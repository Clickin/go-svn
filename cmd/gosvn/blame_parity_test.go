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

func TestBlameTargets(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "wc")
	t.Chdir("wc")
	for name, content := range map[string]string{"a & b": "first\n", "bin": "first\x00tail\n"} {
		if err = os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "add", "a & b", "bin")
	runCLI(t, "ps", "svn:mime-type", "application/octet-stream", "bin")
	runCLI(t, "mkdir", "dir")
	runCLI(t, "ci", "-mseed")
	runCLI(t, "mkdir", "-msecond", repo.URL()+"/other")
	runCLI(t, "up")

	const header = xml.Header + "<blame>\n"
	plain := runCLI(t, "blame", "a & b")
	if !strings.HasSuffix(plain, " first\n") {
		t.Fatal(plain)
	}
	for _, tc := range []struct {
		args            []string
		out, diagnostic string
	}{
		{[]string{"--xml", "-v", "f@bad"}, "", "E205000: 'verbose' option invalid in XML mode"},
		{[]string{"--incremental", "f@bad"}, "", "E205000: 'incremental' option only valid in XML mode"},
		{[]string{"a & b", "f@bad"}, plain, "Syntax error parsing peg revision 'bad'"},
		{[]string{"--xml", "f@WORKING"}, header, "Syntax error parsing peg revision 'WORKING'"},
		{[]string{"--xml", "^/bin", "f@bad"}, "", "Syntax error parsing peg revision 'bad'"},
		{[]string{"--xml", repo.URL() + "/bin@BASE"}, header, "E195002: PREV, BASE, or COMMITTED revision keywords are invalid for URL"},
		{[]string{"-r1:2", "dir"}, "", "W160017: '/dir' is not a file\n"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), append([]string{"blame"}, tc.args...), nil, &stdout, &stderr)
		if code != 1 || stdout.String() != tc.out || !strings.Contains(stderr.String(), tc.diagnostic) {
			t.Errorf("blame %q: exit %d, stdout %q, stderr %q", tc.args, code, stdout.String(), stderr.String())
		}
	}
	for _, target := range []string{"./a & b@1", repo.URL() + "/a & b@1"} {
		got := runCLI(t, "blame", "--xml", target)
		want := "a &amp; b"
		if isURL(target) {
			want = repo.URL() + "/a%20&amp;%20b"
		}
		if !strings.Contains(got, `path="`+want+`"`) {
			t.Errorf("%q: %s", target, got)
		}
	}
	if got := runCLI(t, "blame", "bin@1"); got != plain {
		t.Errorf("single revision: %q, want %q", got, plain)
	}
	if got := runCLI(t, "blame", "--force", "-r1:2", "bin"); got != plain {
		t.Errorf("forced binary: %q, want %q", got, plain)
	}
	if got := runCLI(t, "blame", "-r1:2", "bin"); got != "" {
		t.Errorf("binary file was not skipped: %q", got)
	}
}
