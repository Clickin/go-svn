package rasvn

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/svn"
)

func TestEditorDeltaOrdering(t *testing.T) {
	const prefix = "( open-root ( ( ) 1:d ) ) ( add-file ( 1:a 1:d 1:a ( ) ) ) ( add-file ( 1:b 1:d 1:b ( ) ) ) ( apply-textdelta ( 1:a ( ) ) ) "
	for _, cmd := range []string{"close-file ( 1:a ( ) )", "close-edit ( )", "apply-textdelta ( 1:b ( ) )", "finish-replay ( )", "change-file-prop ( 1:b 1:k ( ) )"} {
		r := NewReader(strings.NewReader(prefix + "( " + cmd + " ) ( abort-edit ( ) ) "))
		if err := DriveEditor(t.Context(), r, NewWriter(io.Discard), delta.Noop(), true); !errors.Is(err, svn.ErrRASvnMalformedData) {
			t.Errorf("%s: %v", cmd, err)
		}
	}
}

func TestEditorItemBudget(t *testing.T) {
	wire := "( close-edit ( " + strings.Repeat("1 ", 4096) + ") ) ( abort-edit ( ) ) "
	if err := DriveEditor(t.Context(), NewReader(strings.NewReader(wire)), NewWriter(io.Discard), delta.Noop(), false); err == nil {
		t.Error("accepted large list")
	}
	if err := drainEditor(NewReader(strings.NewReader(wire))); err == nil {
		t.Error("drained large list")
	}
}
