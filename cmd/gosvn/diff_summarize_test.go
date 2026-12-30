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

type diffSummaryXML struct {
	XMLName xml.Name             `xml:"diff"`
	Paths   []diffSummaryXMLPath `xml:"paths>path"`
}

// svn 1.15.0 opens <paths> before checking summary options and target revisions.
func TestDiffSummarizeDiagnostics(t *testing.T) {
	t.Chdir(t.TempDir())
	const (
		open   = xml.Header + "<diff>\n<paths>\n"
		badURL = "E195002: PREV, BASE, or COMMITTED revision keywords are invalid for URL"
	)
	hint := "E205000: Try '" + programName() + " help diff' for more information\ngosvn: E205000: "
	for _, tc := range []struct{ args, out, diagnostic string }{
		{"--xml", "", hint + "'--xml' option only valid with '--summarize' option"},
		{"--summarize --diff-cmd tool", "", hint + "'--diff-cmd' not valid with '--summarize' option"},
		{"--summarize --xml --diff-cmd=", open, hint + "'--diff-cmd' not valid with '--summarize' option"},
		{"--summarize --xml --force --git", open, hint + "'--git' not valid with '--summarize' option"},
		{"--summarize --xml --no-diff-deleted --no-diff-added", open, hint + "'--no-diff-added' not valid with '--summarize' option"},
		{"--summarize --xml --new a", open, hint + "'--new' option only valid with '--old' option"},
		{"--old . svn://alice:secret@host/repo", "", hint + "Path 'svn://alice:xxxxx@host/repo' not relative to base URLs"},
		{"--summarize --old . file:///repo", "", hint + "Path 'file:///repo' not relative to base URLs"},
		{"--summarize --old . --new a@bad", "", hint + "Syntax error parsing peg revision 'bad'"},
		{"--summarize --xml -r1:2 a@bad", open, hint + "Syntax error parsing peg revision 'bad'"},
		{"--summarize --xml file:///repo@1", open, "E195002: Not all required revisions are specified"},
		{"--summarize -rBASE file:///repo", "", badURL},
		{"--summarize --xml -r1:PREV file:///repo", open, badURL},
		{"--summarize -r1:2 file:///repo@COMMITTED", "", badURL},
		{"--summarize --xml -r1:2 file:///repo .", open, hint + "'" + programName() + " diff [-r N[:M]] [TARGET[@REV]...]' does not support mixed target types. Try using the --old and --new options or one of the shorthand invocations listed in '" + programName() + " help diff'.\ngosvn: E205000: Error parsing arguments\ngosvn: E200009: Cannot mix repository and working copy targets"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), strings.Fields("diff "+tc.args), nil, &stdout, &stderr)
		want := "gosvn: " + tc.diagnostic + "\n"
		if code != 1 || stdout.String() != tc.out || stderr.String() != want {
			t.Errorf("diff %s: exit %d, stdout %q, stderr %q; want %q and %q", tc.args, code, stdout.String(), stderr.String(), tc.out, want)
		}
	}
}

func TestDiffSummarizePaths(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), ".")
	const name = "a & b#c"
	writeFiles := func(content string) {
		t.Helper()
		for _, file := range []string{name, "--git", "f@1"} {
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeFiles("a\n")
	runCLI(t, "add", "--", name, "--git", "f@1@")
	runCLI(t, "ci", "-mseed")
	writeFiles("new\n")
	u := repo.URL() + "/a%20&%20b%23c"
	withPassword := strings.Replace(u, "file://", "file://alice:secret@", 1)
	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"--", "--git"}, "--git"},
		{[]string{"-x", "invalid", name}, name},
		{[]string{"-r{2100-01-01T00:00:00Z}", name}, name},
		{[]string{"f@1"}, "f@1"},
		{[]string{"--old", "f@1@BASE", "--new", "f@1@"}, "f@1"},
		{[]string{"--old", ".@BASE", "--new", ".", "f@1"}, "f@1"},
		{[]string{"-rBASE", "f@1"}, "f@1"},
		{[]string{withPassword + "@1", name}, strings.Replace(withPassword, ":secret@", ":xxxxx@", 1)},
		{[]string{u + "@1", name}, u},
		{[]string{repo.URL() + "/" + name + "@1", name}, u},
		{[]string{"--old", repo.URL() + "@1", "--new", ".", name}, u},
	} {
		if got := runCLI(t, append([]string{"di", "--summarize"}, tc.args...)...); got != "M       "+tc.path+"\n" {
			t.Errorf("%q: got %q", tc.args, got)
		}
		out := runCLI(t, append([]string{"di", "--summarize", "--xml"}, tc.args...)...)
		var summary diffSummaryXML
		if xml.Unmarshal([]byte(out), &summary) != nil || len(summary.Paths) != 1 || summary.Paths[0].Path != tc.path || summary.Paths[0].Item != "modified" || summary.Paths[0].Props != "none" || summary.Paths[0].Kind != "file" {
			t.Errorf("%q: got %q", tc.args, out)
		}
	}
	if got := runCLI(t, "diff", "--summarize", "--old", "f@1@", "--new", "f@1@"); got != "" {
		t.Errorf("identical working targets: %q", got)
	}
	if got := runCLI(t, "diff", "--summarize", "-r{2100-01-01T00:00:00Z}:0", u); got != "D       "+u+"\n" {
		t.Errorf("dated range: %q", got)
	}
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"diff", "--summarize", "--xml", name, "missing"}, nil, &stdout, &stderr)
	want := xml.Header + "<diff>\n<paths>\n<path\n   kind=\"file\"\n   item=\"modified\"\n   props=\"none\">a &amp; b#c</path>\n"
	if code != 1 || stdout.String() != want || !strings.Contains(stderr.String(), "E155010:") {
		t.Errorf("partial XML: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestDiffSummarizeURLRelativeWC(t *testing.T) {
	f := newMergeFixture(t, map[string]string{"deleted": "base\n", "modified": "base\n"})
	f.write("wc/trunk/modified", "changed\n")
	f.write("wc/trunk/new & name", "added\n")
	runCLI(t, "add", "wc/trunk/new & name")
	runCLI(t, "rm", "wc/trunk/deleted")

	root := f.u + "/trunk"
	f.check("D       "+root+"/deleted\nM       "+root+"/modified\nA       "+root+"/new%20&%20name\n", "diff", "--summarize", root+"@3", "wc/trunk")
	out := runCLI(t, "diff", "--summarize", "--xml", root+"@3", "wc/trunk")
	var summary diffSummaryXML
	if err := xml.Unmarshal([]byte(out), &summary); err != nil || len(summary.Paths) != 3 {
		t.Fatalf("XML summary: %v: %s", err, out)
	}
	for i, want := range []struct{ name, item string }{
		{"deleted", "deleted"}, {"modified", "modified"}, {"new%20&%20name", "added"},
	} {
		p := summary.Paths[i]
		if p.Path != root+"/"+want.name || p.Kind != "file" || p.Props != "none" || p.Item != want.item {
			t.Errorf("path %d: %+v", i, p)
		}
	}
}

func seedDiffSummaryRepo(t *testing.T, name string) (*repos.Repository, string) {
	t.Helper()
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	id, err := repo.UUID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seed := t.TempDir()
	for _, file := range []string{name, "modified"} {
		if err := os.WriteFile(filepath.Join(seed, file), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "import", "-mseed", seed, repo.URL()+"/trunk")
	return repo, id
}

// svn 1.15.0 rejects a foreign WC before reporting any paths, even for XML.
func TestDiffSummarizeForeignWC(t *testing.T) {
	t.Chdir(t.TempDir())
	foreign, oldID := seedDiffSummaryRepo(t, "deleted")
	working, localID := seedDiffSummaryRepo(t, "added")
	old, local := foreign.URL(), working.URL()
	if err := os.CopyFS(working.Path()+"-copy", os.DirFS(working.Path())); err != nil {
		t.Fatal(err)
	}
	runCLI(t, "co", local, "wc")
	alias := local + "-copy"
	mismatch := "E170009: Repository UUID '" + oldID + "' doesn't match expected UUID '" + localID + "'"
	differentRoot := "E170000: '" + local + "' isn't in the same repository as '" + alias + "'"
	for _, tc := range []struct {
		args       []string
		diagnostic string
	}{
		{[]string{old + "/trunk@1", "wc/trunk"}, mismatch},
		{[]string{old, "wc@BASE"}, mismatch},
		{[]string{old, "wc@1"}, "E170000: '" + old + "' isn't in the same repository as '" + local + "'"},
		{[]string{alias + "/trunk", "wc/trunk"}, differentRoot},
		{[]string{"--old", "wc/trunk", "--new", old + "/trunk"}, mismatch},
		{[]string{"--old", "wc/trunk", "--new", alias + "/trunk"}, differentRoot},
	} {
		for _, open := range []string{"", xml.Header + "<diff>\n<paths>\n"} {
			args := []string{"diff", "--summarize"}
			if open != "" {
				args = append(args, "--xml")
			}
			args = append(args, tc.args...)
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), args, nil, &stdout, &stderr)
			if code != 1 || stdout.String() != open || stderr.String() != "gosvn: "+tc.diagnostic+"\n" {
				t.Errorf("%q: exit %d, stdout %q, stderr %q; want %q", args, code, stdout.String(), stderr.String(), tc.diagnostic)
			}
		}
	}
}
