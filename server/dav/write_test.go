package dav

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/ra/conformance"
	"github.com/otuschhoff/go-svn/radav/davxml"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
)

func TestControlInTarget(t *testing.T) {
	h := Handler{ParentPath: fixture(t)}
	const target = "/basic/!svn/txr/4-0/tab%09name"
	for method, want := range map[string]int{"MKCOL": 400, "PUT": 400, "COPY": 400, "GET": 404, "PROPFIND": 404} {
		r := httptest.NewRequest(method, target, nil)
		if method == "COPY" {
			r = httptest.NewRequest(method, "/basic/!svn/rvr/4/trunk", nil)
			r.Header.Set("Destination", target)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || want == 400 && !strings.Contains(w.Body.String(), `errcode="160005"`) {
			t.Errorf("%s: %d %s, want %d", method, w.Code, w.Body, want)
		}
	}
}

func TestTxnPropNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	if _, err := repos.Create(t.Context(), dir, repos.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{RootPath: dir, MountPath: "/repo"}
	post := httptest.NewRequest("POST", "/repo/!svn/me", strings.NewReader("(create-txn-with-props (x/><evil value custom:key ok))"))
	post.Header.Set("Content-Type", "application/vnd.svn-skel")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, post)
	if w.Code != 201 {
		t.Fatalf("POST: %d %s", w.Code, w.Body)
	}
	find := httptest.NewRequest("PROPFIND", "/repo/!svn/txn/"+w.Header().Get("SVN-Txn-Name"), nil)
	find.Header.Set("Depth", "0")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, find)
	if w.Code != 207 || strings.Contains(w.Body.String(), "<evil") || !strings.Contains(w.Body.String(), "<C:custom:key>ok") {
		t.Fatalf("PROPFIND: %d %s", w.Code, w.Body)
	}
}

func TestDAVWrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	_, e := repos.Create(t.Context(), dir, repos.CreateOptions{})
	if e != nil {
		t.Fatal(e)
	}
	testutil.InstallAcceptingHook(t, dir, "pre-revprop-change")
	s := httptest.NewServer(&Handler{RootPath: dir, MountPath: "/repo", User: func(*http.Request) string { return "fixture" }})
	defer s.Close()
	u := s.URL + "/repo"
	conformance.RunWrites(t, conformance.WriteFixture{RootURL: u, Open: func(t *testing.T) ra.Session {
		remote, _, e := ra.Open(t.Context(), u, nil)
		if e != nil {
			t.Fatal(e)
		}
		return remote
	}})
}

func TestCopyBehindProxy(t *testing.T) {
	h := Handler{ParentPath: fixture(t)}
	post := httptest.NewRequest("POST", "/basic/!svn/me", strings.NewReader("( create-txn )"))
	post.Header.Set("Content-Type", "application/vnd.svn-skel")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, post)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST: %d %s", w.Code, w.Body)
	}
	r := httptest.NewRequest("COPY", "http://backend:8080/basic/!svn/rvr/4/trunk", nil)
	r.Header.Set("Destination", "https://svn.example.com/basic/!svn/txr/"+w.Header().Get("SVN-Txn-Name")+"/copy")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Errorf("COPY: %d %s", w.Code, w.Body)
	}
}

func TestProppatchEdgeCases(t *testing.T) {
	t.Run("empty body returns 400", func(t *testing.T) {
		h := Handler{ParentPath: fixture(t)}
		req := httptest.NewRequest("PROPPATCH", "/basic/!svn/rev/4", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("empty PROPPATCH status = %d, want 400\nbody: %s", w.Code, w.Body.String())
		}
	})

	t.Run("first rejection diagnostic is preserved", func(t *testing.T) {
		h := Handler{ParentPath: fixture(t)}
		body := `<D:propertyupdate xmlns:D="DAV:" xmlns:S="` + davxml.SVNProp + `"><D:set><D:prop>` +
			`<S:date>not-a-date</S:date>` +
			`<S:log>` + "bad\r\nline" + `</S:log>` +
			`</D:prop></D:set></D:propertyupdate>`
		req := httptest.NewRequest("PROPPATCH", "/basic/!svn/rev/4", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusMultiStatus {
			t.Fatalf("status = %d, want 207\nbody: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), svn.ErrBadPropertyValue.Error()) {
			t.Fatalf("expected first rejection %q in body:\n%s", svn.ErrBadPropertyValue.Error(), w.Body.String())
		}
	})

	t.Run("absent wins regardless of attribute order and nil element is safe", func(t *testing.T) {
		var nilElem *element
		if v, err := nilElem.value(); err != nil || v != nil {
			t.Fatalf("nil element.value() = (%v, %v), want (nil, nil)", v, err)
		}
		el := &element{
			Text: "not-base64!!!",
			Attrs: []xml.Attr{
				{Name: xml.Name{Local: propAttrEncoding}, Value: "unknown"},
				{Name: xml.Name{Local: davxml.Absent}, Value: "1"},
			},
		}
		if v, err := el.value(); err != nil || v != nil {
			t.Fatalf("absent+encoding element.value() = (%v, %v), want (nil, nil)", v, err)
		}
		foreign := &element{
			Text: "plain",
			Attrs: []xml.Attr{
				{Name: xml.Name{Space: "http://example.com/ns", Local: propAttrEncoding}, Value: "gzip"},
			},
		}
		if v, err := foreign.value(); err != nil || string(v) != "plain" {
			t.Fatalf("foreign encoding element.value() = (%q, %v), want (\"plain\", nil)", v, err)
		}
	})

	t.Run("live DAV property returns 409 Conflict", func(t *testing.T) {
		h := Handler{ParentPath: fixture(t)}
		body := `<D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:getetag>v</D:getetag></D:prop></D:set></D:propertyupdate>`
		req := httptest.NewRequest("PROPPATCH", "/basic/!svn/rev/4", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusConflict {
			t.Fatalf("live prop PROPPATCH status = %d, want 409\nbody: %s", w.Code, w.Body.String())
		}
	})

	t.Run("multi-property PROPPATCH rolls back earlier change on failure", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "repo")
		repo, err := repos.Create(t.Context(), dir, repos.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = repo.Close() })
		testutil.InstallAcceptingHook(t, dir, "pre-revprop-change")
		h := &Handler{RootPath: dir, MountPath: "/repo"}

		body := `<D:propertyupdate xmlns:D="DAV:" xmlns:C="` + davxml.Custom + `" xmlns:V="` + davxml.DAVSVN + `">` +
			`<D:set><D:prop>` +
			`<C:first>updated</C:first>` +
			`<C:second><V:old-value>wrong</V:old-value>new</C:second>` +
			`</D:prop></D:set></D:propertyupdate>`
		req := httptest.NewRequest("PROPPATCH", "/repo/!svn/rev/0", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusMultiStatus || !strings.Contains(w.Body.String(), davStatusPreconditionFailed) {
			t.Fatalf("PROPPATCH status = %d, want 207 with 412\nbody: %s", w.Code, w.Body.String())
		}
		got, err := repo.RevisionProps(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := got["first"]; exists {
			t.Fatalf("expected 'first' revprop to be rolled back, got %q", got["first"])
		}
	})

	t.Run("applyChange guards nil targets without panicking", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			req  request
			want svn.Code
		}{
			{"nil session", request{resource: resource{kind: resourceKindRev}}, svn.ErrIncorrectParams},
			{"nil txn", request{resource: resource{kind: "txn"}}, svn.ErrFSNotFound},
			{"nil tree", request{resource: resource{kind: "txr", name: "a"}}, svn.ErrFSNotFound},
		} {
			if err := tc.req.applyChange(t.Context(), propChange{name: "k", value: []byte("v")}); !errors.Is(err, tc.want) {
				t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
			}
		}
	})
}

func TestMergeAndDeleteLockEdgeCases(t *testing.T) {
	t.Run("empty MERGE body returns 400", func(t *testing.T) {
		h := Handler{ParentPath: fixture(t)}
		req := httptest.NewRequest("MERGE", "/basic", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("empty MERGE status = %d, want 400\nbody: %s", w.Code, w.Body.String())
		}
	})

	t.Run("chunked DELETE with empty body succeeds", func(t *testing.T) {
		h := Handler{ParentPath: fixture(t)}
		post := httptest.NewRequest("POST", "/basic/!svn/me", strings.NewReader("( create-txn )"))
		post.Header.Set("Content-Type", "application/vnd.svn-skel")
		pw := httptest.NewRecorder()
		h.ServeHTTP(pw, post)
		if pw.Code != http.StatusCreated {
			t.Fatalf("POST: %d %s", pw.Code, pw.Body)
		}
		txnName := pw.Header().Get("SVN-Txn-Name")
		del := httptest.NewRequest("DELETE", "/basic/!svn/txr/"+txnName+"/trunk", io.NopCloser(strings.NewReader("")))
		del.ContentLength = -1 // simulate chunked transfer with empty body
		dw := httptest.NewRecorder()
		h.ServeHTTP(dw, del)
		if dw.Code != http.StatusNoContent {
			t.Fatalf("chunked empty DELETE status = %d, want 204\nbody: %s", dw.Code, dw.Body.String())
		}
	})

	t.Run("verifyLocks skips nil entries and respects canceled ctx", func(t *testing.T) {
		q := request{ctx: t.Context()}
		if err := q.verifyLocks("/a", map[string]*svn.Lock{"/a": nil}, nil, nil); err != nil {
			t.Fatalf("verifyLocks nil lock: %v", err)
		}
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		q.ctx = canceled
		if err := q.verifyLocks("/a", map[string]*svn.Lock{"/a": {Token: "tok"}}, nil, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("verifyLocks canceled ctx: got %v, want context.Canceled", err)
		}
		list := lockList{Locks: []struct {
			Path  string `xml:"lock-path"`
			Token string `xml:"lock-token"`
		}{{Path: "a", Token: "tok"}}}
		if _, err := q.tokens("/", list); !errors.Is(err, context.Canceled) {
			t.Fatalf("tokens canceled ctx: got %v, want context.Canceled", err)
		}
	})

	t.Run("mergeResponse handles nil CommitInfo", func(t *testing.T) {
		w := httptest.NewRecorder()
		q := request{ctx: t.Context(), r: httptest.NewRequest("MERGE", "/repo", nil), w: w, root: "/repo"}
		q.mergeResponse(nil, true)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<D:version-name>0</D:version-name>") {
			t.Fatalf("mergeResponse(nil) = %d %s", w.Code, w.Body.String())
		}
	})
}

func TestPutEdgeCases(t *testing.T) {
	t.Run("mismatched result MD5 matches Apache finalize-time check order", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "repo")
		repo, err := repos.Create(t.Context(), dir, repos.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = repo.Close() })
		h := &Handler{RootPath: dir, MountPath: "/repo"}

		post := httptest.NewRequest("POST", "/repo/!svn/me", strings.NewReader("( create-txn )"))
		post.Header.Set("Content-Type", "application/vnd.svn-skel")
		pw := httptest.NewRecorder()
		h.ServeHTTP(pw, post)
		if pw.Code != http.StatusCreated {
			t.Fatalf("POST: %d %s", pw.Code, pw.Body)
		}
		txnName := pw.Header().Get("SVN-Txn-Name")

		const wrongMD5 = "900150983cd24fb0d6963f7d28e17f72" // md5("abc")
		const helloMD5 = "5d41402abc4b2a76b9719d911017c592" // md5("hello")

		putReq := httptest.NewRequest("PUT", "/repo/!svn/txr/"+txnName+"/corrupt.txt", strings.NewReader("hello"))
		putReq.Header.Set(headerSVNResultMD5, wrongMD5)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, putReq)
		if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `errcode="200014"`) {
			t.Fatalf("PUT checksum mismatch = %d %s", w.Code, w.Body.String())
		}

		// Like Apache mod_dav_svn (libsvn_fs_fs/dag.c:1085-1110), a follow-up
		// PUT in the same txn with X-SVN-Base-Fulltext-MD5 observes the MD5 of
		// the previously written bytes ("hello"), not an empty file.
		followUp := httptest.NewRequest("PUT", "/repo/!svn/txr/"+txnName+"/corrupt.txt", strings.NewReader("hello"))
		followUp.Header.Set(headerSVNBaseMD5, wrongMD5)
		fw := httptest.NewRecorder()
		h.ServeHTTP(fw, followUp)
		if fw.Code != http.StatusInternalServerError || !strings.Contains(fw.Body.String(), `errcode="200014"`) || !strings.Contains(fw.Body.String(), helloMD5) {
			t.Fatalf("follow-up base MD5 mismatch = %d %s (want 500 with errcode 200014 and actual %s)", fw.Code, fw.Body.String(), helloMD5)
		}
	})

	t.Run("malformed base MD5 returns 400", func(t *testing.T) {
		h := Handler{ParentPath: fixture(t)}
		post := httptest.NewRequest("POST", "/basic/!svn/me", strings.NewReader("( create-txn )"))
		post.Header.Set("Content-Type", "application/vnd.svn-skel")
		pw := httptest.NewRecorder()
		h.ServeHTTP(pw, post)
		if pw.Code != http.StatusCreated {
			t.Fatalf("POST: %d %s", pw.Code, pw.Body)
		}
		txnName := pw.Header().Get("SVN-Txn-Name")
		putReq := httptest.NewRequest("PUT", "/basic/!svn/txr/"+txnName+"/trunk/a.txt", strings.NewReader("hello"))
		putReq.Header.Set(headerSVNBaseMD5, "not-valid-hex")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, putReq)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("malformed base MD5 status = %d, want 400\nbody: %s", w.Code, w.Body.String())
		}
	})

	t.Run("nil tree returns ErrFSNotFound without panicking", func(t *testing.T) {
		q := request{ctx: t.Context(), r: httptest.NewRequest("PUT", "/a", nil)}
		if err := q.put("/a", svn.NodeNone); !errors.Is(err, svn.ErrFSNotFound) {
			t.Fatalf("put(nil tree) = %v, want ErrFSNotFound", err)
		}
		if _, err := q.readBase(nil, "/a", svn.NodeFile, ""); !errors.Is(err, svn.ErrFSNotFound) {
			t.Fatalf("readBase(nil tree) = %v, want ErrFSNotFound", err)
		}
	})
}

func TestLockEdgeCases(t *testing.T) {
	t.Run("nil lock and nil lockInfo are safe", func(t *testing.T) {
		q := request{w: httptest.NewRecorder()}
		q.lockHeaders(nil)
		if got := activeLock(nil, davDepthZero); got != "" {
			t.Fatalf("activeLock(nil) = %q, want empty", got)
		}
		var nilInfo *lockInfo
		if c, isDAV := nilInfo.comment(false); c != "" || isDAV {
			t.Fatalf("nil lockInfo.comment() = (%q, %v), want (\"\", false)", c, isDAV)
		}
	})

	t.Run("activeLock formats infinite and timed locks", func(t *testing.T) {
		gotInf := activeLock(&svn.Lock{Token: "opaquelocktoken:1", Comment: "a & b"}, davDepthInfinity) //nolint:gosec // synthetic WebDAV lock URI in test
		if !strings.Contains(gotInf, "<D:depth>infinity</D:depth>") ||
			!strings.Contains(gotInf, "<D:owner>a &amp; b</D:owner>") ||
			!strings.Contains(gotInf, "<D:timeout>Infinite</D:timeout>") ||
			!strings.Contains(gotInf, "<D:href>opaquelocktoken:1</D:href>") {
			t.Fatalf("unexpected infinite activeLock XML:\n%s", gotInf)
		}
		gotTimed := activeLock(&svn.Lock{ //nolint:gosec // synthetic WebDAV lock URI in test
			Token:          "opaquelocktoken:2",
			Comment:        `<ns0:owner xmlns:ns0="DAV:">raw</ns0:owner>`,
			IsDAVComment:   true,
			ExpirationDate: time.Now().Add(60 * time.Second),
		}, davDepthZero)
		if !strings.Contains(gotTimed, `<ns0:owner xmlns:ns0="DAV:">raw</ns0:owner>`) ||
			!strings.Contains(gotTimed, "<D:timeout>Second-") {
			t.Fatalf("unexpected timed activeLock XML:\n%s", gotTimed)
		}
	})
}
