package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// As in svn 1.15.0, cp records a copy of an item that is missing on disk, and mv fails.
func TestCopyMissingSource(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	must(err)
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "w")
	runCLI(t, "mkdir", "w/d")
	must(os.WriteFile("w/d/f", []byte("aaa\n"), 0o600))
	runCLI(t, "add", "w/d/f")
	runCLI(t, "ci", "-mx", "w")

	must(os.Remove("w/d/f"))
	before := runCLI(t, "st", "w")
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"mv", "w/d/f", "w/m"}, nil, &stdout, &stderr); code == 0 {
		t.Error("mv of a missing file succeeded")
	}
	if after := runCLI(t, "st", "w"); after != before {
		t.Errorf("status after mv:\n%s\nwas:\n%s", after, before)
	}

	runCLI(t, "cp", "w/d/f", "w/file")
	must(os.RemoveAll("w/d"))
	runCLI(t, "cp", "w/d", "w/dir")
	must(os.WriteFile("w/d", []byte("mine\n"), 0o600))
	runCLI(t, "cp", "w/d/f", "w/below")
	for _, name := range []string{"w/file", "w/dir", "w/below"} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("%s: %v", name, err)
		}
		if out := runCLI(t, "st", "--depth", "empty", name); out != "!       "+filepath.FromSlash(name)+"\n" {
			t.Errorf("status of %s: %q", name, out)
		}
		if out := runCLI(t, "info", "--show-item", "schedule", name); out != "add\n" {
			t.Errorf("schedule of %s: %q", name, out)
		}
	}
	if data, err := os.ReadFile("w/d"); err != nil || string(data) != "mine\n" {
		t.Errorf("w/d: %q, %v", data, err)
	}
}

// svn 1.15.0 copies the pristine instead of a directory obstructing a file, but moves the directory itself.
func TestCopyObstructedFile(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	must(err)
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	trunk := repo.URL() + "/trunk"
	runCLI(t, "mkdir", "-mtrunk", trunk)
	runCLI(t, "co", trunk, "w")
	runCLI(t, "mkdir", "w/d")
	must(os.WriteFile("w/d/f", []byte("base $URL$\n"), 0o600))
	runCLI(t, "add", "w/d/f")
	runCLI(t, "ps", "svn:keywords", "URL", "w/d/f")
	runCLI(t, "ci", "-mx", "w")
	runCLI(t, "ps", "p", "v", "w/d/f")

	check := func(name, want string) {
		t.Helper()
		if data, err := os.ReadFile(filepath.FromSlash(name)); err != nil || string(data) != want {
			t.Errorf("%s: %q, %v; want %q", name, data, err, want)
		}
	}
	must(os.WriteFile("w/d/f", []byte("edited\n"), 0o600))
	runCLI(t, "cp", "w/d/f", "w/edited")
	check("w/edited", "edited\n")
	must(os.Remove("w/d/f"))
	must(os.Mkdir("w/d/f", 0o700))
	must(os.WriteFile("w/d/f/mine", []byte("keep"), 0o600))
	runCLI(t, "cp", "w/d/f", "w/n")
	check("w/n", "base $URL: "+trunk+"/n $\n")
	if out := runCLI(t, "st", "w/n"); out != "A  +    "+filepath.FromSlash("w/n")+"\n" {
		t.Errorf("status: %q", out)
	}
	if out := runCLI(t, "pg", "p", "w/n"); out != "v\n" {
		t.Errorf("property: %q", out)
	}
	runCLI(t, "cp", "w/d", "w/tree")
	check("w/tree/f", "base $URL: "+trunk+"/tree/f $\n")
	runCLI(t, "cp", "--parents", "w/d/f", "w/new/sub/f")
	check("w/new/sub/f", "base $URL: "+trunk+"/new/sub/f $\n")
	runCLI(t, "cp", "w/d/f", "w/tree/another")
	check("w/tree/another", "base $URL: "+trunk+"/tree/another $\n")
	check("w/d/f/mine", "keep")

	// svn renames the whole directory. Our copy-and-delete move would discard nested .svn data.
	must(os.MkdirAll("w/d/f/sub/.svn", 0o700))
	must(os.WriteFile("w/d/f/sub/.svn/data", []byte("admin"), 0o600))
	before := runCLI(t, "st", "w")
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"mv", "w/d/f", "w/moved"}, nil, &stdout, &stderr); code == 0 || !bytes.Contains(stderr.Bytes(), []byte("E155000")) {
		t.Errorf("move with nested administrative data: code=%d, %q", code, stderr.String())
	}
	if _, err := os.Lstat("w/moved"); !os.IsNotExist(err) {
		t.Errorf("destination after rejection: %v", err)
	}
	if after := runCLI(t, "st", "w"); after != before {
		t.Errorf("status after rejected move:\n%s\nwas:\n%s", after, before)
	}
	check("w/d/f/sub/.svn/data", "admin")
	check("w/d/f/mine", "keep")
	must(os.RemoveAll("w/d/f/sub"))
	runCLI(t, "mv", "w/d/f", "w/moved")
	check("w/moved/mine", "keep")

	t.Run("symlink to directory", func(t *testing.T) {
		if err := os.Remove("w/edited"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("d", "w/edited"); err != nil {
			t.Skipf("no symlinks: %v", err)
		}
		runCLI(t, "cp", "w/edited", "w/link")
		if target, err := os.Readlink("w/link"); err != nil || target != "d" {
			t.Errorf("copied link: %q, %v", target, err)
		}
	})
}

// The flags of svn:needs-lock are not set on files that are missing, also in a directory that is only partly missing.
func TestCopyMissingNeedsLock(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	must(err)
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	runCLI(t, "co", repo.URL(), "w")
	runCLI(t, "mkdir", "w/d")
	for _, name := range []string{"w/d/f", "w/d/g"} {
		must(os.WriteFile(name, []byte("aaa\n"), 0o600))
		runCLI(t, "add", name)
		runCLI(t, "ps", "svn:needs-lock", "x", name)
	}
	runCLI(t, "ci", "-mx", "w")

	must(os.Remove("w/d/f"))
	runCLI(t, "cp", "w/d/f", "w/file")
	runCLI(t, "cp", "w/d", "w/copy")
	runCLI(t, "mv", "w/d", "w/moved")
	for _, name := range []string{"w/file", "w/copy/f", "w/moved/f"} {
		if out := runCLI(t, "st", "--depth", "empty", name); out != "!       "+filepath.FromSlash(name)+"\n" {
			t.Errorf("status of %s: %q", name, out)
		}
	}
	if out := runCLI(t, "info", "--show-item", "schedule", "w/d"); out != "delete\n" {
		t.Errorf("schedule of the moved directory: %q", out)
	}
	for _, name := range []string{"w/copy/g", "w/moved/g"} {
		if _, err := os.Stat(name); err != nil {
			t.Error(err)
		}
	}
}
