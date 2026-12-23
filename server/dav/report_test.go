package dav

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/delta"
)

type failedReportWriter struct{}

func (failedReportWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestApplyTextDeltaReturnsWriteError(t *testing.T) {
	// Force the opening tag through the buffer before returning a window handler.
	update := &updateEditor{
		q:    &request{r: httptest.NewRequest("REPORT", "/", nil)},
		b:    bufio.NewWriterSize(failedReportWriter{}, 1),
		bulk: true,
	}
	for name, editor := range map[string]delta.FileEditor{
		"replay": replayFile{replayEditor{b: bufio.NewWriterSize(failedReportWriter{}, 1)}},
		"update": file{&item{updateEditor: update}},
	} {
		handler, err := editor.ApplyTextDelta(t.Context(), nil)
		if handler != nil || !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%s: got handler %T, error %v; want nil, closed pipe", name, handler, err)
		}
	}
}

func TestOversizedXMLControlRequestsReturn413(t *testing.T) {
	t.Parallel()
	h := Handler{
		ParentPath:        fixture(t),
		DenyRecursiveRoot: true,
		MaxRequestSize:    64,
		User:              func(*http.Request) string { return "alice" },
	}
	for _, tc := range []struct {
		method, target, body string
	}{
		{"REPORT", "/basic/!svn/bc/4/trunk", `<S:log-report xmlns:S="svn:"><S:path>` + strings.Repeat("a", 128) + `</S:path></S:log-report>`},
		{"LOCK", "/basic/trunk/README.txt", `<D:lockinfo xmlns:D="DAV:"><D:owner>` + strings.Repeat("a", 128) + `</D:owner></D:lockinfo>`},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body)))
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s oversized XML got %d, want 413", tc.method, w.Code)
		}
	}
}

func TestActivitySweepGateCoalescesConcurrentCallers(t *testing.T) {
	t.Parallel()
	var gate activitySweepGate
	nowNs := time.Now().UnixNano()
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if gate.tryAcquire("activities.d", nowNs) {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	if got := winners.Load(); got != 1 {
		t.Fatalf("expected exactly 1 sweep winner, got %d", got)
	}
}
