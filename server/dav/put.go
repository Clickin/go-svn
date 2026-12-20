package dav

import (
	"crypto/md5"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/radav/davxml"
	"github.com/otuschhoff/go-svn/svn"
)

// repos.c:2935-3025,3047-3086. Stage the fulltext before editing the
// transaction so a truncated request cannot install partial data.
func (q *request) put(p string, kind svn.NodeKind) error {
	if kind == svn.NodeDir {
		q.w.WriteHeader(405)
		return nil
	}
	diff := q.r.Header.Get("Content-Type") == davxml.Svndiff
	base := q.r.Header.Get("X-SVN-Base-Fulltext-MD5")
	var source io.ReadSeeker
	if diff || base != "" {
		f, e := os.CreateTemp("", "dav-source-")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		defer f.Close()
		source = f
		h := md5.New()
		if kind == svn.NodeFile {
			if e = q.tree.FileContents(q.ctx, p, io.MultiWriter(f, h)); e != nil {
				return e
			}
		}
		if e = checkMD5(p, "Base checksum mismatch on", base, fmt.Sprintf("%x", h.Sum(nil))); e != nil {
			return e
		}
	}
	out, e := os.CreateTemp("", "dav-put-")
	if e != nil {
		return e
	}
	defer os.Remove(out.Name())
	defer out.Close()
	var sum string
	if diff {
		windows, e := delta.NewSvndiffReader(q.r.Body)
		if e != nil {
			return e
		}
		digest, e := delta.Apply(source, out, windows, nil)
		if e != nil {
			return e
		}
		sum = digest.Hex()
	} else {
		h := md5.New()
		if _, e = io.Copy(io.MultiWriter(out, h), q.r.Body); e != nil {
			return e
		}
		sum = fmt.Sprintf("%x", h.Sum(nil))
	}
	if _, e = out.Seek(0, 0); e != nil {
		return e
	}
	if kind == svn.NodeNone {
		if e = q.tree.MakeFile(q.ctx, p); e != nil {
			return e
		}
	}
	if e = q.tree.ApplyText(q.ctx, p, out); e != nil {
		return e
	}
	// libsvn_fs_fs/dag.c:1085-1110 verifies the result after finalizing the edit.
	if e = checkMD5(p, "Checksum mismatch for", q.r.Header.Get("X-SVN-Result-Fulltext-MD5"), sum); e != nil {
		return e
	}
	q.w.Header().Set("X-SVN-Result-Fulltext-MD5", sum)
	if kind == svn.NodeNone {
		q.created()
	} else {
		q.w.WriteHeader(204)
	}
	return nil
}
func checkMD5(p, which, want, got string) error {
	if want == "" || strings.EqualFold(want, got) {
		return nil
	}
	if _, e := svn.ParseChecksumHex(svn.ChecksumMD5, want); e != nil {
		return svn.ErrIncorrectParams
	}
	return svn.NewError(svn.ErrChecksumMismatch, fmt.Sprintf("%s '%s':\n   expected:  %s\n     actual:  %s\n", which, p, want, got))
}
