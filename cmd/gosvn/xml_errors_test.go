package main

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestListXMLInvalidPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows forbids control characters in directory names")
	}
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	const wc = "wc\x01&"
	runCLI(t, "co", repo.URL(), wc)
	for _, tc := range []struct {
		target, want string
		code         int
	}{
		{wc, "wc\uFFFD&", 0},
		{wc + "/missing\xff\ufffe\uffff", "wc\uFFFD&/missing\uFFFD\uFFFD\uFFFD", 1},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), []string{"ls", "--xml", tc.target}, nil, &stdout, &stderr)
		if code != tc.code || code == 1 && !strings.Contains(stderr.String(), "W155010") {
			t.Fatalf("%q: exit %d, stderr %q", tc.target, code, stderr.String())
		}
		var doc listXML
		if err := xml.Unmarshal(stdout.Bytes(), &doc); err != nil || len(doc.Lists) != 1 || doc.Lists[0].Path != tc.want {
			t.Errorf("%q: invalid list XML %q: %v", tc.target, stdout.String(), err)
		}
	}
}

// Like svn, keep the output of the other targets and the frame of the document when a target fails.
func TestXMLOutputWithErrors(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	u := repo.URL()
	t.Chdir(t.TempDir())
	runCLI(t, "mkdir", "-mx", u+"/x y")
	runCLI(t, "co", u, "wc")
	for _, name := range []string{"wc/a", "wc/b"} {
		if err = os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "add", "wc/a", "wc/b")
	runCLI(t, "ps", "p", "v", "wc/b")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const header = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"ls", "--xml", u + "/none", u + "/x y@1"}, header + "<lists>\n<list\n   path=\"" + u + "/none\">\n</list>\n<list\n   path=\"" + u + "/x%20y\">\n</list>\n</lists>\n"},
		{[]string{"ls", "wc", "wc@bad"}, "x y/\n"},
		{[]string{"ls", "wc", "wc@WORKING"}, "x y/\n"},
		{[]string{"ls", "wc", "^/x y@bad"}, "x y/\n"},
		{[]string{"ls", "wc", "^/x y@%31"}, "x y/\n"},
		{[]string{"ls", "--xml", "wc", "^/x y", "wc@bad"}, ""},
		{[]string{"ls", "--xml", "wc@bad"}, header + "<lists>\n"},
		{[]string{"ls", "--xml", "./wc/./x y/", "wc@bad"}, header + "<lists>\n<list\n   path=\"" + filepath.Join("wc", "x y") + "\">\n</list>\n"},
		{[]string{"ls", "--xml", "--incremental", u + "/x y@1", "a&b"}, "<list\n   path=\"" + u + "/x%20y\">\n</list>\n<list\n   path=\"a&amp;b\">\n"},
		{[]string{"log", "--xml", u + "/none"}, header + "<log>\n"},
		{[]string{"pg", "--xml", "p", u + "/none"}, header + "<properties>\n"},
		{[]string{"pl", "--xml", "wc/b", u + "/none"}, header + "<properties>\n<target\n   path=\"" + filepath.Join("wc", "b") + "\">\n<property\n   name=\"p\"/>\n</target>\n"},
		{[]string{"pg", "--xml", "--revprop", "-r1", "none", u}, ""},
		{[]string{"pg", "--xml", "p", "wc/a", "wc/b"}, header + "<properties>\n<target\n   path=\"" + filepath.Join(cwd, "wc", "b") + "\">\n<property\n   name=\"p\">v</property>\n</target>\n</properties>\n"},
		{[]string{"pg", "p", "wc/a", "wc/b"}, filepath.Join("wc", "b") + " - v\n"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), append([]string{"--non-interactive"}, tt.args...), strings.NewReader(""), &stdout, &stderr); code != 1 || stdout.String() != tt.want {
			t.Errorf("%q: exit %d, %s\n%s\nwant:\n%s", tt.args, code, stderr.String(), stdout.String(), tt.want)
		}
	}
	var stdout, stderr bytes.Buffer
	args := []string{"ls", "--include-externals", u + "/missing@1", u}
	if code := run(t.Context(), args, nil, &stdout, &stderr); code != 1 || stdout.String() != "x y/\n" ||
		!strings.Contains(stderr.String(), "W160013: URL '"+u+"/missing' non-existent in revision 1") {
		t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
	}
	if got := runCLI(t, "log", "--search", "nothing", u); got != separatorLine+"\n" {
		t.Errorf("log without a match: %q", got)
	}
}
