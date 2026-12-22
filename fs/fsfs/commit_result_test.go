package fsfs

import (
	"errors"
	"os"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestRevisionPermissions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := concurrentRepo(t)
	for i, mode := range []os.FileMode{0o660, 0o440} {
		base := svn.Revnum(i)
		name := f.unpackedRevisionPath(base)
		if err := os.Chmod(name, mode); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		txn, err := f.BeginTxn(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		rev, err := txn.Commit(ctx, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(f.unpackedRevisionPath(rev))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := after.Mode().Perm(), before.Mode().Perm(); got != want {
			t.Errorf("r%d mode %o, want %o", rev, got, want)
		}
	}
}

func TestCommitPublication(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"before", "after"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			f := concurrentRepo(t)
			txn, err := f.BeginTxn(ctx, 0)
			if err != nil {
				t.Fatal(err)
			}
			want, head := svn.InvalidRevnum, svn.Revnum(0)
			failure := errors.New("current directory sync")
			if phase == "before" {
				// Prevent the revision properties from being renamed into place.
				if mkdirErr := os.MkdirAll(f.unpackedRevpropPath(1), 0o750); mkdirErr != nil {
					t.Fatal(mkdirErr)
				}
			} else {
				want, head = 1, 1
				txn.(*Transaction).syncCurrentDir = func(string) error { return failure }
			}
			rev, err := txn.Commit(ctx, nil, false)
			if rev != want || err == nil || phase == "after" && !errors.Is(err, failure) {
				t.Errorf("Commit = (%d, %v), want r%d with error", rev, err, want)
			}
			if got, err := f.YoungestRevision(ctx); err != nil || got != head {
				t.Fatalf("youngest = (%d, %v), want r%d", got, err, head)
			}
		})
	}
}
