package radav

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestAnchoredListAndMissingLocks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "OPTIONS":
			w.Header().Set("SVN-Repository-Root", "/repo")
			w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
		case "REPORT":
			http.NotFound(w, r)
		case "PROPFIND":
			w.WriteHeader(207)
			p := r.URL.Path
			body := propResponseXML(p, "<D:resourcetype/>")
			if strings.HasSuffix(p, "/A") {
				body = propResponseXML(p, "<D:resourcetype><D:collection/></D:resourcetype>")
				if r.Header.Get("Depth") == "1" {
					body += propResponseXML(p+"/f", "<D:resourcetype/>") + propResponseXML(p+"/B", "<D:resourcetype><D:collection/></D:resourcetype>")
				}
			}
			io.WriteString(w, multistatusXML(body))
		}
	}))
	defer server.Close()
	s := openTestSession(t, server.URL+"/repo/A")
	ctx := context.Background()
	for name, want := range map[string]string{"": "/A /A/f", "f": "/A/f"} {
		var paths []string
		err := s.List(ctx, name, 1, nil, svn.DepthFiles, svn.DirentKind, func(p string, d *svn.Dirent) error { paths = append(paths, p); return nil })
		if err != nil || strings.Join(paths, " ") != want {
			t.Errorf("%q: %v %v", name, paths, err)
		}
	}
	if _, _, err := s.GetFile(ctx, "", 1, io.Discard, true); !errors.Is(err, svn.ErrFSNotFile) {
		t.Errorf("directory: %v", err)
	}
	if locks, err := s.GetLocks(ctx, "gone", svn.DepthEmpty); err != nil || len(locks) != 0 {
		t.Errorf("locks %v %v", locks, err)
	}
}

func TestDiscoveryFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(strings.Join(r.Header.Values("DAV"), ","), "svn/mergeinfo") {
			t.Error("missing capabilities")
		}
		switch r.URL.Path {
		case "/temp":
			http.Redirect(w, r, "/new", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusMovedPermanently)
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	for p, want := range map[string]svn.Code{"/temp": svn.ErrRASessionURLMismatch, "/loop": svn.ErrClientCycleDetected, "/new": svn.ErrRADAVOptionsReqFailed} {
		_, _, err := openSession(context.Background(), mustURL(t, server.URL+p), nil)
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestDAVDiagnostics(t *testing.T) {
	r := httptest.NewRecorder()
	r.WriteHeader(403)
	resp := r.Result()
	resp.Request = httptest.NewRequest("OPTIONS", "http://example.org/repo/A", nil)
	if err := responseError(resp); !errors.Is(err, svn.ErrRADAVForbidden) || !strings.Contains(err.Error(), "/repo/A") {
		t.Error(err)
	}
	for status, want := range map[int]string{400: "No lock on path", 405: "doesn't exist in HEAD revision"} {
		r := httptest.NewRecorder()
		r.WriteHeader(status)
		if err := lockStatusError(r.Result(), "f"); !strings.Contains(err.Error(), want) {
			t.Error(err)
		}
	}
	r = httptest.NewRecorder()
	r.WriteHeader(207)
	io.WriteString(r, multistatusXML("<D:response><D:propstat><D:status>HTTP/1.1 500 (status)</D:status><D:responsedescription>pre-revprop-change failed</D:responsedescription></D:propstat></D:response>"))
	if err := checkProppatchResponse(r.Result()); err == nil || !strings.Contains(err.Error(), "pre-revprop-change") {
		t.Error(err)
	}
}
