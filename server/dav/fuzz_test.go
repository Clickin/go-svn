package dav

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/radav/davxml"
)

// FuzzDAVHandler feeds arbitrary HTTP methods, paths, headers, and bodies into
// dav.Handler and asserts that malformed client input never panics or triggers
// an unhandled 500 Internal Server Error.
func FuzzDAVHandler(f *testing.F) {
	root := fixture(f)
	h := &Handler{
		ParentPath:     root,
		MaxRequestSize: 256 << 10,
	}

	f.Add("OPTIONS", "/basic", "0", "", "", "", []byte(`<D:options xmlns:D="DAV:"><D:activity-collection-set/></D:options>`))
	f.Add("PROPFIND", "/basic/trunk", "1", "", "", "", []byte(`<D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>`))
	f.Add("PROPFIND", "/basic/missing", "0", "", "", "", []byte{})
	f.Add("PROPPATCH", "/basic/!svn/rev/4", "", "", "", "", []byte{})
	f.Add("PROPPATCH", "/basic/!svn/rev/4", "", "", "", "", []byte(`<D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:resourcetype>x</D:resourcetype></D:prop></D:set></D:propertyupdate>`))
	f.Add("REPORT", "/basic/!svn/me", "", "", "", "", []byte(`<S:log-report xmlns:S="svn:"><S:start-revision>4</S:start-revision><S:end-revision>1</S:end-revision></S:log-report>`))
	f.Add("REPORT", "/basic/!svn/me", "", "", "", "", []byte(`<S:update-report xmlns:S="svn:"><S:src-path>/basic</S:src-path></S:update-report>`))
	f.Add("POST", "/basic/!svn/me", "", "", "", "", []byte(`( create-txn )`))
	f.Add("POST", "/basic/!svn/me", "", "", "", "", []byte(`( unknown-post )`))
	f.Add("MERGE", "/basic", "", "", "", "", []byte{})
	f.Add("LOCK", "/basic/trunk/README.txt", "", "", "", "", []byte(`<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockinfo>`))
	f.Add("UNLOCK", "/basic/trunk/README.txt", "", "<opaquelocktoken:missing>", "", "", []byte{})
	f.Add("GET", "/basic/trunk/README.txt", "", "", "", "/basic/!svn/rvr/1/trunk/README.txt", []byte{})
	f.Add("GET", "/basic/../../etc/passwd", "", "", "", "", []byte{})
	f.Add("COPY", "/basic/trunk/README.txt", "infinity", "", "/basic/!svn/txr/0-0/copy", "", []byte{})

	f.Fuzz(func(t *testing.T, method, rawPath, depth, ifHeader, dest, deltaBase string, body []byte) {
		if method == "" || strings.ContainsAny(method, " \t\r\n") {
			method = http.MethodGet
		}
		if len(body) > 64<<10 {
			body = body[:64<<10]
		}
		if !strings.HasPrefix(rawPath, "/") {
			rawPath = "/" + rawPath
		}
		u := &url.URL{Path: rawPath}
		req, err := http.NewRequestWithContext(t.Context(), method, "http://fuzz.test"+u.EscapedPath(), bytes.NewReader(body))
		if err != nil {
			return
		}
		if depth != "" {
			req.Header.Set(davxml.Depth, depth)
		}
		if ifHeader != "" {
			req.Header.Set("If", ifHeader)
		}
		if dest != "" {
			req.Header.Set("Destination", dest)
		}
		if deltaBase != "" {
			req.Header.Set("SVN-Delta-Base", deltaBase)
			req.Header.Set("Accept-Encoding", "svndiff")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code == http.StatusInternalServerError {
			t.Fatalf("%s %q returned 500: %s", method, rawPath, w.Body.String())
		}
	})
}

// FuzzDAVControlXML targets XML and skel control endpoints (PROPPATCH, REPORT,
// MERGE, LOCK, POST, PROPFIND) with arbitrary payloads to catch parser panics,
// unbounded allocations, or 500s on malformed wire documents.
func FuzzDAVControlXML(f *testing.F) {
	root := fixture(f)
	h := &Handler{
		ParentPath:     root,
		MaxRequestSize: 256 << 10,
	}

	f.Add(uint8(0), []byte(`<D:propertyupdate xmlns:D="DAV:" xmlns:C="http://subversion.tigris.org/xmlns/custom/"><D:set><D:prop><C:a:b>v</C:a:b></D:prop></D:set></D:propertyupdate>`))
	f.Add(uint8(1), []byte(`<S:dated-rev-report xmlns:S="svn:" xmlns:D="DAV:"><D:creationdate>2020-01-05T00:00:00.000000Z</D:creationdate></S:dated-rev-report>`))
	f.Add(uint8(1), []byte(`<S:get-locations xmlns:S="svn:"><S:path>trunk/README.txt</S:path><S:peg-revision>4</S:peg-revision><S:location-revision>2</S:location-revision></S:get-locations>`))
	f.Add(uint8(1), []byte(`<S:get-locks-report xmlns:S="svn:" depth="infinity"/>`))
	f.Add(uint8(1), []byte(`<S:mergeinfo-report xmlns:S="svn:"><S:revision>4</S:revision><S:inherit>explicit</S:inherit><S:path>trunk</S:path></S:mergeinfo-report>`))
	f.Add(uint8(1), []byte(`<S:inherited-props-report xmlns:S="svn:"><S:revision>4</S:revision><S:path>trunk/README.txt</S:path></S:inherited-props-report>`))
	f.Add(uint8(1), []byte(`<S:list-report xmlns:S="svn:"><S:revision>4</S:revision><S:path>trunk</S:path><S:depth>immediates</S:depth></S:list-report>`))
	f.Add(uint8(2), []byte(`<D:merge xmlns:D="DAV:"><D:source><D:href>/basic/!svn/txn/nonexistent</D:href></D:source></D:merge>`))
	f.Add(uint8(3), []byte(`<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>alice</D:owner></D:lockinfo>`))
	f.Add(uint8(4), []byte(`( create-txn-with-props ( 7 svn:log 5 hello ) )`))
	f.Add(uint8(5), []byte(`<D:propfind xmlns:D="DAV:"><D:prop><D:version-name/></D:prop></D:propfind>`))

	endpoints := [...]struct {
		method, path, contentType string
	}{
		{"PROPPATCH", "/basic/!svn/rev/4", xmlType},
		{"REPORT", "/basic/!svn/me", xmlType},
		{"MERGE", "/basic", xmlType},
		{"LOCK", "/basic/trunk/README.txt", xmlType},
		{"POST", "/basic/!svn/me", "application/vnd.svn-skel"},
		{"PROPFIND", "/basic/trunk", xmlType},
	}

	f.Fuzz(func(t *testing.T, selector uint8, body []byte) {
		if len(body) > 64<<10 {
			body = body[:64<<10]
		}
		ep := endpoints[int(selector)%len(endpoints)]
		req := httptest.NewRequest(ep.method, "http://fuzz.test"+ep.path, bytes.NewReader(body))
		req.Header.Set("Content-Type", ep.contentType)
		if ep.method == "PROPFIND" {
			req.Header.Set(davxml.Depth, "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code == http.StatusInternalServerError {
			t.Fatalf("%s %s returned 500: %s", ep.method, ep.path, w.Body.String())
		}
	})
}
