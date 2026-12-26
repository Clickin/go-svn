package wc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/svn"
)

func TestStatusForInfoCopiedConflict(t *testing.T) {
	t.Parallel()
	db := Database{optional: true}
	file := filepath.Join(t.TempDir(), "copy")
	if err := os.WriteFile(file, []byte("base\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := svn.Sum(svn.ChecksumSHA1, []byte("base\n"))
	info := &Info{
		Path: file, RelativePath: "copy", Kind: svn.NodeFile, Presence: PresenceNormal, Schedule: ScheduleAdd, Copied: true, OperationDepth: 1,
		Revision: 2, Checksum: &sum, WorkingProperties: svn.Props{props.EOLStyle: []byte("CRLF")},
		Conflict: &Conflict{Text: true, OldPath: file + ".old", Property: true, PropertyPath: file + ".prej"},
	}
	status, err := db.statusForInfo(t.Context(), info)
	if err != nil || status.NodeStatus != StatusAdded || status.TextStatus != StatusAdded || status.Conflicted || info.Conflict != nil {
		t.Fatalf("after removing markers: %+v, %v", status, err)
	}
	info.Conflict = &Conflict{Property: true}
	status, err = db.statusForInfo(t.Context(), info)
	if err != nil || status.NodeStatus != StatusConflicted || status.TextStatus != StatusNormal || status.PropertyStatus != StatusConflicted || !status.Copied {
		t.Fatalf("property conflict on copy: %+v, %v", status, err)
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	status, err = db.statusForInfo(t.Context(), info)
	if err != nil || status.NodeStatus != StatusMissing || status.TextStatus != StatusMissing || status.PropertyStatus != StatusConflicted || status.Copied || status.Revision.IsValid() {
		t.Fatalf("missing copy: %+v, %v", status, err)
	}
}

func TestStatusHotPathZeroAllocAndNilCallback(t *testing.T) {
	// withinDepth matches accurately across depths with 0 heap allocations.
	if !withinDepth("dir", "dir", svn.DepthEmpty, false) ||
		withinDepth("dir", "dir/a", svn.DepthEmpty, true) ||
		!withinDepth("dir", "dir/a", svn.DepthFiles, true) ||
		withinDepth("dir", "dir/a", svn.DepthFiles, false) ||
		!withinDepth("dir", "dir/a", svn.DepthImmediates, false) ||
		withinDepth("dir", "dir/a/b", svn.DepthImmediates, true) ||
		!withinDepth("dir", "dir/a/b", svn.DepthInfinity, true) ||
		withinDepth("dir", "dir2/a", svn.DepthInfinity, true) ||
		!withinDepth("", "a", svn.DepthFiles, true) {
		t.Fatal("withinDepth returned unexpected result")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		if !withinDepth("dir/sub", "dir/sub/a", svn.DepthFiles, true) {
			t.Fatal("expected match")
		}
	}); allocs != 0 {
		t.Fatalf("withinDepth allocs/op = %v, want 0", allocs)
	}

	// matchesExpectedReposPath matches with 0 heap allocations.
	if !matchesExpectedReposPath("trunk/a/b", "trunk", "a/b") ||
		matchesExpectedReposPath("trunk2/a/b", "trunk", "a/b") ||
		matchesExpectedReposPath("trunk/a/c", "trunk", "a/b") ||
		!matchesExpectedReposPath("a/b", "", "a/b") {
		t.Fatal("matchesExpectedReposPath returned unexpected result")
	}
	if allocs := testing.AllocsPerRun(50, func() {
		if !matchesExpectedReposPath("trunk/a/b", "trunk", "a/b") {
			t.Fatal("expected match")
		}
	}); allocs != 0 {
		t.Fatalf("matchesExpectedReposPath allocs/op = %v, want 0", allocs)
	}

	// statusRelpath returns exact relpath with 0 allocs on POSIX paths.
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	child := filepath.Join(db.RootPath(), "sub", "file.txt")
	if got, err := db.statusRelpath(child); err != nil || got != "sub/file.txt" {
		t.Fatalf("statusRelpath = (%q, %v), want (\"sub/file.txt\", nil)", got, err)
	}
	if filepath.Separator == '/' {
		if allocs := testing.AllocsPerRun(50, func() {
			if got, err := db.statusRelpath(child); err != nil || got != "sub/file.txt" {
				t.Fatalf("got (%q, %v)", got, err)
			}
		}); allocs != 0 {
			t.Fatalf("statusRelpath allocs/op = %v, want 0", allocs)
		}
	}

	// Status with nil callback completes cleanly without panicking.
	if err := db.Status(t.Context(), db.RootPath(), StatusOptions{Verbose: true}, nil); err != nil {
		t.Fatalf("Status(nil callback) = %v", err)
	}
}
