package wc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestFindRootSearch(t *testing.T) {
	t.Parallel()
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	root := db.RootPath()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{file, filepath.Join(file, "child"), filepath.Join(root, "missing", "child")} {
		if got, err := FindRoot(t.Context(), target); err != nil || got != root {
			t.Errorf("FindRoot(%q) = %q, %v; want %q", target, got, err, root)
		}
	}
	_, err := FindRoot(t.Context(), filepath.Join(root, "invalid\x00"))
	// Windows rejects NUL in filepath.Abs, before os.Stat can return a PathError.
	if !errors.Is(err, syscall.EINVAL) || !strings.Contains(err.Error(), "working copy target") {
		t.Fatalf("FindRoot invalid path: %v", err)
	}
}

func TestRelocateRollback(t *testing.T) {
	t.Parallel()
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	ctx := t.Context()
	const destination = "file:///relocated"
	original, originalURL := db.repository, db.repositoryURL
	if _, err := db.sql.ExecContext(ctx, `
		INSERT INTO EXTERNALS (wc_id, local_relpath, parent_relpath, repos_id, presence, kind, def_local_relpath, def_repos_relpath)
			SELECT wc_id, 'ext', '', repos_id, 'normal', 'file', '', 'ext' FROM NODES;
		INSERT INTO LOCK (repos_id, repos_relpath, lock_token) SELECT id, 'trunk', 'token' FROM REPOSITORY;
		CREATE TEMP TRIGGER fail_relocation BEFORE UPDATE ON LOCK BEGIN SELECT RAISE(ABORT, 'locked'); END;`); err != nil {
		t.Fatal(err)
	}
	checkReferences := func(want int64) {
		t.Helper()
		var node, external, lock int64
		if err := db.sql.QueryRowContext(ctx, `SELECT NODES.repos_id, EXTERNALS.repos_id, LOCK.repos_id FROM NODES, EXTERNALS, LOCK`).Scan(&node, &external, &lock); err != nil {
			t.Fatal(err)
		}
		if node != want || external != want || lock != want {
			t.Fatalf("repository IDs = %d, %d, %d; want %d", node, external, lock, want)
		}
	}
	if err := db.Relocate(ctx, destination); errors.Unwrap(err) == nil || !strings.Contains(err.Error(), "relocate repository references") {
		t.Fatalf("Relocate with failing lock update: %v", err)
	}
	if db.sql.Stats().InUse != 0 {
		t.Fatal("failed relocation left the transaction open")
	}
	if db.repository != original || db.repositoryURL != originalURL {
		t.Fatal("failed relocation changed cached metadata")
	}
	checkReferences(original.ID)
	if _, err := db.sql.ExecContext(ctx, `DROP TRIGGER fail_relocation`); err != nil {
		t.Fatal(err)
	}
	if err := db.Relocate(ctx, destination+"/"); err != nil {
		t.Fatal(err)
	}
	if db.RepositoryRoot() != destination || db.repository.ID == original.ID {
		t.Fatalf("relocated repository = %+v", db.repository)
	}
	checkReferences(db.repository.ID)
}

func TestRelocateSentinels(t *testing.T) {
	t.Parallel()
	db := createTestWorkingCopy(t)
	defer testutil.Close(t, db)
	const destination = "file:///other"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := db.Relocate(ctx, destination); !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
		t.Fatalf("canceled relocation: %v", err)
	}
	if _, err := db.sql.ExecContext(t.Context(), `INSERT INTO REPOSITORY(root,uuid) VALUES(?, 'other')`, destination); err != nil {
		t.Fatal(err)
	}
	if err := db.Relocate(t.Context(), destination); !errors.Is(err, svn.ErrRAUUIDMismatch) || errors.Unwrap(err) != nil {
		t.Fatalf("relocation to a different repository: %v", err)
	}
}

type stubHydrateSession struct {
	ra.Session
	closed bool
}

func (s *stubHydrateSession) Close() error {
	s.closed = true
	return nil
}

func TestWCSlice1HardeningAndPooling(t *testing.T) {
	var nilCtx context.Context
	var nilDB *Database

	// Nil *Database and zero-value *WCLock never panic.
	if nilDB.RootPath() != "" || nilDB.RepositoryRoot() != "" || nilDB.RepositoryUUID() != "" {
		t.Fatal("nil Database accessors returned non-empty strings")
	}
	if err := nilDB.Relocate(nilCtx, "file:///x"); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil Relocate = %v", err)
	}
	if _, err := nilDB.Pristine(nilCtx, svn.EmptySHA1); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil Pristine = %v", err)
	}
	if _, err := nilDB.OpenPristine(nilCtx, svn.EmptySHA1); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil OpenPristine = %v", err)
	}
	if _, err := nilDB.AcquireLock(nilCtx, ".", -1); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil AcquireLock = %v", err)
	}
	if err := (&WCLock{}).Release(nilCtx); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("zero WCLock.Release = %v", err)
	}
	if err := nilDB.RecordLock(nilCtx, "/a", &svn.Lock{Token: "t"}); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil RecordLock = %v", err)
	}
	if err := nilDB.RemoveLock(nilCtx, "/a"); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil RemoveLock = %v", err)
	}
	if _, err := nilDB.Enqueue(nilCtx, PostUpgradeWork()); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil Enqueue = %v", err)
	}
	if err := nilDB.RunWorkQueue(nilCtx); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil RunWorkQueue = %v", err)
	}

	// runParallel and withoutCancel tolerate nil ctx and nil fn.
	runParallel(nilCtx, 4, nil)
	ran := 0
	runParallel(nilCtx, 1, func(int) { ran++ })
	if ran != 1 || withoutCancel(nilCtx) == nil {
		t.Fatalf("runParallel ran=%d", ran)
	}

	// Read-only Database rejects Relocate, RecordLock, and RemoveLock with ErrWCNotLocked,
	// and FindRoot / OpenDatabase tolerate nil ctx.
	rw := createTestWorkingCopy(t)
	defer testutil.Close(t, rw)
	if got, err := FindRoot(nilCtx, rw.RootPath()); err != nil || got != rw.RootPath() {
		t.Fatalf("FindRoot(nil ctx) = (%q, %v)", got, err)
	}
	ro, err := Open(nilCtx, rw.RootPath(), Options{Writable: false})
	if err != nil {
		t.Fatalf("Open(nil ctx, ro) = %v", err)
	}
	defer testutil.Close(t, ro)
	if err = ro.Relocate(nilCtx, "file:///other"); !errors.Is(err, svn.ErrWCNotLocked) {
		t.Fatalf("ro Relocate = %v, want ErrWCNotLocked", err)
	}
	if err = ro.RecordLock(nilCtx, "/a", &svn.Lock{Token: "t"}); !errors.Is(err, svn.ErrWCNotLocked) {
		t.Fatalf("ro RecordLock = %v, want ErrWCNotLocked", err)
	}
	if err = ro.RemoveLock(nilCtx, "/a"); !errors.Is(err, svn.ErrWCNotLocked) {
		t.Fatalf("ro RemoveLock = %v, want ErrWCNotLocked", err)
	}

	// releaseHydrateSession caps idle sessions per root at maxIdleHydrateSessions.
	var poolDB Database
	const rootURL = "http://example.test/repo"
	for range maxIdleHydrateSessions {
		poolDB.releaseHydrateSession(rootURL, &stubHydrateSession{}, true)
	}
	extra := &stubHydrateSession{}
	poolDB.releaseHydrateSession(rootURL, extra, true)
	if !extra.closed || len(poolDB.hydrateSessions[rootURL]) != maxIdleHydrateSessions {
		t.Fatalf("extra.closed=%v pooled=%d, want true and %d", extra.closed, len(poolDB.hydrateSessions[rootURL]), maxIdleHydrateSessions)
	}

	// lockCovers matches accurately with 0 heap allocations.
	if !lockCovers("a", -1, "a/b/c") || lockCovers("a", -1, "ab/c") || !lockCovers("a", 1, "a/b") || lockCovers("a", 1, "a/b/c") || !lockCovers("", 1, "a") {
		t.Fatal("lockCovers returned unexpected result")
	}
	allocs := testing.AllocsPerRun(50, func() {
		if !lockCovers("dir/sub", 2, "dir/sub/a/b") {
			t.Fatal("expected cover")
		}
	})
	if allocs != 0 {
		t.Fatalf("lockCovers allocs/op = %v, want 0", allocs)
	}
}
