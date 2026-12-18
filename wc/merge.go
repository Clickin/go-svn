package wc

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/props"

	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/skel"
)

func (database *Database) RecordPropertyConflict(ctx context.Context, targetPath string, propertyNames []string, mine, theirs svn.Props) error {
	return database.RecordPropertyMergeConflict(ctx, targetPath, propertyNames, nil, mine, theirs)
}

// RecordPropertyMergeConflict keeps the incoming left side distinct from WC BASE.
func (database *Database) RecordPropertyMergeConflict(ctx context.Context, targetPath string, propertyNames []string, original, mine, theirs svn.Props) error {
	info, err := database.Info(ctx, targetPath)
	if err != nil {
		return err
	}
	if original == nil {
		original = info.BaseProperties
	}
	names := make(svn.Props)
	keys := skel.NewList()
	for _, name := range propertyNames {
		names[name] = nil
		keys.Children = append(keys.Children, skel.NewString(name))
	}
	reject := propertyRejectContents(names, original, mine, theirs)
	return database.recordMergeMarkers(ctx, info, info.Revision, "prop", []string{filepath.Base(info.Path) + ".prej"}, [][]byte{reject}, keys, skel.PropsToProplist(original), skel.PropsToProplist(mine), skel.PropsToProplist(theirs))
}

// libsvn_wc/conflicts.c:345-496. Markers are WC-relative, never overwrite
// an unrelated file or follow an existing symlink at a suggested name.
func (database *Database) recordMergeMarkers(ctx context.Context, info *Info, end svn.Revnum, kind string, names []string, contents [][]byte, details ...*skel.Node) (err error) {
	root, err := database.Info(ctx, database.wcRoot)
	if err != nil {
		return err
	}
	var created []string
	defer func() {
		if err != nil {
			for _, name := range created {
				_ = os.Remove(name)
			}
		}
	}()
	markers := skel.NewList()
	dir := filepath.Dir(info.Path)
	if info.Kind == svn.NodeDir {
		dir = info.Path
		names[0] = "dir_conflicts.prej"
	}
	for i, name := range names {
		if name == "" {
			markers.Children = append(markers.Children, skel.NewList())
			continue
		}
		candidate := filepath.Join(dir, name)
		f, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		for n := 1; os.IsExist(err); n++ {
			f, err = os.OpenFile(candidate+"."+strconv.Itoa(n), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		}
		if err != nil {
			return err
		}
		created = append(created, f.Name())
		_, writeErr := f.Write(contents[i])
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
		rel, err := database.localRelpath(f.Name())
		if err != nil {
			return err
		}
		markers.Children = append(markers.Children, skel.NewString(rel))
	}
	editor := &updateEditor{database: database, repositoryBase: root.RepositoryPath, target: end}
	record := skel.NewList(skel.NewString(kind), markers)
	record.Children = append(record.Children, details...)
	return database.appendConflictRecord(ctx, editor, info.RelativePath, info.Kind, record)
}

// ConflictVersion identifies one repository endpoint of a merge conflict.
type ConflictVersion struct {
	Root, UUID, Path string
	Revision         svn.Revnum
	Kind             svn.NodeKind
}

// RecordMergeTreeConflict stores both source locations, not the WC target's
// location (libsvn_wc/conflicts.c:conflict__prepend_location).
func (database *Database) RecordMergeTreeConflict(ctx context.Context, targetPath, reason, action string, left, right ConflictVersion) error {
	relpath, err := database.localRelpath(targetPath)
	if err != nil {
		return err
	}
	version := func(v ConflictVersion) *skel.Node {
		return skel.NewList(skel.NewString("subversion"), skel.NewString(v.Root), skel.NewString(v.UUID),
			skel.NewString(v.Path), skel.NewString(strconv.FormatInt(int64(v.Revision), 10)), skel.NewString(v.Kind.String()))
	}
	header := skel.NewList(skel.NewString("merge"), skel.NewList(version(left), version(right)))
	record := skel.NewList(skel.NewString("tree"), skel.NewList(), skel.NewString(reason), skel.NewString(action))
	return database.storeConflict(ctx, relpath, skel.NewList(header, skel.NewList()), record)
}

func (database *Database) RecordTreeConflict(ctx context.Context, targetPath string, kind svn.NodeKind, reason, action string, revision svn.Revnum) error {
	root, err := database.Info(ctx, database.wcRoot)
	if err != nil {
		return err
	}
	editor := &updateEditor{database: database, repositoryBase: root.RepositoryPath, target: revision}
	relpath, err := database.localRelpath(targetPath)
	if err != nil {
		return err
	}
	return database.recordTreeConflict(ctx, editor, relpath, kind, reason, action)
}

// ConflictExtension returns the configured extension to repeat after a marker label.
func (database *Database) ConflictExtension(name string) string {
	if database.callbacks == nil || database.callbacks.Config == nil {
		return ""
	}
	ext := filepath.Ext(name)
	for _, pattern := range database.callbacks.Config.GetList("miscellany", "preserved-conflict-file-exts", nil) {
		if match, _ := filepath.Match(pattern, strings.TrimPrefix(ext, ".")); match {
			return ext
		}
	}
	return ""
}

func (database *Database) RecordTextConflict(ctx context.Context, targetPath string, base, mine, theirs []byte, start, end svn.Revnum) error {
	info, err := database.Info(ctx, targetPath)
	if err != nil {
		return err
	}
	baseName := filepath.Base(targetPath)
	ext := database.ConflictExtension(baseName)
	oldMarker := baseName + ".merge-left.r" + strconv.FormatInt(int64(start), 10) + ext
	mineMarker := baseName + ".working" + ext
	if props.IsBinaryMIMEType(string(info.WorkingProperties[props.MIMEType])) {
		mineMarker = ""
	}
	newMarker := baseName + ".merge-right.r" + strconv.FormatInt(int64(end), 10) + ext
	return database.recordMergeMarkers(ctx, info, end, "text", []string{oldMarker, mineMarker, newMarker}, [][]byte{base, mine, theirs})
}
