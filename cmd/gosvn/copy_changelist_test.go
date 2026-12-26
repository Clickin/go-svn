package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// The expected output is that of svn 1.15.0.
func TestCopyAndMoveKeepChangelists(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	check := func(want string, args ...string) {
		t.Helper()
		if got := filepath.ToSlash(runCLI(t, args...)); got != want {
			t.Errorf("%q:\n%s\nwant:\n%s", args, got, want)
		}
	}
	runCLI(t, "co", repo.URL(), "w")
	runCLI(t, "mkdir", "w/d", "w/d/s")
	for _, name := range []string{"w/d/g", "w/d/s/f"} {
		if err = os.WriteFile(filepath.FromSlash(name), []byte("a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "add", name)
	}
	runCLI(t, "ci", "-mx", "w")
	runCLI(t, "up", "w")
	runCLI(t, "co", repo.URL(), "v")
	runCLI(t, "changelist", "cl", "w/d/s/f")
	runCLI(t, "cp", "w/d", "v/c")
	check("A  +    v/c\n\n--- Changelist 'cl':\n   +    v/c/s/f\n", "st", "v")
	runCLI(t, "mv", "w/d", "w/m")
	check("D       w/d\n        > moved to w/m\nA  +    w/m\n        > moved from w/d\n\n--- Changelist 'cl':\nD       w/d/s/f\n   +    w/m/s/f\n", "st", "w")
	runCLI(t, "ci", "-mx", "w")
	check("\n--- Changelist 'cl':\n        w/m/s/f\n", "st", "w")

	// Back over the deletion of its own source, with a deleted child.
	runCLI(t, "up", "w")
	runCLI(t, "rm", "w/m/g")
	runCLI(t, "mv", "w/m", "w/n")
	runCLI(t, "mv", "w/n", "w/m")
	check("D       w/m/g\n\n--- Changelist 'cl':\n        w/m/s/f\n", "st", "w")

	// An addition that is gone leaves no changelist to a later one.
	if err = os.WriteFile(filepath.Join("w", "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, undo := range [][]string{{"revert", "w/new"}, {"rm", "--keep-local", "w/new"}} {
		runCLI(t, "add", "w/new")
		runCLI(t, "changelist", "cl", "w/new")
		runCLI(t, undo...)
		runCLI(t, "add", "w/new")
		check("A       w/new\n", "st", "w/new")
		runCLI(t, "revert", "w/new")
	}
}
