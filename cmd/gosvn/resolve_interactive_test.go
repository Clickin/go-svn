package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

func TestResolveInteractiveTextAndPropertyConflicts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	base := t.TempDir()
	repoPath := filepath.Join(base, "repo")
	repo, err := repos.Create(ctx, repoPath, repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	u := repo.URL()
	if closeErr := repo.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	wc1 := filepath.Join(base, "wc1")
	wc2 := filepath.Join(base, "wc2")
	runCLI(t, "co", u, wc1)
	if writeErr := os.WriteFile(filepath.Join(wc1, "f.txt"), []byte("line1\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	runCLI(t, "add", filepath.Join(wc1, "f.txt"))
	runCLI(t, "ps", "p", "v1", filepath.Join(wc1, "f.txt"))
	runCLI(t, "ci", wc1, "-m", "init")

	runCLI(t, "co", u, wc2)
	// Commit remote edits from wc1.
	if writeErr := os.WriteFile(filepath.Join(wc1, "f.txt"), []byte("theirs\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	runCLI(t, "ps", "p", "theirs-prop", filepath.Join(wc1, "f.txt"))
	runCLI(t, "ci", wc1, "-m", "remote")

	// Make conflicting local edits in wc2 and update with --accept=postpone.
	f2 := filepath.Join(wc2, "f.txt")
	if writeErr := os.WriteFile(f2, []byte("mine\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	runCLI(t, "ps", "p", "mine-prop", f2)
	runCLI(t, "up", "--accept=postpone", wc2)

	// Drive interactive resolve via piped stdin: invalid option -> help -> diff -> mine-full.
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"resolve", "--force-interactive", f2}, strings.NewReader("bogus\ns\ndf\nmf\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("interactive resolve failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), `Unrecognized option "bogus"`) {
		t.Errorf("expected unrecognized option diagnostic, got %q", stderr.String())
	}
	if !strings.Contains(stdout.String(), "(df)   show diff") || !strings.Contains(stdout.String(), "@@") {
		t.Errorf("expected help menu and unified diff in stdout, got %q", stdout.String())
	}
	gotContent, err := os.ReadFile(f2) //nolint:gosec // test fixture path under t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	if string(gotContent) != "mine\n" {
		t.Errorf("resolved content = %q, want %q", gotContent, "mine\n")
	}
	if st := runCLI(t, "st", wc2); !strings.HasPrefix(st, "MM ") {
		t.Errorf("expected MM status after resolving text+prop conflicts, got:\n%s", st)
	}
}

func TestResolveInteractivePostponeAllAndEOF(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	base := t.TempDir()
	repoPath := filepath.Join(base, "repo")
	repo, err := repos.Create(ctx, repoPath, repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	u := repo.URL()
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	wc1 := filepath.Join(base, "wc1")
	wc2 := filepath.Join(base, "wc2")
	runCLI(t, "co", u, wc1)
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(wc1, name), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "add", filepath.Join(wc1, name))
	}
	runCLI(t, "ci", wc1, "-m", "init")
	runCLI(t, "co", u, wc2)
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(wc1, name), []byte("theirs\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wc2, name), []byte("mine\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "ci", wc1, "-m", "remote")
	runCLI(t, "up", "--accept=postpone", wc2)

	// Choosing 'q' postpones both a.txt and b.txt without prompting twice.
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"resolve", "--force-interactive", "-R", wc2}, strings.NewReader("q\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("resolve q failed: code=%d stderr=%q", code, stderr.String())
	}
	if count := strings.Count(stdout.String(), "Conflict discovered"); count != 1 {
		t.Errorf("expected 1 prompt before postpone-all, got %d in %q", count, stdout.String())
	}
	// EOF on stdin also postpones cleanly without error.
	stdout.Reset()
	stderr.Reset()
	code = run(ctx, []string{"resolve", "--force-interactive", filepath.Join(wc2, "a.txt")}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("resolve EOF failed: code=%d stderr=%q", code, stderr.String())
	}
}
