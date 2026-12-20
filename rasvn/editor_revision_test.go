package rasvn

import (
	"testing"

	"github.com/otuschhoff/go-svn/delta"
)

func TestEditorRevisionOverflow(t *testing.T) {
	bad := Number(1 << 63)
	d := editorDriver{editor: delta.Noop()}
	if _, err := d.dispatch(t.Context(), "target-rev", []Item{bad}); err == nil {
		t.Error("target-rev")
	}
	if _, err := optionalRevisionValue(List(bad)); err == nil {
		t.Error("optional revision")
	}
	if _, err := parseCopySource(List(String(nil), bad)); err == nil {
		t.Error("copy source")
	}
}
