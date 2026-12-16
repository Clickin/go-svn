package fsfs

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/svn"
)

// Like libsvn_fs_fs/cached_data.c: get_contents, pull one window per
// delta level. Do not materialize each predecessor as a full temporary file.
type baseStream struct {
	ctx           context.Context
	header        representationHeader
	windows       delta.WindowReader
	parent        *baseStream
	view, pending []byte
	offset        int64
	done          bool
}

func (fs *FS) openBase(ctx context.Context, rep *Representation) (*baseStream, error) {
	if rep == nil {
		return nil, nil
	}
	h, err := fs.readRepresentation(rep)
	if err != nil {
		return nil, err
	}
	return fs.openStream(ctx, h)
}

func (fs *FS) openStream(ctx context.Context, h representationHeader) (*baseStream, error) {
	var top, last *baseStream
	var err error
	for depth := 0; ; depth++ {
		if depth >= maxRepresentationDepth {
			h.close()
			top.close()
			return nil, fmt.Errorf("%w: excessive delta depth", svn.ErrFSCorrupt)
		}
		r := &baseStream{ctx: ctx, header: h}
		if last == nil {
			top = r
		} else {
			last.parent = r
		}
		last = r
		if !h.plain {
			r.windows, err = delta.NewDecoder(h.data)
			if err != nil {
				top.close()
				return nil, err
			}
		}
		if h.base == nil {
			break
		}
		h, err = fs.readRepresentation(h.base)
		if err != nil {
			top.close()
			return nil, err
		}
	}
	return top, nil
}

func (r *baseStream) close() {
	for ; r != nil; r = r.parent {
		r.header.close()
	}
}

func (r *baseStream) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	for len(r.pending) == 0 {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
		if r.header.plain {
			n, err := r.header.data.Read(p)
			if err != io.EOF {
				return n, err
			}
			if n != 0 {
				return n, nil
			}
		} else {
			w, err := r.windows.NextWindow()
			if err == nil {
				if err = r.next(w); err != nil {
					return 0, err
				}
				continue
			}
			if err != io.EOF {
				return 0, err
			}
		}
		if err := r.header.finish(); err != nil {
			return 0, err
		}
		r.done = true
		return 0, io.EOF
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *baseStream) next(w *delta.Window) error {
	if w.SourceLength != 0 {
		if r.parent == nil || w.SourceOffset < r.offset {
			return fmt.Errorf("%w: missing delta source", svn.ErrFSCorrupt)
		}
		// Source views advance monotonically but may overlap.
		skip := w.SourceOffset - r.offset
		if skip > int64(len(r.view)) {
			if _, err := io.CopyN(io.Discard, r.parent, skip-int64(len(r.view))); err != nil {
				return fmt.Errorf("%w: short delta base: %v", svn.ErrFSCorrupt, err)
			}
			r.view = r.view[:0]
		} else {
			r.view = r.view[:copy(r.view, r.view[skip:])]
		}
		r.offset = w.SourceOffset
		if extra := w.SourceLength - len(r.view); extra > 0 {
			n := len(r.view)
			r.view = append(r.view, make([]byte, extra)...)
			if _, err := io.ReadFull(r.parent, r.view[n:]); err != nil {
				return fmt.Errorf("%w: short delta base: %v", svn.ErrFSCorrupt, err)
			}
		}
	}
	if len(w.Ops) == 1 && w.Ops[0].Kind == delta.OpSource {
		op := w.Ops[0]
		r.pending = r.view[op.Offset : op.Offset+op.Length]
		return nil
	}
	var err error
	r.pending, err = delta.ApplyWindow(r.view[:w.SourceLength], *w)
	return err
}

func (t *Transaction) sendDelta(ctx context.Context, base *Representation, target io.Reader, encoder delta.WindowHandler) (svn.Checksum, error) {
	if base == nil {
		return delta.SendStream(nil, target, encoder)
	}
	stream, err := t.filesystem.openBase(ctx, base)
	if err != nil {
		return svn.Checksum{}, err
	}
	defer stream.close()
	md, sha := md5.New(), sha1.New()
	count := &countingWriter{writer: io.MultiWriter(md, sha)}
	source := io.TeeReader(stream, count)
	sum, err := delta.SendStream(source, target, encoder)
	if err != nil {
		return sum, err
	}
	if _, err = io.Copy(io.Discard, source); err != nil {
		return sum, err
	}
	if count.count != base.ExpandedSize || base.MD5 != "" && !strings.EqualFold(base.MD5, hex.EncodeToString(md.Sum(nil))) || base.SHA1 != "" && !strings.EqualFold(base.SHA1, hex.EncodeToString(sha.Sum(nil))) {
		return sum, fmt.Errorf("%w: delta base", svn.ErrChecksumMismatch)
	}
	return sum, nil
}
