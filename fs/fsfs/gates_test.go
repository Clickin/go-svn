package fsfs

import (
	"path/filepath"
	"testing"
)

func TestGateReleased(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "lock")
	if err := withWriteLock(t.Context(), p, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	gatesMu.Lock()
	defer gatesMu.Unlock()
	if _, ok := lockGates[p]; ok {
		t.Fatal("gate retained")
	}
}
