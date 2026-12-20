package repos

import (
	"strconv"
	"testing"
)

func BenchmarkCheckAddedAncestor(b *testing.B) {
	e := commitEditor{added: map[string]bool{"/added": true}}
	for i := range 10000 {
		e.added["/other"+strconv.Itoa(i)] = true
	}
	for b.Loop() {
		if err := e.checkOutOfDate(b.Context(), "/added/child", 0); err != nil {
			b.Fatal(err)
		}
	}
}
