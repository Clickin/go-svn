package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// The expected output is that of svn 1.15.0.
func TestCopyAndMoveKeepChangelists(t *testing.T) {
	repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	t.Chdir(t.TempDir())
	check := func(want string, args ...string) {
		t.Helper()
		if got := filepath.ToSlash(runCLI(t, args...)); got != want {
			t.Errorf("%q:\n%s\nwant:\n%s", args, got, want)
		}
	}
	runCLI(t, "co", repo.URL(), "w")
	runCLI(t, "mkdir", "w/d", "w/d/s")
	for _, name := range []string{"w/d/g", "w/d/s/f"} {
		if err = os.WriteFile(filepath.FromSlash(name), []byte("a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "add", name)
	}
	runCLI(t, "ci", "-mx", "w")
	runCLI(t, "up", "w")
	runCLI(t, "co", repo.URL(), "v")
	runCLI(t, "changelist", "cl", "w/d/s/f")
	runCLI(t, "cp", "w/d", "v/c")
	check("A  +    v/c\n\n--- Changelist 'cl':\n   +    v/c/s/f\n", "st", "v")
	runCLI(t, "mv", "w/d", "w/m")
	check("D       w/d\n        > moved to w/m\nA  +    w/m\n        > moved from w/d\n\n--- Changelist 'cl':\nD       w/d/s/f\n   +    w/m/s/f\n", "st", "w")
	runCLI(t, "ci", "-mx", "w")
	check("\n--- Changelist 'cl':\n        w/m/s/f\n", "st", "w")

	// Back over the deletion of its own source, with a deleted child.
	runCLI(t, "up", "w")
	runCLI(t, "rm", "w/m/g")
	runCLI(t, "mv", "w/m", "w/n")
	runCLI(t, "mv", "w/n", "w/m")
	check("D       w/m/g\n\n--- Changelist 'cl':\n        w/m/s/f\n", "st", "w")

	// An addition that is gone leaves no changelist to a later one.
	if err = os.WriteFile(filepath.Join("w", "new"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, undo := range [][]string{{"revert", "w/new"}, {"rm", "--keep-local", "w/new"}} {
		runCLI(t, "add", "w/new")
		runCLI(t, "changelist", "cl", "w/new")
		runCLI(t, undo...)
		runCLI(t, "add", "w/new")
		check("A       w/new\n", "st", "w/new")
		runCLI(t, "revert", "w/new")
	}

	// A copy over a deleted directory keeps the link of a file that was moved out of it before.
	runCLI(t, "revert", "-R", "w")
	runCLI(t, "changelist", "--remove", "w/m/s/f")
	runCLI(t, "cp", "w/m", "w/e")
	runCLI(t, "ci", "-mx", "w")
	runCLI(t, "up", "w")
	runCLI(t, "mv", "w/m/g", "w/x")
	runCLI(t, "rm", "w/m", "w/e/g")
	runCLI(t, "cp", "w/e", "w/m")
	runCLI(t, "revert", "w/m/g")
	check("D       w/e/g\nR  +    w/m\n   +    w/m/g\n        > moved to w/x\n?       w/new\nA  +    w/x\n        > moved from w/m/g\n", "st", "w")
}

// TestChangelistSVN115Quirks pins three non-obvious WC-NG changelist behaviors
// verified empirically against Apache Subversion 1.15.0.
func TestChangelistSVN115Quirks(t *testing.T) {
	setup := func(t *testing.T) {
		t.Helper()
		repo, err := repos.Create(t.Context(), filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = repo.Close() })
		t.Chdir(t.TempDir())
		runCLI(t, "co", repo.URL(), "w")
		runCLI(t, "mkdir", "w/d")
		for _, name := range []string{"w/d/f", "w/f"} {
			if err = os.WriteFile(filepath.FromSlash(name), []byte("a\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			runCLI(t, "add", name)
		}
		runCLI(t, "ci", "-mx", "w")
		runCLI(t, "up", "w")
	}
	check := func(t *testing.T, want string, args ...string) {
		t.Helper()
		if got := filepath.ToSlash(runCLI(t, args...)); got != want {
			t.Errorf("%q:\n%s\nwant:\n%s", args, got, want)
		}
	}

	t.Run("deleted_child_changelist_not_copied_or_moved", func(t *testing.T) {
		setup(t)
		runCLI(t, "changelist", "cl", "w/d/f")
		runCLI(t, "rm", "w/d/f")
		runCLI(t, "cp", "w/d", "w/e")
		check(t, "A  +    w/e\nD  +    w/e/f\n\n--- Changelist 'cl':\nD       w/d/f\n", "st", "w")
		runCLI(t, "revert", "w/e/f")
		check(t, "A  +    w/e\n\n--- Changelist 'cl':\nD       w/d/f\n", "st", "w")

		runCLI(t, "revert", "-R", "w/e")
		if err := os.RemoveAll("w/e"); err != nil {
			t.Fatal(err)
		}
		runCLI(t, "mv", "w/d", "w/m")
		check(t, "D       w/d\n        > moved to w/m\nA  +    w/m\n        > moved from w/d\nD  +    w/m/f\n\n--- Changelist 'cl':\nD       w/d/f\n", "st", "w")
		runCLI(t, "revert", "w/m/f")
		check(t, "D       w/d\n        > moved to w/m\nA  +    w/m\n        > moved from w/d\n\n--- Changelist 'cl':\nD       w/d/f\n", "st", "w")
	})

	t.Run("move_back_changelist_depends_on_prop_edit", func(t *testing.T) {
		setup(t)
		runCLI(t, "changelist", "cl", "w/f")
		runCLI(t, "mv", "w/f", "w/g")
		runCLI(t, "changelist", "--remove", "w/g")
		runCLI(t, "mv", "w/g", "w/f")
		check(t, "\n--- Changelist 'cl':\n        w/f\n", "st", "w")

		runCLI(t, "mv", "w/f", "w/g")
		runCLI(t, "changelist", "--remove", "w/g")
		runCLI(t, "ps", "p", "v", "w/g")
		runCLI(t, "mv", "w/g", "w/f")
		check(t, " M      w/f\n", "st", "w")
	})

	t.Run("not_present_base_keeps_changelist", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			undo []string
		}{
			{"rm_force", []string{"rm", "--force", "w/f"}},
			{"revert", []string{"revert", "w/f"}},
			{"mv", []string{"mv", "w/f", "w/g"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				setup(t)
				runCLI(t, "rm", "w/f")
				runCLI(t, "ci", "-mx", "w/f") // leaves a not-present BASE row without updating w
				if err := os.WriteFile(filepath.Join("w", "f"), []byte("new1\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				runCLI(t, "add", "w/f")
				runCLI(t, "changelist", "cl", "w/f")
				runCLI(t, tc.undo...)
				if err := os.WriteFile(filepath.Join("w", "f"), []byte("new2\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				runCLI(t, "add", "w/f")
				check(t, "\n--- Changelist 'cl':\nA       w/f\n", "st", "w/f")
			})
		}
	})
}
