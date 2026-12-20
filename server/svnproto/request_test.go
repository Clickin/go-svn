package svnproto

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestRequestSizeDisconnect(t *testing.T) {
	for _, cmd := range []string{"", "( replay ( 42 0 true ) ) ", "( update ( ( ) 0: true ) ) ( set-path ( 0: 0 true ) ) ( finish-report ( ) ) "} {
		s := newServer(t)
		s.MaxRequestSize = 64
		var out bytes.Buffer
		input := hello + "( ANONYMOUS ( ) ) " + cmd + strings.Repeat(" ", 64) + "( get-latest-rev ( ) ) "
		err := s.ServeConn(t.Context(), struct {
			io.Reader
			io.Writer
		}{strings.NewReader(input), &out}, "")
		if err != svn.ErrRASvnRequestSize || strings.Contains(out.String(), "failure") {
			t.Errorf("%q: %v: %s", cmd, err, &out)
		}
	}
}
