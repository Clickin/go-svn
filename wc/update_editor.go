package wc

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/internal/diff"
	"github.com/otuschhoff/go-svn/internal/diff3"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/svn/skel"
)

type UpdateOptions struct {
	Format             int
	StorePristine      *bool
	Callbacks          *ra.Callbacks
	Depth              svn.Depth
	SetDepth           *svn.Depth
	Parents            bool
	IgnoreExternals    bool
	IgnoreAncestry     bool
	Force              bool
	AddsAsModification bool
	Accept             ConflictChoice
	ExternalDiff3      string // Explicitly trusted merge executable, run without a shell.
	SwitchURL          string
	switchTarget       string
	movedAncestor      string
	dirents            []svn.Dirent
	UseCommitTimes     bool
	Notify             notify.Func
}

type ConflictChoice uint8

const (
	ConflictPostpone ConflictChoice = iota
	ConflictWorking
	ConflictBase
	ConflictMine
	ConflictTheirs
	ConflictMineConflict
	ConflictTheirsConflict
)

type updateEditor struct {
	database             *Database
	anchor               string
	repositoryBase       string
	repositoryTarget     string
	links                map[string]string
	options              UpdateOptions
	target               svn.Revnum
	aborted              bool
	corruptPath          string
	deleted              map[string]bool
	shadowDeleted        map[string]bool
	copySources          map[string]nodeRow
	original             map[string]nodeRow
	transactionOpen      bool
	shadowChanges        []notify.Notify
	skipped              []string
	externalObstructions []string
}

type entryMetadata struct {
	revision *svn.Revnum
	date     *int64
	author   *string
}

type updateDirectory struct {
	childEdited  bool
	entry        entryMetadata
	editor       *updateEditor
	path         string
	added        bool
	props        svn.Props
	baseProps    svn.Props
	workingProps svn.Props
	depth        svn.Depth
	localDeleted bool
	localAdded   bool
	adopted      bool
	conflicted   bool
	obstructed   bool
	existed      bool
	shadowed     bool
	shadowDepth  int
}

type updateFile struct {
	parent        *updateDirectory
	lockBroken    bool
	entry         entryMetadata
	editor        *updateEditor
	path          string
	added         bool
	props         svn.Props
	baseProps     svn.Props
	workingProps  svn.Props
	baseChecksum  *svn.Checksum
	baseRevision  svn.Revnum
	temporary     *os.File
	source        pristineReader
	textState     byte
	localModified bool
	localDeleted  bool
	localAdded    bool
	adopted       bool
	obstructed    bool
	conflicted    bool
	shadowed      bool
	shadowDepth   int
}

type updateWindows struct {
	file   *updateFile
	closed bool
}

func NewUpdateEditor(ctx context.Context, database *Database, anchorPath string, options UpdateOptions) (delta.Editor, error) {
	if database == nil || !database.writable {
		return nil, fmt.Errorf("%w: writable working copy required", svn.ErrWCNotLocked)
	}
	anchor, err := database.localRelpath(anchorPath)
	if err != nil {
		return nil, err
	}
	if options.Depth == svn.DepthUnknown {
		options.Depth = svn.DepthInfinity
	}
	repositoryBase := database.repositoryPathForAnchor(anchor)
	if options.SwitchURL != "" {
		var ok bool
		repositoryBase, ok = svnpath.URISkipAncestor(database.repository.Root, options.SwitchURL)
		if !ok {
			return nil, fmt.Errorf("%w: %s", svn.ErrWCInvalidSwitch, options.SwitchURL)
		}
	}
	if _, err := database.sql.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return nil, err
	}
	return &updateEditor{database: database, anchor: anchor, repositoryBase: repositoryBase, repositoryTarget: options.switchTarget, options: options, target: svn.InvalidRevnum, deleted: make(map[string]bool), copySources: make(map[string]nodeRow), original: make(map[string]nodeRow), transactionOpen: true}, nil
}

func (editor *updateEditor) SetTargetRevision(_ context.Context, revision svn.Revnum) error {
	editor.target = revision
	return nil
}

// A start-empty report supplies a complete property list (issue #1672).
func initialDirectoryProps(info *Info) svn.Props {
	if info.Presence == PresenceIncomplete {
		return make(svn.Props)
	}
	return info.BaseProperties.Clone()
}

func (editor *updateEditor) OpenRoot(ctx context.Context, _ svn.Revnum) (delta.DirEditor, error) {
	info, err := editor.database.Info(ctx, editor.localPath(""))
	if err != nil {
		return nil, err
	}
	depth := info.Depth
	if editor.options.SetDepth != nil && editor.repositoryTarget == "" {
		depth = *editor.options.SetDepth
	}
	return &updateDirectory{editor: editor, path: "", props: initialDirectoryProps(info), baseProps: info.BaseProperties.Clone(), workingProps: info.WorkingProperties.Clone(), depth: depth}, nil
}

// A skipped incoming file must be reported missing on the next update
// if this edit also removed the obstructing external's definition.
func (editor *updateEditor) retireFileExternal(ctx context.Context, name string) error {
	db := editor.database
	rel := editor.relpath(name)
	var active bool
	if err := db.sql.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM EXTERNALS WHERE wc_id=? AND local_relpath=?)", db.wcID, rel).Scan(&active); err != nil || active {
		return err
	}
	info, err := db.Info(ctx, editor.localPath(name))
	if err != nil {
		return err
	}
	s, err := db.statusForInfo(ctx, info)
	if err != nil {
		return err
	}
	if s.NodeStatus != StatusNormal || s.PropertyStatus == StatusModified || s.Conflicted {
		return svn.ErrWCLeftLocalMod
	}
	if _, err := db.sql.ExecContext(ctx, `UPDATE NODES SET presence='not-present',file_external=NULL,checksum=NULL,properties=NULL,repos_path=?,revision=? WHERE wc_id=? AND local_relpath=? AND op_depth=0 AND file_external=1`, editor.repositoryPath(name), editor.target, db.wcID, rel); err != nil {
		return err
	}
	_, err = db.Enqueue(ctx, FileRemoveWork(rel))
	return err
}

func (editor *updateEditor) CloseEdit(ctx context.Context) error {
	if editor.aborted {
		return fmt.Errorf("%w: update was aborted", svn.ErrCancelled)
	}
	if err := editor.bumpRevisions(ctx); err != nil {
		editor.rollback()
		return err
	}
	for _, child := range editor.options.dirents {
		if !validCopyName(child.Path) {
			editor.rollback()
			return svn.ErrBadFilename
		}
		if child.Kind != svn.NodeDir && editor.options.Depth == svn.DepthFiles {
			continue
		}
		parent := editor.relpath(editor.repositoryTarget)
		if _, err := editor.database.sql.ExecContext(ctx, `INSERT INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,kind)
 SELECT wc_id,?,0,local_relpath,repos_id,?,revision,'not-present',? FROM NODES_BASE
 WHERE wc_id=? AND local_relpath=? AND presence='normal' AND kind='dir'
 ON CONFLICT(wc_id,local_relpath,op_depth) DO NOTHING`, path.Join(parent, child.Path), editor.repositoryPath(path.Join(editor.repositoryTarget, child.Path)), child.Kind.String(), editor.database.wcID, parent); err != nil {
			editor.rollback()
			return err
		}
	}
	if !editor.options.IgnoreExternals && editor.options.Depth == svn.DepthInfinity {
		if err := editor.database.collectExternals(ctx, editor.relpath(editor.repositoryTarget), editor.repositoryBase, editor.anchor); err != nil {
			editor.rollback()
			return err
		}
		for _, name := range editor.externalObstructions {
			if err := editor.retireFileExternal(ctx, name); err != nil {
				editor.rollback()
				return err
			}
		}
	}
	if err := editor.database.runWorkQueue(ctx); err != nil {
		editor.rollback()
		return err
	}
	if _, err := editor.database.sql.ExecContext(ctx, "COMMIT"); err != nil {
		editor.rollback()
		return err
	}
	editor.transactionOpen = false
	if err := editor.database.syncPristines(ctx); err != nil {
		return err
	}
	if editor.options.Notify != nil {
		editor.options.Notify(notify.Notify{Action: notify.ActionUpdateCompleted, Path: editor.localPath(""), Revision: editor.target})
	}
	return nil
}

// Like libsvn_wc/wc_db.c:bump_node_revision, visit BASE even for an empty edit.
func (editor *updateEditor) bumpRevisions(ctx context.Context) error {
	if !editor.target.IsValid() {
		return nil
	}
	db := editor.database
	target := editor.relpath(editor.repositoryTarget)
	if moved := editor.options.movedAncestor; moved != "" {
		if err := db.RecordTreeConflict(ctx, moved, svn.NodeDir, "moved-away", "edited", editor.target); err != nil {
			return err
		}
		if fn := editor.options.Notify; fn != nil {
			fn(notify.Notify{Action: notify.ActionTreeConflict, Path: moved, Kind: svn.NodeDir})
		}
	}
	depth := editor.options.Depth
	const tree = `WITH RECURSIVE tree(local_relpath, presence, level) AS (
 SELECT local_relpath, presence, 0 FROM NODES_BASE WHERE wc_id=?1 AND local_relpath=?2
 AND presence IN ('normal','incomplete')
 UNION ALL
 SELECT n.local_relpath,n.presence,t.level+1 FROM tree t JOIN NODES_BASE n
 ON n.wc_id=?1 AND n.parent_relpath=t.local_relpath
 WHERE t.presence IN ('normal','incomplete') AND COALESCE(n.file_external,0)=0
 AND n.local_relpath NOT IN (SELECT value FROM json_each(?5) WHERE value IS NOT NULL)
 AND (?3='infinity' OR (t.level=0 AND (?3='immediates' OR (?3='files' AND n.kind!='dir'))))
 ) `
	skipped, err := json.Marshal(editor.skipped)
	if err != nil {
		return err
	}
	args := []any{db.wcID, target, depth.String(), editor.target, string(skipped)}
	if _, err := db.sql.ExecContext(ctx, tree+`DELETE FROM NODES WHERE wc_id=?1 AND op_depth=0
 AND (presence='server-excluded' AND revision IS NOT ?4 OR presence='not-present' AND
 (revision IS NOT ?4 OR EXISTS (SELECT 1 FROM NODES_BASE p WHERE p.wc_id=?1 AND p.local_relpath=NODES.parent_relpath
 AND NODES.repos_path=trim(p.repos_path||'/'||ltrim(substr(NODES.local_relpath,length(p.local_relpath)+1),'/'),'/'))
 AND NOT EXISTS(SELECT 1 FROM ACTUAL_NODE a WHERE a.wc_id=?1 AND a.local_relpath=NODES.local_relpath AND a.conflict_data IS NOT NULL)))
 AND local_relpath IN (SELECT local_relpath FROM tree)`, args...); err != nil {
		return err
	}
	// A normal update follows links reported by Crawl; only switch rewrites their URLs.
	var switchRoot any
	if editor.options.SwitchURL != "" {
		switchRoot = editor.repositoryBase
		// An unchanged file may not receive an editor callback on switch.
		rows, err := db.sql.QueryContext(ctx, tree+`SELECT local_relpath FROM NODES_BASE WHERE wc_id=?1 AND presence='normal' AND kind='file'
 AND local_relpath IN (SELECT local_relpath FROM tree) AND instr(properties,'svn:keywords')>0
 AND repos_path != trim(?6 || '/' || ltrim(substr(local_relpath,length(?2)+1),'/'),'/')`, append(args, switchRoot)...)
		if err != nil {
			return err
		}
		var files []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			files = append(files, name)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, name := range files {
			local, err := db.resolveWorkPath(name)
			if err != nil {
				return err
			}
			info, err := db.Info(ctx, local)
			if err != nil {
				return err
			}
			if info.OperationDepth != 0 || info.Conflict != nil || len(info.WorkingProperties[props.Keywords]) == 0 || len(info.WorkingProperties[props.Special]) != 0 {
				continue
			}
			st, err := os.Lstat(local)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if st.Mode().IsRegular() {
				if _, err := db.Enqueue(ctx, FileInstallWork(name, false, false, name)); err != nil {
					return err
				}
			}
		}
	}
	_, err = db.sql.ExecContext(ctx, tree+`UPDATE NODES SET revision=?4,
 repos_path=CASE WHEN ?6 IS NULL THEN repos_path ELSE
 trim(?6 || '/' || ltrim(substr(local_relpath,length(?2)+1),'/'),'/') END
 WHERE wc_id=?1 AND op_depth=0 AND (revision IS NOT ?4 OR ?6 IS NOT NULL)
 AND local_relpath IN (SELECT local_relpath FROM tree)`, append(args, switchRoot)...)
	return err
}

func (editor *updateEditor) AbortEdit(ctx context.Context) error {
	if editor.aborted {
		return nil
	}
	editor.aborted = true
	editor.rollback()
	// On a corrupt base, retry open directories from scratch, not the damaged file.
	if editor.corruptPath != "" && editor.target.IsValid() && editor.options.SwitchURL == "" {
		_, err := editor.database.sql.ExecContext(ctx, `UPDATE NODES SET presence='incomplete',revision=?
WHERE wc_id=? AND op_depth=0 AND kind='dir' AND presence IN ('normal','incomplete')
AND (local_relpath=? OR local_relpath LIKE ? ESCAPE '#')
AND (local_relpath='' OR instr(?,local_relpath||'/')=1)`, editor.target, editor.database.wcID, editor.relpath(editor.repositoryTarget), descendantPattern(editor.relpath(editor.repositoryTarget)), editor.corruptPath)
		return err
	}
	return nil
}

func (editor *updateEditor) rollback() {
	if editor.transactionOpen {
		_, _ = editor.database.sql.Exec("ROLLBACK")
		editor.transactionOpen = false
	}
}

func (editor *updateEditor) relpath(editorPath string) string {
	return path.Join(editor.anchor, editorPath)
}
func (editor *updateEditor) localPath(editorPath string) string {
	return filepath.Join(editor.database.wcRoot, filepath.FromSlash(editor.relpath(editorPath)))
}
func (editor *updateEditor) rememberLink(name string, info *Info) {
	editor.original[name] = nodeRow{reposPath: info.RepositoryPath, revision: info.Revision}
	if editor.options.SwitchURL == "" && info.OperationDepth == 0 && info.RepositoryPath != editor.repositoryPath(name) {
		if editor.links == nil {
			editor.links = make(map[string]string)
		}
		editor.links[name] = info.RepositoryPath
	}
}

func (editor *updateEditor) repositoryPath(editorPath string) string {
	if len(editor.links) > 0 {
		for p := editorPath; p != ""; p = svnpath.RelpathDirname(p) {
			if base, ok := editor.links[p]; ok {
				return svnpath.RelpathJoin(base, strings.TrimPrefix(editorPath, p))
			}
		}
	}
	if editor.options.SwitchURL != "" && editor.repositoryTarget != "" {
		if editorPath == editor.repositoryTarget {
			return editor.repositoryBase
		}
		if relative, ok := strings.CutPrefix(editorPath, editor.repositoryTarget+"/"); ok {
			return path.Join(editor.repositoryBase, relative)
		}
	}
	return path.Join(editor.repositoryBase, editorPath)
}

func (editor *updateEditor) directoryDepth(editorPath string, current svn.Depth) svn.Depth {
	if editor.options.SetDepth == nil {
		return current
	}
	if *editor.options.SetDepth == svn.DepthInfinity {
		return svn.DepthInfinity
	}
	if editor.repositoryTarget == "" {
		return current
	}
	if editorPath == editor.repositoryTarget {
		return *editor.options.SetDepth
	}
	relative, ok := strings.CutPrefix(editorPath, editor.repositoryTarget+"/")
	if ok && *editor.options.SetDepth == svn.DepthImmediates && !strings.Contains(relative, "/") {
		return svn.DepthEmpty
	}
	return current
}

func copySourceKey(repositoryPath string, revision svn.Revnum) string {
	return strings.TrimPrefix(repositoryPath, "/") + "@" + strconv.FormatInt(int64(revision), 10)
}

func (editor *updateEditor) rememberCopySources(ctx context.Context, relpath string) ([]*skel.Node, error) {
	var removals []*skel.Node
	rows, err := editor.database.sql.QueryContext(ctx, `SELECT `+nodeColumns+` FROM NODES_BASE
		WHERE wc_id=? AND (local_relpath=? OR local_relpath LIKE ? ESCAPE '#') ORDER BY local_relpath DESC`, editor.database.wcID, relpath, descendantPattern(relpath))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row nodeRow
		if err := scanNode(rows, &row); err != nil {
			return nil, err
		}
		editor.copySources[copySourceKey(row.reposPath, row.revision)] = row
		if row.presence == string(PresenceNormal) {
			// A replacement can re-add these paths before the removal queue runs.
			if name, ok := svnpath.RelpathSkipAncestor(editor.anchor, row.relpath); ok {
				editor.deleted[name] = true
			}
			item := FileRemoveWork(row.relpath)
			if row.kind == "dir" {
				item = DirectoryRemoveWork(row.relpath, false)
			}
			removals = append(removals, item)
		}
	}
	return removals, rows.Err()
}

func (editor *updateEditor) copySourceNode(ctx context.Context, source *delta.CopySource) (*nodeRow, error) {
	if source == nil || !source.Rev.IsValid() {
		return nil, nil
	}
	repositoryPath := source.Path
	if svnpath.IsURL(repositoryPath) {
		var ok bool
		repositoryPath, ok = svnpath.URISkipAncestor(editor.database.repository.Root, repositoryPath)
		if !ok {
			return nil, fmt.Errorf("%w: %s", svn.ErrRAIllegalURL, source.Path)
		}
	}
	repositoryPath = strings.TrimPrefix(repositoryPath, "/")
	if cached, ok := editor.copySources[copySourceKey(repositoryPath, source.Rev)]; ok {
		copy := cached
		return &copy, nil
	}
	row := &nodeRow{}
	err := editor.database.sql.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM NODES_BASE
		WHERE wc_id=? AND repos_path=? AND revision=? LIMIT 1`, editor.database.wcID, repositoryPath, source.Rev).Scan(
		&row.relpath, &row.opDepth, &row.reposID, &row.reposPath, &row.revision, &row.presence,
		&row.movedHere, &row.movedTo, &row.kind, &row.properties, &row.depth, &row.checksum,
		&row.symlinkTarget, &row.changedRevision, &row.changedDate, &row.changedAuthor,
		&row.translatedSize, &row.lastModified, &row.fileExternal,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (editor *updateEditor) materializeCopyDirectory(ctx context.Context, editorPath string, source *delta.CopySource) (*nodeRow, error) {
	root, err := editor.copySourceNode(ctx, source)
	if err != nil || root == nil || root.kind != svn.NodeDir.String() || root.depth != svn.DepthInfinity.String() {
		return nil, err
	}
	sourcePath := root.reposPath
	byPath := make(map[string]nodeRow)
	rows, err := editor.database.sql.QueryContext(ctx, `SELECT `+nodeColumns+` FROM NODES_BASE
		WHERE wc_id=? AND (repos_path=? OR repos_path LIKE ? ESCAPE '#') ORDER BY repos_path`, editor.database.wcID, sourcePath, descendantPattern(sourcePath))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var row nodeRow
		if err := scanNode(rows, &row); err != nil {
			rows.Close()
			return nil, err
		}
		if row.revision != source.Rev {
			rows.Close()
			return nil, nil
		}
		byPath[row.reposPath] = row
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, row := range editor.copySources {
		if row.revision == source.Rev && (row.reposPath == sourcePath || strings.HasPrefix(row.reposPath, sourcePath+"/")) {
			byPath[row.reposPath] = row
		}
	}
	if len(byPath) == 0 {
		return nil, nil
	}
	paths := make([]string, 0, len(byPath))
	for repositoryPath := range byPath {
		paths = append(paths, repositoryPath)
	}
	sort.Slice(paths, func(left, right int) bool {
		leftDepth, rightDepth := strings.Count(paths[left], "/"), strings.Count(paths[right], "/")
		return leftDepth < rightDepth || leftDepth == rightDepth && paths[left] < paths[right]
	})
	for _, repositoryPath := range paths {
		row := byPath[repositoryPath]
		suffix := strings.TrimPrefix(strings.TrimPrefix(repositoryPath, sourcePath), "/")
		relpath := editor.relpath(path.Join(editorPath, suffix))
		parent := path.Dir(relpath)
		if parent == "." {
			parent = ""
		}
		presence := PresenceNormal
		if suffix == "" {
			presence = PresenceIncomplete
		}
		_, err := editor.database.sql.ExecContext(ctx, `INSERT INTO NODES
			(wc_id, local_relpath, op_depth, parent_relpath, repos_id, repos_path, revision, presence, kind, properties,
			depth, checksum, symlink_target, changed_revision, changed_date, changed_author, file_external)
			VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''),
			NULLIF(?, -1), NULLIF(?, 0), NULLIF(?, ''), ?)
			ON CONFLICT(wc_id, local_relpath, op_depth) DO UPDATE SET repos_id=excluded.repos_id, repos_path=excluded.repos_path,
			revision=excluded.revision, presence=excluded.presence, kind=excluded.kind, properties=excluded.properties,
			depth=excluded.depth, checksum=excluded.checksum, symlink_target=excluded.symlink_target,
			changed_revision=excluded.changed_revision, changed_date=excluded.changed_date, changed_author=excluded.changed_author,
			file_external=excluded.file_external`, editor.database.wcID, relpath, nullableParent(relpath, parent), editor.database.repository.ID,
			editor.repositoryPath(path.Join(editorPath, suffix)), editor.target, string(presence), row.kind, []byte(row.properties),
			row.depth, row.checksum, row.symlinkTarget, row.changedRevision, row.changedDate, row.changedAuthor, row.fileExternal)
		if err != nil {
			return nil, err
		}
		op := workFileInstall
		arguments := []string{relpath, boolString(editor.options.UseCommitTimes), "1"}
		if row.kind == svn.NodeDir.String() {
			op, arguments = workDirInstall, []string{relpath}
		}
		if _, err := editor.database.Enqueue(ctx, WorkItem(op, arguments...)); err != nil {
			return nil, err
		}
	}
	return root, nil
}

func (database *Database) repositoryPathForAnchor(anchor string) string {
	var repositoryPath string
	_ = database.sql.QueryRow(`SELECT COALESCE(repos_path, '') FROM NODES_CURRENT WHERE wc_id = ? AND local_relpath = ?`, database.wcID, anchor).Scan(&repositoryPath)
	return repositoryPath
}

// Preserve mixed-revision and switched children as separate copy roots.
func (db *Database) preserveBase(ctx context.Context, rel string) error {
	var hidden string
	err := db.sql.QueryRowContext(ctx, `SELECT local_relpath FROM NODES_BASE WHERE wc_id=? AND presence='server-excluded' AND local_relpath LIKE ? ESCAPE '#' LIMIT 1`, db.wcID, descendantPattern(rel)).Scan(&hidden)
	if err == nil {
		return svn.NewError(svn.ErrWCPathUnexpectedStatus, fmt.Sprintf("Cannot copy '%s' excluded by server", filepath.Join(db.wcRoot, filepath.FromSlash(hidden))))
	}
	if err != sql.ErrNoRows {
		return err
	}
	_, err = db.sql.ExecContext(ctx, `WITH RECURSIVE copies(rel,origin,rev,layer,level) AS (
 SELECT local_relpath,repos_path,revision,?3,?3 FROM NODES_BASE WHERE wc_id=?1 AND local_relpath=?2
 UNION ALL
 SELECT n.local_relpath,n.repos_path,n.revision,
 CASE WHEN n.revision=p.rev AND n.repos_path=p.origin||substr(n.local_relpath,length(p.rel)+1) THEN p.layer ELSE p.level+1 END,p.level+1
 FROM NODES_BASE n JOIN copies p ON n.parent_relpath=p.rel WHERE n.wc_id=?1 AND n.presence='normal'
 )
 INSERT OR IGNORE INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,kind,properties,depth,checksum,symlink_target,changed_revision,changed_date,changed_author)
 SELECT wc_id,local_relpath,layer,parent_relpath,repos_id,repos_path,revision,'normal',kind,properties,depth,checksum,symlink_target,changed_revision,changed_date,changed_author
 FROM NODES_BASE JOIN copies ON local_relpath=rel WHERE wc_id=?1`, db.wcID, rel, relpathDepth(rel))
	return err
}

func (directory *updateDirectory) DeleteEntry(ctx context.Context, name string, _ svn.Revnum) error {
	directory.childEdited = true
	if err := validateEditorPath(name); err != nil {
		return err
	}
	if directory.obstructed {
		return nil
	}
	relpath := directory.editor.relpath(name)
	directory.editor.deleted[name] = true
	removals, err := directory.editor.rememberCopySources(ctx, relpath)
	if err != nil {
		return err
	}
	info, infoErr := directory.editor.database.Info(ctx, directory.editor.localPath(name))
	if infoErr == nil {
		directory.editor.rememberLink(name, info)
		if info.Schedule == ScheduleReplace {
			base, err := directory.editor.database.readNode(ctx, "NODES_BASE", relpath)
			if err != nil {
				return err
			}
			directory.editor.original[name] = *base
		}
	}
	locallyModified := false
	reason := "edited"
	if infoErr == nil && info.Lock != nil {
		if err := directory.editor.database.RemoveLock(ctx, info.RepositoryPath); err != nil {
			return err
		}
	}
	if infoErr == nil && info.Schedule != ScheduleDelete && directory.shadowDepth != obstructedAncestor {
		if info.Kind == svn.NodeDir {
			if st, err := os.Lstat(directory.editor.localPath(name)); err == nil && !st.IsDir() {
				locallyModified, reason = true, "replaced"
			} else if err == nil {
				err = directory.editor.database.Diff(ctx, directory.editor.localPath(name), svn.DepthInfinity, func(context.Context, *Difference) error {
					locallyModified = true
					return nil
				})
				if err != nil {
					return err
				}
			}
		} else {
			status, err := directory.editor.database.statusForInfo(ctx, info)
			if err != nil {
				return err
			}
			locallyModified = status.TextStatus == StatusModified || status.PropertyStatus == StatusModified
			if status.TextStatus == StatusObstructed {
				locallyModified, reason = true, "replaced"
			}
		}
	}
	if infoErr == nil && info.Schedule == ScheduleReplace {
		locallyModified, reason = true, "replaced"
	}
	if directory.editor.options.Accept == ConflictTheirs && reason != "replaced" {
		locallyModified = false
	}
	if locallyModified {
		if err := directory.editor.database.preserveBase(ctx, relpath); err != nil {
			return err
		}
	}
	if _, err := directory.editor.database.sql.ExecContext(ctx, `DELETE FROM NODES WHERE wc_id = ? AND (local_relpath = ? OR local_relpath LIKE ? ESCAPE '#') AND op_depth = 0`, directory.editor.database.wcID, relpath, descendantPattern(relpath)); err != nil {
		return err
	}
	// A replacement's delete markers no longer hide anything once BASE is gone.
	if infoErr == nil && info.Schedule == ScheduleReplace && info.Kind == svn.NodeDir {
		db := directory.editor.database
		if _, err := db.sql.ExecContext(ctx, `DELETE FROM NODES WHERE wc_id=? AND local_relpath LIKE ? ESCAPE '#'
 AND op_depth=? AND presence='base-deleted' AND moved_to IS NULL`, db.wcID, descendantPattern(relpath), info.OperationDepth); err != nil {
			return err
		}
	}
	// The unchanged parent must report a deleted update target on its next crawl.
	if infoErr == nil && (name == directory.editor.repositoryTarget || directory.editor.database.isSwitched(ctx, info)) {
		db := directory.editor.database
		if _, err := db.sql.ExecContext(ctx, `INSERT INTO NODES
(wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,kind)
VALUES (?,?,0,?,?,?,?,'not-present',?)`, db.wcID, relpath, svnpath.RelpathDirname(relpath), db.repository.ID, info.RepositoryPath, directory.editor.target, info.Kind.String()); err != nil {
			return err
		}
	}
	if _, err := directory.editor.database.sql.ExecContext(ctx, `DELETE FROM EXTERNALS WHERE wc_id=? AND (def_local_relpath=? OR def_local_relpath LIKE ? ESCAPE '#')`, directory.editor.database.wcID, relpath, descendantPattern(relpath)); err != nil {
		return err
	}
	if directory.shadowDepth == obstructedAncestor && infoErr == nil {
		return directory.editor.closeShadow(ctx, name, info.Kind, 'D', obstructedAncestor)
	}
	if infoErr == nil && info.Schedule == ScheduleDelete {
		db := directory.editor.database
		if _, err := db.sql.ExecContext(ctx, `DELETE FROM NODES WHERE wc_id=? AND (local_relpath=? OR local_relpath LIKE ? ESCAPE '#') AND presence='base-deleted'`, db.wcID, relpath, descendantPattern(relpath)); err != nil {
			return err
		}
		if directory.deletedAncestor() != 0 {
			return directory.editor.closeShadow(ctx, name, info.Kind, 'D', directory.deletedAncestor())
		}
		reason = "deleted"
		if info.MovedTo != "" {
			reason = "moved-away"
		}
		if err := db.recordTreeConflict(ctx, directory.editor, name, info.Kind, reason, "deleted"); err != nil {
			return err
		}
		// The add half of a replacement must remain below the local deletion.
		if directory.editor.shadowDeleted == nil {
			directory.editor.shadowDeleted = make(map[string]bool)
		}
		directory.editor.shadowDeleted[name] = true
		directory.editor.notifyChange(name, info.Kind, false, false, true, false, 0, 0)
		return nil
	}
	if locallyModified {
		if directory.editor.shadowDeleted == nil {
			directory.editor.shadowDeleted = make(map[string]bool)
		}
		directory.editor.shadowDeleted[name] = true
		if err := directory.editor.database.recordTreeConflict(ctx, directory.editor, name, info.Kind, reason, "deleted"); err != nil {
			return err
		}
		if fn := directory.editor.options.Notify; fn != nil {
			fn(notify.Notify{Action: notify.ActionTreeConflict, Path: directory.editor.localPath(name), Kind: info.Kind})
		}
		return nil
	}
	// Only remove BASE children. Unversioned entries keep their directories alive.
	if infoErr == nil && len(removals) > 0 {
		if _, err := directory.editor.database.Enqueue(ctx, skel.NewList(removals...)); err != nil {
			return err
		}
	}
	if directory.editor.options.Notify != nil {
		directory.editor.options.Notify(notify.Notify{Action: notify.ActionUpdateDelete, Path: directory.editor.localPath(name)})
	}
	return nil
}

func (directory *updateDirectory) addShadowDepth(name string) int {
	if directory.editor.shadowDeleted[name] {
		return relpathDepth(directory.editor.relpath(name))
	}
	return directory.deletedAncestor()
}

func (directory *updateDirectory) deletedAncestor() int {
	if directory.shadowDepth != 0 {
		return directory.shadowDepth
	}
	if directory.localDeleted || directory.localAdded {
		return relpathDepth(directory.editor.relpath(directory.path))
	}
	return 0
}

// A wrong-kind ancestor shadows the edit without a working delete layer.
const obstructedAncestor = -1

// The delete op-root owns the conflict. Descendants advance BASE only.
func (editor *updateEditor) closeShadow(ctx context.Context, name string, kind svn.NodeKind, action byte, depth int) error {
	if editor.options.Accept == ConflictMineConflict && (action != 'U' || kind != svn.NodeDir) {
		editor.shadowChanges = append(editor.shadowChanges, notify.Notify{ContentState: action, Path: editor.relpath(name), Kind: kind})
	}
	if action == 'A' && editor.shadowDeleted[name] {
		// The editor sends a replacement as delete followed by add.
		db := editor.database
		rel := editor.relpath(name)
		actual, err := db.readActual(ctx, rel)
		if err != nil {
			return err
		}
		if actual == nil || actual.conflict == nil || !actual.conflict.Tree || actual.conflict.Data == nil || len(actual.conflict.Data.Children) != 2 {
			return svn.ErrWCCorrupt
		}
		c := actual.conflict
		records := skel.NewList()
		for _, record := range c.Data.Children[1].Children {
			if len(record.Children) == 0 || string(record.Children[0].Atom) != "tree" {
				records.Children = append(records.Children, record)
			}
		}
		conflict := skel.NewList(editor.conflictHeader(name, c.Left.Revision, c.Left.Kind, kind), records)
		tree := skel.NewList(skel.NewString("tree"), skel.NewList(), skel.NewString(c.TreeReason), skel.NewString("replaced"))
		if err := db.storeConflict(ctx, rel, conflict, tree); err != nil {
			return err
		}
	} else if action == 'A' && depth > 0 {
		db := editor.database
		if _, err := db.sql.ExecContext(ctx, `INSERT OR IGNORE INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,presence,kind)
 SELECT wc_id,local_relpath,?,parent_relpath,'base-deleted',kind FROM NODES_BASE WHERE wc_id=? AND local_relpath=?`, depth, db.wcID, editor.relpath(name)); err != nil {
			return err
		}
	}
	if fn := editor.options.Notify; fn != nil {
		fn(notify.Notify{Action: notify.ActionUpdateShadowed, ContentState: action, Path: editor.localPath(name), Kind: kind})
	}
	return nil
}

// Leave a not-present BASE row so a skipped add is retried on the next crawl.
func (editor *updateEditor) skipConflictedAdd(ctx context.Context, name string, kind svn.NodeKind) (bool, error) {
	if editor.deleted[name] {
		return false, nil
	}
	db := editor.database
	rel := editor.relpath(name)
	actual, err := db.readActual(ctx, rel)
	if err != nil || actual == nil || actual.conflict == nil || !actual.conflict.Tree {
		return false, err
	}
	err = editor.rememberSkippedAdd(ctx, name, kind)
	if err == nil && editor.options.Notify != nil {
		editor.options.Notify(notify.Notify{Action: notify.ActionSkip, Path: editor.localPath(name), ContentState: 'C'})
	}
	return true, err
}

func (editor *updateEditor) rememberSkippedAdd(ctx context.Context, name string, kind svn.NodeKind) error {
	db := editor.database
	rel := editor.relpath(name)
	editor.skipped = append(editor.skipped, rel)
	_, err := db.sql.ExecContext(ctx, `INSERT OR IGNORE INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,kind)
 VALUES(?,?,0,?,?,?,?,'not-present',?)`, db.wcID, rel, svnpath.RelpathDirname(rel), db.repository.ID, editor.repositoryPath(name), editor.target, kind.String())
	return err
}

// A plain local add can become a modification against an empty base.
func (editor *updateEditor) adoptAdd(ctx context.Context, info *Info, kind svn.NodeKind) (bool, error) {
	if !editor.options.AddsAsModification || info.Copied || info.Kind != kind || len(info.WorkingProperties[props.Special]) != 0 {
		return false, nil
	}
	st, err := os.Lstat(info.Path)
	if err != nil || !(st.IsDir() && kind == svn.NodeDir || st.Mode().IsRegular() && kind == svn.NodeFile) {
		return false, nil
	}
	_, err = editor.database.sql.ExecContext(ctx, "DELETE FROM NODES WHERE wc_id=? AND local_relpath=? AND op_depth=? AND op_depth>0", editor.database.wcID, info.RelativePath, info.OperationDepth)
	return err == nil, err
}

func (directory *updateDirectory) AddDirectory(ctx context.Context, name string, source *delta.CopySource) (delta.DirEditor, error) {
	if strings.EqualFold(path.Base(name), ".svn") {
		return nil, svn.NewError(svn.ErrWCObstructedUpdate, fmt.Sprintf("Failed to add directory '%s': object of the same name as the administrative directory", directory.editor.localPath(name)))
	}
	if err := validateEditorPath(name); err != nil {
		return nil, err
	}
	if skip, err := directory.editor.skipConflictedAdd(ctx, name, svn.NodeDir); err != nil {
		return nil, err
	} else if skip {
		return noopUpdateDirectory(ctx)
	}
	depth := svn.DepthInfinity
	if name == directory.editor.repositoryTarget {
		depth = directory.editor.options.Depth
	} else if directory.depth == svn.DepthImmediates || directory.path == directory.editor.repositoryTarget && directory.editor.options.Depth == svn.DepthImmediates {
		depth = svn.DepthEmpty
	}
	if d := directory.addShadowDepth(name); d != 0 {
		directory.childEdited = true
		return &updateDirectory{editor: directory.editor, path: name, added: true, props: make(svn.Props), depth: depth, shadowDepth: d}, nil
	}
	if directory.obstructed {
		child := &updateDirectory{editor: directory.editor, path: name, added: true, props: make(svn.Props), depth: depth, obstructed: true, shadowed: true}
		if err := child.writeNode(ctx, PresenceIncomplete); err != nil {
			return nil, err
		}
		return child, nil
	}
	if info, err := directory.editor.database.Info(ctx, directory.editor.localPath(name)); err == nil {
		switch info.Schedule {
		case ScheduleDelete:
			return &updateDirectory{editor: directory.editor, path: name, props: info.BaseProperties.Clone(), baseProps: info.BaseProperties.Clone(), workingProps: info.WorkingProperties.Clone(), depth: directory.editor.directoryDepth(name, info.Depth), localDeleted: true}, nil
		case ScheduleAdd:
			adopt, err := directory.editor.adoptAdd(ctx, info, svn.NodeDir)
			if err != nil {
				return nil, err
			}
			child := &updateDirectory{editor: directory.editor, path: name, added: true, localAdded: !adopt, adopted: adopt, existed: adopt, workingProps: info.WorkingProperties, props: make(svn.Props), depth: depth}
			if err := child.writeNode(ctx, PresenceIncomplete); err != nil {
				return nil, err
			}
			return child, nil
		}
	}
	if st, err := os.Lstat(directory.editor.localPath(name)); err == nil && !directory.editor.deleted[name] {
		if st.IsDir() {
			if _, err := os.Lstat(filepath.Join(directory.editor.localPath(name), ".svn", "wc.db")); err == nil {
				if err := directory.editor.rememberSkippedAdd(ctx, name, svn.NodeDir); err != nil {
					return nil, err
				}
				if fn := directory.editor.options.Notify; fn != nil {
					fn(notify.Notify{Action: notify.ActionSkip, ContentState: 'W', Path: directory.editor.localPath(name)})
				}
				return delta.Noop().OpenRoot(ctx, directory.editor.target)
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		child := &updateDirectory{editor: directory.editor, path: name, added: true, props: make(svn.Props), depth: depth, existed: true, obstructed: !directory.editor.options.Force || !st.IsDir()}
		if err := child.writeNode(ctx, PresenceIncomplete); err != nil {
			return nil, err
		}
		return child, nil
	}
	if source != nil {
		sourceNode, err := directory.editor.materializeCopyDirectory(ctx, name, source)
		if err != nil {
			return nil, err
		}
		if sourceNode != nil {
			properties, err := parseProperties([]byte(sourceNode.properties))
			if err != nil {
				return nil, err
			}
			return &updateDirectory{editor: directory.editor, path: name, added: true, props: properties.Clone(), baseProps: properties.Clone(), workingProps: properties.Clone(), depth: depth}, nil
		}
	}
	child := &updateDirectory{editor: directory.editor, path: name, added: true, props: make(svn.Props), depth: depth}
	if err := child.writeNode(ctx, PresenceIncomplete); err != nil {
		return nil, err
	}
	if _, err := directory.editor.database.Enqueue(ctx, WorkItem(workDirInstall, directory.editor.relpath(name))); err != nil {
		return nil, err
	}
	return child, nil
}

func (editor *updateEditor) skipUnresolved(info *Info) bool {
	c := info.Conflict
	if c == nil || c.Tree || !c.Text && !c.Property {
		return false
	}
	editor.skipped = append(editor.skipped, info.RelativePath)
	if fn := editor.options.Notify; fn != nil {
		fn(notify.Notify{Action: notify.ActionSkip, Path: info.Path, ContentState: 'C'})
	}
	return true
}

func (directory *updateDirectory) OpenDirectory(ctx context.Context, name string, _ svn.Revnum) (delta.DirEditor, error) {
	directory.childEdited = true
	if err := validateEditorPath(name); err != nil {
		return nil, err
	}
	if directory.obstructed {
		return noopUpdateDirectory(ctx)
	}
	info, err := directory.editor.database.Info(ctx, directory.editor.localPath(name))
	if err != nil {
		return directory.AddDirectory(ctx, name, nil)
	}
	if info.Conflict != nil {
		if _, err := directory.editor.database.statusForInfo(ctx, info); err != nil {
			return nil, err
		}
		if directory.editor.skipUnresolved(info) {
			return noopUpdateDirectory(ctx)
		}
	}
	directory.editor.rememberLink(name, info)
	if info.Schedule == ScheduleReplace {
		base, err := directory.editor.database.readNode(ctx, "NODES_BASE", directory.editor.relpath(name))
		if err != nil {
			return nil, err
		}
		directory.editor.original[name] = *base
	}
	if info.Conflict != nil && info.Conflict.Tree && info.OperationDepth > 0 {
		base, err := directory.editor.database.readNode(ctx, "NODES_BASE", directory.editor.relpath(name))
		if err != nil {
			return nil, err
		}
		baseProps, err := parseProperties([]byte(base.properties))
		if err != nil {
			return nil, err
		}
		return &updateDirectory{editor: directory.editor, path: name, added: true, localAdded: true, conflicted: true, props: baseProps.Clone(), baseProps: baseProps, workingProps: info.WorkingProperties.Clone(), depth: info.Depth}, nil
	}
	shadow := directory.deletedAncestor()
	if shadow == 0 && info.Schedule == ScheduleNormal {
		if st, err := os.Lstat(info.Path); err == nil && !st.IsDir() {
			if err := directory.editor.database.recordTreeConflict(ctx, directory.editor, name, svn.NodeDir, "obstructed", "edited"); err != nil {
				return nil, err
			}
			directory.editor.notifyChange(name, svn.NodeDir, false, false, true, false, 0, 0)
			shadow = obstructedAncestor
		}
	}
	return &updateDirectory{editor: directory.editor, path: name, props: initialDirectoryProps(info), baseProps: info.BaseProperties.Clone(), workingProps: info.WorkingProperties.Clone(), depth: directory.editor.directoryDepth(name, info.Depth), localDeleted: info.Schedule == ScheduleDelete || info.Schedule == ScheduleReplace, shadowDepth: shadow, conflicted: shadow == obstructedAncestor && directory.shadowDepth != obstructedAncestor}, nil
}

func (directory *updateDirectory) ChangeProp(_ context.Context, name string, value []byte) error {
	return directory.entry.changeProperty(directory.props, name, value)
}

func (directory *updateDirectory) AbsentDirectory(ctx context.Context, name string) error {
	return directory.absentNode(ctx, name, svn.NodeDir)
}

func (directory *updateDirectory) AddFile(ctx context.Context, name string, source *delta.CopySource) (delta.FileEditor, error) {
	if err := validateEditorPath(name); err != nil {
		return nil, err
	}
	if skip, err := directory.editor.skipConflictedAdd(ctx, name, svn.NodeFile); err != nil {
		return nil, err
	} else if skip {
		return noopUpdateFile(ctx)
	}
	if d := directory.addShadowDepth(name); d != 0 {
		directory.childEdited = true
		return &updateFile{editor: directory.editor, path: name, added: true, props: make(svn.Props), shadowDepth: d}, nil
	}
	if directory.obstructed {
		return &updateFile{editor: directory.editor, path: name, added: true, props: make(svn.Props), localModified: true, obstructed: true, shadowed: true}, nil
	}
	if info, err := directory.editor.database.Info(ctx, directory.editor.localPath(name)); err == nil {
		if info.FileExternal {
			directory.editor.externalObstructions = append(directory.editor.externalObstructions, name)
			if fn := directory.editor.options.Notify; fn != nil {
				fn(notify.Notify{Action: notify.ActionSkip, Path: info.Path})
			}
			return noopUpdateFile(ctx)
		}
		switch info.Schedule {
		case ScheduleDelete:
			return &updateFile{editor: directory.editor, path: name, props: info.BaseProperties.Clone(), baseProps: info.BaseProperties.Clone(), workingProps: info.WorkingProperties.Clone(), baseChecksum: info.Checksum, baseRevision: info.Revision, localDeleted: true}, nil
		case ScheduleAdd:
			adopt, err := directory.editor.adoptAdd(ctx, info, svn.NodeFile)
			if err != nil {
				return nil, err
			}
			return &updateFile{editor: directory.editor, path: name, added: true, props: make(svn.Props), localAdded: !adopt, adopted: adopt, localModified: adopt, workingProps: info.WorkingProperties}, nil
		}
	}
	if st, err := os.Lstat(directory.editor.localPath(name)); err == nil && !directory.editor.deleted[name] {
		return &updateFile{editor: directory.editor, path: name, added: true, props: make(svn.Props), localModified: true, obstructed: !directory.editor.options.Force || !st.Mode().IsRegular()}, nil
	}
	if sourceNode, err := directory.editor.copySourceNode(ctx, source); err == nil && sourceNode != nil {
		properties, err := parseProperties([]byte(sourceNode.properties))
		if err != nil {
			return nil, err
		}
		var checksum *svn.Checksum
		if sourceNode.checksum != "" {
			parsed, err := svn.ParseChecksum(sourceNode.checksum)
			if err != nil {
				return nil, err
			}
			checksum = &parsed
		}
		return &updateFile{editor: directory.editor, path: name, added: true, props: properties.Clone(), baseProps: properties.Clone(), workingProps: properties.Clone(), baseChecksum: checksum, baseRevision: source.Rev}, nil
	} else if err != nil && source != nil {
		return nil, err
	}
	return &updateFile{editor: directory.editor, path: name, added: true, props: make(svn.Props)}, nil
}

func (directory *updateDirectory) OpenFile(ctx context.Context, name string, _ svn.Revnum) (delta.FileEditor, error) {
	if err := validateEditorPath(name); err != nil {
		return nil, err
	}
	if directory.obstructed {
		return noopUpdateFile(ctx)
	}
	info, err := directory.editor.database.Info(ctx, directory.editor.localPath(name))
	if err != nil {
		return directory.AddFile(ctx, name, nil)
	}
	directory.editor.rememberLink(name, info)
	if directory.shadowDepth == obstructedAncestor {
		return &updateFile{editor: directory.editor, path: name, props: info.BaseProperties.Clone(), baseProps: info.BaseProperties, baseChecksum: info.Checksum, baseRevision: info.Revision, shadowDepth: obstructedAncestor}, nil
	}
	status, err := directory.editor.database.statusForInfo(ctx, info)
	if err != nil {
		return nil, err
	}
	if status.TextStatus == StatusObstructed && info.Schedule == ScheduleNormal {
		if err := directory.editor.database.recordTreeConflict(ctx, directory.editor, name, svn.NodeFile, "obstructed", "edited"); err != nil {
			return nil, err
		}
		directory.editor.notifyChange(name, svn.NodeFile, false, false, true, false, 0, 0)
		return &updateFile{editor: directory.editor, path: name, props: info.BaseProperties.Clone(), baseProps: info.BaseProperties, baseChecksum: info.Checksum, baseRevision: info.Revision, localModified: true, conflicted: true}, nil
	}
	if directory.editor.skipUnresolved(info) {
		return noopUpdateFile(ctx)
	}
	if info.Schedule == ScheduleReplace || info.Conflict != nil && info.Conflict.Tree && info.OperationDepth > 0 {
		base, err := directory.editor.database.readNode(ctx, "NODES_BASE", directory.editor.relpath(name))
		if err != nil {
			return nil, err
		}
		directory.editor.original[name] = *base
		var checksum *svn.Checksum
		if base.checksum != "" {
			parsed, err := svn.ParseChecksum(base.checksum)
			if err != nil {
				return nil, err
			}
			checksum = &parsed
		}
		baseProps, err := parseProperties([]byte(base.properties))
		if err != nil {
			return nil, err
		}
		return &updateFile{editor: directory.editor, path: name, added: true, props: baseProps.Clone(), baseProps: baseProps, workingProps: info.WorkingProperties.Clone(), baseChecksum: checksum, baseRevision: base.revision, localAdded: true, conflicted: info.Conflict != nil && info.Conflict.Tree}, nil
	}
	return &updateFile{editor: directory.editor, path: name, props: info.BaseProperties.Clone(), baseProps: info.BaseProperties.Clone(), workingProps: info.WorkingProperties.Clone(), baseChecksum: info.Checksum, baseRevision: info.Revision, parent: directory, localModified: status.TextStatus == StatusModified, localDeleted: info.Schedule == ScheduleDelete, shadowDepth: directory.deletedAncestor()}, nil
}

func validateEditorPath(name string) error {
	if name == "" {
		return nil
	}
	if strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) || path.Clean(name) != name {
		return fmt.Errorf("%w: unsafe editor path %q", svn.ErrBadFilename, name)
	}
	for _, component := range strings.Split(name, "/") {
		if component == ".." || strings.EqualFold(component, ".svn") {
			return fmt.Errorf("%w: unsafe editor path %q", svn.ErrBadFilename, name)
		}
	}
	return nil
}

func (directory *updateDirectory) AbsentFile(ctx context.Context, name string) error {
	return directory.absentNode(ctx, name, svn.NodeFile)
}

func (directory *updateDirectory) Close(ctx context.Context) error {
	// Matches libsvn_wc/update_editor.c: close_directory leaves a non-target anchor alone.
	if directory.path == "" && directory.editor.repositoryTarget != "" {
		return nil
	}
	if err := directory.writeNode(ctx, PresenceNormal); err != nil {
		return err
	}
	if directory.shadowDepth != 0 {
		if directory.conflicted {
			return nil
		}
		if !directory.added && !propsEqual(directory.props, directory.baseProps) {
			directory.editor.shadowChanges = append(directory.editor.shadowChanges, notify.Notify{Path: directory.editor.relpath(directory.path)})
		}
		action := byte('A')
		if !directory.added {
			action = 'U'
		}
		return directory.editor.closeShadow(ctx, directory.path, svn.NodeDir, action, directory.shadowDepth)
	}
	var prop byte
	if !directory.added || directory.adopted {
		if err := directory.editor.database.reconcileUpdateProperties(ctx, directory.editor, directory.path, svn.NodeDir, directory.baseProps, directory.workingProps, directory.props, &prop); err != nil {
			return err
		}
	}
	// Opening a directory just to bump entry metadata is not an incoming edit.
	if directory.localDeleted && prop == 0 && !directory.childEdited {
		return nil
	}
	if directory.localDeleted {
		if err := directory.editor.database.recordTreeConflict(ctx, directory.editor, directory.path, svn.NodeDir, "deleted", "edited"); err != nil {
			return err
		}
	}
	if directory.localAdded && !directory.conflicted {
		if err := directory.editor.database.recordTreeConflict(ctx, directory.editor, directory.path, svn.NodeDir, "added", "added"); err != nil {
			return err
		}
	}
	if directory.obstructed {
		if err := directory.editor.database.insertDeleteLayer(ctx, directory.editor.relpath(directory.path)); err != nil {
			return err
		}
		if !directory.shadowed {
			if err := directory.editor.database.recordTreeConflict(ctx, directory.editor, directory.path, svn.NodeDir, "unversioned", "added"); err != nil {
				return err
			}
		}
	}
	directory.editor.notifyChange(directory.path, svn.NodeDir, directory.added, directory.existed, directory.localDeleted || directory.localAdded || directory.obstructed, directory.shadowed || directory.conflicted, 0, prop)
	if directory.localDeleted && directory.path == directory.editor.repositoryTarget && directory.editor.options.SwitchURL == "" {
		if _, err := directory.editor.database.movedChildren(ctx, directory.editor.relpath(directory.path), directory.editor.target, directory.editor.options.Notify); err != nil {
			return err
		}
	}
	if directory.localDeleted && prop == 0 && directory.editor.options.Accept == ConflictMineConflict {
		return directory.editor.replayMovedAdds(ctx, directory.path)
	}
	return nil
}

func noopUpdateDirectory(ctx context.Context) (delta.DirEditor, error) {
	return delta.Noop().OpenRoot(ctx, svn.InvalidRevnum)
}

func noopUpdateFile(ctx context.Context) (delta.FileEditor, error) {
	directory, err := noopUpdateDirectory(ctx)
	if err != nil {
		return nil, err
	}
	return directory.AddFile(ctx, "", nil)
}

func (directory *updateDirectory) writeNode(ctx context.Context, presence Presence) error {
	relpath := directory.editor.relpath(directory.path)
	parent := path.Dir(relpath)
	if parent == "." {
		parent = ""
	}
	_, err := directory.editor.database.sql.ExecContext(ctx, `INSERT INTO NODES
		(wc_id, local_relpath, op_depth, parent_relpath, repos_id, repos_path, revision, presence, kind, properties, depth, changed_revision, changed_date, changed_author)
		VALUES (?, ?, 0, ?, ?, ?, ?, ?, 'dir', ?, ?, COALESCE(?, ?), ?, ?)
		ON CONFLICT(wc_id, local_relpath, op_depth) DO UPDATE SET repos_id=excluded.repos_id, repos_path=excluded.repos_path,
		revision=excluded.revision, presence=excluded.presence, kind='dir', properties=excluded.properties, depth=excluded.depth,
		changed_revision=COALESCE(?, NODES.changed_revision), changed_date=COALESCE(excluded.changed_date, NODES.changed_date),
		changed_author=COALESCE(excluded.changed_author, NODES.changed_author)`, directory.editor.database.wcID, relpath, nullableParent(relpath, parent),
		directory.editor.database.repository.ID, directory.editor.repositoryPath(directory.path), directory.editor.target,
		string(presence), propertyBytes(directory.props), directory.depth.String(), directory.entry.revision, directory.editor.target, directory.entry.date, directory.entry.author, directory.entry.revision)
	return err
}

// update_editor.c:absent_node. Losing read access is a delete for an
// existing node, but an incoming add against a local addition.
func (directory *updateDirectory) absentNode(ctx context.Context, name string, kind svn.NodeKind) error {
	if err := validateEditorPath(name); err != nil {
		return err
	}
	if directory.obstructed {
		return nil
	}
	e := directory.editor
	db := e.database
	local := e.localPath(name)
	info, err := db.Info(ctx, local)
	if err != nil && !errors.Is(err, svn.ErrWCPathNotFound) {
		return err
	}
	if info != nil && info.Presence == PresenceNormal {
		switch {
		case info.FileExternal:
			if e.options.Notify != nil {
				e.options.Notify(notify.Notify{Action: notify.ActionSkip, Path: local})
			}
			return nil
		case info.Schedule == ScheduleNormal:
			if err := directory.DeleteEntry(ctx, name, info.Revision); err != nil {
				return err
			}
		case info.Schedule == ScheduleAdd && directory.deletedAncestor() == 0:
			if err := db.recordTreeConflict(ctx, e, name, kind, "added", "added"); err != nil {
				return err
			}
			e.notifyChange(name, kind, false, false, true, false, 0, 0)
		}
	}
	rel := e.relpath(name)
	_, err = db.sql.ExecContext(ctx, `INSERT OR REPLACE INTO NODES
 (wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,kind)
 VALUES(?,?,0,?,?,?,?,'server-excluded',?)`, db.wcID, rel, svnpath.RelpathDirname(rel), db.repository.ID, e.repositoryPath(name), e.target, kind.String())
	return err
}

func (file *updateFile) ApplyTextDelta(ctx context.Context, base *svn.Checksum) (delta.WindowHandler, error) {
	if base != nil && file.baseChecksum == nil {
		column := "checksum"
		if base.Kind == svn.ChecksumMD5 {
			column = "md5_checksum"
		}
		var serialized string
		err := file.editor.database.sql.QueryRowContext(ctx, `SELECT checksum FROM PRISTINE WHERE `+column+`=?`, base.Serialize()).Scan(&serialized)
		if err == nil {
			checksum, parseErr := svn.ParseChecksum(serialized)
			if parseErr != nil {
				return nil, parseErr
			}
			file.baseChecksum = &checksum
		} else if err != sql.ErrNoRows {
			return nil, err
		}
	}
	if base != nil && file.baseChecksum != nil {
		pristine, err := file.editor.database.Pristine(ctx, *file.baseChecksum)
		if err != nil {
			return nil, err
		}
		actual := pristine.MD5
		if base.Kind == svn.ChecksumSHA1 {
			actual = pristine.Checksum
		}
		if !actual.Equal(*base) {
			return nil, fmt.Errorf("%w: base text", svn.ErrChecksumMismatch)
		}
	}
	var err error
	if file.baseChecksum != nil {
		reader, openErr := file.editor.database.openPristine(ctx, *file.baseChecksum)
		if openErr != nil {
			return nil, openErr
		}
		file.source = reader
		hash := sha1.New()
		if _, err = io.Copy(hash, file.source); err == nil && !bytes.Equal(hash.Sum(nil), file.baseChecksum.Digest) {
			file.editor.corruptPath = file.editor.relpath(file.path)
			err = svn.NewError(svn.ErrWCCorruptTextBase, fmt.Sprintf("Checksum mismatch while updating '%s'", file.editor.localPath(file.path)))
		}
		if err == nil {
			_, err = file.source.Seek(0, io.SeekStart)
		}
		if err != nil {
			file.source.Close()
		}
	} else {
		file.source, err = os.Open(os.DevNull)
	}
	if err != nil {
		return nil, err
	}
	file.temporary, err = os.CreateTemp(filepath.Join(file.editor.database.wcRoot, ".svn", "tmp"), "update-")
	if err != nil {
		file.source.Close()
		return nil, svn.Wrap(svn.ErrFSGeneral, "Unable to create pristine install stream: "+err.Error(), err)
	}
	return &updateWindows{file: file}, nil
}

func (windows *updateWindows) Window(window *delta.Window) error {
	if windows.closed || window == nil {
		return fmt.Errorf("invalid text delta window")
	}
	source := make([]byte, window.SourceLength)
	if window.SourceLength != 0 {
		if _, err := windows.file.source.ReadAt(source, window.SourceOffset); err != nil {
			return err
		}
	}
	target, err := delta.ApplyWindow(source, *window)
	if err != nil {
		return err
	}
	_, err = windows.file.temporary.Write(target)
	return err
}

func (windows *updateWindows) Close() error {
	if windows.closed {
		return fmt.Errorf("text delta already closed")
	}
	windows.closed = true
	return nil
}

func (file *updateFile) ChangeProp(ctx context.Context, name string, value []byte) error {
	if name == "svn:entry:lock-token" && value == nil {
		reposPath := file.editor.repositoryPath(file.path)
		// Switching away from a lock does not invalidate the original lock.
		if old, ok := file.editor.original[file.path]; ok && old.reposPath != reposPath {
			return nil
		}
		file.lockBroken = true
		return file.editor.database.RemoveLock(ctx, reposPath)
	}
	return file.entry.changeProperty(file.props, name, value)
}

func (file *updateFile) Close(ctx context.Context, expected *svn.Checksum) error {
	if file.source != nil {
		file.source.Close()
	}
	var checksum *svn.Checksum
	var md5Checksum svn.Checksum
	var size int64
	installSource := ""
	if file.temporary != nil {
		if err := file.temporary.Close(); err != nil {
			return err
		}
		name := file.temporary.Name()
		defer os.Remove(name)
		sha1Value, md5Value, fileSize, err := checksumsForFile(name)
		if err != nil {
			return err
		}
		if expected != nil {
			actual := md5Value
			if expected.Kind == svn.ChecksumSHA1 {
				actual = sha1Value
			}
			if !actual.Equal(*expected) {
				return fmt.Errorf("%w: result text", svn.ErrChecksumMismatch)
			}
		}
		if err := file.editor.database.installPristine(ctx, name, sha1Value, md5Value, fileSize); err != nil {
			return err
		}
		checksum, md5Checksum, size = &sha1Value, md5Value, fileSize
		if file.localModified && !file.conflicted && (file.baseChecksum != nil || file.adopted) {
			incoming, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			mergedSource, err := file.mergeLocalChanges(ctx, incoming)
			if err != nil {
				return err
			}
			installSource = mergedSource
		}
	} else if file.baseChecksum != nil {
		checksum = file.baseChecksum
		pristine, err := file.editor.database.Pristine(ctx, *checksum)
		if err != nil {
			return err
		}
		md5Checksum, size = pristine.MD5, pristine.Size
		if expected != nil {
			actual := md5Checksum
			if expected.Kind == svn.ChecksumSHA1 {
				actual = *checksum
			}
			if !actual.Equal(*expected) {
				return fmt.Errorf("%w: result text", svn.ErrChecksumMismatch)
			}
		}
	}
	// A local edit cannot be installed as a different on-disk kind.
	specialChange := !file.added && !file.localDeleted && !file.conflicted && file.shadowDepth == 0 && (len(file.props[props.Special]) != 0) != (len(file.baseProps[props.Special]) != 0) && (file.localModified || !propsEqual(file.baseProps, file.workingProps))
	if specialChange {
		if err := file.editor.database.preserveBase(ctx, file.editor.relpath(file.path)); err != nil {
			return err
		}
	}
	if err := file.writeNode(ctx, checksum); err != nil {
		return err
	}
	// A lock-token invalidation alone is not an incoming edit.
	if file.lockBroken && file.temporary == nil && !file.added && propsEqual(file.props, file.baseProps) {
		if !file.localDeleted && file.shadowDepth == 0 && len(file.props[props.NeedsLock]) > 0 {
			if _, err := file.editor.database.Enqueue(ctx, SyncFileFlagsWork(file.editor.relpath(file.path))); err != nil {
				return err
			}
		}
		if fn := file.editor.options.Notify; fn != nil {
			fn(notify.Notify{Action: notify.ActionUpdateBrokenLock, Path: file.editor.localPath(file.path), Kind: svn.NodeFile})
		}
		return nil
	}
	if file.parent != nil {
		file.parent.childEdited = true
	}
	if specialChange {
		if err := file.editor.database.recordTreeConflict(ctx, file.editor, file.path, svn.NodeFile, "edited", "replaced"); err != nil {
			return err
		}
		file.editor.notifyChange(file.path, svn.NodeFile, false, false, true, false, 0, 0)
		return nil
	}
	if file.shadowDepth != 0 {
		action := byte('U')
		if file.added {
			action = 'A'
		}
		return file.editor.closeShadow(ctx, file.path, svn.NodeFile, action, file.shadowDepth)
	}
	var prop byte
	if !file.added || file.adopted {
		if err := file.editor.database.reconcileUpdateProperties(ctx, file.editor, file.path, svn.NodeFile, file.baseProps, file.workingProps, file.props, &prop); err != nil {
			return err
		}
	}
	_ = md5Checksum
	_ = size
	eolChanged := prop == 'U' && len(file.props[props.EOLStyle]) > 0 && !bytes.Equal(file.props[props.EOLStyle], file.baseProps[props.EOLStyle])
	switchedKeywords := file.editor.options.SwitchURL != "" && len(file.props[props.Keywords]) != 0
	retranslate := file.localModified && !file.conflicted && file.temporary == nil && (eolChanged || switchedKeywords) && len(file.workingProps[props.Special]) == 0
	if retranslate {
		installSource = file.editor.relpath(file.path)
		if eolChanged {
			file.textState = 'G'
		}
	}
	if (!file.localModified || installSource != "") && !file.localDeleted && !file.localAdded {
		arguments := []string{file.editor.relpath(file.path), boolString(file.editor.options.UseCommitTimes), "1"}
		if installSource != "" {
			arguments[2] = "0" // merged text must not populate the pristine stat cache
			arguments = append(arguments, installSource)
		}
		if _, err := file.editor.database.Enqueue(ctx, WorkItem(workFileInstall, arguments...)); err != nil {
			return err
		}
		if installSource != "" && !retranslate {
			if _, err := file.editor.database.Enqueue(ctx, WorkItem(workFileRemove, installSource)); err != nil {
				return err
			}
		}
	}
	if file.localDeleted && (file.temporary != nil || prop != 0) {
		if err := file.editor.database.recordTreeConflict(ctx, file.editor, file.path, svn.NodeFile, "deleted", "edited"); err != nil {
			return err
		}
	}
	if file.localAdded && !file.conflicted {
		if err := file.editor.database.recordTreeConflict(ctx, file.editor, file.path, svn.NodeFile, "added", "added"); err != nil {
			return err
		}
	}
	if file.obstructed {
		if err := file.editor.database.insertDeleteLayer(ctx, file.editor.relpath(file.path)); err != nil {
			return err
		}
		if !file.shadowed {
			if err := file.editor.database.recordTreeConflict(ctx, file.editor, file.path, svn.NodeFile, "unversioned", "added"); err != nil {
				return err
			}
		}
	}
	if file.temporary != nil && file.textState == 0 {
		file.textState = 'U'
	}
	file.editor.notifyChange(file.path, svn.NodeFile, file.added, file.localModified, file.localDeleted && (file.temporary != nil || prop != 0) || file.localAdded || file.obstructed, file.shadowed || file.conflicted, file.textState, prop)
	return nil
}

func (editor *updateEditor) notifyChange(name string, kind svn.NodeKind, added, existed, tree, shadowed bool, text, prop byte) {
	if editor.options.Notify == nil || shadowed && !added {
		return
	}
	n := notify.Notify{Path: editor.localPath(name), Kind: kind}
	switch {
	case shadowed:
		n.Action, n.ContentState = notify.ActionUpdateShadowed, 'A'
	case tree:
		n.Action = notify.ActionTreeConflict
	case added && existed:
		n.Action, n.ContentState, n.PropertyState = notify.ActionUpdateUpdate, 'E', prop
		if text == 'C' {
			n.ContentState = text
		}
	case added:
		n.Action = notify.ActionUpdateAdd
	case text != 0 || prop != 0:
		n.Action, n.ContentState, n.PropertyState = notify.ActionUpdateUpdate, text, prop
	default:
		return
	}
	editor.options.Notify(n)
}

func (file *updateFile) mergeLocalChanges(ctx context.Context, theirs []byte) (string, error) {
	var base, mine []byte
	var err error
	if !file.adopted {
		baseReader, err := file.editor.database.OpenPristine(ctx, *file.baseChecksum)
		if err != nil {
			return "", err
		}
		base, err = io.ReadAll(baseReader)
		baseReader.Close()
		if err != nil {
			return "", err
		}
	}
	local := file.editor.localPath(file.path)
	if len(file.workingProps[props.Special]) != 0 {
		var target string
		target, err = os.Readlink(local)
		mine = props.EncodeSpecial(target)
	} else {
		mine, err = os.ReadFile(local)
	}
	if err != nil {
		return "", err
	}
	binary := props.IsBinaryMIMEType(string(file.workingProps[props.MIMEType])) || props.IsBinaryMIMEType(string(file.props[props.MIMEType]))
	ext := file.editor.database.ConflictExtension(local)
	oldLabel := ".r" + strconv.FormatInt(int64(file.baseRevision), 10) + ext
	newLabel := ".r" + strconv.FormatInt(int64(file.editor.target), 10) + ext
	mineLabel := ".mine" + ext
	var result diff3.Result
	if binary {
		result = diff3.Result{Contents: mine, Conflicted: !bytes.Equal(base, theirs) && !bytes.Equal(mine, theirs)}
	} else {
		if style := string(file.props[props.EOLStyle]); style != "" && !bytes.Equal(file.props[props.EOLStyle], file.baseProps[props.EOLStyle]) {
			if err := diff3.TranslateEOL(style, &base, &mine, &theirs); err != nil {
				return "", err
			}
		} else if err := diff3.TranslateEOL(string(file.workingProps[props.EOLStyle]), &base, &theirs); err != nil {
			return "", err
		}
		favor := diff3.Markers
		switch file.editor.options.Accept {
		case ConflictMineConflict:
			favor = diff3.Mine
		case ConflictTheirsConflict:
			favor = diff3.Theirs
		}
		if tool := file.editor.options.ExternalDiff3; tool != "" {
			result, err = diff3.External(ctx, tool, mine, base, theirs, mineLabel, oldLabel, newLabel)
			if err != nil {
				return "", err
			}
		}
		if file.editor.options.ExternalDiff3 == "" || result.Conflicted && favor != diff3.Markers {
			result = diff3.MergeWithFavor(base, mine, theirs, mineLabel, oldLabel, newLabel, diff.Options{}, favor)
		}
	}
	file.textState = 'G'
	if result.Conflicted {
		file.textState = 'C'
		switch file.editor.options.Accept {
		case ConflictWorking, ConflictMine:
			result.Contents, result.Conflicted = mine, false
		case ConflictBase:
			result.Contents, result.Conflicted = base, false
		case ConflictTheirs:
			result.Contents, result.Conflicted = theirs, false
		case ConflictMineConflict, ConflictTheirsConflict:
			result.Conflicted = binary
		}
	}
	if file.textState == 'C' && !result.Conflicted && file.editor.options.Notify != nil {
		file.editor.options.Notify(notify.Notify{Action: notify.ActionResolvedText, Path: local})
	}
	if result.Conflicted {
		relpath := file.editor.relpath(file.path)
		oldMarker, err := file.editor.writeMarker(relpath, oldLabel, base)
		if err != nil {
			return "", err
		}
		newMarker, err := file.editor.writeMarker(relpath, newLabel, theirs)
		if err != nil {
			return "", err
		}
		minePath := ""
		if !binary {
			minePath, err = file.editor.writeMarker(relpath, mineLabel, mine)
			if err != nil {
				return "", err
			}
		}
		parent := path.Dir(relpath)
		if parent == "." {
			parent = ""
		}
		conflictData, marshalErr := file.textConflictSkel(oldMarker, minePath, newMarker).MarshalBinary()
		if marshalErr != nil {
			return "", marshalErr
		}
		_, err = file.editor.database.sql.ExecContext(ctx, `INSERT INTO ACTUAL_NODE
			(wc_id, local_relpath, parent_relpath, conflict_data) VALUES (?, ?, ?, ?)
			ON CONFLICT(wc_id, local_relpath) DO UPDATE SET conflict_data=excluded.conflict_data`,
			file.editor.database.wcID, relpath, parent, conflictData)
		if err != nil {
			return "", err
		}
	}
	if binary && result.Conflicted {
		return "", nil
	}
	merged, err := os.CreateTemp(filepath.Join(file.editor.database.wcRoot, ".svn", "tmp"), "merge-")
	if err != nil {
		return "", err
	}
	if _, err = merged.Write(result.Contents); err == nil {
		err = merged.Close()
	} else {
		merged.Close()
	}
	if err != nil {
		os.Remove(merged.Name())
		return "", err
	}
	mergedRelpath, err := file.editor.database.localRelpath(merged.Name())
	if err != nil {
		return "", err
	}
	return mergedRelpath, nil
}

func (file *updateFile) textConflictSkel(oldMarker, mineMarker, newMarker string) *skel.Node {
	operation := file.editor.conflictHeader(file.path, file.baseRevision, svn.NodeFile, svn.NodeFile)
	mine := skel.NewList()
	if mineMarker != "" {
		mine = skel.NewString(mineMarker)
	}
	markers := skel.NewList(skel.NewString(oldMarker), mine, skel.NewString(newMarker))
	conflicts := skel.NewList(skel.NewList(skel.NewString("text"), markers))
	return skel.NewList(operation, conflicts)
}

// Reserve names exclusively: a conflict must not overwrite a user's file.
func (editor *updateEditor) writeMarker(base, suffix string, contents []byte) (string, error) {
	root, err := os.OpenRoot(editor.database.wcRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := base + suffix
	for n := 2; ; n++ {
		local := filepath.FromSlash(name)
		f, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if os.IsExist(err) {
			name = base + "." + strconv.Itoa(n) + suffix
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(contents)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = root.Remove(local)
			return "", err
		}
		return name, nil
	}
}

func (file *updateFile) writeNode(ctx context.Context, checksum *svn.Checksum) error {
	relpath := file.editor.relpath(file.path)
	parent := path.Dir(relpath)
	if parent == "." {
		parent = ""
	}
	var serialized any
	if checksum != nil {
		serialized = checksum.Serialize()
	}
	_, err := file.editor.database.sql.ExecContext(ctx, `INSERT INTO NODES
		(wc_id, local_relpath, op_depth, parent_relpath, repos_id, repos_path, revision, presence, kind, properties, checksum, changed_revision, changed_date, changed_author)
		VALUES (?, ?, 0, ?, ?, ?, ?, 'normal', 'file', ?, ?, COALESCE(?, ?), ?, ?)
		ON CONFLICT(wc_id, local_relpath, op_depth) DO UPDATE SET repos_id=excluded.repos_id, repos_path=excluded.repos_path,
		revision=excluded.revision, presence='normal', kind='file', properties=excluded.properties, checksum=excluded.checksum,
		changed_revision=COALESCE(?, NODES.changed_revision), changed_date=COALESCE(excluded.changed_date, NODES.changed_date),
		changed_author=COALESCE(excluded.changed_author, NODES.changed_author), translated_size=NULL, last_mod_time=NULL`, file.editor.database.wcID, relpath, parent,
		file.editor.database.repository.ID, file.editor.repositoryPath(file.path), file.editor.target, propertyBytes(file.props), serialized, file.entry.revision, file.editor.target, file.entry.date, file.entry.author, file.entry.revision)
	return err
}

func (database *Database) installPristine(ctx context.Context, source string, sha1Checksum, md5Checksum svn.Checksum, size int64) error {
	hexValue := sha1Checksum.Hex()
	directory := filepath.Join(database.wcRoot, ".svn", "pristine", hexValue[:2])
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	destination := filepath.Join(directory, hexValue+".svn-base")
	if _, err := os.Stat(destination); os.IsNotExist(err) {
		if err := copyFile(source, destination, 0o444); err != nil {
			return err
		}
	}
	_, err := database.sql.ExecContext(ctx, `INSERT OR IGNORE INTO PRISTINE (checksum, compression, size, refcount, md5_checksum) VALUES (?, NULL, ?, 0, ?)`, sha1Checksum.Serialize(), size, md5Checksum.Serialize())
	if err == nil && database.optional {
		_, err = database.sql.ExecContext(ctx, "UPDATE PRISTINE SET hydrated=1 WHERE checksum=?", sha1Checksum.Serialize())
	}
	return err
}

func checksumsForFile(name string) (svn.Checksum, svn.Checksum, int64, error) {
	file, err := os.Open(name)
	if err != nil {
		return svn.Checksum{}, svn.Checksum{}, 0, err
	}
	defer file.Close()
	sha1Hash, md5Hash := sha1.New(), md5.New()
	size, err := io.Copy(io.MultiWriter(sha1Hash, md5Hash), file)
	return svn.Checksum{Kind: svn.ChecksumSHA1, Digest: sha1Hash.Sum(nil)}, svn.Checksum{Kind: svn.ChecksumMD5, Digest: md5Hash.Sum(nil)}, size, err
}

func copyFile(source, destination string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// Entry props describe the last change, not versioned properties or the update target.
func (entry *entryMetadata) changeProperty(properties svn.Props, name string, value []byte) error {
	if value == nil && svn.IsEntryProp(name) {
		return nil
	}
	switch name {
	case "svn:entry:committed-rev":
		number, err := strconv.ParseUint(string(value), 10, 63)
		if err != nil {
			return err
		}
		rev := svn.Revnum(number)
		entry.revision = &rev
	case "svn:entry:committed-date":
		date, err := svn.ParseDate(string(value))
		if err != nil {
			return err
		}
		micros := date.UnixMicro()
		entry.date = &micros
	case "svn:entry:last-author":
		author := string(value)
		entry.author = &author
	default:
		if svn.IsRegularProp(name) {
			setPropertyValue(properties, name, value, value != nil)
		}
	}
	return nil
}

func nullableParent(relpath, parent string) any {
	if relpath == "" {
		return nil
	}
	return parent
}

func boolString(value bool) string {
	if value {
		return "1"
	}
	return "0"
}
