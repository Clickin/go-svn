package main

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestStatusQuietIgnored(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "wc")
	t.Chdir("wc")
	runCLI(t, "ps", "svn:ignore", "skip", ".")
	for _, name := range []string{"skip", "other"} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"st", "-q", "skip"}, {"st", "-qv", "--no-ignore", "skip", "other"}, {"st", "-uq", "--no-ignore", "skip"}} {
		if got := runCLI(t, args...); got != "" {
			t.Errorf("%v: unexpected output %q", args, got)
		}
	}
	if got := runCLI(t, "st", "skip"); got != "I       skip\n" {
		t.Errorf("explicit ignored target: %q", got)
	}
	if got := runCLI(t, "st", "-u", "skip"); got != "Status against revision:      0\n" {
		t.Errorf("remote ignored target: %q", got)
	}
	got := runCLI(t, "st", "--xml", "-q", "--no-ignore", "skip", "other")
	if !strings.Contains(got, `item="ignored"`) || !strings.Contains(got, `item="unversioned"`) || strings.Contains(got, "revision=") || strings.Contains(got, "<commit") {
		t.Errorf("quiet XML must retain unversioned entries without revisions:\n%s", got)
	}
	runCLI(t, "mkdir", "d")
	runCLI(t, "add", "other")
	runCLI(t, "cl", "group", "other")
	got = runCLI(t, "st", "--xml", "--incremental", "./d/../other", "d/../skip")
	if strings.Count(got, `path="`+filepath.FromSlash("d/../other")+`"`) != 2 || strings.Count(got, `path="skip"`) != 2 || !strings.Contains(got, "</target>\n<changelist\n   name=\"group\">") {
		t.Errorf("expected canonical targets followed by changelist entries:\n%s", got)
	}
}

func TestStatusTargetErrors(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "wc")
	missing := filepath.Join("wc", "missing", "child")
	const start = xml.Header + "<status>\n"
	const outside = "<target\n   path=\"a&amp;b\">\n</target>\n"
	const wcStart = "<target\n   path=\"wc\">\n"
	const wcEnd = "<against\n   revision=\"0\"/>\n</target>\n"
	missingTarget := "<target\n   path=\"" + missing + "\">\n</target>\n"
	for _, tc := range []struct {
		args            []string
		code            int
		out, diagnostic string
	}{
		{[]string{"st", "--xml", "wc", "wc@bad"}, 1, start, "E200009: 'wc@bad': a peg revision is not allowed here"},
		{[]string{"st", "--xml", "wc@"}, 0, start + wcStart + "</target>\n</status>\n", ""},
		{[]string{"st", "--xml", "-r1", "wc"}, 1, "", "E205000: --revision (-r) option valid only with --show-updates (-u) option"},
		{[]string{"st", "--xml", "--incremental", missing, "./wc/"}, 0, missingTarget + wcStart + "</target>\n", "W155010"},
		{[]string{"st", "--xml", "-u", "a&b", "wc", missing}, 0, start + outside + wcStart + wcEnd + missingTarget + "</status>\n", "W155007: '" + missing + "' is not a working copy"},
		{[]string{"st", "--xml", "-uq", "wc", "a&b", missing, "wc"}, 0, start + wcStart + wcEnd + outside + missingTarget + wcStart + wcEnd + "</status>\n", ""},
		{[]string{"st", "--xml", "-u", "-r99", "a&b", "wc"}, 1, start + outside + wcStart, "E160006: No such revision 99"},
		{[]string{"st", "--xml", "--incremental", "-uq", "-r99", "wc"}, 1, wcStart, "E160006: No such revision 99"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), tc.args, nil, &stdout, &stderr)
		if code != tc.code || stdout.String() != tc.out || !strings.Contains(stderr.String(), tc.diagnostic) || tc.diagnostic == "" && stderr.Len() != 0 {
			t.Errorf("%v: exit %d, stderr %q, stdout %q; want exit %d, diagnostic %q, stdout %q", tc.args, code, stderr.String(), stdout.String(), tc.code, tc.diagnostic, tc.out)
		}
	}
}
