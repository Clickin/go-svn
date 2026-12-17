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
