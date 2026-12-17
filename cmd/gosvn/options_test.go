package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
)

func TestDisplayNotifications(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := command{stdout: &out}
	for _, path := range []string{cwd, filepath.Join(cwd, "a"), cwd + "-other", "https://host/a%20b"} {
		cmd.notify(notify.Notify{Action: notify.ActionUpdateAdd, Path: path})
	}
	cmd.notify(notify.Notify{Action: notify.ActionLocked, Path: cwd, Lock: &svn.Lock{Owner: "alice"}})
	if got, want := out.String(), "A    .\nA    a\nA    "+cwd+"-other\nA    https://host/a%20b\n'.' locked by user 'alice'.\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestDisplayWCPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	repo, err := repos.Create(context.Background(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runCLI(t, "mkdir", repo.URL()+"/dir", "-mseed")
	if got := runCLI(t, "co", repo.URL(), "wc"); !strings.Contains(got, "A    "+filepath.Join("wc", "dir")+"\n") {
		t.Fatal(got)
	}
	t.Chdir("wc")
	if got := runCLI(t, "mkdir", "--", "-new"); got != "A         -new\n" {
		t.Fatal(got)
	}
	if got := runCLI(t, "st"); !strings.Contains(got, "A       -new\n") {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", ".", "--xml"); !strings.Contains(got, `<entry path="-new">`) {
		t.Fatal(got)
	}
}

func TestCommitNotifications(t *testing.T) {
	t.Chdir(t.TempDir())
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runCLI(t, "co", repo.URL(), "wc")
	t.Chdir("wc")
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(name, []byte("text"), 0644); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "add", name)
	}
	if got := runCLI(t, "ci", "-madd"); got != "Adding         a\nAdding         b\nTransmitting file data ..done\nCommitting transaction...\nCommitted revision 1.\n" {
		t.Fatal(got)
	}
	runCLI(t, "co", repo.URL(), "../stale")
	if err := os.WriteFile("a", []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	runCLI(t, "rm", "b")
	if got := runCLI(t, "ci", "-mchange", "a", "b"); got != "Sending        a\nDeleting       b\nTransmitting file data .done\nCommitting transaction...\nCommitted revision 2.\n" {
		t.Fatal(got)
	}
	file := filepath.Join("..", "stale", "a")
	if got := runCLI(t, "st", "-u", file); got != "        *        1   "+file+"\nStatus against revision:      2\n" {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "-u", "--xml", "../stale"); !strings.Contains(got, `<repos-status item="deleted" props="none">`) || !strings.Contains(got, `<repos-status item="modified" props="none">`) {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "-u", "--xml", filepath.Join("..", "stale", "b")); !strings.Contains(got, `<repos-status item="deleted" props="none">`) {
		t.Fatal(got)
	}
	runCLI(t, "up", "../stale")
	runCLI(t, "ps", "key", "value", "a")
	if got := runCLI(t, "ci", "-mprops"); got != "Sending        a\nCommitting transaction...\nCommitted revision 3.\n" {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "-uv", "--xml", file); !strings.Contains(got, `<repos-status item="none" props="modified">`) {
		t.Fatal(got)
	}
}

func TestRemoteStatus(t *testing.T) {
	t.Chdir(t.TempDir())
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runCLI(t, "mkdir", repo.URL()+"/dir", "-mseed")
	runCLI(t, "co", repo.URL(), "wc")
	runCLI(t, "mkdir", repo.URL()+"/dir/sub", "-madd")
	t.Chdir("wc")
	if got := runCLI(t, "st", "-u"); !strings.Contains(got, "        *        1   dir\n") || !strings.Contains(got, "        *            "+filepath.Join("dir", "sub")+"\n") || !strings.HasSuffix(got, "Status against revision:      2\n") {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "-uq"); strings.Contains(got, "sub") || !strings.Contains(got, "*") {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "-uvq", "-r1"); strings.Contains(got, "*") || !strings.Contains(got, "Status against revision:      1") {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "-u", "--xml", filepath.Join("dir", "sub")); !strings.Contains(got, `<wc-status item="none" props="none"`) || !strings.Contains(got, `<repos-status item="added" props="none">`) {
		t.Fatal(got)
	}
	if got := runCLI(t, "st", "--show-updates", "--xml", "dir"); !strings.Contains(got, `<repos-status item="added" props="none">`) || !strings.Contains(got, `<against revision="2">`) {
		t.Fatal(got)
	}
}

func TestInterleavedOptions(t *testing.T) {
	repo, err := repos.Create(context.Background(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i, args := range [][]string{
		{"mkdir", repo.URL() + "/one", "-m", ""},
		{"-mmsg", "mkdir", repo.URL() + "/two"},
		{"mkdir", "-m", "--username", repo.URL() + "/three"},
	} {
		if got := runCLI(t, args...); !strings.HasPrefix(got, "Committing transaction...\nCommitted revision ") {
			t.Fatalf("mkdir %d: %q", i, got)
		}
	}
	if got := runCLI(t, "log", repo.URL(), "-qvr3"); !strings.Contains(got, "r3 |") {
		t.Fatal(got)
	}
	if got := runCLI(t, "ls", repo.URL(), "-r1"); got != "one/\n" {
		t.Fatal(got)
	}
}

func TestQuiet(t *testing.T) {
	t.Chdir(t.TempDir())
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"co", "-q", repo.URL(), "wc"}, {"mkdir", "wc/sub", "--quiet"},
		{"ps", "key", "value", "wc/sub", "-q"}, {"ci", "wc", "-msecret", "--quiet"}, {"up", "wc", "-q"},
	} {
		if out := runCLI(t, args...); out != "" {
			t.Errorf("%v: %q", args, out)
		}
	}
	if out := runCLI(t, "pl", "-q", "wc/sub"); out != "  key\n" {
		t.Fatal(out)
	}
	if out := runCLI(t, "log", "-q", "--xml", repo.URL()); strings.Contains(out, "<msg>") || !strings.Contains(out, "<logentry") {
		t.Fatal(out)
	}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"add", "-q", "wc/missing"}, nil, &stdout, &stderr); code == 0 || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("quiet failure: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if _, _, err := parseGlobalOptions([]string{"info", "-q"}); err == nil {
		t.Fatal("info accepted -q")
	}
}

func TestOptionBoundaries(t *testing.T) {
	options, args, err := parseGlobalOptions([]string{"add", "--", "--username", "-rPREV"})
	if err != nil || options.username != "" || strings.Join(args, " ") != "add -- --username -rPREV" {
		t.Errorf("%v %v %v", options, args, err)
	}
	_, args, err = parseGlobalOptions([]string{"cat", "a", "-rPREV", "b"})
	if err != nil || strings.Join(args, " ") != "cat --revision=PREV -- a b" {
		t.Errorf("%v %v", args, err)
	}
	var out, stderr bytes.Buffer
	code := run(context.Background(), []string{"st", ".", "-mmsg"}, nil, &out, &stderr)
	if code != 1 || stderr.String() != "Subcommand 'status' doesn't accept option '-m [--message] ARG'\nType 'svn help status' for usage.\n" {
		t.Errorf("%d %q", code, stderr.String())
	}
}
