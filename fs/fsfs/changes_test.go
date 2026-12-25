package fsfs

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/svn"
)

func TestParseChangesSpaces(t *testing.T) {
	t.Parallel()
	for prefix, kind := range map[string]svn.NodeKind{
		"add true false":           svn.NodeUnknown,
		"add-dir false true":       svn.NodeDir,
		"add-file true true false": svn.NodeFile,
		"add-dir false true true":  svn.NodeDir,
	} {
		const name, source = "/ leading /two  spaces ", "/source file  "
		changes, err := parseChanges([]byte("0.0.r3/2 " + prefix + " " + name + "\n2 " + source + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		c := changes[name]
		if c.Path != name || c.NodeKind != kind || c.CopyFromRev != 2 || c.CopyFromPath != source {
			t.Errorf("%s: %+v", prefix, changes)
		}
	}
}

func TestFSFSSlice2HardeningAndConformity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// NUL bytes in canonicalAbsolutePath are rejected across noderev and changes.
	if canonicalAbsolutePath("/a\x00b") {
		t.Fatal("canonicalAbsolutePath accepted NUL byte")
	}
	if _, err := parseChanges([]byte("0.0.r1/1 add-file true false /a\x00b\n\n")); !errors.Is(err, svn.ErrFSCorrupt) {
		t.Fatalf("parseChanges NUL path = %v, want ErrFSCorrupt", err)
	}

	// Oversized node-revision line wraps ErrFSCorrupt and preserves bufio.ErrTooLong.
	oversized := bytes.Repeat([]byte("a"), maxNodeRevisionLineBytes)
	var fields nodeRevFields
	if err := fields.parse(oversized); !errors.Is(err, svn.ErrFSCorrupt) || !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("oversized nodeRevFields.parse = %v, want ErrFSCorrupt wrapping bufio.ErrTooLong", err)
	}

	// inflatePackedRevprops rejects trailing bytes after a valid zlib stream and
	// recovers cleanly after a corrupt zlib header without poisoning the pool.
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("payload"))
	_ = zw.Close()
	validZlib := zbuf.Bytes()
	if got, err := inflatePackedRevprops(validZlib, len("payload")); err != nil || string(got) != "payload" {
		t.Fatalf("inflatePackedRevprops(valid) = (%q, %v)", got, err)
	}
	if _, err := inflatePackedRevprops(append(bytes.Clone(validZlib), 0x00), len("payload")); !errors.Is(err, svn.ErrFSPackedRevpropReadFailure) {
		t.Fatalf("inflatePackedRevprops(trailing) = %v, want ErrFSPackedRevpropReadFailure", err)
	}
	if _, err := inflatePackedRevprops([]byte{0xff, 0xff, 0xff}, 4); !errors.Is(err, svn.ErrFSPackedRevpropReadFailure) {
		t.Fatalf("inflatePackedRevprops(corrupt) = %v, want ErrFSPackedRevpropReadFailure", err)
	}
	if got, err := inflatePackedRevprops(validZlib, len("payload")); err != nil || string(got) != "payload" {
		t.Fatalf("inflatePackedRevprops(after corrupt) = (%q, %v)", got, err)
	}

	// Nil *FS and nil ctx guards on RevisionProps and ChangeRevisionProp.
	var nilFS *FS
	var nilCtx context.Context
	if _, err := nilFS.RevisionProps(nilCtx, 0); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil RevisionProps = %v, want ErrIncorrectParams", err)
	}
	if err := nilFS.ChangeRevisionProp(nilCtx, 0, "k", []byte("v"), nil, true); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil ChangeRevisionProp = %v, want ErrIncorrectParams", err)
	}

	dir := filepath.Join(t.TempDir(), "repo")
	f, err := Create(ctx, dir, CreateOptions{Format: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, f)
	if _, err = f.RevisionProps(nilCtx, 0); err != nil {
		t.Fatalf("RevisionProps(nil ctx) = %v", err)
	}
	if err = f.ChangeRevisionProp(nilCtx, 0, "custom:k", []byte("v"), nil, true); err != nil {
		t.Fatalf("ChangeRevisionProp(nil ctx) = %v", err)
	}

	// openStream honors a canceled ctx before opening a chained base representation.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	h := representationHeader{
		plain:  true,
		base:   &Representation{Revision: 0, Item: 0, Length: 0},
		data:   bytes.NewReader(nil),
		close:  func() error { return nil },
		finish: func() error { return nil },
	}
	if _, err = f.openStream(canceled, h); !errors.Is(err, context.Canceled) {
		t.Fatalf("openStream(canceled) = %v, want context.Canceled", err)
	}
}
