//go:build gosvn_no_modernc

// CI runs only these tests under this tag because other write tests need a registered driver.
package ralocal

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

func repCacheSession(t *testing.T) (*Session, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := repos.Create(t.Context(), dir, repos.CreateOptions{Format: 8})
	hookCheck(t, err)
	hookCheck(t, repo.Close())
	url, err := svnpath.DirentToFileURL(dir)
	hookCheck(t, err)
	s, _, err := ra.Open(t.Context(), url, nil)
	hookCheck(t, err)
	t.Cleanup(func() { hookCheck(t, s.Close()) })
	return s.(*Session), dir
}

func TestRepCacheMissingDefaultDriver(t *testing.T) {
	if slices.Contains(sql.Drivers(), "sqlite") {
		if fakeRepCacheDriverRegistered {
			t.Skip("sqlite already registered by TestRepCacheDefaultNameRoutesFileURL")
		}
		t.Fatal("unexpected sqlite driver registered in gosvn_no_modernc build")
	}
	s, dir := repCacheSession(t)
	if err := hookCommit(t, s, 0, nil); !errors.Is(err, svn.ErrSQLiteError) {
		t.Fatalf("commit error = %v, want svn.ErrSQLiteError", err)
	}
	if rev, err := s.LatestRevision(t.Context()); err != nil || rev != 0 {
		t.Fatalf("LatestRevision = %v, %v; want 0, nil", rev, err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "db", "transactions"))
	hookCheck(t, err)
	if len(entries) != 0 {
		t.Fatalf("transactions left behind: %v", entries)
	}
	if kind, err := s.CheckPath(t.Context(), "", 0); err != nil || kind != svn.NodeDir {
		t.Fatalf("r0 root = %v, %v; want directory, nil", kind, err)
	}
}

type failingRepCacheDriver struct{ dsn string }

var fakeRepCacheDriverRegistered bool

var registerRepCacheDriver = sync.OnceValue(func() *failingRepCacheDriver {
	d := new(failingRepCacheDriver)
	sql.Register("sqlite", d)
	fakeRepCacheDriverRegistered = true
	return d
})

const repCacheFailure = "fake rep-cache open failed"

func (d *failingRepCacheDriver) Open(dsn string) (driver.Conn, error) {
	d.dsn = dsn
	return nil, errors.New(repCacheFailure)
}

func TestRepCacheDefaultNameRoutesFileURL(t *testing.T) {
	d := registerRepCacheDriver()
	d.dsn = ""
	s, _ := repCacheSession(t)
	ctx := t.Context()
	var postCommitError string
	ed, err := s.GetCommitEditor(ctx, nil, nil, true, func(info *ra.CommitInfo) error {
		postCommitError = info.PostCommitError
		return nil
	})
	hookCheck(t, err)
	root, err := ed.OpenRoot(ctx, 0)
	hookCheck(t, err)
	file, err := root.AddFile(ctx, "file", nil)
	hookCheck(t, err)
	handler, err := file.ApplyTextDelta(ctx, nil)
	hookCheck(t, err)
	checksum, err := delta.SendString("", "contents", handler)
	hookCheck(t, err)
	hookCheck(t, file.Close(ctx, &checksum))
	hookCheck(t, root.Close(ctx))
	hookCheck(t, ed.CloseEdit(ctx))

	dsn := filepath.ToSlash(d.dsn)
	if !strings.HasPrefix(dsn, "file:") || !strings.HasSuffix(dsn, "/db/rep-cache.db") {
		t.Errorf("unexpected rep-cache DSN %q", dsn)
	}
	if !strings.Contains(postCommitError, repCacheFailure) {
		t.Errorf("PostCommitError = %q, want %q", postCommitError, repCacheFailure)
	}
	rev, err := s.LatestRevision(ctx)
	if err != nil || rev != 1 {
		t.Fatalf("LatestRevision = %v, %v; want 1, nil", rev, err)
	}
	var contents strings.Builder
	_, _, err = s.GetFile(ctx, "file", 1, &contents, false)
	hookCheck(t, err)
	if contents.String() != "contents" {
		t.Errorf("r1 file = %q, want contents", contents.String())
	}
}
