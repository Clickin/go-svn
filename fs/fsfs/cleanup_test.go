package fsfs

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestCancelledTxnCleanup(t *testing.T) {
	t.Parallel()
	f := concurrentRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	txn, err := f.BeginTxn(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := txn.Abort(ctx); err != nil {
		t.Error(err)
	}
	partial := &Transaction{filesystem: f, name: "0-test"}
	if err := partial.create(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, tr := range []*Transaction{txn.(*Transaction), partial} {
		for _, p := range []string{tr.directory(), tr.protorevPath(), tr.protorevPath() + "-lock"} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("left %s: %v", p, err)
			}
		}
	}
}
