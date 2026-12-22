package dav

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/radav/davxml"
	"github.com/otuschhoff/go-svn/svn"
)

// mod_dav_svn/reports/replay.c:435-555. ReplayRange sends one REPORT per revision.
func (q *request) replay(b *bufio.Writer, x *report) error {
	malformed := func(k string) error {
		return davError{400, "The request's '" + k + "' element is malformed; there is a problem with the client."}
	}
	rev := x.rev("revision")
	if q.kind == "rev" || q.kind == "bln" {
		if x.has("revision") {
			return malformed("revision")
		}
		rev = q.rev
	} else if len(x.values["revision"]) > 1 {
		return malformed("revision")
	}
	if !rev.IsValid() {
		return davError{400, "Request was missing the revision argument"}
	}
	low := x.rev("low-water-mark")
	if !low.IsValid() {
		return davError{400, "Request was missing the low-water-mark argument"}
	}
	send := strings.TrimSpace(x.get("send-deltas"))
	if x.has("send-deltas") && send != "0" && send != "1" {
		return malformed("send-deltas")
	}
	base := q.name
	if x.has("include-path") {
		base = strings.TrimPrefix(x.get("include-path"), "/")
		if !valid(base) || strings.HasPrefix(base, "/") {
			return svn.ErrIncorrectParams
		}
	}
	if base != "" {
		if err := q.Reparent(q.ctx, q.URL()+"/"+uri(base)); err != nil {
			return err
		}
	}
	q.rev = rev
	b.WriteString(declaration + `<S:editor-report xmlns:S="` + davxml.SVN + `">`)
	if err := q.Replay(q.ctx, rev, low, send != "0", replayEditor{b, q.diffVersion()}); err != nil {
		return err
	}
	_, err := b.WriteString("</S:editor-report>")
	return err
}

// replay.c:97-364 emits a flat command stream with repository-relative paths.
type replayEditor struct {
	b       *bufio.Writer
	version int
}
type replayFile struct{ replayEditor }

func (e replayEditor) SetTargetRevision(_ context.Context, n svn.Revnum) error {
	_, err := fmt.Fprintf(e.b, `<S:target-revision rev="%d"/>`, n)
	return err
}

func (e replayEditor) OpenRoot(_ context.Context, n svn.Revnum) (delta.DirEditor, error) {
	_, err := fmt.Fprintf(e.b, `<S:open-root rev="%d"/>`, n)
	return e, err
}
func (replayEditor) CloseEdit(context.Context) error { return nil }
func (replayEditor) AbortEdit(context.Context) error { return nil }
func (e replayEditor) open(tag, p string, n svn.Revnum) error {
	_, err := fmt.Fprintf(e.b, `<S:%s name="%s" rev="%d"/>`, tag, escape(p), n)
	return err
}

func (e replayEditor) add(kind, p string, c *delta.CopySource) error {
	fmt.Fprintf(e.b, `<S:add-%s name="%s"`, kind, escape(p))
	if c != nil {
		fmt.Fprintf(e.b, ` copyfrom-path="%s" copyfrom-rev="%d"`, escape(c.Path), c.Rev)
	}
	_, err := e.b.WriteString("/>")
	return err
}

func (e replayEditor) DeleteEntry(_ context.Context, p string, n svn.Revnum) error {
	return e.open("delete-entry", p, n)
}

func (e replayEditor) OpenDirectory(_ context.Context, p string, n svn.Revnum) (delta.DirEditor, error) {
	return e, e.open("open-directory", p, n)
}

func (e replayEditor) AddDirectory(_ context.Context, p string, c *delta.CopySource) (delta.DirEditor, error) {
	return e, e.add("directory", p, c)
}

func (e replayEditor) OpenFile(_ context.Context, p string, n svn.Revnum) (delta.FileEditor, error) {
	return replayFile{e}, e.open("open-file", p, n)
}

func (e replayEditor) AddFile(_ context.Context, p string, c *delta.CopySource) (delta.FileEditor, error) {
	return replayFile{e}, e.add("file", p, c)
}
func (replayEditor) AbsentDirectory(context.Context, string) error { return nil }
func (replayEditor) AbsentFile(context.Context, string) error      { return nil }
func (e replayEditor) prop(kind, k string, v []byte) error {
	fmt.Fprintf(e.b, `<S:change-%s-prop name="%s"`, kind, escape(k))
	if v == nil {
		_, err := e.b.WriteString(` del="true"/>`)
		return err
	}
	e.b.WriteByte('>')
	for len(v) > 0 {
		n := min(len(v), 57) // libsvn_subr/base64.c:39-47: 76 encoded columns.
		e.b.WriteString(base64.StdEncoding.EncodeToString(v[:n]))
		e.b.WriteByte('\n')
		v = v[n:]
	}
	_, err := fmt.Fprintf(e.b, "</S:change-%s-prop>", kind)
	return err
}

func (e replayEditor) ChangeProp(_ context.Context, k string, v []byte) error {
	return e.prop("dir", k, v)
}

func (e replayFile) ChangeProp(_ context.Context, k string, v []byte) error {
	return e.prop("file", k, v)
}

func (e replayFile) checksum(sum *svn.Checksum) {
	if sum != nil {
		fmt.Fprintf(e.b, ` checksum="%s"`, sum.Hex())
	}
}

func (e replayFile) ApplyTextDelta(_ context.Context, sum *svn.Checksum) (delta.WindowHandler, error) {
	e.b.WriteString("<S:apply-textdelta")
	e.checksum(sum)
	e.b.WriteByte('>')
	return textDelta(e.b, e.version, "</S:apply-textdelta>"), nil
}

func (e replayFile) Close(_ context.Context, sum *svn.Checksum) error {
	e.b.WriteString("<S:close-file")
	e.checksum(sum)
	_, err := e.b.WriteString("/>")
	return err
}

func (e replayEditor) Close(context.Context) error {
	_, err := e.b.WriteString("<S:close-directory/>")
	return err
}
