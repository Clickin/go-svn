package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestStatusOfExternals(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "wc")
	t.Chdir("wc")
	runCLI(t, "mkdir", "d", "e")
	for _, path := range []string{"a", filepath.Join("d", "a")} {
		if err := os.WriteFile(path, []byte("a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "add", path)
	}
	runCLI(t, "ps", "svn:externals", "^/a file\n^/d dir", "e")
	runCLI(t, "ci", "-mx")
	runCLI(t, "up")
	file, dir := filepath.Join("e", "file"), filepath.Join("e", "dir")
	begin := "\nPerforming status on external item at '" + dir + "':\n"
	check := func(want string, args ...string) {
		t.Helper()
		if got := runCLI(t, args...); got != want {
			t.Errorf("%v: %q, want %q", args, got, want)
		}
	}
	check("X       "+dir+"\n    X   "+file+"\n"+begin, "st")
	check("", "st", "-q")
	check("", "st", "-uq")
	if got := runCLI(t, "st", "--xml"); strings.Count(got, "file-external=\"true\"") != 1 || strings.Count(got, "revision=") != 2 {
		t.Errorf("only the file external has revisions:\n%s", got)
	}
	if err := os.WriteFile(file, []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("M   X   "+file+"\n", "st", "-q")
	child := filepath.Join(dir, "a")
	if err := os.WriteFile(child, []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.FromSlash("d/../")
	check("X       "+prefix+dir+"\nM   X   "+prefix+file+"\n"+begin+"M       "+prefix+child+"\n", "st", "d/../e")
	check("M   X   "+prefix+file+"\nM       "+prefix+child+"\n", "st", "-q", "d/../e")
}
