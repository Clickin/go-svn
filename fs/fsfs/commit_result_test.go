package fsfs

import (
	"errors"
	"os"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestCommitPublication(t *testing.T) {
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
				if err := os.MkdirAll(f.unpackedRevpropPath(1), 0755); err != nil {
					t.Fatal(err)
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
