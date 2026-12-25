package delta

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestCancelStopsDelegation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	child := &countingEditor{}
	editor := Cancel(ctx, child)
	cancel()
	if err := editor.SetTargetRevision(context.Background(), 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	if child.calls != 0 {
		t.Fatalf("delegated %d calls", child.calls)
	}
	if err := editor.AbortEdit(context.Background()); err != nil || child.calls != 1 {
		t.Fatalf("abort error = %v, calls = %d", err, child.calls)
	}
}

func TestTraceCallOrder(t *testing.T) {
	var output bytes.Buffer
	editor := Trace(&output, Noop())
	ctx := context.Background()
	_ = editor.SetTargetRevision(ctx, 2)
	root, _ := editor.OpenRoot(ctx, 1)
	file, _ := root.AddFile(ctx, "a", nil)
	handler, _ := file.ApplyTextDelta(ctx, nil)
	_ = handler.Window(&Window{TargetLength: 3})
	_ = handler.Window(nil)
	_ = handler.Close()
	_ = file.Close(ctx, nil)
	_ = root.Close(ctx)
	_ = editor.CloseEdit(ctx)
	want := strings.Join([]string{"set-target-revision 2", "open-root 1", "add-file a", "apply-text-delta", "window 3", "window nil", "close-windows", "close-file", "close-directory", "close-edit", ""}, "\n")
	if output.String() != want {
		t.Fatalf("trace = %q, want %q", output.String(), want)
	}
}

func TestSendContentsPreservesWindowCallbackError(t *testing.T) {
	stop := errors.New("stop edit")
	for _, stopAt := range []int{1, 2} {
		calls := 0
		callback := WindowHandlerFunc(func(*Window) error {
			calls++
			if calls == stopAt {
				return stop
			}
			return nil
		})
		traced := &traceWindows{trace: &traceWriter{writer: io.Discard}, handler: callback}
		handler := &cancelWindows{ctx: t.Context(), handler: traced}
		_, err := SendContents([]byte("data"), handler)
		if err != stop { //nolint:errorlint // A wrapped error would break callback sentinel identity.
			t.Fatalf("call %d: got %v, want the original callback error", stopAt, err)
		}
		if calls != stopAt {
			t.Fatalf("got %d calls, want %d", calls, stopAt)
		}
	}
}

func TestEditorWrappersPreserveSVNError(t *testing.T) {
	ctx := t.Context()
	editor := Cancel(ctx, Trace(io.Discard, NewTreeBuilder()))
	root, err := editor.OpenRoot(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	file, err := root.AddFile(ctx, "file", nil)
	if err != nil {
		t.Fatal(err)
	}
	wrong := svn.Sum(svn.ChecksumMD5, []byte("wrong"))
	_, err = file.ApplyTextDelta(ctx, &wrong)
	if !errors.Is(err, svn.ErrChecksumMismatch) || err.Error() != "base checksum" {
		t.Fatalf("unexpected base checksum error: %+v", err)
	}
}

type nilDeltaEditor struct{ noopEditor }

func (nilDeltaEditor) OpenRoot(context.Context, svn.Revnum) (DirEditor, error) {
	return nilDeltaDir{}, nil
}

type nilDeltaDir struct{ noopDir }

func (nilDeltaDir) AddFile(context.Context, string, *CopySource) (FileEditor, error) {
	return nilDeltaFile{}, nil
}

type nilDeltaFile struct{ noopFile }

func (nilDeltaFile) ApplyTextDelta(context.Context, *svn.Checksum) (WindowHandler, error) {
	return nil, nil
}

type failingRootEditor struct{ noopEditor }

func (failingRootEditor) OpenRoot(context.Context, svn.Revnum) (DirEditor, error) {
	return nil, svn.ErrFSNotFound
}

func TestEditorWrappersNilHandlerAndPartialOpenCleanup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// Nil constructors fall back cleanly without panicking.
	var nilCtx context.Context
	for _, ed := range []Editor{Cancel(nilCtx, nil), Trace(nil, nil), DepthFilter(nil, svn.DepthInfinity, "")} {
		root, err := ed.OpenRoot(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = root.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// A FileEditor returning (nil, nil) from ApplyTextDelta must stay untyped nil.
	wrapped := Cancel(ctx, Trace(io.Discard, Compose(nilDeltaEditor{}, nilDeltaEditor{})))
	root, err := wrapped.OpenRoot(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	file, err := root.AddFile(ctx, "f", nil)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := file.ApplyTextDelta(ctx, nil)
	if err != nil || handler != nil {
		t.Fatalf("handler = %#v, err = %v; want (nil, nil)", handler, err)
	}
	// Partial OpenRoot failure in Compose aborts already-opened siblings.
	first := &countingEditor{}
	composed := Compose(first, failingRootEditor{})
	if _, openErr := composed.OpenRoot(ctx, 0); !errors.Is(openErr, svn.ErrFSNotFound) {
		t.Fatalf("expected ErrFSNotFound, got %v", openErr)
	}
	// OpenRoot + Close(root) + AbortEdit == 3 calls on first.
	if first.calls != 3 {
		t.Fatalf("first.calls = %d, want 3 (OpenRoot + Close + AbortEdit)", first.calls)
	}
}
