package delta

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/otuschhoff/go-svn/svn"
)

// Trace logs each operation to writer before forwarding it to editor.
// Logging failures do not affect the edit.
func Trace(writer io.Writer, editor Editor) Editor {
	if writer == nil {
		writer = io.Discard
	}
	if editor == nil {
		editor = Noop()
	}
	return &traceEditor{trace: &traceWriter{writer: writer}, editor: editor}
}

type traceWriter struct {
	sync.Mutex
	writer io.Writer
}

func (trace *traceWriter) log(format string, args ...any) {
	trace.Lock()
	defer trace.Unlock()
	_, _ = fmt.Fprintf(trace.writer, format, args...)
}

type traceEditor struct {
	trace  *traceWriter
	editor Editor
}
type traceDir struct {
	trace  *traceWriter
	editor DirEditor
}
type traceFile struct {
	trace  *traceWriter
	editor FileEditor
}
type traceWindows struct {
	trace   *traceWriter
	handler WindowHandler
}

func (wrapper *traceEditor) SetTargetRevision(ctx context.Context, rev svn.Revnum) error {
	wrapper.trace.log("set-target-revision %d\n", rev)
	return wrapper.editor.SetTargetRevision(ctx, rev)
}

func (wrapper *traceEditor) OpenRoot(ctx context.Context, rev svn.Revnum) (DirEditor, error) {
	wrapper.trace.log("open-root %d\n", rev)
	child, err := wrapper.editor.OpenRoot(ctx, rev)
	if err != nil || child == nil {
		return nil, err
	}
	return &traceDir{wrapper.trace, child}, nil
}

func (wrapper *traceEditor) CloseEdit(ctx context.Context) error {
	wrapper.trace.log("close-edit\n")
	return wrapper.editor.CloseEdit(ctx)
}

func (wrapper *traceEditor) AbortEdit(ctx context.Context) error {
	wrapper.trace.log("abort-edit\n")
	return wrapper.editor.AbortEdit(ctx)
}

func (wrapper *traceDir) DeleteEntry(ctx context.Context, path string, rev svn.Revnum) error {
	wrapper.trace.log("delete-entry %s %d\n", path, rev)
	return wrapper.editor.DeleteEntry(ctx, path, rev)
}

func (wrapper *traceDir) AddDirectory(ctx context.Context, path string, source *CopySource) (DirEditor, error) {
	wrapper.trace.log("add-directory %s\n", path)
	child, err := wrapper.editor.AddDirectory(ctx, path, source)
	if err != nil || child == nil {
		return nil, err
	}
	return &traceDir{wrapper.trace, child}, nil
}

func (wrapper *traceDir) OpenDirectory(ctx context.Context, path string, rev svn.Revnum) (DirEditor, error) {
	wrapper.trace.log("open-directory %s %d\n", path, rev)
	child, err := wrapper.editor.OpenDirectory(ctx, path, rev)
	if err != nil || child == nil {
		return nil, err
	}
	return &traceDir{wrapper.trace, child}, nil
}

func (wrapper *traceDir) ChangeProp(ctx context.Context, name string, value []byte) error {
	wrapper.trace.log("change-dir-prop %s %d\n", name, len(value))
	return wrapper.editor.ChangeProp(ctx, name, value)
}

func (wrapper *traceDir) AbsentDirectory(ctx context.Context, path string) error {
	wrapper.trace.log("absent-directory %s\n", path)
	return wrapper.editor.AbsentDirectory(ctx, path)
}

func (wrapper *traceDir) AddFile(ctx context.Context, path string, source *CopySource) (FileEditor, error) {
	wrapper.trace.log("add-file %s\n", path)
	child, err := wrapper.editor.AddFile(ctx, path, source)
	if err != nil || child == nil {
		return nil, err
	}
	return &traceFile{wrapper.trace, child}, nil
}

func (wrapper *traceDir) OpenFile(ctx context.Context, path string, rev svn.Revnum) (FileEditor, error) {
	wrapper.trace.log("open-file %s %d\n", path, rev)
	child, err := wrapper.editor.OpenFile(ctx, path, rev)
	if err != nil || child == nil {
		return nil, err
	}
	return &traceFile{wrapper.trace, child}, nil
}

func (wrapper *traceDir) AbsentFile(ctx context.Context, path string) error {
	wrapper.trace.log("absent-file %s\n", path)
	return wrapper.editor.AbsentFile(ctx, path)
}

func (wrapper *traceDir) Close(ctx context.Context) error {
	wrapper.trace.log("close-directory\n")
	return wrapper.editor.Close(ctx)
}

func (wrapper *traceFile) ApplyTextDelta(ctx context.Context, checksum *svn.Checksum) (WindowHandler, error) {
	wrapper.trace.log("apply-text-delta\n")
	handler, err := wrapper.editor.ApplyTextDelta(ctx, checksum)
	if err != nil || handler == nil {
		return nil, err
	}
	return &traceWindows{wrapper.trace, handler}, nil
}

func (wrapper *traceFile) ChangeProp(ctx context.Context, name string, value []byte) error {
	wrapper.trace.log("change-file-prop %s %d\n", name, len(value))
	return wrapper.editor.ChangeProp(ctx, name, value)
}

func (wrapper *traceFile) Close(ctx context.Context, checksum *svn.Checksum) error {
	wrapper.trace.log("close-file\n")
	return wrapper.editor.Close(ctx, checksum)
}

func (wrapper *traceWindows) Window(window *Window) error {
	if window == nil {
		wrapper.trace.log("window nil\n")
	} else {
		wrapper.trace.log("window %d\n", window.TargetLength)
	}
	return wrapper.handler.Window(window)
}

func (wrapper *traceWindows) Close() error {
	wrapper.trace.log("close-windows\n")
	return wrapper.handler.Close()
}
