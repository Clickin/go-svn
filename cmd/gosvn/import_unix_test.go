//go:build linux || darwin

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestImportForceSkipsFIFO(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	if err = syscall.Mkfifo("pipe", 0o600); err != nil {
		t.Fatal(err)
	}
	for _, quiet := range []bool{false, true} {
		args := []string{"import", "--force", "-mx", ".", repo.URL()}
		want := "Skipped 'pipe'\n"
		if quiet {
			args = append(args, "-q")
			want = ""
		}
		if got := runCLI(t, args...); got != want {
			t.Errorf("%v: got %q, want %q", args, got, want)
		}
	}
	var diag bytes.Buffer
	if code := run(t.Context(), []string{"import", "--force", "-mx", "pipe", repo.URL() + "/pipe"}, nil, &diag, &diag); code != 1 || !strings.Contains(diag.String(), "E145000") {
		t.Fatalf("direct import: exit %d, %s", code, diag.String())
	}
	if err = os.WriteFile("a", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runCLI(t, "import", "--force", "-mx", ".", repo.URL()); !strings.HasPrefix(got, "Adding         a\nSkipped 'pipe'\n") {
		t.Fatalf("import order: %q", got)
	}

	for _, dir := range []string{"src", "run"} {
		if err = os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, pipe := range []string{"first", "last"} {
		if err = syscall.Mkfifo(filepath.Join("src", pipe), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Rename("a", "src/item"); err != nil {
		t.Fatal(err)
	}
	t.Chdir("run")
	src, err := filepath.Abs("../src")
	if err != nil {
		t.Fatal(err)
	}
	want := "Skipped '" + src + "/first'\nAdding         " + src + "/item\nSkipped '" + src + "/last'\n"
	if got := runCLI(t, "import", "--force", "-mx", "../src", repo.URL()); !strings.HasPrefix(got, want) {
		t.Fatalf("external source: got %q, want prefix %q", got, want)
	}
}
