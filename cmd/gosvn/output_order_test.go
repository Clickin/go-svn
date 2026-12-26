package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestOutputOrder(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	u := repo.URL()
	var out bytes.Buffer // stdout and stderr, like 2>&1
	run(t.Context(), []string{"info", "--show-item", "kind", u, u + "/none", u}, strings.NewReader(""), &out, &out)
	first, warning := strings.Index(out.String(), "dir "), strings.Index(out.String(), "W170000")
	if last := strings.LastIndex(out.String(), "dir "); first < 0 || warning < first || last < warning {
		t.Errorf("wrong order:\n%s", out.String())
	}
	// Verify flushingWriter handles nil fields without panicking.
	if n, err := (flushingWriter{}).Write([]byte("ok")); err != nil || n != 2 {
		t.Errorf("flushingWriter{}.Write = (%d, %v), want (2, nil)", n, err)
	}
}
