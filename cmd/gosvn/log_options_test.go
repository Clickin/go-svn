package main

import (
	"bytes"
	"encoding/xml"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// svn 1.15.0 reports conflicts before mode errors, and some errors after opening <log>.
func TestLogOptionValidation(t *testing.T) {
	t.Chdir(t.TempDir())
	const (
		open   = xml.Header + "<log>\n"
		badURL = "E195002: PREV, BASE, or COMMITTED revision keywords are invalid for URL"
	)
	hint := "E205000: Try '" + programName() + " help log' for more information\ngosvn: E205000: "
	for _, tc := range []struct{ args, out, diagnostic string }{
		{"-l0 -l1", "", "E200004: Argument to --limit must be positive"},
		{"--limit=2147483648", "", "E205000: Non-numeric limit argument given\ngosvn: E200004: Number '2147483648' is out of range '[-2147483648, 2147483647]'"},
		{"--with-revprop=", "", "E205000: Revision property pair is empty"},
		{"--xml --with-revprop 1bad", "", "E195011: '1bad' is not a valid Subversion property name"},
		{"--with-no-revprops --with-all-revprops", "", "E205000: --with-all-revprops and --with-no-revprops are mutually exclusive"},
		{"--xml --with-revprop x --with-no-revprops", "", "E205000: --with-revprop and --with-no-revprops are mutually exclusive"},
		{"--with-revprop x=y", "", hint + "'with-revprop' option only valid in XML mode"},
		{"--with-no-revprops --depth files", "", hint + "'with-no-revprops' option only valid in XML mode"},
		{"--xml --with-revprop x --with-revprop x=y", open, hint + "cannot assign with 'with-revprop' option (drop the '=')"},
		{"--diff --internal-diff --diff-cmd tool", "", "E205000: --diff-cmd and --internal-diff are mutually exclusive"},
		{"--internal-diff -x -w", "", hint + "'internal-diff' option requires 'diff' option"},
		{"--extensions= --depth empty", "", hint + "'extensions' option requires 'diff' option"},
		{"--xml --diff -x invalid", "", hint + "'diff' option is not supported in XML mode"},
		{"-c2 -r3 path@bad", "", "E195002: -c and -r are mutually exclusive"},
		{"--xml one two", open, "E200007: When specifying working copy paths, only one target may be given"},
		{"--xml -r1 -r2:BASE -l1 file:///repo", open, badURL},
		{"-rPREV:HEAD file:///repo", "", badURL},
		{"--xml --incremental file:///repo@COMMITTED", "", badURL},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), strings.Fields("log "+tc.args), nil, &stdout, &stderr)
		want := "gosvn: " + tc.diagnostic + "\n"
		if code != 1 || stdout.String() != tc.out || stderr.String() != want {
			t.Errorf("log %s: exit %d, stdout %q, stderr %q; want %q and %q", tc.args, code, stdout.String(), stderr.String(), tc.out, want)
		}
	}
}

func TestLogRevisionProperties(t *testing.T) {
	t.Parallel()
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	u := repo.URL()
	runCLI(t, "mkdir", "-mseed", "--with-revprop", "x=one", u+"/a")
	const (
		start   = "<logentry\n   revision=\"1\">\n"
		end     = "</logentry>\n"
		message = "<msg>seed</msg>\n"
		custom  = "<revprops>\n<property\n   name=\"x\">one</property>\n</revprops>\n"
	)
	logXML := func(options string) string {
		t.Helper()
		return runCLI(t, append(strings.Fields("log --xml --incremental "+options), u)...)
	}
	all := strings.TrimSuffix(logXML(""), end) + custom + end
	for _, tc := range []struct{ args, want string }{
		{"--with-revprop x --with-revprop x", start + custom + end},
		{"--with-revprop x=value --with-revprop x=", start + custom + end},
		{"-q --with-revprop svn:log= --search seed", start + message + end},
		{"-q --with-all-revprops --with-revprop x --search seed", all},
		{"--with-revprop x=value --with-all-revprops", all},
		{"--with-no-revprops --search *", ""},
		{"-q --search seed", ""},
	} {
		if got := logXML(tc.args); got != tc.want {
			t.Errorf("log %s: got %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestLogRevisionRanges(t *testing.T) {
	t.Parallel()
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	u := repo.URL()
	for _, dir := range []string{"a", "b", "c"} {
		runCLI(t, "mkdir", "-m"+dir, u+"/"+dir)
	}
	const (
		r1 = "<logentry\n   revision=\"1\">\n</logentry>\n"
		r2 = "<logentry\n   revision=\"2\">\n</logentry>\n"
		r3 = "<logentry\n   revision=\"3\">\n</logentry>\n"
	)
	for _, tc := range []struct{ args, path, want string }{
		{"-r{2100-01-01T00:00:00Z} -r1:2 -l08", ".", r3 + r1 + r2},
		{"-r{2100-01-01T00:00:00,000Z}:2 -r1:3 -l4", ".", r3 + r2 + r1 + r2},
		{"-r1:{2100-01-01T00:00:00Z} -l1 -l2", ".", r1 + r2},
		{"-c3-1 -c2,3 -l4", ".", r3 + r2 + r1 + r2},
		{"-rHEAD:1", "./b/", r2},
	} {
		args := strings.Fields("log --xml --incremental --with-no-revprops " + tc.args)
		if got := runCLI(t, append(args, u, tc.path)...); got != tc.want {
			t.Errorf("log %s %s: got %q, want %q", tc.args, tc.path, got, tc.want)
		}
	}
	for _, tc := range []struct{ args, out string }{
		{"-r1 -r2:9", ""},
		{"--xml -c1,9 -l1", xml.Header + "<log>\n"},
		{"-r8 -r9:1", ""},
	} {
		var stdout, stderr bytes.Buffer
		args := append(strings.Fields("log "+tc.args), u)
		code := run(t.Context(), args, nil, &stdout, &stderr)
		if code != 1 || stdout.String() != tc.out || stderr.String() != "gosvn: E160006: No such revision 9\n" {
			t.Errorf("log %s: exit %d, stdout %q, stderr %q", tc.args, code, stdout.String(), stderr.String())
		}
	}
	if got := runCLI(t, "log", "--xml", "--incremental", "--with-no-revprops", "-r1", "-r3", u+"@1"); got != r1+r3 {
		t.Errorf("valid range beyond peg: %q", got)
	}
}
