package dav

import (
	"bufio"
	"encoding/xml"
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
		{"PROPFIND", "/basic/trunk/README.txt", `<D:propfind xmlns:D="DAV:"><D:prop><D:` + strings.Repeat("a", 128) + `/></D:prop></D:propfind>`},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body)))
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s oversized XML got %d, want 413", tc.method, w.Code)
		}
	}
}

func TestUnknownOversizedReportAndInvalidProppatchXML(t *testing.T) {
	t.Parallel()
	h := Handler{
		ParentPath: fixture(t),
		User:       func(*http.Request) string { return "alice" },
	}

	// Unknown REPORT tag exceeding the 32 KiB report writer buffer must still
	// return 501 Not Implemented without flushing 200 OK + tag bytes first.
	bigTag := "unknown-" + strings.Repeat("x", 40_000)
	repReq := httptest.NewRequest("REPORT", "/basic/!svn/bc/4/trunk", strings.NewReader(`<S:`+bigTag+` xmlns:S="svn:"/>`))
	repResp := httptest.NewRecorder()
	h.ServeHTTP(repResp, repReq)
	if repResp.Code != http.StatusNotImplemented {
		t.Fatalf("unknown oversized REPORT status = %d, want 501", repResp.Code)
	}

	// Create a v2 transaction and verify PROPPATCH rejects smuggled __svn_colon__
	// tags (<C:svn__svn_colon__1bad> -> "svn:1bad") with 400 instead of emitting
	// malformed <S:1bad/> XML in a 207 Multi-Status response.
	postReq := httptest.NewRequest("POST", "/basic/!svn/me", strings.NewReader("( create-txn )"))
	postReq.Header.Set("Content-Type", "application/vnd.svn-skel")
	postResp := httptest.NewRecorder()
	h.ServeHTTP(postResp, postReq)
	txnName := postResp.Header().Get("SVN-Txn-Name")
	if postResp.Code != http.StatusCreated || txnName == "" {
		t.Fatalf("POST !svn/me status = %d, txn = %q", postResp.Code, txnName)
	}

	patchBody := `<?xml version="1.0" encoding="utf-8"?><D:propertyupdate xmlns:D="DAV:" xmlns:C="http://subversion.tigris.org/xmlns/custom/"><D:set><D:prop><C:svn__svn_colon__1bad>v</C:svn__svn_colon__1bad></D:prop></D:set></D:propertyupdate>`
	patchReq := httptest.NewRequest("PROPPATCH", "/basic/!svn/txn/"+txnName, strings.NewReader(patchBody))
	patchResp := httptest.NewRecorder()
	h.ServeHTTP(patchResp, patchReq)
	if patchResp.Code != http.StatusBadRequest {
		t.Fatalf("PROPPATCH smuggled invalid tag status = %d, want 400", patchResp.Code)
	}
	dec := xml.NewDecoder(strings.NewReader(patchResp.Body.String()))
	for {
		if _, err := dec.Token(); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("PROPPATCH error response is invalid XML: %v\nbody: %s", err, patchResp.Body.String())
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
