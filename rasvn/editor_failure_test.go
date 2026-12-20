package rasvn

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestEditorFailureMasksPaths(t *testing.T) {
	for _, err := range []error{&os.PathError{Op: "open", Path: "/secret", Err: os.ErrPermission}, fmt.Errorf("/secret: %w", svn.ErrFSGeneral)} {
		var b bytes.Buffer
		if e := NewWriter(&b).writeFailure(err); e != nil {
			t.Fatal(e)
		}
		if strings.Contains(b.String(), "secret") || !strings.Contains(b.String(), svn.ErrFSGeneral.DefaultMessage()) {
			t.Error(b.String())
		}
	}
}
