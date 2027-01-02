package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// The messages are those of svn 1.15.0 with a file:// URL.
func TestLockErrors(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	u := repo.URL()
	t.Chdir(t.TempDir())
	runCLI(t, "mkdir", "-mx", u+"/d")
	runCLI(t, "co", u, "wc")
	for _, name := range []string{"wc/a", "wc/b"} {
		if err = os.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "add", "wc/a", "wc/b")
	runCLI(t, "ci", "-mx", "wc")
	runCLI(t, "up", "wc")
	runCLI(t, "co", u, "stale")
	runCLI(t, "lock", "--username", "one", "wc/a")
	runCLI(t, "lock", "--username", "one", "stale/b")
	runCLI(t, "cp", "wc/a", "wc/copy")
	runCLI(t, "unlock", "--force", u+"/b")
	copied, err := filepath.Abs("wc/copy")
	if err != nil {
		t.Fatal(err)
	}
	uuid, err := repo.UUID(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"lock", "stale/a"}, "warning: W160035: Path '/a' is already locked by user 'one' in filesystem '" + uuid + "'"},
		{[]string{"lock", u + "/d"}, "warning: W160017: '/d' is not a file in filesystem '" + uuid + "'"},
		{[]string{"lock", u + "/none"}, "warning: W160013: Path '/none' doesn't exist in HEAD revision"},
		{[]string{"unlock", "stale/b"}, "warning: W160040: No lock on path '/b' in filesystem '" + uuid + "'"},
		{[]string{"unlock", "--username", "two", u + "/a"}, "warning: W160039: User 'two' is trying to use a lock owned by 'one' in filesystem '" + uuid + "'"},
		{[]string{"unlock", "--force", "wc/copy"}, "E155010: The node '" + copied + "' was not found."},
		{[]string{"lock", "--force", "wc/copy"}, "E155010: The node '" + copied + "' was not found."},
		{[]string{"unlock", "wc/d"}, "is not a file"},
		{[]string{"unlock", u + "/b"}, "E195013: 'b' is not locked"},
		{[]string{"unlock", u + "/none"}, "E195013: 'none' is not locked"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), append([]string{"--non-interactive"}, tt.args...), strings.NewReader(""), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("%q: exit %d, %s\nwant: %s", tt.args, code, stderr.String(), tt.want)
		}
	}
	if got := runCLI(t, "info", u+"/a"); !strings.Contains(got, "Lock Owner: one") {
		t.Errorf("a command for the copy changed the lock of the source:\n%s", got)
	}
}

func TestMultipleLockTargets(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	u := repo.URL()
	t.Chdir(t.TempDir())
	runCLI(t, "co", u, ".")
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runCLI(t, "add", "a", "b")
	runCLI(t, "ci", "-mx", ".")
	for _, pair := range [][]string{
		{"a", "./a"},
		{u + "/a", "^/a"},
		{u + "/a", u + "/./a"},
		{u + "/a", u + "/%61"},
		{u + "/%2e/a", u + "/a"},
	} {
		for _, verb := range []string{"lock", "unlock"} {
			if got := runCLI(t, verb, pair[0], pair[1]); strings.Count(got, "\n") != 1 {
				t.Errorf("%s %v: %q", verb, pair, got)
			}
		}
	}

	fail := func(want string, args ...string) {
		t.Helper()
		var out, diag bytes.Buffer
		code := run(t.Context(), append([]string{"--non-interactive"}, args...), strings.NewReader(""), &out, &diag)
		if code != 1 || out.Len() != 0 || !strings.Contains(diag.String(), want) {
			t.Errorf("%v: exit %d stdout %q stderr %q, want %q", args, code, out.String(), diag.String(), want)
		}
	}
	for _, verb := range []string{"lock", "unlock"} {
		fail("E205000: Try '"+programName()+" help "+verb+"' for more information\ngosvn: E205000: Error parsing arguments\ngosvn: E200009: Cannot mix repository and working copy targets", verb, "a", u+"/b")
		fail("E155010:", verb, "a", "missing")
		fail("E155008:", verb, "a", ".")
		if verb == "lock" {
			runCLI(t, "lock", "a")
		}
	}
	fail("E200007: No common parent found", "lock", u+"/a", "https://example.invalid/b")
	fail("E195013:", "unlock", "a", "b")
	fail("E195013:", "unlock", u+"/a", u+"/b")
	runCLI(t, "unlock", "a")

	runCLI(t, "lock", u+"/a", u+"/b")
	runCLI(t, "unlock", "--force", "a", "b")
	runCLI(t, "lock", "a", "b", "./a")
	runCLI(t, "unlock", "a", "b")
	other := filepath.Join(t.TempDir(), "other")
	runCLI(t, "co", u, other)
	if got := runCLI(t, "lock", "--force", "a", filepath.Join(other, "a")); strings.Count(got, "\n") != 1 {
		t.Fatalf("duplicate repository file: %q", got)
	}
	// SVN 1.15 checks every working copy's token before unlocking the first file.
	fail("E195013:", "unlock", "a", filepath.Join(other, "a"))
	runCLI(t, "unlock", "a")
}
