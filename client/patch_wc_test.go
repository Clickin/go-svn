package client_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	"github.com/otuschhoff/go-svn/wc"
)

func TestPatchWorkingCopy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := t.TempDir()
	repo, err := repos.Create(ctx, filepath.Join(d, "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	root := filepath.Join(d, "wc")
	if _, err = c.Checkout(ctx, repo.URL(), root, svn.InvalidRevnum, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(d, "change.patch")
	file := filepath.Join(root, "file")
	write := func(s string) {
		t.Helper()
		if writeErr := os.WriteFile(patch, []byte(s), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	check := func(path, want string) {
		t.Helper()
		if data, readErr := os.ReadFile(path); readErr != nil || string(data) != want { //nolint:gosec // the test names the file
			t.Fatalf("%s: %q, %v", path, data, readErr)
		}
	}
	apply := func(options client.PatchOptions) {
		t.Helper()
		if err = c.Patch(ctx, patch, root, options); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".", filepath.ToSlash(root)} {
		write("--- " + name + "\n+++ " + name + "\n@@ -1 +1 @@\n-before\n+after\n")
		var reason string
		apply(client.PatchOptions{Notify: func(n notify.Notify) { reason = n.SkipReason }})
		if reason != "missing" {
			t.Fatalf("patch root %q: skip reason %q", name, reason)
		}
	}
	write("--- file\n+++ file\n@@ -1 +1 @@\n-before\n+after\n")
	apply(client.PatchOptions{Strip: 1})
	dirRejectPath := filepath.Join(root, "dir_conflicts.svnpatch.rej")
	check(dirRejectPath, "--- file\n+++ file\n@@ -1,1 +1,1 @@\n-before\n+after\n")
	if err = os.Remove(dirRejectPath); err != nil {
		t.Fatal(err)
	}
	write("--- mixed\n+++ mixed\n@@ -1 +1 @@\n-before\n+after\n" +
		"Property changes on: mixed\nAdded: mixed\n## -0,0 +1 ##\n+kept\n")
	apply(client.PatchOptions{Strip: 1})
	check(dirRejectPath, "--- mixed\n+++ mixed\n@@ -1,1 +1,1 @@\n-before\n+after\n")
	if got, propErr := c.PropList(ctx, root, client.PropertyOptions{}); propErr != nil || string(got["mixed"]) != "kept\n" {
		t.Fatalf("property after text rejection: %q, %v", got["mixed"], propErr)
	}
	write("--- dir\n+++ dir\nProperty changes on: dir\nAdded: p\n## -0,0 +1 ##\n+value\n")
	apply(client.PatchOptions{Strip: 1})
	if got, propErr := c.PropList(ctx, root, client.PropertyOptions{}); propErr != nil || string(got["p"]) != "value\n" {
		t.Fatalf("directory property: %q, %v", got["p"], propErr)
	}
	write("--- /dev/null\n+++ file\n@@ -0,0 +1 @@\n+before\n")
	if err = c.Patch(ctx, patch, root, client.PatchOptions{Strip: 2}); !errors.Is(err, svn.ErrClientPatchBadStripCount) {
		t.Fatalf("strip: %v", err)
	}
	apply(client.PatchOptions{DryRun: true})
	if _, err = os.Lstat(file); !os.IsNotExist(err) {
		t.Fatalf("dry run created file: %v", err)
	}
	apply(client.PatchOptions{})
	check(file, "before\n")
	write("--- a/file\n+++ b/file\n@@ -1 +1 @@\n-before\n+after\n\nProperty changes on: file\nAdded: p\n## -0,0 +1 ##\n+value\n\\ No newline at end of property\n")
	apply(client.PatchOptions{Strip: 1})
	check(file, "after\n")
	properties, err := c.PropList(ctx, file, client.PropertyOptions{})
	if err != nil || string(properties["p"]) != "value" {
		t.Fatal(properties, err)
	}
	apply(client.PatchOptions{Strip: 1, ReverseDiff: true})
	check(file, "before\n")
	write("--- file\n+++ file\n@@ -1 +1 @@\n-wrong\n+after\n--- /dev/null\n+++ ../outside\n@@ -0,0 +1 @@\n+bad\n--- /dev/null\n+++ .svn/bad\n@@ -0,0 +1 @@\n+bad\n")
	skipped := 0
	apply(client.PatchOptions{Notify: func(n notify.Notify) {
		if n.Action == notify.ActionSkip {
			skipped++
		}
	}})
	if skipped != 2 {
		t.Fatal(skipped)
	}
	check(file, "before\n")
	const reject = "--- file\n+++ file\n@@ -1,1 +1,1 @@\n-wrong\n+after\n"
	check(file+".svnpatch.rej", reject)
	apply(client.PatchOptions{})
	check(file+".2.svnpatch.rej", reject)
	check(file+".svnpatch.rej", reject)
	for _, path := range []string{filepath.Join(d, "outside"), filepath.Join(root, ".svn", "bad")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("unsafe patch target %s: %v", path, err)
		}
	}
}

// Applying a binary delta twice reports the second time as already applied.
func TestPatchBinaryTwice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := t.TempDir()
	repo, err := repos.Create(ctx, filepath.Join(d, "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	root := filepath.Join(d, "wc")
	if _, err = c.Checkout(ctx, repo.URL(), root, svn.InvalidRevnum, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 1024)
	for i := range data {
		data[i] = byte(i)
	}
	file, patch := filepath.Join(root, "x"), filepath.Join(d, "x.patch")
	const diff = "diff --git a/x b/x\nGIT binary patch\ndelta 17\nYcmZqRXye!*#>|$PSDac@GEwXm052y73;+NC\n\ndelta 10\nRcmZqUXyDi&#ynB%6#x+_191QV\n"
	if err = errors.Join(os.WriteFile(file, data, 0o600), os.WriteFile(patch, []byte(diff), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err = c.Add(ctx, file, wc.AddOptions{}); err != nil {
		t.Fatal(err)
	}
	var states []byte
	for range 2 {
		if err = c.Patch(ctx, patch, root, client.PatchOptions{Notify: func(n notify.Notify) { states = append(states, n.ContentState) }}); err != nil {
			t.Fatal(err)
		}
	}
	if string(states) != "UG" {
		t.Fatalf("states %q", states)
	}
}

// Rejects for a file in a deleted directory go to the closest parent on disk.
func TestPatchRejectMissingDirectory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := t.TempDir()
	repo, err := repos.Create(ctx, filepath.Join(d, "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	root := filepath.Join(d, "wc")
	if _, err = c.Checkout(ctx, repo.URL(), root, svn.InvalidRevnum, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	dir, patch := filepath.Join(root, "a", "b"), filepath.Join(d, "x.patch")
	const diff = "--- a/b/f\n+++ a/b/f\n@@ -1 +1 @@\n-old\n+new\n"
	if err = errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "f"), []byte("text\n"), 0o600), os.WriteFile(patch, []byte(diff), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err = c.Add(ctx, filepath.Join(root, "a"), wc.AddOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Commit(ctx, root, wc.CommitOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(d, "saved")
	if err = os.Rename(dir, saved); err != nil {
		t.Fatal(err)
	}
	var reason string
	err = c.Patch(ctx, patch, root, client.PatchOptions{Notify: func(n notify.Notify) {
		if n.Action == notify.ActionSkip {
			reason = n.SkipReason
		}
	}})
	if err != nil || reason != "obstructed" {
		t.Fatalf("missing versioned directory: skip reason %q, error %v", reason, err)
	}
	if err = os.Rename(saved, dir); err != nil {
		t.Fatal(err)
	}
	if err = c.Delete(ctx, dir, wc.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = c.Patch(ctx, patch, root, client.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(filepath.Join(root, "a", "f.svnpatch.rej")); readErr != nil || len(data) == 0 { //nolint:gosec // the test names the file
		t.Fatalf("reject: %q, %v", data, readErr)
	}
}
