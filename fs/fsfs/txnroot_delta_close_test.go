package fsfs

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/svn"
)

func TestTxnDeltaReportsSourceCloseError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := concurrentRepo(t)
	defer testutil.Close(t, f)
	tx, err := f.BeginTxn(ctx, 0)
	txnOK(t, err)
	root, err := tx.Root(ctx)
	txnOK(t, err)
	txnOK(t, root.MakeFile(ctx, "/file"))
	txnOK(t, root.ApplyText(ctx, "/file", strings.NewReader("seed")))
	h, err := root.ApplyTextDelta(ctx, "/file", nil)
	txnOK(t, err)
	txnOK(t, h.(*txnWindowHandler).base.Close())
	if err := h.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closing delta with already closed source: got %v, want os.ErrClosed", err)
	}
	txnOK(t, tx.Abort(ctx))
}

func TestTxnDeltaSkipsEmptySourceAndCachesFileChecksum(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := concurrentRepo(t)
	defer testutil.Close(t, f)
	tx, err := f.BeginTxn(ctx, 0)
	txnOK(t, err)
	root, err := tx.Root(ctx)
	txnOK(t, err)
	txnOK(t, root.MakeFile(ctx, "/added"))

	// Newly added empty files do not materialize a temporary source-* file.
	h, err := root.ApplyTextDelta(ctx, "/added", nil)
	txnOK(t, err)
	if h.(*txnWindowHandler).base != nil {
		t.Fatal("expected nil base file handle on newly added empty file")
	}
	txnOK(t, h.Close())

	const payload = "fast-path checksum payload\n"
	txnOK(t, root.ApplyText(ctx, "/added", strings.NewReader(payload)))
	txnRoot := root.(*TxnRoot)
	for _, kind := range []svn.ChecksumKind{svn.ChecksumMD5, svn.ChecksumSHA1, svn.ChecksumFNV1a32} {
		got, sumErr := txnRoot.FileChecksum(ctx, "/added", kind)
		txnOK(t, sumErr)
		want := svn.Sum(kind, []byte(payload))
		if got == nil || !got.Equal(want) {
			t.Fatalf("FileChecksum(%s) = %v, want %v", kind, got, want)
		}
	}
	txnOK(t, tx.Abort(ctx))
}
