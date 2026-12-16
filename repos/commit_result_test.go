package repos

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

type failingCommit struct {
	fs.Txn
	publish, aborted bool
}

var errCommitPhase = errors.New("commit processing failed")

func (txn *failingCommit) Commit(ctx context.Context, tokens map[string]string, keep bool) (svn.Revnum, error) {
	if !txn.publish {
		return svn.InvalidRevnum, errCommitPhase
	}
	rev, err := txn.Txn.Commit(ctx, tokens, keep)
	if err != nil {
		return rev, err
	}
	return rev, errCommitPhase
}

func (txn *failingCommit) Abort(ctx context.Context) error {
	txn.aborted = true
	return txn.Txn.Abort(ctx)
}

func TestCommitResult(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		publish, hookFailure, load bool
	}{
		{name: "unpublished"},
		{name: "published", publish: true},
		{name: "published with hook failure", publish: true, hookFailure: true},
		{name: "load unpublished", load: true},
		{name: "load published", load: true, publish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			r, err := Create(ctx, filepath.Join(t.TempDir(), "repository"), CreateOptions{Format: 8})
			if err != nil {
				t.Fatal(err)
			}
			var info *ra.CommitInfo
			ed, err := r.GetCommitEditor(ctx, CommitOptions{Callback: func(i *ra.CommitInfo) error { info = i; return nil }})
			if err != nil {
				t.Fatal(err)
			}
			e := ed.(*commitEditor)
			txn := &failingCommit{Txn: e.transaction, publish: tc.publish}
			e.transaction = txn
			mapping := make(map[svn.Revnum]svn.Revnum)
			warning := "post commit FS processing had error:\ncommit processing failed"
			if tc.load {
				err = r.finishLoadRevision(ctx, &loadRevision{number: 5, transaction: txn}, mapping)
			} else {
				if tc.hookFailure {
					if runtime.GOOS == "windows" {
						t.Skip("POSIX hook")
					}
					writeHook(t, r.path, "post-commit", "#!/bin/sh\necho warning >&2\nexit 1\n")
					warning += "\npost-commit hook failed (exit code 1) with output:\nwarning\n"
				}
				err = e.CloseEdit(ctx)
			}
			if !txn.publish {
				if !errors.Is(err, errCommitPhase) || !txn.aborted || info != nil || len(mapping) != 0 {
					t.Fatalf("error = %v, aborted = %v, info = %#v, mapping = %v", err, txn.aborted, info, mapping)
				}
				return
			}
			if err != nil || txn.aborted {
				t.Fatalf("error = %v, aborted = %v", err, txn.aborted)
			}
			if tc.load {
				if mapping[5] != 1 {
					t.Fatalf("mapping = %v", mapping)
				}
			} else if info == nil || info.Revision != 1 || info.PostCommitError != warning {
				t.Fatalf("info = %#v, want r1 with %q", info, warning)
			}
		})
	}
}
