package rasvn

import (
	"bytes"
	"errors"
	"strconv"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestMalformedSASLChallengeStopsExchange(t *testing.T) {
	t.Parallel()
	oversized := "( step ( " + strconv.Itoa(maxSASLChallengeBytes+1) + ":" + string(bytes.Repeat([]byte("a"), maxSASLChallengeBytes+1)) + " ) ) "
	for _, reply := range []string{"( step ) ", "( failure ( bad ) ) ", "( failure ( 1:a 1:b ) ) ", oversized} {
		conn := newConnection(&bufferStream{new(bytes.Buffer)}, nil, "", "", true)
		conn.reader = NewReader(bytes.NewBufferString(reply))
		retry, err := conn.exchangeSASL(saslMechExternal, nil, nil)
		if retry || err == nil {
			t.Errorf("len=%d: retry=%t err=%v, want protocol error without retry", len(reply), retry, err)
		}
	}
	var nilDecoder *Decoder
	if _, err := nilDecoder.Decode(); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil Decoder.Decode = %v, want ErrIncorrectParams", err)
	}
}
