package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/buildinfo"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

func TestVersionFlag(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--version"}, &out); err != nil || out.String() != "gosvnsync, version "+buildinfo.String()+"\n" {
		t.Fatalf("version output = %q, err = %v", out.String(), err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"--version", "-q"}, &out); err != nil || out.String() != buildinfo.String()+"\n" {
		t.Fatalf("quiet version output = %q, err = %v", out.String(), err)
	}
}

func TestRevisions(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		a, b svn.Revnum
	}{{"", 0, -1}, {"HEAD", -1, -1}, {"r2", 2, 2}, {"HEAD:1", -1, 1}, {"4:0", 4, 0}} {
		a, b, err := revisions(tc.arg)
		if err != nil || a != tc.a || b != tc.b {
			t.Errorf("%q: %d:%d, %v", tc.arg, a, b, err)
		}
	}
	for _, bad := range []string{"BASE", "-1", "1:", "1:2:3"} {
		if _, _, err := revisions(bad); err == nil {
			t.Error(bad)
		}
	}
}

func TestCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a shell hook")
	}
	ctx := t.Context()
	var out bytes.Buffer
	repo := func(hook string) string {
		d := filepath.Join(t.TempDir(), "repo")
		if _, err := repos.Create(ctx, d, repos.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "hooks/pre-revprop-change"), []byte("#!/bin/sh\n"+hook+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		url, err := svnpath.DirentToFileURL(d)
		if err != nil {
			t.Fatal(err)
		}
		return url
	}
	src, dst := repo("exit 0"), repo("exit 0")
	blocked := repo(`if [ "$5" = D ]; then echo release-denied >&2; exit 1; fi`)
	if err := run(ctx, []string{"sync", blocked, src, "--config-dir", t.TempDir()}, &out); err == nil || !strings.Contains(err.Error(), "E000022") || !strings.Contains(err.Error(), "release-denied") {
		t.Fatalf("uninitialized mirror and failed lock release: %v", err)
	}
	cfg := t.TempDir()
	call := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := run(ctx, append(args, "--config-dir", cfg), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if !strings.Contains(call("help"), "copy-revprops") {
		t.Fatal(out.String())
	}
	for _, args := range [][]string{{"sync", dst}, {"sync", dst, src}, {"copy-revprops", dst}, {"copy-revprops", dst, src}} {
		err := run(ctx, append(args, "--config-dir", cfg), &out)
		if err == nil || err.Error() != "E000022: Destination repository has not been initialized" {
			t.Errorf("%v: %v", args, err)
		}
	}
	if got := call("init", dst, src, "--source-username", "reader", "--sync-username", "writer", "--non-interactive", "--no-auth-cache"); got != "Copied properties for revision 0.\n" {
		t.Fatal(got)
	}
	if got := call("info", dst); !strings.HasPrefix(got, "Source URL: "+src+"\nSource Repository UUID: ") || !strings.HasSuffix(got, "Last Merged Revision: 0\n") {
		t.Fatal(got)
	}
	if got := call("sync", dst); got != "" {
		t.Fatal(got)
	}
	if got := call("copy-revprops", dst, "-r0:HEAD", "-q"); got != "" {
		t.Fatal(got)
	}
	if got := call("copy-revprops", dst, "0"); got != "Copied properties for revision 0.\n" {
		t.Fatal(got)
	}
}

func TestParseArgsStopsAtDoubleDash(t *testing.T) {
	var o options
	f := o.flags()
	positional, err := parseArgs(f, []string{"sync", "--", "-not-a-flag", "--also-positional"})
	if err != nil {
		t.Fatalf("parseArgs with --: %v", err)
	}
	want := []string{"sync", "-not-a-flag", "--also-positional"}
	if len(positional) != len(want) || positional[0] != want[0] || positional[1] != want[1] || positional[2] != want[2] {
		t.Fatalf("positional = %q, want %q", positional, want)
	}
}
