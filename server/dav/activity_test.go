package dav

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSVNKitDAV(t *testing.T) {
	h := Handler{ParentPath: fixture(t)}
	do := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/basic"+path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	w := do("OPTIONS", "/", `<options xmlns="DAV:"><activity-collection-set/></options>`, 200)
	// Header.Get would hide changes in wire spelling.
	for _, key := range []string{"SVN-Youngest-Rev", "SVN-Repository-UUID", "SVN-Me-Resource"} {
		if len(w.Header()[key]) != 1 {
			t.Errorf("missing %s", key)
		}
	}
	do("PROPFIND", "/trunk/README.txt", `<propfind xmlns="DAV:"><prop><lockdiscovery/></prop></propfind>`, 207)
	do("PROPFIND", "/trunk", "", 403)
	do("REPORT", "/!svn/bc/4/trunk", `<mergeinfo-report xmlns="svn:"><revision>-1</revision><path/></mergeinfo-report>`, 200)

	h.DisableV2 = true
	const act = "/!svn/act/test"
	const checkout = `<checkout xmlns="DAV:"><activity-set><href>/basic` + act + `</href></activity-set></checkout>`
	do("MKACTIVITY", act, "", 201)
	do("MKACTIVITY", act, "", 409)
	do("CHECKOUT", "/!svn/bln/1", checkout, 409)
	do("CHECKOUT", "/!svn/bln/4", checkout, 201)
	do("CHECKOUT", "/!svn/ver/1/trunk/README.txt", checkout, 409)
	w = do("CHECKOUT", "/!svn/ver/4/trunk", checkout, 201)
	if got := w.Header().Get("Location"); got != "http://example.com/basic/!svn/wrk/test/trunk" {
		t.Fatal(got)
	}
	do("PUT", "/!svn/wrk/test/trunk/new", "test", 201)
	do("MERGE", "/trunk", `<merge xmlns="DAV:"><source><href>/basic`+act+`</href></source></merge>`, 200)
	do("DELETE", act, "", 204)
	if got := do("GET", "/trunk/new", "", 200).Body.String(); got != "test" {
		t.Fatal(got)
	}
}
