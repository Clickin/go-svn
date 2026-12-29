package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// Expected values and diagnostic precedence are from svn 1.15.0.
func TestInfoItemValidation(t *testing.T) {
	t.Chdir(t.TempDir()) // Invalid items must fail before looking for a working copy.
	const single = "--no-newline is only available for single-target, non-recursive info operations"
	for _, tc := range []struct{ args, want string }{
		{"--show-item=", "'' is not a valid value for --show-item"},
		{"--show-item= --no-newline", "'' is not a valid value for --show-item"},
		{"--show-item= --xml --no-newline", "--show-item is not valid in --xml mode"},
		{"--xml --no-newline -H", "--no-newline is not valid in --xml mode"},
		{"--xml --incremental -H", "--human-readable is not valid in --xml mode"},
		{"--no-newline", "--no-newline' is only valid with --show-item"},
		{"--show-item=bogus --incremental", "--incremental is only valid in --xml mode"},
		{"--show-item=bogus --no-newline -R", single},
		{"--show-item=kind --no-newline a b@bad", single},
		{"--show-item=revison missing", "'revison' is not a valid value for --show-item; did you mean 'revision'?"},
		{"--show-item=size --cl work", "'size' is not a valid value for --show-item"},
		{"--show-item=ve-url", "'ve-url' is not a valid value for --show-item; did you mean 'url' or 'relative-url'?"},
		{"--show-item=repos-url", "'repos-url' is not a valid value for --show-item; did you mean 'repos-root-url' or 'repos-uuid'?"},
		{"--show-item=last-changed-rev", "'last-changed-rev' is not a valid value for --show-item; did you mean 'last-changed-revision', 'last-changed-date' or 'last-changed-author'?"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), strings.Fields("info "+tc.args), nil, &stdout, &stderr)
		want := "gosvn: E205000: Try '" + programName() + " help info' for more information\ngosvn: E205000: " + tc.want + "\n"
		if code != 1 || stdout.Len() != 0 || stderr.String() != want {
			t.Errorf("info %s: exit %d, stdout %q, stderr %q, want %q", tc.args, code, stdout.String(), stderr.String(), want)
		}
	}
}

func TestInfoItems(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	// Unlike regular info, svn 1.15.0 viewspec takes a literal working-copy path.
	runCLI(t, "co", repo.URL(), "w@bad")
	if got := runCLI(t, "info", "--x-viewspec=classic", "w@bad"); !strings.Contains(got, "Url: "+repo.URL()+"\n") {
		t.Fatal(got)
	}
	t.Chdir("w@bad")
	if err = os.WriteFile("f", []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, "add", "f")
	runCLI(t, "ci", "-m1", "f")
	u := repo.URL() + "/f"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--show-item=depth", "f"}, "\n"},
		{[]string{"--show-item=depth", "--no-newline", "f"}, ""},
		{[]string{"--show-item=depth", "--depth=files"}, "infinity   .\n           f\n"},
		{[]string{"--show-item=wc-format", u}, "-1\n"},
		{[]string{"--show-item=wc-format", "-rHEAD", "--no-newline", "f"}, "-1"},
		{[]string{"--show-item=kind", "--cl", "other", "f", u}, "file       " + u + "\n"},
		{[]string{"--show-item=kind", "--cl", "other", "f@BASE"}, "file\n"},
		{[]string{"--show-item=kind", "--cl", "other", "f"}, ""},
		{[]string{"--show-item=", "--show-item=kind", "--depth=empty", "--no-newline"}, "dir"},
		{[]string{"--show-item=repos-size", u, "f", "."}, "3          " + u + "\n"},
	} {
		if got := runCLI(t, append([]string{"info"}, tc.args...)...); got != tc.want {
			t.Errorf("info %q: got %q, want %q", tc.args, got, tc.want)
		}
	}

	// A fatal error leaves the last item unterminated; a missing target is a warning.
	missing, err := filepath.Abs("missing")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ args, out, diagnostic string }{
		{"f f@bad", "file       f", "E205000: Syntax error parsing peg revision 'bad'"},
		{"f missing@1", "file       f\n", "W155010: The node '" + missing + "' was not found."},
		{"--cl= f", "", "E205000: Changelist names must not be empty"},
		{"-r1:2 --no-newline f f", "", "E195008: Revision range is not allowed"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), strings.Fields("info --show-item=kind "+tc.args), nil, &stdout, &stderr)
		if code != 1 || stdout.String() != tc.out || !strings.Contains(stderr.String(), tc.diagnostic) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q, want %q and %q", tc.args, code, stdout.String(), stderr.String(), tc.out, tc.diagnostic)
		}
	}
}
