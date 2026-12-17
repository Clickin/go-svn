package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

type failingDiffWriter struct {
	remaining int
	failed    bool
	retried   bool
}

func (w *failingDiffWriter) Write(p []byte) (int, error) {
	if w.failed {
		w.retried = true
		return 0, io.ErrClosedPipe
	}
	if len(p) > w.remaining {
		w.failed = true
		return w.remaining, io.ErrUnexpectedEOF
	}
	w.remaining -= len(p)
	return len(p), nil
}

// Apache tests/cmdline/patch_tests.py:5782-5810.
func TestBinaryPatch(t *testing.T) {
	old := []byte("This is the file 'iota'.\n")
	next := append(bytes.Clone(old), []byte("\x00\x82\x83\x84\x85\x86\x87nsomething\nelse\xff")...)
	var out bytes.Buffer
	if err := writeBinaryPatch(context.Background(), &out, old, next); err != nil {
		t.Fatal(err)
	}
	const want = "GIT binary patch\nliteral 48\nzc$^E#$ShU>qLPeMg|y6^R0Z|S{E|d<JuZf(=9bpB_PpZ!+|-hc%)E52)STkf{{Wp*\nB5)uFa\n\nliteral 25\nec$^E#$ShU>qLPeMg|y6^R0Z|S{E|d<JuU!m{s;*G\n"
	if out.String() != want {
		t.Fatalf("%q", out.String())
	}
	for i := range len(want) {
		w := &failingDiffWriter{remaining: i}
		if err := writeBinaryPatch(context.Background(), w, old, next); !errors.Is(err, io.ErrUnexpectedEOF) || w.retried {
			t.Fatalf("offset %d: %v", i, err)
		}
	}
}

func TestEmptyPropertyMembership(t *testing.T) {
	if equalProps(svn.Props{"a": {}}, svn.Props{"b": {}}) {
		t.Fatal("different empty properties considered equal")
	}
}

func TestDiffWriteError(t *testing.T) {
	right := map[string]diffNode{
		"a": {kind: svn.NodeFile, content: []byte("line\n")},
		"b": {kind: svn.NodeFile, content: []byte{0, 1}, properties: svn.Props{"svn:mime-type": []byte("application/octet-stream")}},
	}
	var patch bytes.Buffer
	if err := emitDiff(context.Background(), &patch, nil, right, 0, 1, DiffOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"Index:", "@@", "Cannot display", "Property changes", "Added:", "##"} {
		offset := strings.Index(patch.String(), section)
		if offset < 0 {
			t.Fatalf("missing %s", section)
		}
		w := &failingDiffWriter{remaining: offset + 1}
		if err := emitDiff(context.Background(), w, nil, right, 0, 1, DiffOptions{}, nil); !errors.Is(err, io.ErrUnexpectedEOF) || w.retried {
			t.Errorf("%s: got %v, retried=%v, want first write error", section, err, w.retried)
		}
	}
}

func TestEmitDiffLabelsAbsentSidesAsNonexistent(t *testing.T) {
	left := map[string]diffNode{
		"deleted": {kind: svn.NodeFile, content: []byte("old\n")},
	}
	right := map[string]diffNode{
		"added": {kind: svn.NodeFile, content: []byte("new\n")},
	}
	var output bytes.Buffer
	if err := emitDiff(context.Background(), &output, left, right, 1, 2, DiffOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"--- added\t(nonexistent)\n+++ added\t(revision 2)\n",
		"--- deleted\t(revision 1)\n+++ deleted\t(nonexistent)\n",
	} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("diff does not contain %q:\n%s", expected, output.String())
		}
	}
}

func TestEmitGitDiffAndPatchCompatible(t *testing.T) {
	right := map[string]diffNode{
		"script": {
			kind: svn.NodeFile, content: []byte("echo ok\n"), repositoryPath: "trunk/script",
			properties: svn.Props{"svn:executable": []byte("*")},
		},
	}
	var output bytes.Buffer
	if err := emitDiff(context.Background(), &output, nil, right, 1, svn.InvalidRevnum, DiffOptions{Git: true}, nil); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"diff --git a/trunk/script b/trunk/script\n",
		"new file mode 100755\n",
		"--- a/trunk/script\t(nonexistent)\n+++ b/trunk/script\t(working copy)\n",
	} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("git diff does not contain %q:\n%s", expected, output.String())
		}
	}

	left := map[string]diffNode{".": {kind: svn.NodeDir}}
	right = map[string]diffNode{".": {kind: svn.NodeDir, properties: svn.Props{"custom:p": []byte("value")}}}
	output.Reset()
	if err := emitDiff(context.Background(), &output, left, right, 1, 2, DiffOptions{PatchCompatible: true}, nil); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("patch-compatible property output=%q", output.String())
	}
}
