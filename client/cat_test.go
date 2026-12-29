package client_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/internal/spillbuf"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

// Without an operative revision, cat reads the peg revision.
func TestCatPegRevision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := t.TempDir()
	repo, err := repos.Create(ctx, filepath.Join(d, "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	root := filepath.Join(d, "wc")
	if _, err = c.Checkout(ctx, repo.URL(), root, svn.InvalidRevnum, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "f")
	for i, text := range []string{"one\n", "two\n"} {
		if err = os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			err = c.Add(ctx, file, wc.AddOptions{})
		}
		_, commitErr := c.Commit(ctx, root, wc.CommitOptions{Depth: svn.DepthInfinity})
		if err = errors.Join(err, commitErr); err != nil {
			t.Fatal(err)
		}
	}
	for target, want := range map[string]string{
		file: "two\n", file + "@1": "one\n", repo.URL() + "/f@1": "one\n", repo.URL() + "/f": "two\n",
		repo.URL() + "/f%401": "one\n", repo.URL() + "/f%40%31": "one\n",
	} {
		var out bytes.Buffer
		if err = c.Cat(ctx, target, &out, client.CatOptions{}); err != nil {
			t.Fatal(err)
		}
		if out.String() != want {
			t.Errorf("%s: %q, want %q", target, out.String(), want)
		}
	}
	var out bytes.Buffer
	opts := client.CatOptions{InfoOptions: client.InfoOptions{PegRevision: svn.Revision{Kind: svn.RevisionNumber, Number: 1}}}
	if err = c.Cat(ctx, file, &out, opts); err != nil || out.String() != "one\n" {
		t.Fatalf("explicit peg 1: %q, %v", out.String(), err)
	}
}

func TestCatSpilledAndDirectStreamAndNilCallbacks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := t.TempDir()
	repo, err := repos.Create(ctx, filepath.Join(d, "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	root := filepath.Join(d, "wc")
	if _, err = c.Checkout(ctx, repo.URL(), root, svn.InvalidRevnum, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Status(ctx, root, svn.Revision{}, wc.StatusOptions{}, nil); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("Status nil callback got %v, want ErrIncorrectParams", err)
	}
	if err = c.WalkTargets(ctx, root, svn.Revision{}, svn.DepthEmpty, nil); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("WalkTargets nil callback got %v, want ErrIncorrectParams", err)
	}
	large := strings.Repeat("0123456789abcdef\n", spillbuf.MaxInMemoryBytes/16+64)
	file := filepath.Join(root, "large.txt")
	if err = os.WriteFile(file, []byte(large), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = c.Add(ctx, file, wc.AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Commit(ctx, root, wc.CommitOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	for _, ignoreKeywords := range []bool{false, true} {
		var out bytes.Buffer
		if err = c.Cat(ctx, repo.URL()+"/large.txt", &out, client.CatOptions{IgnoreKeywords: ignoreKeywords}); err != nil {
			t.Fatalf("Cat(IgnoreKeywords=%v): %v", ignoreKeywords, err)
		}
		if out.String() != large {
			t.Fatalf("Cat(IgnoreKeywords=%v) length=%d, want %d", ignoreKeywords, out.Len(), len(large))
		}
	}
}
