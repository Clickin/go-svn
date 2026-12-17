package client

import (
	"bytes"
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

func TestDiffWriteError(t *testing.T) {
	right := map[string]diffNode{
		"a": {kind: svn.NodeFile, content: []byte("line\n")},
		"b": {kind: svn.NodeFile, content: []byte{0, 1}, properties: svn.Props{"svn:mime-type": []byte("application/octet-stream")}},
	}
	var patch bytes.Buffer
	if err := emitDiff(&patch, nil, right, 0, 1, DiffOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"Index:", "@@", "Cannot display", "Property changes", "Added:", "##"} {
		offset := strings.Index(patch.String(), section)
		if offset < 0 {
			t.Fatalf("missing %s", section)
		}
		w := &failingDiffWriter{remaining: offset + 1}
		if err := emitDiff(w, nil, right, 0, 1, DiffOptions{}, nil); !errors.Is(err, io.ErrUnexpectedEOF) || w.retried {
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
	if err := emitDiff(&output, left, right, 1, 2, DiffOptions{}, nil); err != nil {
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
	if err := emitDiff(&output, nil, right, 1, svn.InvalidRevnum, DiffOptions{Git: true}, nil); err != nil {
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
	if err := emitDiff(&output, left, right, 1, 2, DiffOptions{PatchCompatible: true}, nil); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("patch-compatible property output=%q", output.String())
	}
}
