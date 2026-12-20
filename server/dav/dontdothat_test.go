package dav

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDenyRecursiveRoot(t *testing.T) {
	h := Handler{ParentPath: fixture(t), DenyRecursiveRoot: true, HideSignature: true}
	for _, tc := range []struct {
		body string
		deny bool
	}{
		{`<S:replay-report/>`, true},
		{`<S:update-report><S:src-path>/basic</S:src-path><S:depth>empty</S:depth></S:update-report>`, true},
		{`<S:update-report><S:src-path>/basic/trunk</S:src-path><S:dst-path>http://example.org/basic/</S:dst-path></S:update-report>`, true},
		{`<S:update-report><S:src-path>/basic/!svn/rvr/1</S:src-path></S:update-report>`, true},
		{`<S:update-report><S:src-path>/basic</S:src-path><S:recursive>no</S:recursive><S:entry rev="1"/></S:update-report>`, false},
		{`<S:update-report><S:src-path>/basic/trunk</S:src-path><S:entry rev="1"/></S:update-report>`, false},
	} {
		body := strings.Replace(tc.body, "-report", `-report xmlns:S="svn:"`, 1)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("REPORT", "/basic/!svn/me", strings.NewReader(body)))
		if tc.deny {
			if w.Code != 403 || w.Header().Get("WWW-Authenticate") != "" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.HasSuffix(w.Body.String(), "<p>You don't have permission to access this resource.</p>\n</body></html>\n") {
				t.Errorf("%s: %d %v %s", body, w.Code, w.Header(), w.Body.String())
			}
		} else if w.Code != 200 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
}
