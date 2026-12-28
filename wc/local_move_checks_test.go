package wc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra/inmem"
	"github.com/otuschhoff/go-svn/svn"
)

func TestMoveWithRevisionsRejectsNestedWorkingCopy(t *testing.T) {
	t.Parallel()
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	src, dst := filepath.Join(db.RootPath(), "src"), filepath.Join(db.RootPath(), "dst")
	if err := db.Mkdir(t.Context(), src, false); err != nil {
		t.Fatal(err)
	}
	admin := filepath.Join(src, "child", ".SvN")
	if err := os.MkdirAll(admin, workingDirectoryMode); err != nil {
		t.Fatal(err)
	}
	err := db.MoveWithRevisions(t.Context(), src, dst, false, true, nil)
	if !errors.Is(err, svn.ErrWCObstructedUpdate) || errors.Unwrap(err) != nil {
		t.Fatalf("nested move: %v", err)
	}
	if _, err = os.Stat(admin); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination after rejection: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = checkMoveObstructions(ctx, src, nil); !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
		t.Fatalf("canceled walk: %v", err)
	}
	if err = checkMoveObstructions(t.Context(), dst, nil); !errors.Is(err, os.ErrNotExist) || !strings.HasPrefix(err.Error(), "walk move source ") {
		t.Fatalf("missing move source: %v", err)
	}
}

func TestMoveDirectoryExternalsRollsBack(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), t.TempDir()
	first := filepath.Join(src, "a")
	if err := os.Mkdir(first, workingDirectoryMode); err != nil {
		t.Fatal(err)
	}
	dirs := map[string]bool{first: true, filepath.Join(src, "missing"): true}
	if err := moveDirectoryExternals(src, dst, dirs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("move: %v", err)
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatal(err)
	}
}

func TestMoveNeedsLockModes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := inmem.NewRepository("memory://move", "uuid")
	file := inmem.File([]byte("content"))
	file.Props = svn.Props{props.NeedsLock: []byte("*")}
	repo.AddRevision(inmem.Revision{Root: inmem.Directory(map[string]*inmem.Node{
		"file": file,
		"dir":  inmem.Directory(map[string]*inmem.Node{"readonly": file, "writable": file}),
	})})
	session, err := repo.Open("memory://move")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)
	root := filepath.Join(t.TempDir(), "wc")
	db, err := Checkout(ctx, session, root, 1, UpdateOptions{Depth: svn.DepthInfinity})
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, db)
	if err = os.Chmod(filepath.Join(root, "dir", "writable"), workingFileMode); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "dir"} {
		src := filepath.Join(root, name)
		if err = db.Copy(ctx, src, filepath.Join(root, "copy-"+name)); err != nil {
			t.Fatal(err)
		}
		if err = db.Move(ctx, src, filepath.Join(root, "move-"+name), false); err != nil {
			t.Fatal(err)
		}
	}
	// Cross-WC moves preserve the mode even though they cannot record a move link.
	other, err := Checkout(ctx, session, filepath.Join(t.TempDir(), "wc"), 1, UpdateOptions{Depth: svn.DepthInfinity})
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, other)
	if err = other.Move(ctx, filepath.Join(other.RootPath(), "file"), filepath.Join(root, "cross-wc"), false); err != nil {
		t.Fatal(err)
	}
	for name, writable := range map[string]bool{
		"copy-file": true, "copy-dir/readonly": true, "copy-dir/writable": true,
		"move-file": false, "move-dir/readonly": false, "move-dir/writable": true,
		"cross-wc": false,
	} {
		stat, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if (stat.Mode()&writePermissionBits != 0) != writable {
			t.Errorf("%s: mode %v, want writable=%t", name, stat.Mode(), writable)
		}
	}
}

func TestMoveAddedFileChangelist(t *testing.T) {
	t.Parallel()
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	ctx := t.Context()
	src, dst := filepath.Join(db.RootPath(), "src"), filepath.Join(db.RootPath(), "dst")
	if err := os.WriteFile(src, nil, workingFileMode); err != nil {
		t.Fatal(err)
	}
	if err := db.Add(ctx, src, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChangelist(ctx, src, "review"); err != nil {
		t.Fatal(err)
	}
	if err := db.Move(ctx, src, dst, false); err != nil {
		t.Fatal(err)
	}
	info, err := db.Info(ctx, dst)
	if err != nil || info.Changelist != "review" || info.MovedFrom != "" {
		t.Fatalf("destination after move: %+v, %v", info, err)
	}
	var count int
	if err = db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM ACTUAL_NODE WHERE local_relpath='src' AND changelist IS NOT NULL`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("source changelists: %d, %v", count, err)
	}
}

func TestMoveWithRevisionsBackToSource(t *testing.T) {
	t.Parallel()
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	ctx := t.Context()
	src, dst := filepath.Join(db.RootPath(), "src"), filepath.Join(db.RootPath(), "dst")
	if err := os.Mkdir(src, workingDirectoryMode); err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.ExecContext(ctx, `INSERT INTO NODES(wc_id,local_relpath,op_depth,parent_relpath,repos_id,repos_path,revision,presence,kind,depth,properties)
 VALUES(?, 'src', 0, '', ?, 'trunk/src', 1, 'normal','dir','infinity',X'2829')`, db.wcID, db.repository.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveWithRevisions(ctx, src, dst, false, false, nil); err != nil {
		t.Fatal(err)
	}
	info, err := db.Info(ctx, dst)
	if err != nil || info.MovedFrom != src {
		t.Fatalf("move destination: %+v, %v", info, err)
	}
	if err = db.MoveWithRevisions(ctx, dst, src, false, false, nil); err != nil {
		t.Fatal(err)
	}
	info, err = db.Info(ctx, src)
	if err != nil || info.Schedule != ScheduleNormal || info.OperationDepth != 0 || info.MovedFrom != "" {
		t.Fatalf("restored source: %+v, %v", info, err)
	}
	if _, err = db.Info(ctx, dst); !errors.Is(err, svn.ErrWCPathNotFound) {
		t.Fatalf("destination after move back: %v", err)
	}
}
