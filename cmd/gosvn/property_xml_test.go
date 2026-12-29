package main

import (
	"encoding/xml"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestPropertyXML(t *testing.T) {
	t.Parallel()
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	wc := filepath.Join(t.TempDir(), "wc")
	runCLI(t, "co", repo.URL(), wc)
	dir := filepath.Join(wc, "x & y")
	runCLI(t, "mkdir", dir)
	runCLI(t, "ps", "bin", strings.Repeat("\x00", 57)+"\xff", dir)
	runCLI(t, "ps", "text", "<&>\r\n\t'\"", dir)
	runCLI(t, "ci", "-mseed", "--with-revprop", "bin=\x01", dir)

	// svn 1.15.0 wraps at 76 columns and terminates even the last base64 line.
	const (
		start  = xml.Header + "<properties>\n"
		end    = "</properties>\n"
		binary = "<property\n   encoding=\"base64\"\n   name=\"bin\">"
		text   = "<property\n   name=\"text\">&lt;&amp;&gt;&#13;\n\t'\"</property>\n"
		revbin = binary + "AQ==\n</property>\n"
	)
	url := repo.URL() + "/x & y/"
	target := start + "<target\n   path=\"" + repo.URL() + "/x%20&amp;%20y\">\n"
	bin := binary + strings.Repeat("A", 76) + "\n/w==\n</property>\n"
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"pg", "--xml", "bin", url}, target + bin + "</target>\n" + end},
		{[]string{"pg", "--xml", "text", url}, target + text + "</target>\n" + end},
		{[]string{"pl", "--xml", "-v", url}, target + bin + text + "</target>\n" + end},
		{[]string{"pl", "--xml", url}, target + "<property\n   name=\"bin\"/>\n<property\n   name=\"text\"/>\n</target>\n" + end},
		{[]string{"pg", "--xml", "--revprop", "-rHEAD", "bin", repo.URL()}, start + "<revprops\n   rev=\"1\">\n" + revbin + "</revprops>\n" + end},
	} {
		if got := runCLI(t, tt.args...); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.args, got, tt.want)
		}
	}
	if got := runCLI(t, "pl", "--xml", "--revprop", "-v", "-r1", repo.URL()); !strings.Contains(got, revbin) {
		t.Errorf("missing binary revision property: %s", got)
	}
	if got := runCLI(t, "log", "--xml", "--with-revprop", "bin", "-r1", repo.URL()); !strings.Contains(got, revbin) {
		t.Errorf("missing binary log property: %s", got)
	}
}
