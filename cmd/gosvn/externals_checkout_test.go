package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// The expected output is that of svn 1.15.0.
func TestDroppedExternals(t *testing.T) {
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
	url := repo.URL()
	runCLI(t, "mkdir", "-mx", url+"/a", url+"/l")
	runCLI(t, "co", url, "w")
	runCLI(t, "ps", "svn:externals", "^/a ext", "w/l")
	runCLI(t, "ci", "-mx", "w")
	runCLI(t, "up", "w")
	check(" U   w/l\nRemoved external 'w/l/ext'\nChecked out revision 1.\n", "co", "-r1", url, "w")
	check("", "st", "w")
	runCLI(t, "up", "w")
	check("Removed external 'w/l/ext'\nChecked out revision 2.\n", "co", "--depth", "immediates", url, "w")
	runCLI(t, "up", "--set-depth", "infinity", "w")

	// A new working copy inside another one does not take over its externals.
	runCLI(t, "co", url, "outer")
	runCLI(t, "ps", "svn:externals", "^/a ext", "outer")
	runCLI(t, "up", "outer")
	runCLI(t, "co", url+"/a", "outer/new/ext")
	check("Checked out revision 2.\n", "co", url+"/a", "outer/new")
	check("?       outer/new/ext\n", "st", "outer/new")

	runCLI(t, "mkdir", "outer/gone")
	if err := os.RemoveAll(filepath.Join("outer", "gone")); err != nil {
		t.Fatal(err)
	}
	check("Checked out revision 2.\n", "co", url+"/a", "outer/gone")

	// A locked external stays registered until an update can remove it.
	lock := func() {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join("w", "l", "ext", ".svn", "wc.db"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(t.Context(), "INSERT INTO WC_LOCK VALUES(1,'',-1)")
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
	}
	lock()
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"--non-interactive", "up", "-r1", "w"}, strings.NewReader(""), &stdout, &stderr); code != 1 ||
		!strings.HasSuffix(stdout.String(), " locked.\nUpdated to revision 1.\n") || !strings.Contains(stderr.String(), "warning: W205011: Error handling externals definition for '"+filepath.FromSlash("w/l/ext")+"':\n") {
		t.Errorf("up: %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	check("X       w/l/ext\n\nPerforming status on external item at 'w/l/ext':\n  L     w/l/ext\n", "st", "w")
	runCLI(t, "cleanup", "w/l/ext")
	check("Updating 'w':\nRemoved external 'w/l/ext'\nUpdated to revision 1.\n", "up", "-r1", "w")
	check("", "st", "w")

	// The same if the directory with the definition is gone.
	runCLI(t, "up", "w")
	runCLI(t, "rm", "-mx", url+"/l")
	lock()
	if code := run(t.Context(), []string{"--non-interactive", "up", "w"}, strings.NewReader(""), &stdout, &stderr); code != 1 {
		t.Errorf("up: %d", code)
	}
	runCLI(t, "cleanup", "w/l/ext")
	check("Updating 'w':\nRemoved external 'w/l/ext'\nUpdated to revision 3.\n", "up", "w")
	check("", "st", "w")

	// An update of the parent also removes the externals that an external lost.
	runCLI(t, "mkdir", "-mx", url+"/b", url+"/c")
	runCLI(t, "co", url+"/b", "b")
	runCLI(t, "ps", "svn:externals", "^/a in", "b")
	runCLI(t, "ci", "-mx", "b")
	runCLI(t, "co", url+"/c", "c")
	runCLI(t, "ps", "svn:externals", "^/b ext", "c")
	runCLI(t, "up", "c")
	runCLI(t, "pd", "svn:externals", "b")
	runCLI(t, "ci", "-mx", "b")
	check("Updating 'c':\n\nFetching external item into 'c/ext':\n U   c/ext\nRemoved external 'c/ext/in'\nUpdated external to revision 6.\n\nAt revision 6.\n", "up", "c")
}
