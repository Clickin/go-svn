package dav

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/repos"
)

// TestDAVPathTraversalAndInvalidInputs verifies that traversal attempts,
// double slashes, NUL bytes, and invalid UTF-8 never panic or escape the repo.
func TestDAVPathTraversalAndInvalidInputs(t *testing.T) {
	t.Parallel()
	h := &Handler{ParentPath: fixture(t)}

	cases := []struct {
		name string
		raw  string
	}{
		{"dotdot", "/basic/../etc/passwd"},
		{"encoded_dotdot", "/basic/trunk/%2e%2e/%2e%2e/secret"},
		{"double_slash", "/basic//trunk//README.txt"},
		{"nul_byte", "/basic/trunk/bad%00name"},
		{"invalid_utf8", "/basic/trunk/%ff%fe"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, tc.raw, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code >= http.StatusInternalServerError {
				t.Fatalf("%s returned %d: %s", tc.raw, w.Code, w.Body.String())
			}
			if tc.name != "double_slash" && w.Code == http.StatusOK {
				t.Fatalf("expected %s to be rejected, got 200 OK", tc.raw)
			}
		})
	}
}

// TestDAVLargeBinaryAndSVNPropertiesRoundTrip verifies a 2 MiB binary payload
// (exact SHA-256) and svn:* properties (svn:executable, svn:ignore,
// svn:mime-type) survive PUT + PROPPATCH + MERGE + GET + PROPFIND.
func TestDAVLargeBinaryAndSVNPropertiesRoundTrip(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := repos.Create(t.Context(), dir, repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	h := &Handler{RootPath: dir, MountPath: "/repo"}

	doReq := func(method, target, contentType string, body io.Reader) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, body)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// Create txn.
	pw := doReq(http.MethodPost, "/repo/!svn/me", "application/vnd.svn-skel", strings.NewReader("( create-txn )"))
	if pw.Code != http.StatusCreated {
		t.Fatalf("POST create-txn: %d %s", pw.Code, pw.Body.String())
	}
	txn := pw.Header().Get("SVN-Txn-Name")

	// Upload 2 MiB binary payload.
	const size = 2 << 20
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte((i*131 + 17) & 0xff)
	}
	wantSHA := sha256.Sum256(payload)

	if w := doReq(http.MethodPut, "/repo/!svn/txr/"+txn+"/blob.bin", "application/octet-stream", bytes.NewReader(payload)); w.Code != http.StatusCreated {
		t.Fatalf("PUT 2MiB binary: %d %s", w.Code, w.Body.String())
	}

	// Set svn:executable and svn:mime-type on file, and svn:ignore on root dir.
	fileProps := `<D:propertyupdate xmlns:D="DAV:" xmlns:S="http://subversion.tigris.org/xmlns/svn/"><D:set><D:prop><S:executable>*</S:executable><S:mime-type>application/octet-stream</S:mime-type></D:prop></D:set></D:propertyupdate>`
	if w := doReq("PROPPATCH", "/repo/!svn/txr/"+txn+"/blob.bin", xmlType, strings.NewReader(fileProps)); w.Code != http.StatusMultiStatus {
		t.Fatalf("PROPPATCH file: %d %s", w.Code, w.Body.String())
	}
	dirProps := `<D:propertyupdate xmlns:D="DAV:" xmlns:S="http://subversion.tigris.org/xmlns/svn/"><D:set><D:prop><S:ignore>*.tmp</S:ignore></D:prop></D:set></D:propertyupdate>`
	if w := doReq("PROPPATCH", "/repo/!svn/txr/"+txn, xmlType, strings.NewReader(dirProps)); w.Code != http.StatusMultiStatus {
		t.Fatalf("PROPPATCH root dir: %d %s", w.Code, w.Body.String())
	}

	// Commit via MERGE.
	mergeBody := `<D:merge xmlns:D="DAV:"><D:source><D:href>/repo/!svn/txn/` + txn + `</D:href></D:source><D:no-auto-merge/><D:no-checkout/></D:merge>`
	if w := doReq("MERGE", "/repo", xmlType, strings.NewReader(mergeBody)); w.Code != http.StatusOK {
		t.Fatalf("MERGE: %d %s", w.Code, w.Body.String())
	}

	// Read back 2 MiB binary and verify exact SHA-256.
	gw := doReq(http.MethodGet, "/repo/blob.bin", "", nil)
	if gw.Code != http.StatusOK {
		t.Fatalf("GET blob.bin: %d", gw.Code)
	}
	if gotSHA := sha256.Sum256(gw.Body.Bytes()); gotSHA != wantSHA {
		t.Fatalf("SHA-256 mismatch: got %x, want %x", gotSHA, wantSHA)
	}

	// Verify svn:* properties survived round-trip.
	pfReq := httptest.NewRequest("PROPFIND", "/repo/blob.bin", strings.NewReader(`<D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>`))
	pfReq.Header.Set("Content-Type", xmlType)
	pfReq.Header.Set("Depth", "0")
	pfw := httptest.NewRecorder()
	h.ServeHTTP(pfw, pfReq)
	if pfw.Code != http.StatusMultiStatus || !strings.Contains(pfw.Body.String(), "executable") || !strings.Contains(pfw.Body.String(), "application/octet-stream") {
		t.Fatalf("PROPFIND file props: %d %s", pfw.Code, pfw.Body.String())
	}

	dirPf := httptest.NewRequest("PROPFIND", "/repo", strings.NewReader(`<D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>`))
	dirPf.Header.Set("Content-Type", xmlType)
	dirPf.Header.Set("Depth", "0")
	dirPfw := httptest.NewRecorder()
	h.ServeHTTP(dirPfw, dirPf)
	if dirPfw.Code != http.StatusMultiStatus || !strings.Contains(dirPfw.Body.String(), "*.tmp") {
		t.Fatalf("PROPFIND dir svn:ignore: %d %s", dirPfw.Code, dirPfw.Body.String())
	}
}

// TestDAVOutOfDateSamePathVsDisjointPaths verifies that two concurrent
// transactions editing the same path reject the stale commit (409 Conflict),
// whereas edits to disjoint paths both commit cleanly.
func TestDAVOutOfDateSamePathVsDisjointPaths(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := repos.Create(t.Context(), dir, repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	h := &Handler{RootPath: dir, MountPath: "/repo"}

	newTxn := func() string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/repo/!svn/me", strings.NewReader("( create-txn )"))
		req.Header.Set("Content-Type", "application/vnd.svn-skel")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("create-txn: %d %s", w.Code, w.Body.String())
		}
		return w.Header().Get("SVN-Txn-Name")
	}
	put := func(txn, p, body string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/repo/!svn/txr/"+txn+p, strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	merge := func(txn string) int {
		t.Helper()
		body := `<D:merge xmlns:D="DAV:"><D:source><D:href>/repo/!svn/txn/` + txn + `</D:href></D:source><D:no-auto-merge/><D:no-checkout/></D:merge>`
		req := httptest.NewRequest("MERGE", "/repo", strings.NewReader(body))
		req.Header.Set("Content-Type", xmlType)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}

	// Disjoint paths from same base r0 must both succeed.
	t1, t2 := newTxn(), newTxn()
	if code := put(t1, "/a.txt", "a"); code != http.StatusCreated {
		t.Fatalf("put t1: %d", code)
	}
	if code := put(t2, "/b.txt", "b"); code != http.StatusCreated {
		t.Fatalf("put t2: %d", code)
	}
	if code := merge(t1); code != http.StatusOK {
		t.Fatalf("merge t1: %d", code)
	}
	if code := merge(t2); code != http.StatusOK {
		t.Fatalf("merge t2 (disjoint path): %d, want 200", code)
	}

	// Same path from same base r2: first succeeds, second is rejected as out-of-date (409).
	t3, t4 := newTxn(), newTxn()
	if code := put(t3, "/a.txt", "v2"); code != http.StatusNoContent {
		t.Fatalf("put t3: %d", code)
	}
	if code := put(t4, "/a.txt", "v2-conflict"); code != http.StatusNoContent {
		t.Fatalf("put t4: %d", code)
	}
	if code := merge(t3); code != http.StatusOK {
		t.Fatalf("merge t3: %d", code)
	}
	if code := merge(t4); code != http.StatusConflict {
		t.Fatalf("merge t4 (same path conflict): %d, want 409", code)
	}
}
