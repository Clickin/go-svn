package dav

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/radav/davxml"
)

var reGoldenUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// TestDAVProtocolGoldenResponses verifies WebDAV OPTIONS, PROPFIND, and REPORT
// wire payloads against golden fixtures in testdata/ (regenerate with -update).
func TestDAVProtocolGoldenResponses(t *testing.T) {
	t.Parallel()
	h := &Handler{ParentPath: fixture(t)}

	cases := []struct {
		name       string
		method     string
		path       string
		headers    map[string]string
		body       string
		wantStatus int
		golden     string
	}{
		{
			name:       "options_v2",
			method:     http.MethodOptions,
			path:       "/basic",
			headers:    map[string]string{"Content-Type": xmlType},
			body:       `<D:options xmlns:D="DAV:"><D:activity-collection-set/></D:options>`,
			wantStatus: http.StatusOK,
			golden:     "options_v2.golden.xml",
		},
		{
			name:       "propfind_readme",
			method:     "PROPFIND",
			path:       "/basic/trunk/README.txt",
			headers:    map[string]string{"Content-Type": xmlType, davxml.Depth: "0"},
			body:       `<D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/><D:getcontentlength/></D:prop></D:propfind>`,
			wantStatus: http.StatusMultiStatus,
			golden:     "propfind_readme.golden.xml",
		},
		{
			name:       "report_get_locations",
			method:     "REPORT",
			path:       "/basic/!svn/me",
			headers:    map[string]string{"Content-Type": xmlType},
			body:       `<S:get-locations xmlns:S="svn:"><S:path>/trunk/README.txt</S:path><S:peg-revision>4</S:peg-revision><S:location-revision>4</S:location-revision></S:get-locations>`,
			wantStatus: http.StatusOK,
			golden:     "report_get_locations.golden.xml",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d\nbody: %s", w.Code, tc.wantStatus, w.Body.String())
			}
			normalized := reGoldenUUID.ReplaceAll(w.Body.Bytes(), []byte("<UUID>"))
			testutil.Golden(t, filepath.Join("testdata", tc.golden), normalized)
		})
	}
}
