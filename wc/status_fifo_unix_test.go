//go:build unix

package wc

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestProbeFilesystemStatusFIFOIsObstructed(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := svn.Sum(svn.ChecksumSHA1, []byte("data"))
	info := &Info{
		Path:         fifo,
		RelativePath: "pipe",
		Kind:         svn.NodeFile,
		Presence:     PresenceNormal,
		Schedule:     ScheduleNormal,
		Checksum:     &sum,
	}
	kind, pending, err := probeFilesystemStatus(info, false)
	if err != nil || pending != nil || kind != StatusObstructed {
		t.Fatalf("probeFilesystemStatus(FIFO) = (%s, %v, %v), want (obstructed, nil, nil)", kind, pending, err)
	}
	db := Database{}
	legacyKind, legacyErr := db.filesystemStatusLegacy(t.Context(), info, nil)
	if legacyErr != nil || legacyKind != StatusObstructed {
		t.Fatalf("filesystemStatusLegacy(FIFO) = (%s, %v), want (obstructed, nil)", legacyKind, legacyErr)
	}
}
