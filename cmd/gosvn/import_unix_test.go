//go:build linux || darwin

package main

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestImportForceSkipsFIFO(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	if err := syscall.Mkfifo("pipe", 0o600); err != nil {
		t.Fatal(err)
	}
	for _, quiet := range []bool{false, true} {
		args := []string{"import", "--force", "-mx", ".", repo.URL()}
		want := "Skipped 'pipe'\n"
		if quiet {
			args = append(args, "-q")
			want = ""
		}
		if got := runCLI(t, args...); got != want {
			t.Errorf("%v: got %q, want %q", args, got, want)
		}
	}
}
