package svnproto

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestReplayApacheStatus(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{
		{"( replay-range ( 2 1 0 true ) ) ", "( success ( ( ) 0: ) ) ( success ( ) ) "},
		{"( replay ( 42 0 true ) ) ( failure ( ( 200015 4:stop 0: 0 ) ) ) ", "( abort-edit ( ) ) ( failure ( ( 160006 "},
	} {
		var out bytes.Buffer
		err := newServer(t).ServeConn(t.Context(), struct {
			io.Reader
			io.Writer
		}{strings.NewReader(hello + "( ANONYMOUS ( ) ) " + tc.cmd), &out}, "")
		if err != nil || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: %s", err, &out)
		}
	}
}
