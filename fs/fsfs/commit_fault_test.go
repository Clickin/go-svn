package fsfs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/otuschhoff/go-svn/internal/svnio"
	"github.com/otuschhoff/go-svn/svn"
)

type faultCommitIO struct {
	failSync   func(path string) bool
	failRename func(oldpath, newpath string) bool
	err        error
}

func (f *faultCommitIO) SyncFile(file *os.File) error {
	if f.failSync != nil && f.failSync(file.Name()) {
		return f.err
	}
	return syncFile(file)
}

func (f *faultCommitIO) Rename(oldpath, newpath string) error {
	if f.failRename != nil && f.failRename(oldpath, newpath) {
		return f.err
	}
	return svnio.Rename(oldpath, newpath)
}

// TestCommitAtomicRollbackOnFault injects Sync and Rename failures at every
// commit publication boundary and verifies that HEAD does not advance and zero
// temporary (.tmp-*) files are left behind in db/.
func TestCommitAtomicRollbackOnFault(t *testing.T) {
	t.Parallel()
	injected := errors.New("injected storage fault")

	cases := []struct {
		name  string
		hooks *faultCommitIO
	}{
		{
			name: "sync-protorev",
			hooks: &faultCommitIO{
				failSync: func(p string) bool { return strings.HasSuffix(p, ".rev") },
				err:      injected,
			},
		},
		{
			name: "rename-protorev",
			hooks: &faultCommitIO{
				failRename: func(_, dst string) bool { return strings.Contains(filepath.ToSlash(dst), "/revs/") },
				err:        injected,
			},
		},
		{
			name: "sync-current",
			hooks: &faultCommitIO{
				failSync: func(p string) bool { return strings.Contains(filepath.Base(p), ".tmp-") },
				err:      injected,
			},
		},
		{
			name: "rename-current",
			hooks: &faultCommitIO{
				failRename: func(_, dst string) bool { return filepath.Base(dst) == "current" },
				err:        injected,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			repoPath := filepath.Join(t.TempDir(), "repo")
			filesystem, err := Create(ctx, repoPath, CreateOptions{})
			if err != nil {
				t.Fatal(err)
			}

			txn, err := filesystem.BeginTxn(ctx, 0)
			if err != nil {
				t.Fatal(err)
			}
			root, err := txn.Root(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err = root.MakeFile(ctx, "/hello.txt"); err != nil {
				t.Fatal(err)
			}
			if err = root.ApplyText(ctx, "/hello.txt", strings.NewReader("payload\n")); err != nil {
				t.Fatal(err)
			}
			txn.(*Transaction).io = tc.hooks

			rev, err := txn.Commit(ctx, nil, false)
			if !errors.Is(err, injected) {
				t.Fatalf("Commit() = (%d, %v), want error wrapping %v", rev, err, injected)
			}
			if rev != svn.InvalidRevnum {
				t.Fatalf("Commit() returned rev %d on failure, want InvalidRevnum", rev)
			}
			head, err := filesystem.YoungestRevision(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if head != 0 {
				t.Fatalf("HEAD advanced to %d after failed commit, want 0", head)
			}
			// Ensure zero leftover .tmp-* files remain under db/.
			var leftover []string
			if walkErr := filepath.WalkDir(filepath.Join(repoPath, "db"), func(p string, d fs.DirEntry, e error) error {
				if e != nil {
					return e
				}
				if strings.HasPrefix(d.Name(), ".tmp-") {
					leftover = append(leftover, p)
				}
				return nil
			}); walkErr != nil {
				t.Fatal(walkErr)
			}
			if len(leftover) > 0 {
				t.Fatalf("leftover temp files after rollback: %v", leftover)
			}
		})
	}
}

// TestCommitStress24Goroutines spawns 24 goroutines committing concurrently to
// distinct paths and verifies strictly monotonic revisions 1..24, zero
// duplicates, and zero lost writes under -race.
func TestCommitStress24Goroutines(t *testing.T) {
	t.Parallel()
	const workers = 24
	ctx := t.Context()
	filesystem, err := Create(ctx, filepath.Join(t.TempDir(), "repo"), CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	revs := make([]svn.Revnum, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			<-start
			txn, beginErr := filesystem.BeginTxn(ctx, 0)
			if beginErr != nil {
				errs[i] = beginErr
				return
			}
			root, rootErr := txn.Root(ctx)
			if rootErr != nil {
				errs[i] = rootErr
				return
			}
			p := fmt.Sprintf("/worker-%02d.txt", i)
			if mkErr := root.MakeFile(ctx, p); mkErr != nil {
				errs[i] = mkErr
				return
			}
			if txtErr := root.ApplyText(ctx, p, strings.NewReader(fmt.Sprintf("payload-%02d\n", i))); txtErr != nil {
				errs[i] = txtErr
				return
			}
			revs[i], errs[i] = txn.Commit(ctx, nil, false)
		})
	}
	close(start)
	wg.Wait()

	for i, commitErr := range errs {
		if commitErr != nil {
			t.Fatalf("worker %d failed: %v", i, commitErr)
		}
	}
	sorted := slices.Clone(revs)
	slices.Sort(sorted)
	for i, r := range sorted {
		if want := svn.Revnum(i + 1); r != want {
			t.Fatalf("sorted revisions = %v; expected strictly monotonic 1..%d", sorted, workers)
		}
	}

	headRoot, err := filesystem.RevisionRoot(ctx, svn.Revnum(workers))
	if err != nil {
		t.Fatal(err)
	}
	for i := range workers {
		p := fmt.Sprintf("/worker-%02d.txt", i)
		var buf bytes.Buffer
		if err := headRoot.FileContents(ctx, p, &buf); err != nil {
			t.Fatalf("missing committed file %s at HEAD: %v", p, err)
		}
		if want := fmt.Sprintf("payload-%02d\n", i); buf.String() != want {
			t.Fatalf("%s content = %q, want %q", p, buf.String(), want)
		}
	}
}
