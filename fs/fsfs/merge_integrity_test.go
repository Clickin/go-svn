package fsfs

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

func TestConcurrentDeleteReplaceCopy(t *testing.T) {
	ctx := t.Context()
	f := concurrentRepo(t)
	seed, err := f.BeginTxn(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err := seed.Root(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/gone", "/old", "/source"} {
		if err := r.MakeFile(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := r.ApplyText(ctx, p, strings.NewReader(p)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := seed.Commit(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	a, err := f.BeginTxn(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	r, err = a.Root(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/gone", "/old"} {
		if err := r.Delete(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Copy(ctx, 1, "/source", "/old"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		b, e := f.BeginTxn(ctx, 1)
		if e == nil {
			br, err := b.Root(ctx)
			e = err
			if e == nil {
				e = br.MakeFile(ctx, "/other")
			}
		}
		if e == nil {
			_, e = b.Commit(ctx, nil, false)
		}
		done <- e
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("svnmucc"); err == nil {
		repoURL, err := svnpath.DirentToFileURL(f.path)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.CommandContext(ctx, "svnmucc", "-m", "interleaved", "mkdir", repoURL+"/external").CombinedOutput(); err != nil {
			t.Fatalf("svnmucc: %v: %s", err, out)
		}
	}
	rev, err := a.Commit(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	head, err := f.RevisionRoot(ctx, rev)
	if err != nil {
		t.Fatal(err)
	}
	if kind, err := head.CheckPath(ctx, "/gone"); err != nil || kind != svn.NodeNone {
		t.Errorf("deleted node: %v %v", kind, err)
	}
	var got strings.Builder
	if err := head.FileContents(ctx, "/old", &got); err != nil || got.String() != "/source" {
		t.Errorf("copy: %q %v", got.String(), err)
	}
}
