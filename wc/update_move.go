package wc

import (
	"context"
	"database/sql"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
)

// wc_db_update_move.c: an addition under a moved directory belongs to the
// destination layer, even when a second move now hides that layer.
func (editor *updateEditor) replayMovedAdds(ctx context.Context, name string) error {
	db := editor.database
	src := editor.relpath(name)
	info, err := db.Info(ctx, editor.localPath(name))
	if err != nil {
		return err
	}
	if info.MovedTo == "" || info.Conflict == nil || info.Conflict.TreeReason != "moved-away" {
		return nil
	}
	dst, err := db.localRelpath(info.MovedTo)
	if err != nil {
		return err
	}
	// Only replay additions. Edits and deletes need a three-way merge.
	type add struct {
		source, target string
		depth, hidden  int
		kind           svn.NodeKind
	}
	var adds []add
	var conflicts []string
	for _, change := range editor.shadowChanges {
		if !strings.HasPrefix(change.Path, src+"/") {
			continue
		}
		if change.ContentState != 'A' {
			return nil
		}
		target := path.Join(dst, strings.TrimPrefix(change.Path, src+"/"))
		layer := relpathDepth(dst)
		seen := map[string]bool{}
		for {
			if seen[target] || !filepath.IsLocal(filepath.FromSlash(target)) {
				return svn.ErrWCCorrupt
			}
			seen[target] = true
			parent := path.Dir(target)
			var hidden int
			var next string
			err := db.sql.QueryRowContext(ctx, `SELECT op_depth,COALESCE(moved_to,'') FROM NODES WHERE wc_id=? AND local_relpath=? AND op_depth>? ORDER BY op_depth LIMIT 1`, db.wcID, parent, layer).Scan(&hidden, &next)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			adds = append(adds, add{change.Path, target, layer, hidden, change.Kind})
			if hidden == 0 {
				if _, err := os.Lstat(filepath.Join(db.wcRoot, target)); !os.IsNotExist(err) {
					return nil
				}
				break
			}
			if next == "" {
				return nil
			}
			if hidden < relpathDepth(parent) {
				conflicts = append(conflicts, strings.Join(strings.Split(parent, "/")[:hidden], "/"))
			}
			conflicts = append(conflicts, parent)
			layer = relpathDepth(next)
			target = path.Join(next, path.Base(target))
		}
	}
	if len(adds) == 0 {
		return nil
	}
	for _, a := range adds {
		if _, err := db.sql.ExecContext(ctx, `INSERT INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,moved_here,kind,properties,depth,checksum,changed_revision,changed_date,changed_author)
 SELECT wc_id,?,?,?,repos_id,repos_path,revision,presence,1,kind,properties,depth,checksum,changed_revision,changed_date,changed_author FROM NODES_BASE WHERE wc_id=? AND local_relpath=?
 ON CONFLICT(wc_id,local_relpath,op_depth) DO UPDATE SET repos_id=excluded.repos_id,repos_path=excluded.repos_path,revision=excluded.revision,presence='normal',moved_here=1,kind=excluded.kind,properties=excluded.properties,depth=excluded.depth,checksum=excluded.checksum,changed_revision=excluded.changed_revision,changed_date=excluded.changed_date,changed_author=excluded.changed_author WHERE NODES.presence='base-deleted'`, a.target, a.depth, path.Dir(a.target), db.wcID, a.source); err != nil {
			return err
		}
		if a.hidden != 0 {
			if _, err := db.sql.ExecContext(ctx, `INSERT INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,presence,kind) VALUES(?,?,?,?,'base-deleted',?)`, db.wcID, a.target, a.hidden, path.Dir(a.target), a.kind.String()); err != nil {
				return err
			}
			continue
		}
		work := DirectoryInstallWork(a.target)
		if a.kind == svn.NodeFile {
			work = FileInstallWork(a.target, false, true, "")
		}
		if _, err := db.Enqueue(ctx, work); err != nil {
			return err
		}
	}
	if err := db.Resolve(ctx, info.Path); err != nil {
		return err
	}
	if fn := editor.options.Notify; fn != nil {
		for _, p := range conflicts {
			fn(notify.Notify{Action: notify.ActionTreeConflict, Path: filepath.Join(db.wcRoot, p)})
		}
		for _, a := range adds {
			if a.hidden == 0 {
				fn(notify.Notify{Action: notify.ActionUpdateAdd, Path: filepath.Join(db.wcRoot, a.target), Kind: a.kind})
			}
		}
		for _, p := range append([]string{src}, conflicts...) {
			fn(notify.Notify{Action: notify.ActionResolvedTree, Path: filepath.Join(db.wcRoot, p)})
		}
	}
	return nil
}
