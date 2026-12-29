package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// svn 1.15.0 prints a warning per target, but wraps the final error only once
// per reason. A later fatal error replaces the entire summary, not prior output.
func TestCatTargets(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	u := repo.URL()
	runCLI(t, "co", u, "wc")
	t.Chdir("wc")
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const content = "one\x00two"
	for _, name := range []string{"f", "added", "unversioned", "excluded"} {
		if err = os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "add", "f", "added", "excluded")
	runCLI(t, "ci", "-mseed", "f", "excluded")
	runCLI(t, "up", "--set-depth=exclude", "excluded")
	if err = os.WriteFile("f", []byte("local edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := "gosvn: warning: W195007: '" + root + "' refers to a directory\n"
	urlDir := "gosvn: warning: W195007: URL '" + u + "' refers to a directory\n"
	unversioned := "gosvn: warning: W200005: '" + filepath.Join(root, "unversioned") + "' is not under version control\n"
	const missing = "gosvn: warning: W160013: '/missing' path not found\n"
	const summary = "gosvn: E200009: Could not cat all targets because some targets "
	const end = "gosvn: E200009: Illegal target for the requested operation\n"
	const badURLRev = "gosvn: E195002: PREV, BASE, or COMMITTED revision keywords are invalid for URL\n"
	badPeg := func(peg string) string {
		return "gosvn: E205000: Try '" + programName() + " help cat' for more information\ngosvn: E205000: Syntax error parsing peg revision '" + peg + "'\n"
	}
	for _, tc := range []struct {
		args            []string
		out, diagnostic string
	}{
		{
			[]string{".", "f", "unversioned", u, u + "/missing", u + "/f", "unversioned"},
			content + content,
			dir + unversioned + urlDir + missing + unversioned + summary + "don't exist\n" + summary + "are not versioned\n" + summary + "are directories\n" + end,
		},
		{[]string{u + "/missing", ".@HEAD", "f"}, content, missing + urlDir + summary + "are directories\n" + summary + "don't exist\n" + end},
		{[]string{"excluded", "f"}, content, "gosvn: warning: W200005: '" + filepath.Join(root, "excluded") + "' is not under version control\n" + summary + "are not versioned\n" + end},
		{[]string{"-rCOMMITTED", "unversioned", "f"}, content, unversioned + summary + "are not versioned\n" + end},
		{[]string{".", "f", "added", "f"}, content, dir + "gosvn: E200009: '" + filepath.Join(root, "added") + "' has no pristine version until it is committed\n"},
		{[]string{"..", "f"}, "", "gosvn: E155007: '" + filepath.Dir(root) + "' is not a working copy\n"},
		{[]string{"-rBASE", "f", u + "/f", "f"}, content, badURLRev},
		{[]string{u + "/f@PREV"}, "", badURLRev},
		{[]string{"-r1:2"}, "", "gosvn: E195008: Revision range is not allowed\n"},
		{[]string{".", "f", "f@WORKING", "f"}, content, dir + badPeg("WORKING")},
		{[]string{"f", u + "/x%40bad"}, content, badPeg("bad")},
		{[]string{"f", "^/x%40bad"}, content, badPeg("bad")},
		{[]string{"f", "^/f@%31"}, content, badPeg("%31")},
		{[]string{"f", "^/f@1%40"}, content, badPeg("1%40")},
		{[]string{"-q", "."}, "", "Subcommand 'cat' doesn't accept option '-q [--quiet]'\nType '" + programName() + " help cat' for usage.\n"},
		{[]string{"^/f", "f@bad"}, "", badPeg("bad")},
		{[]string{u + "/x@2%40"}, "", badPeg("2%40")},
		{[]string{u + "/x@%32"}, "", badPeg("%32")},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), append([]string{"cat"}, tc.args...), nil, &stdout, &stderr)
		if code != 1 || stdout.String() != tc.out || stderr.String() != tc.diagnostic {
			t.Errorf("cat %q: exit %d, stdout %q, stderr %q, want %q and %q", tc.args, code, stdout.String(), stderr.String(), tc.out, tc.diagnostic)
		}
	}
}

func TestCatCopiedKeywords(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "wc")
	t.Chdir("wc")
	const raw = "$URL$ $Rev$\n"
	if err = os.WriteFile("src", []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, "add", "src")
	runCLI(t, "ps", "svn:keywords", "URL Rev", "src")
	runCLI(t, "ci", "-mseed", "src")
	runCLI(t, "cp", "src", "dst")
	copied := "$URL: " + repo.URL() + "/dst $ $Rev: 1 $\n"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"dst", "dst@COMMITTED"}, copied + copied},
		{[]string{"-rCOMMITTED", "dst"}, copied},
		{[]string{"dst@BASE", "--ignore-keywords", "dst@COMMITTED"}, raw + raw},
		{[]string{"-rHEAD", "dst"}, "$URL: " + repo.URL() + "/src $ $Rev: 1 $\n"},
	} {
		if got := runCLI(t, append([]string{"cat"}, tc.args...)...); got != tc.want {
			t.Errorf("cat %q = %q, want %q", tc.args, got, tc.want)
		}
	}
}
