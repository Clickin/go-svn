package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// The branch has mergeinfo for r5 of trunk, which did not change trunk, but not
// for r4, which did. Like svn 1.15.0, refuse to reintegrate it.
func TestReintegrateUnmergedRevision(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	u := repo.URL()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.FromSlash(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "mkdir", u+"/trunk", "-m1")
	runCLI(t, "co", u, "wc")
	write("wc/trunk/a", "a\n")
	write("wc/trunk/b", "b\n")
	runCLI(t, "add", "wc/trunk/a", "wc/trunk/b")
	runCLI(t, "ci", "wc", "-m2")
	runCLI(t, "cp", u+"/trunk", u+"/branch", "-m3")
	runCLI(t, "up", "wc")
	write("wc/trunk/a", "changed in 4\n")
	runCLI(t, "ci", "wc", "-m4")
	write("wc/branch/b", "changed in 5\n")
	runCLI(t, "ci", "wc", "-m5")
	runCLI(t, "up", "wc")
	runCLI(t, "merge", "--record-only", "-c5", u+"/trunk", "wc/branch")
	runCLI(t, "ci", "wc", "-m6")
	runCLI(t, "up", "wc")

	want := "revisions 3 through 6 were previously merged from " + u + "/trunk to the reintegrate source, but this is not the case:\n  branch\n    Missing ranges: /trunk:4\n"
	for _, args := range [][]string{
		{"merge", "--reintegrate", u + "/branch", "wc/trunk"},
		{"merge", "--dry-run", u + "/branch", "wc/trunk"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), args, strings.NewReader(""), &stdout, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), "E195016") || !strings.Contains(stderr.String(), want) {
			t.Errorf("%v: code=%d stdout=%q stderr=%q, want %q", args, code, stdout.String(), stderr.String(), want)
		}
	}
}
