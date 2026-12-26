package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// The expected output is that of svn 1.15.0, except for the switched directory, which svn cannot delete.
func TestUpdateBelowDeletedDirectory(t *testing.T) {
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
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.FromSlash(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	url := repo.URL()
	runCLI(t, "co", url, "o")
	runCLI(t, "mkdir", "--parents", "o/h/i")
	write("o/h/i/f", "a\n")
	runCLI(t, "add", "o/h/i/f")
	runCLI(t, "ci", "-mx", "o")
	runCLI(t, "cp", "-mx", url+"/h", url+"/k")
	write("o/h/i/f", "b\n")
	write("o/h/i/n", "n\n")
	runCLI(t, "add", "o/h/i/n")
	runCLI(t, "ci", "-mx", "o")
	runCLI(t, "co", "-r2", url, "w")

	runCLI(t, "rm", "w/h")
	check("Updating 'w/h/i':\n   U w/h/i/f\n   A w/h/i/n\n   U w/h/i\n   U w/h\nUpdated to revision 3.\n", "up", "w/h/i")
	check("D       w/h\n", "st", "w")
	runCLI(t, "revert", "-R", "w")
	check("", "st", "w")
	check("Updating 'w':\nAt revision 3.\n", "up", "w")
	runCLI(t, "up", "-r2", "w")

	// The conflict of a moved directory is reported twice and counted once.
	runCLI(t, "mv", "w/h", "w/m")
	check("Updating 'w/h/i':\n   C w/h\n   U w/h/i/f\n   A w/h/i/n\n   U w/h/i\n   C w/h\nUpdated to revision 3.\nSummary of conflicts:\n  Tree conflicts: 1\n", "up", "w/h/i")
	runCLI(t, "revert", "-R", "w")
	runCLI(t, "up", "-r2", "w")

	// A deleted directory keeps the location it was switched to.
	runCLI(t, "switch", url+"/h", "w/k")
	runCLI(t, "up", "-r2", "w/k")
	runCLI(t, "rm", "w/k")
	runCLI(t, "up", "w/k")
	runCLI(t, "revert", "-R", "w")
	check("    S   w/k\n", "st", "w")
	check("b\n", "cat", "w/k/i/f")
	runCLI(t, "up", "-r2", "w")
	runCLI(t, "rm", "w/k")
	runCLI(t, "up", "w")
	runCLI(t, "revert", "-R", "w")
	check("    S   w/k\n", "st", "w")
}
