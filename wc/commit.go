package wc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

type CommitOptions struct {
	RevisionProperties svn.Props
	Depth              svn.Depth
	Changelists        []string
	KeepChangelists    bool
	KeepLocks          bool
	IncludeExternals   bool
	Notify             notify.Func
}

type commitNode struct {
	path       string
	info       *Info
	status     *Status
	base       []byte
	working    []byte
	properties svn.Props
}

func (node *commitNode) notify(fn notify.Func, action notify.Action) {
	if fn != nil {
		fn(notify.Notify{Action: action, Path: node.info.Path, Kind: node.info.Kind, Revision: svn.InvalidRevnum, MimeType: string(node.properties[props.MIMEType])})
	}
}

func (database *Database) Commit(ctx context.Context, session ra.Session, targetPath string, options CommitOptions) (*ra.CommitInfo, error) {
	return database.CommitTargets(ctx, session, []string{targetPath}, options)
}

// CommitTargets harvests all targets before opening a single WC-rooted editor.
func (database *Database) CommitTargets(ctx context.Context, session ra.Session, targets []string, options CommitOptions) (*ra.CommitInfo, error) {
	if !database.writable {
		return nil, svn.ErrWCNotLocked
	}
	if len(targets) == 0 {
		return nil, svn.ErrIncorrectParams
	}
	if session == nil {
		return nil, fmt.Errorf("%w: nil RA session", svn.ErrIncorrectParams)
	}
	if options.Depth == svn.DepthUnknown {
		options.Depth = svn.DepthInfinity
	}
	nodes := make(map[string]*commitNode)
	selected := make(map[string]bool)
	for _, changelist := range options.Changelists {
		selected[changelist] = true
	}
	for _, target := range targets {
		if _, err := database.Info(ctx, target); err != nil {
			return nil, err
		}
		if err := database.harvestCommit(ctx, target, options.Depth, selected, nodes); err != nil {
			return nil, err
		}
	}
	targetPath := targets[0]
	if len(targets) > 1 {
		targetPath = database.wcRoot
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("%w: no changes to commit", svn.ErrClientNoVersionedParent)
	}
	lockTokens := make(map[string]string)
	for _, node := range nodes {
		if node.info.Lock != nil {
			lockTokens[node.path] = node.info.Lock.Token
		}
	}
	var committed *ra.CommitInfo
	editor, err := session.GetCommitEditor(ctx, options.RevisionProperties, lockTokens, options.KeepLocks, func(info *ra.CommitInfo) error {
		copy := *info
		committed = &copy
		return nil
	})
	if err != nil {
		return nil, err
	}
	baseInfo, err := database.Info(ctx, database.wcRoot)
	if err != nil {
		return nil, err
	}
	root, err := editor.OpenRoot(ctx, baseInfo.Revision)
	if err != nil {
		return nil, err
	}
	if rootNode := nodes[""]; rootNode != nil {
		rootNode.notify(options.Notify, notify.ActionCommitModified)
		err = sendPropertyChanges(ctx, root.ChangeProp, rootNode.info.BaseProperties, rootNode.properties)
	}
	if err == nil {
		directoryRevisions := map[string]svn.Revnum{"": baseInfo.Revision}
		for relpath := range nodes {
			for parent := path.Dir(relpath); parent != "."; parent = path.Dir(parent) {
				if _, exists := directoryRevisions[parent]; exists {
					continue
				}
				info, infoErr := database.Info(ctx, filepath.Join(database.wcRoot, filepath.FromSlash(parent)))
				if infoErr != nil {
					err = infoErr
					break
				}
				directoryRevisions[parent] = info.Revision
			}
			if err != nil {
				break
			}
		}
		if err == nil {
			err = delta.PathDriverRevisions(ctx, root, commitPaths(nodes), func(relpath string) svn.Revnum {
				return directoryRevisions[relpath]
			}, func(ctx context.Context, parent delta.DirEditor, relpath string) (delta.DirEditor, error) {
				return database.driveCommitNode(ctx, parent, relpath, nodes, options.Notify)
			})
		}
	}
	if err == nil {
		err = root.Close(ctx)
	}
	if err == nil {
		if options.Notify != nil {
			options.Notify(notify.Notify{Action: notify.ActionCommitFinalizing, Path: targetPath})
		}
		err = editor.CloseEdit(ctx)
	} else {
		_ = editor.AbortEdit(ctx)
	}
	if err != nil {
		return nil, err
	}
	if committed == nil {
		return nil, fmt.Errorf("commit completed without revision information")
	}
	if options.Notify != nil {
		options.Notify(notify.Notify{Action: notify.ActionCommitCompleted, Path: targetPath, Revision: committed.Revision})
	}
	if err := database.finalizeCommittedMetadata(ctx, nodes, baseInfo.RepositoryPath, committed, options); err != nil {
		return committed, err
	}
	if err := database.RunWorkQueue(ctx); err != nil {
		return committed, err
	}
	return committed, nil
}

func (database *Database) driveCommitNode(ctx context.Context, parent delta.DirEditor, relpath string, nodes map[string]*commitNode, fn notify.Func) (delta.DirEditor, error) {
	node := nodes[relpath]
	copiedAncestor := copiedDirectoryAncestor(nodes, relpath)
	switch node.status.NodeStatus {
	case StatusAdded:
		if !copiedAncestor {
			node.notify(fn, notify.ActionCommitAdded)
		}
	case StatusReplaced:
		node.notify(fn, notify.ActionCommitReplaced)
	case StatusDeleted:
		node.notify(fn, notify.ActionCommitDeleted)
		return nil, parent.DeleteEntry(ctx, relpath, node.info.Revision)
	default:
		node.notify(fn, notify.ActionCommitModified)
	}
	added := node.status.NodeStatus == StatusAdded || node.status.NodeStatus == StatusReplaced
	if node.status.NodeStatus == StatusReplaced {
		if err := parent.DeleteEntry(ctx, relpath, node.status.Revision); err != nil {
			return nil, err
		}
	}
	copySource := commitCopySource(database, node.info)
	if node.info.Kind == svn.NodeDir {
		var directory delta.DirEditor
		var err error
		if added && !copiedAncestor {
			directory, err = parent.AddDirectory(ctx, relpath, copySource)
		} else {
			directory, err = parent.OpenDirectory(ctx, relpath, node.info.Revision)
		}
		if err == nil {
			err = sendPropertyChanges(ctx, directory.ChangeProp, node.info.BaseProperties, node.properties)
		}
		return directory, err
	}
	var file delta.FileEditor
	var err error
	if added && !copiedAncestor {
		file, err = parent.AddFile(ctx, relpath, copySource)
	} else {
		file, err = parent.OpenFile(ctx, relpath, node.info.Revision)
	}
	if err != nil {
		return nil, err
	}
	if err := sendPropertyChanges(ctx, file.ChangeProp, node.info.BaseProperties, node.properties); err != nil {
		return nil, err
	}
	if node.status.TextStatus == StatusModified || (added && copySource == nil) {
		node.notify(fn, notify.ActionCommitPostfixTxdelta)
		if err := sendTextDelta(ctx, file, node.base, node.working, !added || copySource != nil); err != nil {
			return nil, err
		}
	} else if err := file.Close(ctx, nil); err != nil {
		return nil, err
	}
	return nil, nil
}

func (database *Database) harvestCommit(ctx context.Context, targetPath string, depth svn.Depth, selected map[string]bool, nodes map[string]*commitNode) error {
	return database.Diff(ctx, targetPath, depth, func(_ context.Context, difference *Difference) error {
		relpath := difference.RelativePath
		if nodes[relpath] != nil {
			return nil
		}
		if len(selected) != 0 && !selected[difference.Status.Changelist] {
			return nil
		}
		if difference.Status.Conflicted {
			return fmt.Errorf("%w: Aborting commit: '%s' remains in conflict", svn.ErrWCFoundConflict, difference.Path)
		}
		info, err := database.Info(ctx, difference.Path)
		if err != nil {
			return err
		}
		node := &commitNode{path: relpath, info: info, status: difference.Status, properties: difference.WorkingProperties.Clone()}
		if difference.Base != nil {
			node.base, err = io.ReadAll(difference.Base)
		}
		if err == nil && difference.Working != nil {
			node.working, err = canonicalWorking(info, difference.Working)
		}
		if err != nil {
			return err
		}
		nodes[relpath] = node
		return nil
	})
}

func canonicalWorking(info *Info, source io.Reader) ([]byte, error) {
	if len(info.WorkingProperties[props.Special]) != 0 {
		return io.ReadAll(source)
	}
	keywords := props.ParseKeywords(string(info.WorkingProperties[props.Keywords]), props.KeywordContext{
		Author: info.ChangedAuthor, Basename: filepath.Base(info.Path), Date: info.ChangedDate, Path: info.RepositoryPath,
		Revision: info.ChangedRevision, RootURL: info.RepositoryRoot, URL: info.URL,
	})
	var output bytes.Buffer
	err := props.DetranslateFile(source, &output, string(info.WorkingProperties[props.EOLStyle]), keywords, false)
	return output.Bytes(), err
}

func commitPaths(nodes map[string]*commitNode) []string {
	paths := make([]string, 0, len(nodes))
	for relpath, node := range nodes {
		// Unchanged copy descendants need local promotion, not another editor operation.
		if node.info.Copied && node.status.NodeStatus == StatusNormal && node.status.PropertyStatus == StatusNormal && copiedDirectoryAncestor(nodes, relpath) {
			continue
		}
		if relpath != "" && !deletedAncestor(nodes, relpath) {
			paths = append(paths, relpath)
		}
	}
	sort.Strings(paths)
	return paths
}

func deletedAncestor(nodes map[string]*commitNode, relpath string) bool {
	for parent := path.Dir(relpath); parent != "."; parent = path.Dir(parent) {
		if node := nodes[parent]; node != nil && (node.status.NodeStatus == StatusDeleted ||
			node.status.NodeStatus == StatusReplaced && nodes[relpath].status.NodeStatus == StatusDeleted) {
			return true
		}
	}
	return false
}

func copiedDirectoryAncestor(nodes map[string]*commitNode, relpath string) bool {
	for parent := path.Dir(relpath); parent != "."; parent = path.Dir(parent) {
		if node := nodes[parent]; node != nil && node.info.Kind == svn.NodeDir && node.info.Copied {
			return true
		}
	}
	return false
}

func commitCopySource(database *Database, info *Info) *delta.CopySource {
	if !info.Copied || !info.CopyFromRevision.IsValid() {
		return nil
	}
	// libsvn_client/commit_util.c: add_committable builds the URL from a decoded relpath.
	return &delta.CopySource{Path: database.repository.Root + "/" + svnpath.URIEncode(info.CopyFromPath), Rev: info.CopyFromRevision}
}

func sendPropertyChanges(ctx context.Context, change func(context.Context, string, []byte) error, base, working svn.Props) error {
	names := make(map[string]bool)
	for name := range base {
		names[name] = true
	}
	for name := range working {
		names[name] = true
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	for _, name := range ordered {
		if bytes.Equal(base[name], working[name]) {
			continue
		}
		if err := change(ctx, name, working[name]); err != nil {
			return err
		}
	}
	return nil
}

func sendTextDelta(ctx context.Context, file delta.FileEditor, base, working []byte, hasBase bool) error {
	var baseChecksum *svn.Checksum
	deltaBase := base
	if hasBase {
		checksum := svn.Sum(svn.ChecksumMD5, base)
		baseChecksum = &checksum
	} else {
		deltaBase = nil
	}
	handler, err := file.ApplyTextDelta(ctx, baseChecksum)
	if err != nil {
		return err
	}
	stream := delta.NewTxDeltaStream(bytes.NewReader(deltaBase), bytes.NewReader(working))
	for {
		window, err := stream.NextWindow()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := handler.Window(window); err != nil {
			return err
		}
	}
	if err := handler.Close(); err != nil {
		return err
	}
	result := svn.Sum(svn.ChecksumMD5, working)
	return file.Close(ctx, &result)
}

func (database *Database) installPristineBytes(ctx context.Context, contents []byte) (svn.Checksum, error) {
	f, err := os.CreateTemp(filepath.Join(database.wcRoot, ".svn", "tmp"), "pristine-")
	if err != nil {
		return svn.Checksum{}, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(contents)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return svn.Checksum{}, err
	}
	sum := svn.Sum(svn.ChecksumSHA1, contents)
	return sum, database.installPristine(ctx, f.Name(), sum, svn.Sum(svn.ChecksumMD5, contents), int64(len(contents)))
}

// Collapse only harvested layers into BASE, as in libsvn_wc/wc_db.c global_commit.
func (database *Database) finalizeCommittedMetadata(ctx context.Context, nodes map[string]*commitNode, repositoryBase string, committed *ra.CommitInfo, options CommitOptions) error {
	checksums := make(map[string]svn.Checksum)
	for _, node := range nodes {
		if node.info.Kind != svn.NodeFile || node.status.NodeStatus == StatusDeleted {
			continue
		}
		sum, err := database.installPristineBytes(ctx, node.working)
		if err != nil {
			return err
		}
		checksums[node.info.RelativePath] = sum
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	var committedDate int64
	if !committed.Date.IsZero() {
		committedDate = committed.Date.UnixMicro()
	}
	for _, node := range nodes {
		relpath := node.path
		if node.status.NodeStatus == StatusDeleted {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM NODES WHERE wc_id=? AND (local_relpath=? OR local_relpath LIKE ? ESCAPE '#')`, database.wcID, relpath, descendantPattern(relpath)); err != nil {
				return err
			}
			// The parent still describes its old revision. Report the missing child on update.
			if !deletedAncestor(nodes, relpath) {
				if _, err := transaction.ExecContext(ctx, `INSERT INTO NODES
					(wc_id, local_relpath, op_depth, parent_relpath, repos_id, repos_path, revision, presence, kind)
					VALUES (?, ?, 0, ?, ?, ?, ?, 'not-present', ?)`,
					database.wcID, relpath, svnpath.RelpathDirname(relpath), database.repository.ID, node.info.RepositoryPath, committed.Revision, node.info.Kind.String()); err != nil {
					return err
				}
			}
		} else {
			reposPath := node.info.RepositoryPath
			if node.info.OperationDepth > 0 {
				reposPath = svnpath.RelpathJoin(repositoryBase, relpath)
				if _, err := transaction.ExecContext(ctx, `DELETE FROM NODES WHERE wc_id=? AND local_relpath=? AND op_depth<?`, database.wcID, relpath, node.info.OperationDepth); err != nil {
					return err
				}
			}
			var checksum any
			if sum, ok := checksums[relpath]; ok {
				checksum = sum.Serialize()
				work, err := WorkItem(workFileCommit, relpath).MarshalBinary()
				if err != nil {
					return err
				}
				if _, err := transaction.ExecContext(ctx, `INSERT INTO WORK_QUEUE (work) VALUES (?)`, work); err != nil {
					return err
				}
			}
			changedRev, date, author := committed.Revision, committedDate, committed.Author
			if copiedDirectoryAncestor(nodes, relpath) && node.status.TextStatus != StatusModified && node.status.PropertyStatus != StatusModified {
				changedRev, author, date = node.info.ChangedRevision, node.info.ChangedAuthor, 0
				if !node.info.ChangedDate.IsZero() {
					date = node.info.ChangedDate.UnixMicro()
				}
			}
			if _, err := transaction.ExecContext(ctx, `UPDATE NODES SET op_depth=0, repos_id=?, repos_path=?, revision=?, presence='normal',
				moved_here=NULL, moved_to=NULL, file_external=NULLIF(file_external, 0), properties=?, checksum=?, translated_size=NULL, last_mod_time=NULL,
				changed_revision=?, changed_date=NULLIF(?, 0), changed_author=NULLIF(?, '')
				WHERE wc_id=? AND local_relpath=? AND op_depth=?`,
				database.repository.ID, reposPath, committed.Revision, propertyBytes(node.properties), checksum, changedRev, date, author,
				database.wcID, relpath, node.info.OperationDepth); err != nil {
				return err
			}
		}
		if options.KeepChangelists && node.info.Changelist != "" && node.status.NodeStatus != StatusDeleted {
			if _, err := transaction.ExecContext(ctx, `UPDATE ACTUAL_NODE SET properties=NULL, conflict_data=NULL WHERE wc_id=? AND local_relpath=?`, database.wcID, relpath); err != nil {
				return err
			}
		} else if node.status.NodeStatus == StatusDeleted {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM ACTUAL_NODE WHERE wc_id=? AND (local_relpath=? OR local_relpath LIKE ? ESCAPE '#')`, database.wcID, relpath, descendantPattern(relpath)); err != nil {
				return err
			}
		} else if _, err := transaction.ExecContext(ctx, `DELETE FROM ACTUAL_NODE WHERE wc_id=? AND local_relpath=?`, database.wcID, relpath); err != nil {
			return err
		}
		if node.info.Lock != nil && (!options.KeepLocks || node.status.NodeStatus == StatusDeleted || node.status.NodeStatus == StatusReplaced) {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM LOCK WHERE repos_id=? AND repos_relpath=?`, database.repository.ID, node.info.RepositoryPath); err != nil {
				return err
			}
		}
	}
	return transaction.Commit()
}
