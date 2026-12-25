package repos

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/svn"
)

type sizingFile struct {
	delta.FileEditor
	total, maximum int
}

func (f *sizingFile) ApplyTextDelta(context.Context, *svn.Checksum) (delta.WindowHandler, error) {
	return delta.WindowHandlerFunc(func(w *delta.Window) error {
		if w != nil {
			f.total += len(w.NewData)
			f.maximum = max(f.maximum, len(w.NewData))
		}
		return nil
	}), nil
}

func TestSendTextDeltaBoundsLargeFiles(t *testing.T) {
	const size = 50 << 20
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
	if err = root.MakeFile(ctx, "/large"); err != nil {
		t.Fatal(err)
	}
	if err = root.ApplyText(ctx, "/large", bytes.NewReader(make([]byte, size))); err != nil {
		t.Fatal(err)
	}
	rev, err := txn.Commit(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := repo.Root(ctx, rev)
	if err != nil {
		t.Fatal(err)
	}
	file := &sizingFile{}
	if err := sendTextDelta(ctx, file, nil, nil, "", target, "/large", true); err != nil {
		t.Fatal(err)
	}
	if file.total != size || file.maximum > delta.MaxWindowSize {
		t.Fatalf("total=%d maximum=%d", file.total, file.maximum)
	}
}

type corruptReportStream struct{}

func (corruptReportStream) NextWindow() (*delta.Window, error) {
	return nil, svn.Wrap(svn.ErrFSCorrupt, "truncated delta", io.EOF)
}

func TestSendReportWindows(t *testing.T) {
	ctx := t.Context()
	stop := errors.New("stop receiving windows")
	handler := delta.WindowHandlerFunc(func(*delta.Window) error { return stop })
	if err := sendReportWindows(ctx, delta.Windows(), handler); err != nil {
		t.Fatalf("empty stream: %v", err)
	}
	if err := sendReportWindows(ctx, delta.Windows(delta.Window{}), handler); err != stop { //nolint:errorlint // The caller must receive the callback's stop sentinel, not a wrapper.
		t.Fatalf("window callback: %v", err)
	}
	if err := sendReportWindows(ctx, corruptReportStream{}, handler); !errors.Is(err, svn.ErrFSCorrupt) || !errors.Is(err, io.EOF) || err.Error() != "truncated delta" {
		t.Fatalf("corrupt EOF: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := sendReportWindows(canceled, delta.Windows(), handler); err != context.Canceled { //nolint:errorlint // Check cancellation identity and precedence over EOF.
		t.Fatalf("canceled stream: %v", err)
	}
}

type nilChecksumRoot struct {
	fs.Root
	md5  *svn.Checksum
	sha1 *svn.Checksum
}

func (r nilChecksumRoot) FileChecksum(_ context.Context, _ string, kind svn.ChecksumKind) (*svn.Checksum, error) {
	if kind == svn.ChecksumMD5 {
		return r.md5, nil
	}
	return r.sha1, nil
}

type nilOpenRootReportEditor struct{}

func (nilOpenRootReportEditor) SetTargetRevision(context.Context, svn.Revnum) error { return nil }
func (nilOpenRootReportEditor) OpenRoot(context.Context, svn.Revnum) (delta.DirEditor, error) {
	return nil, nil
}
func (nilOpenRootReportEditor) CloseEdit(context.Context) error { return nil }
func (nilOpenRootReportEditor) AbortEdit(context.Context) error { return nil }

func TestReportGuardsRevInfoCapAndSpillClose(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Zero-value &Repository{} (nil fs) is rejected cleanly by BeginReport.
	if _, err := (&Repository{}).BeginReport(ctx, 0, "/", "", "", delta.Noop(), false, svn.DepthInfinity, false, false, nil); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("zero-repo BeginReport = %v, want ErrIncorrectParams", err)
	}

	// Nil *Report and nil ctx in SetPath/DeletePath never panic.
	var nilReport *Report
	var nilCtx context.Context
	if err := nilReport.SetPath(nilCtx, "", 0, svn.DepthInfinity, false, ""); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil Report.SetPath = %v, want ErrIncorrectParams", err)
	}

	repo, err := Create(ctx, filepath.Join(t.TempDir(), "repo"), CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	// Report editor returning (nil, nil) from OpenRoot fails cleanly, not panicking.
	rep, err := repo.BeginReport(ctx, 0, "/", "", "", nilOpenRootReportEditor{}, false, svn.DepthInfinity, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = rep.SetPath(nilCtx, "", 0, svn.DepthInfinity, false, ""); err != nil {
		t.Fatalf("SetPath(nil ctx) = %v", err)
	}
	if err = rep.FinishReport(ctx); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("FinishReport nil OpenRoot = %v, want ErrIncorrectParams", err)
	}

	// fileDeltaBase handles nil MD5 / nil SHA-1 checksums without panicking.
	md5Val := svn.Sum(svn.ChecksumMD5, []byte("x"))
	b := &Report{root: nilChecksumRoot{md5: &md5Val, sha1: nil}}
	if _, unchanged, baseErr := b.fileDeltaBase(ctx, nilChecksumRoot{md5: nil}, "/a", "/a", &md5Val); baseErr != nil || unchanged {
		t.Fatalf("nil base MD5 = (unchanged=%v, err=%v), want (false, nil)", unchanged, baseErr)
	}
	if _, unchanged, baseErr := b.fileDeltaBase(ctx, nilChecksumRoot{md5: &md5Val, sha1: nil}, "/a", "/a", &md5Val); baseErr != nil || unchanged {
		t.Fatalf("nil SHA-1 = (unchanged=%v, err=%v), want (false, nil)", unchanged, baseErr)
	}

	// revisionInfo caches rev bytes and caps b.infos at maxReportRevInfoCache.
	capReport := &Report{repo: repo, infos: make(map[svn.Revnum]reportRevInfo, maxReportRevInfoCache)}
	for i := range maxReportRevInfoCache {
		capReport.infos[svn.Revnum(i+1)] = reportRevInfo{rev: []byte("x")}
	}
	info, err := capReport.revisionInfo(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(info.rev) != "0" || len(capReport.infos) != 1 {
		t.Fatalf("revisionInfo(0) = %q, cache len = %d, want \"0\" and 1", info.rev, len(capReport.infos))
	}

	// reportStream.close ignores os.ErrNotExist if the temp file was already removed.
	// Windows forbids unlinking an open handle, so only exercise this on non-Windows.
	if runtime.GOOS != "windows" {
		f, tmpErr := os.CreateTemp(t.TempDir(), reportSpillPattern)
		if tmpErr != nil {
			t.Fatal(tmpErr)
		}
		if rmErr := os.Remove(f.Name()); rmErr != nil {
			_ = f.Close()
			t.Fatal(rmErr)
		}
		s := &reportStream{file: f}
		if closeErr := s.close(); closeErr != nil {
			t.Fatalf("reportStream.close on already-removed file = %v, want nil", closeErr)
		}
	}
}

func TestReporterConformityNilCtxAndZeroAllocPrefix(t *testing.T) {
	ctx := t.Context()
	repo, err := Create(ctx, filepath.Join(t.TempDir(), "repo"), CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	// BeginReport rejects invalid target revision upfront.
	if _, err = repo.BeginReport(ctx, svn.InvalidRevnum, "/", "", "", delta.Noop(), false, svn.DepthInfinity, false, false, nil); !errors.Is(err, svn.ErrFSNoSuchRevision) {
		t.Fatalf("BeginReport(InvalidRevnum) = %v, want ErrFSNoSuchRevision", err)
	}

	// BeginReport and FinishReport tolerate nil ctx cleanly.
	var nilCtx context.Context
	rep, err := repo.BeginReport(nilCtx, 0, "/", "", "", delta.Noop(), false, svn.DepthInfinity, false, false, nil)
	if err != nil {
		t.Fatalf("BeginReport(nil ctx) = %v", err)
	}
	// SetPath rejects InvalidRevnum for non-excluded paths, while DepthExclude
	// legitimately allows InvalidRevnum (matching reporter.c:svn_repos_set_path3).
	if err = rep.SetPath(ctx, "sub", svn.InvalidRevnum, svn.DepthInfinity, false, ""); !errors.Is(err, svn.ErrReposBadRevisionReport) {
		t.Fatalf("SetPath(InvalidRevnum, DepthInfinity) = %v, want ErrReposBadRevisionReport", err)
	}
	if err = rep.SetPath(nilCtx, "", 0, svn.DepthInfinity, false, ""); err != nil {
		t.Fatal(err)
	}
	if err = rep.SetPath(ctx, "excluded", svn.InvalidRevnum, svn.DepthExclude, false, ""); err != nil {
		t.Fatalf("SetPath(InvalidRevnum, DepthExclude) = %v, want nil", err)
	}
	if err = rep.FinishReport(nilCtx); err != nil {
		t.Fatalf("FinishReport(nil ctx) = %v", err)
	}

	// FinishReport fails fast on an already-canceled context and releases resources.
	repCanceled, err := repo.BeginReport(ctx, 0, "/", "", "", delta.Noop(), false, svn.DepthInfinity, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err = repCanceled.FinishReport(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("FinishReport(canceled) = %v, want context.Canceled", err)
	}

	// fetchPathInfo handles nil lookahead without panicking.
	empty := &Report{}
	if name, info, fetchErr := empty.fetchPathInfo("a"); name != "" || info != nil || fetchErr != nil {
		t.Fatalf("fetchPathInfo(nil lookahead) = (%q, %v, %v)", name, info, fetchErr)
	}

	// relevant and fetchPathInfo perform 0 heap allocations on nested prefixes.
	probe := &Report{paths: reportStream{lookahead: &pathInfo{name: "dir/sub/file"}}}
	if !probe.relevant("dir") || !probe.relevant("dir/sub") || probe.relevant("dir/su") || probe.relevant("dir/sub/file") {
		t.Fatal("relevant returned unexpected match")
	}
	if name, info, fetchErr := probe.fetchPathInfo("dir"); name != "sub" || info != nil || fetchErr != nil {
		t.Fatalf("fetchPathInfo(dir) = (%q, %v, %v), want (\"sub\", nil, nil)", name, info, fetchErr)
	}
	allocs := testing.AllocsPerRun(50, func() {
		if !probe.relevant("dir") {
			t.Fatal("expected relevant")
		}
		if name, _, _ := probe.fetchPathInfo("dir"); name != "sub" {
			t.Fatalf("got %q", name)
		}
	})
	if allocs != 0 {
		t.Fatalf("relevant+fetchPathInfo allocs/op = %v, want 0", allocs)
	}
}
