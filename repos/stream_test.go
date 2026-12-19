package repos

import (
	"bufio"
	"context"
	"crypto/md5"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/internal/fsaccess"
	"github.com/otuschhoff/go-svn/svn"
)

type largeTxnRoot struct{ fs.TxnRoot }

func (largeTxnRoot) FileContents(_ context.Context, _ string, w io.Writer) error {
	block := make([]byte, 64<<10)
	for range 1024 {
		if _, err := w.Write(block); err != nil {
			return err
		}
	}
	return nil
}
func TestCommitChecksumMemory(t *testing.T) {
	root := largeTxnRoot{}
	file := commitFile{editor: &commitEditor{root: root}}
	h := md5.New()
	if err := root.FileContents(t.Context(), "", h); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := file.Close(t.Context(), &svn.Checksum{Kind: svn.ChecksumMD5, Digest: h.Sum(nil)}); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 16<<20 {
		t.Fatalf("allocated %d for 64 MiB", n)
	}
}

type lockObserver struct {
	fs.FS
	t *testing.T
}

func (o lockObserver) Lock(ctx context.Context, p, token, user, comment string, expiry time.Time, steal bool) (*svn.Lock, error) {
	if target, ok := fsaccess.GetLockTarget(ctx); !ok || target.Revision != 1 {
		o.t.Error("FS cannot validate lock target")
	}
	return o.FS.Lock(ctx, p, token, user, comment, expiry, steal)
}
func TestLockTargetAndHiddenDate(t *testing.T) {
	ctx := t.Context()
	repo, err := Create(ctx, filepath.Join(t.TempDir(), "repo"), CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	txn, err := repo.fs.BeginTxn(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	root, err := txn.Root(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.MakeFile(ctx, "/f"); err != nil {
		t.Fatal(err)
	}
	if _, err := txn.Commit(ctx, nil, false); err != nil {
		t.Fatal(err)
	}
	repo.fs = lockObserver{repo.fs, t}
	if err := repo.LockMany(ctx, "", map[string]svn.Revnum{"f": 1}, "alice", "", false, nil); err != nil {
		t.Fatal(err)
	}
	hidden := repo.WithHistoryAuthz(func(context.Context, string) (bool, error) { t.Error("date queried authz"); return false, nil })
	if r, err := hidden.DatedRevision(ctx, time.Now().Add(time.Hour)); err != nil || r != 1 {
		t.Errorf("dated revision %d: %v", r, err)
	}
}

func TestDumpRecordStreamsText(t *testing.T) {
	body := strings.NewReader("Node-path: f\nText-content-length: 1048576\nContent-length: 1048576\n\n" + strings.Repeat("x", 1<<20))
	if _, err := readDumpRecord(bufio.NewReader(body)); err != nil || body.Len() < 512<<10 {
		t.Fatalf("unread=%d err=%v", body.Len(), err)
	}
}

type dumpRoot struct{ fs.Root }

func (dumpRoot) FileLength(context.Context, string) (int64, error) { return 3, nil }
func (dumpRoot) FileChecksum(_ context.Context, _ string, k svn.ChecksumKind) (*svn.Checksum, error) {
	v := svn.Sum(k, []byte("abc"))
	return &v, nil
}
func (dumpRoot) FileContents(_ context.Context, _ string, w io.Writer) error {
	if w != io.Discard {
		return io.ErrShortBuffer
	}
	_, err := io.WriteString(w, "abc")
	return err
}
func TestDumpDirectOutput(t *testing.T) {
	err := (&Repository{}).dumpNode(t.Context(), io.Discard, 1, dumpRoot{}, fs.PathChange{Path: "/f", Kind: fs.ChangeModify, NodeKind: svn.NodeFile, TextModified: true, CopyFromRev: svn.InvalidRevnum}, false)
	if err != nil {
		t.Fatal(err)
	}
}
