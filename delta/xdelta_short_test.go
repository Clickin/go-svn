package delta

import (
	"slices"
	"testing"
)

func TestWindowTrailer(t *testing.T) {
	for _, tc := range []struct {
		src, dst, literal string
		ops               []Op
	}{
		{"startAtail!", "startBtail!", "B", []Op{{Kind: OpSource, Length: 5}, {Kind: OpNew, Length: 1}, {Kind: OpSource, Offset: 6, Length: 5}}},
		{"abcdXefgh", "abcdYefgh", "abcdYefgh", []Op{{Kind: OpNew, Length: 9}}},
		{"start", "startstart", "", []Op{{Kind: OpSource, Length: 5}, {Kind: OpSource, Length: 5}}},
	} {
		w := buildWindow([]byte(tc.src), []byte(tc.dst), 7)
		if w.SourceOffset != 7 || string(w.NewData) != tc.literal || !slices.Equal(w.Ops, tc.ops) {
			t.Errorf("%q: %+v", tc.dst, w)
		}
	}
}
