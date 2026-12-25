package rasvn

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestGetFileRevsDrainsDeltaAndReadsFinalFailure(t *testing.T) {
	t.Parallel()
	stream := &bufferStream{new(bytes.Buffer)}
	writer := NewWriter(stream)
	for _, item := range []Item{
		response("success", List(), String(nil)),
		List(String([]byte("file")), Number(1), List(), List()),
		String([]byte("SVN\x00")), String([]byte("unread")), String(nil),
		List(String([]byte("file")), Number(2), List(), List()), String(nil),
		Word("done"),
	} {
		if err := writeTestItem(writer, item); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.writeFailure(svn.ErrFSNoSuchRevision); err != nil {
		t.Fatal(err)
	}
	session := &Session{conn: newConnection(stream, nil, "", "", false)}
	var revisions []svn.Revnum
	err := session.GetFileRevs(t.Context(), "file", 1, 2, false, func(_ context.Context, rev ra.FileRevision) error {
		revisions = append(revisions, rev.Revision)
		if (rev.Delta != nil) != (rev.Revision == 1) {
			t.Errorf("unexpected delta presence for r%d", rev.Revision)
		}
		return nil
	})
	if !errors.Is(err, svn.ErrFSNoSuchRevision) || !slices.Equal(revisions, []svn.Revnum{1, 2}) {
		t.Fatalf("GetFileRevs: revisions=%v error=%v", revisions, err)
	}
}

func TestWireItemParsersRejectMalformedFieldKinds(t *testing.T) {
	t.Parallel()
	// Non-string date item inside dirent optional date list.
	if _, err := parseDirent([]Item{Word("file"), Number(4), Word("false"), Number(1), List(Number(9))}, "f"); !errors.Is(err, svn.ErrRASvnMalformedData) {
		t.Fatalf("parseDirent non-string date error = %v", err)
	}
	// Non-list author item and non-string author element inside dirent.
	if _, err := parseDirent([]Item{Word("file"), Number(4), Word("false"), Number(1), List(), Number(9)}, "f"); !errors.Is(err, svn.ErrRASvnMalformedData) {
		t.Fatalf("parseDirent non-list author error = %v", err)
	}
	if _, err := parseDirent([]Item{Word("file"), Number(4), Word("false"), Number(1), List(), List(Number(9))}, "f"); !errors.Is(err, svn.ErrRASvnMalformedData) {
		t.Fatalf("parseDirent non-string author error = %v", err)
	}
	// Non-string property delta value.
	if _, err := parsePropDiffs([]Item{List(String([]byte("k")), List(Number(1)))}); !errors.Is(err, svn.ErrRASvnMalformedData) {
		t.Fatalf("parsePropDiffs non-string value error = %v", err)
	}
	// Non-string copyfrom path in changed-path entry.
	if _, err := parseChangedPath(List(String([]byte("/a")), Word("A"), List(Number(1), Number(2)))); !errors.Is(err, svn.ErrRASvnMalformedData) {
		t.Fatalf("parseChangedPath non-string copyfrom path error = %v", err)
	}
}

func TestParseTuplePreservesEmptyByteStringAndReparentValidation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Present 0-byte wire string must decode to non-nil []byte{}, whereas omitted ?s is nil.
	var present, omitted []byte
	if err := ParseTuple([]Item{String([]byte{})}, "s?s", &present, &omitted); err != nil {
		t.Fatalf("ParseTuple: %v", err)
	}
	if present == nil || len(present) != 0 || omitted != nil {
		t.Fatalf("present=%#v omitted=%#v, want []byte{} and nil", present, omitted)
	}

	// Reparent rejects embedded credentials (without leaking them) and cross-repo paths.
	wire := &bufferStream{new(bytes.Buffer)}
	sess := &Session{
		conn:          newConnection(wire, nil, "", "", false),
		url:           "svn://example.com/repo/trunk",
		repositoryURL: "svn://example.com/repo",
	}
	credErr := sess.Reparent(ctx, "svn://alice:topsecret@example.com/repo/sub")
	if !errors.Is(credErr, svn.ErrRAIllegalURL) || strings.Contains(credErr.Error(), "topsecret") || wire.Len() != 0 {
		t.Fatalf("Reparent userinfo err = %v, wireBytes = %d", credErr, wire.Len())
	}
	if crossErr := sess.Reparent(ctx, "svn://example.com/other"); !errors.Is(crossErr, svn.ErrRAIllegalURL) || wire.Len() != 0 {
		t.Fatalf("Reparent cross-repo err = %v, wireBytes = %d", crossErr, wire.Len())
	}

	// Duplicate active directory token in DriveEditor fails with ErrRASvnMalformedData.
	inBuf := &bufferStream{new(bytes.Buffer)}
	inWriter := NewWriter(inBuf)
	_ = writeTestItem(inWriter, List(Word("open-root"), List(List(), String([]byte("d0")))))
	_ = writeTestItem(inWriter, List(Word("add-dir"), List(String([]byte("sub")), String([]byte("d0")), String([]byte("d0")), List())))
	_ = writeTestItem(inWriter, List(Word("abort-edit"), List()))
	outBuf := &bufferStream{new(bytes.Buffer)}
	if driveErr := DriveEditor(ctx, NewReader(inBuf), NewWriter(outBuf), delta.Noop(), false); !errors.Is(driveErr, svn.ErrRASvnMalformedData) {
		t.Fatalf("duplicate dir token DriveEditor err = %v, want ErrRASvnMalformedData", driveErr)
	}

	// wireDelta.Window(nil) must close the delta and emit textdelta-end.
	encOut := &bufferStream{new(bytes.Buffer)}
	ed := NewEditor(NewWriter(encOut), 0, nil)
	rootDir, err := ed.OpenRoot(ctx, svn.InvalidRevnum)
	if err != nil {
		t.Fatal(err)
	}
	fe, err := rootDir.AddFile(ctx, "f.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	wh, err := fe.ApplyTextDelta(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = wh.Window(nil); err != nil {
		t.Fatalf("wireDelta.Window(nil): %v", err)
	}
	if !strings.Contains(encOut.String(), "textdelta-end") {
		t.Fatalf("wireDelta.Window(nil) omitted textdelta-end: %q", encOut.String())
	}
}
