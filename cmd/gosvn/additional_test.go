package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
)

func TestAdditionalOptions(t *testing.T) {
	t.Parallel()
	for command, names := range map[string]string{
		"auth":     "remove show-passwords",
		"cleanup":  "diff3-cmd",
		"commit":   "encoding",
		"copy":     "force-log editor-cmd encoding",
		"delete":   "file force-log editor-cmd encoding",
		"import":   "file force-log editor-cmd encoding",
		"info":     "x-viewspec",
		"list":     "human-readable incremental",
		"lock":     "file force-log encoding",
		"merge":    "diff3-cmd verbose",
		"mkdir":    "file force-log editor-cmd encoding",
		"move":     "allow-mixed-revisions force-log editor-cmd encoding",
		"propedit": "force-log encoding",
		"propset":  "encoding",
		"status":   "incremental changelist",
		"update":   "editor-cmd",
	} {
		for name := range strings.FieldsSeq(names) {
			t.Run(command+"/"+name, func(t *testing.T) {
				arg := "--" + name
				if takesValue(name) {
					arg += "=classic"
				}
				if _, _, err := parseGlobalOptions([]string{command, arg}); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(runCLI(t, "help", "-v", command), "--"+name) {
					t.Fatal("not in help")
				}
			})
		}
	}
}

func TestPasswordAndTrust(t *testing.T) {
	t.Parallel()
	opts, _, err := parseGlobalOptions([]string{"auth", "--config-dir", t.TempDir(), "--password-from-stdin", "--non-interactive", "--trust-server-cert"})
	if err != nil {
		t.Fatal(err)
	}
	cb, err := makeCallbacks(opts, strings.NewReader(" spaced \r\nnext\n"), io.Discard, io.Discard)
	if err != nil || cb.Auth.DefaultPassword == nil || *cb.Auth.DefaultPassword != " spaced " {
		t.Fatal("stdin password", err)
	}
	trust := cb.Auth.Prompt.SSLServerTrust
	if trust == nil {
		t.Fatal("missing trust callback")
	}
	if _, err := trust(t.Context(), "r", auth.SSLTrustUnknownCA, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := trust(t.Context(), "r", auth.SSLTrustUnknownCA|auth.SSLTrustExpired, "", false); err == nil {
		t.Fatal("accepted expired certificate")
	}
}

func TestOptionBehaviour(t *testing.T) {
	t.Chdir(t.TempDir())
	r, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	url := r.URL()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fail := func(want string, args ...string) {
		t.Helper()
		var diag bytes.Buffer
		if run(t.Context(), args, strings.NewReader(""), io.Discard, &diag) == 0 || !strings.Contains(diag.String(), want) {
			t.Errorf("%v: want %s, got %s", args, want, diag.String())
		}
	}
	write("message", "caf\xe9\r\n")
	write("file", strings.Repeat("f", 1024))
	runCLI(t, "mkdir", "-Fmessage", "--encoding=ISO-8859-1", url+"/dir")
	if got := runCLI(t, "log", "-r1", url); !strings.Contains(got, "café") {
		t.Error(got)
	}
	runCLI(t, "import", "-Fmessage", "--encoding=latin1", "file", url+"/dir/f")
	runCLI(t, "co", url, "wc")
	runCLI(t, "cleanup", "--diff3-cmd", "missing", "wc")
	fail("E205004", "lock", "-Fwc/dir/f", "wc/dir/f")
	for _, command := range []string{"commit", "copy", "delete", "import", "lock", "mkdir", "move", "propedit"} {
		fail("E205005", command, "-mfile")
		fail("E205004", command, "-Fwc/dir/f")
	}
	fail("Can't convert", "mkdir", "--encoding=bogus", "-mtest", url+"/bad")
	runCLI(t, "lock", "--force-log", "-Fwc/dir/f", "wc/dir/f")
	runCLI(t, "unlock", "wc/dir/f")
	runCLI(t, "propset", "--encoding=ISO-8859-1", "svn:ignore", "-Fmessage", "wc")
	if got := runCLI(t, "pg", "svn:ignore", "wc"); !strings.Contains(got, "café") {
		t.Fatal(got)
	}
	runCLI(t, "cl", "one", "wc/dir/f")
	if got := runCLI(t, "st", "--cl", "one", "wc"); !strings.Contains(got, "--- Changelist 'one':") || strings.Contains(got, " M ") {
		t.Error(got)
	}
	if got := runCLI(t, "st", "--xml", "--incremental", "--changelist", "one", "wc"); !strings.Contains(got, "<changelist\n   name=\"one\">") || strings.Contains(got, "<status>") {
		t.Error(got)
	}
	if got := runCLI(t, "ls", "-vH", url+"/dir"); !strings.Contains(got, "1.0K") {
		t.Error(got)
	}
	if got := runCLI(t, "ls", "--xml", "--incremental", url+"/dir"); !strings.HasPrefix(got, "<list\n") || strings.Contains(got, "<lists>") {
		t.Error(got)
	}
	if got := runCLI(t, "info", "--x-viewspec", "classic", "wc"); got != "Format: 2\nUrl: "+url+"\nRevision: 2\n\n** \n" {
		t.Errorf("%q", got)
	}
	write("wc/dir/f", "change")
	runCLI(t, "ci", "--force-log", "-mfile", "wc/dir/f")
	if got := runCLI(t, "info", "--x-viewspec=svn11", "wc"); !strings.Contains(got, "svn update") || !strings.Contains(got, "-r3") {
		t.Error(got)
	}
	fail("E155040", "mv", "wc/dir", "wc/new")
	runCLI(t, "mv", "--allow-mixed-revisions", "wc/dir", "wc/new")
	runCLI(t, "delete", "--encoding=latin1", "-Fmessage", url+"/dir")
	if runtime.GOOS != "windows" {
		write("editor", "#!/bin/sh\necho from-editor > \"$1\"\n")
		for _, args := range [][]string{
			{"mkdir", url + "/edited"},
			{"import", "file", url + "/edited/f"},
			{"copy", url + "/edited", url + "/copied"},
			{"move", url + "/copied", url + "/moved"},
			{"delete", url + "/moved"},
		} {
			var diag bytes.Buffer
			args = append(args, "--force-interactive", "--editor-cmd", "./editor")
			if run(t.Context(), args, strings.NewReader(""), io.Discard, &diag) != 0 {
				t.Fatalf("%v: %s", args, diag.String())
			}
			if got := runCLI(t, "log", "-l1", url); !strings.Contains(got, "from-editor") {
				t.Error(got)
			}
		}
		write("editor", "#!/bin/sh\ncmp message-lf \"$1\" || exit 1\necho updated >> \"$1\"\n")
		write("message-lf", "caf\xe9\n")
		runCLI(t, "pe", "--editor-cmd", "./editor", "--encoding=ISO-8859-1", "svn:ignore", "wc")
		if got := runCLI(t, "pg", "svn:ignore", "wc"); !strings.Contains(got, "café\nupdated") {
			t.Error(got)
		}
	}
}

func TestInputOptions(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"auth", "--force-interactive", "--trust-server-cert"}, {"auth", "--password-from-stdin", "--force-interactive"}, {"commit", "--password-from-stdin", "-F-"}, {"commit", "--password-from-stdin", "--targets=-"}, {"status", "--incremental"}, {"list", "--incremental"}, {"propset", "--encoding", "ASCII", "custom", "value", "."}} {
		var err bytes.Buffer
		if run(t.Context(), args, strings.NewReader("pw\n"), &bytes.Buffer{}, &err) == 0 || strings.Contains(err.String(), "doesn't accept") || strings.Contains(err.String(), "flag provided") {
			t.Errorf("%v: %s", args, err.String())
		}
	}
}

func TestLogXMLNestedFramesAndSearch(t *testing.T) {
	t.Parallel()
	l := &logRun{xml: true}
	if err := l.search.Add("keep", false); err != nil {
		t.Fatal(err)
	}
	entries := []*svn.LogEntry{
		{Revision: 10, Message: "skip parent", HasChildren: true},
		{Revision: 9, Message: "keep merged child", HasChildren: true},
		{Revision: 8, Message: "keep nested grandchild"},
		{Revision: svn.InvalidRevnum},
		{Revision: svn.InvalidRevnum},
		{Revision: 7, Message: "keep unclosed parent", HasChildren: true},
		{Revision: 6, Message: "keep unclosed child"},
	}
	for _, entry := range entries {
		if err := l.entry(t.Context(), ".", entry); err != nil {
			t.Fatal(err)
		}
	}
	for len(l.xmlFrames) > 1 {
		l.popXMLFrame()
	}
	got := l.xmlFrames[0].entries
	if len(got) != 2 {
		t.Fatalf("expected 2 top-level XML entries, got %d: %+v", len(got), got)
	}
	if got[0].Revision != 9 || len(got[0].Children) != 1 || got[0].Children[0].Revision != 8 {
		t.Fatalf("unexpected filtered merge hierarchy: %+v", got[0])
	}
	if got[1].Revision != 7 || len(got[1].Children) != 1 || got[1].Children[0].Revision != 6 {
		t.Fatalf("unexpected unclosed merge hierarchy: %+v", got[1])
	}
}

func TestReadInputFileSizeLimit(t *testing.T) {
	t.Parallel()
	f, err := os.CreateTemp(t.TempDir(), "oversized-*")
	if err != nil {
		t.Fatal(err)
	}
	name := f.Name()
	if err = f.Truncate(maxCLIInputBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = readInput(nil, name)
	if !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("expected ErrIncorrectParams for oversized file, got %v", err)
	}
}
