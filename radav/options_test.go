package radav

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestOpenDiscoversRedirectedRepository(t *testing.T) {
	var advanced atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/repo" {
			http.Redirect(writer, request, "/repo/", http.StatusMovedPermanently)
			return
		}
		if request.Method != "OPTIONS" || request.Header.Get("User-Agent") != userAgent {
			t.Fatalf("request=%s user-agent=%q", request.Method, request.Header.Get("User-Agent"))
		}
		body, _ := io.ReadAll(request.Body)
		if !strings.Contains(string(body), "activity-collection-set") {
			t.Fatalf("body=%q", body)
		}
		writer.Header().Set("SVN-Repository-Root", "/repo/")
		writer.Header().Set("SVN-Repository-UUID", "uuid")
		writer.Header().Set("SVN-Youngest-Rev", "12")
		if advanced.Load() {
			writer.Header().Set("SVN-Youngest-Rev", "13")
		}
		writer.Header().Set("SVN-Me-Resource", "/repo/!svn/me")
		writer.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
		writer.Header().Set("DAV", "1, 2, http://subversion.tigris.org/xmlns/dav/svn/depth, http://subversion.tigris.org/xmlns/dav/svn/mergeinfo, http://subversion.tigris.org/xmlns/dav/svn/svndiff2")
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	session, corrected, err := openSession(context.Background(), mustURL(t, server.URL+"/repo"), &ra.Callbacks{})
	if err != nil {
		t.Fatal(err)
	}
	if corrected != server.URL+"/repo/" || session.URL() != corrected {
		t.Fatalf("corrected=%q session=%q", corrected, session.URL())
	}
	if root, _ := session.RepositoryRoot(context.Background()); root != server.URL+"/repo/" {
		t.Fatalf("root=%q", root)
	}
	if uuid, _ := session.UUID(context.Background()); uuid != "uuid" {
		t.Fatalf("uuid=%q", uuid)
	}
	if revision, _ := session.LatestRevision(context.Background()); revision != 12 {
		t.Fatalf("revision=%d", revision)
	}
	advanced.Store(true)
	if r, err := session.LatestRevision(t.Context()); r != 13 || err != nil {
		t.Fatalf("after external commit: %d %v", r, err)
	}
	if capable, _ := session.HasCapability(t.Context(), ra.CapabilityCommitRevprops); !capable {
		t.Fatal("missing commit-revprops")
	}
	if capable, _ := session.HasCapability(context.Background(), ra.CapabilityDepth); !capable {
		t.Fatal("depth capability not discovered")
	}
	if capable, _ := session.HasCapability(context.Background(), ra.CapabilitySvndiff2); !capable {
		t.Fatal("svndiff2 capability not discovered")
	}
}

func TestLatestRevisionAfterReparentToForbiddenRoot(t *testing.T) {
	var committed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "OPTIONS" || r.URL.Path != "/repo/public" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("SVN-Repository-Root", "/repo")
		w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
		w.Header().Set("SVN-Youngest-Rev", "1")
		if committed.Load() {
			w.Header().Set("SVN-Youngest-Rev", "2")
		}
	}))
	defer server.Close()

	root := server.URL + "/repo"
	session, _, err := openSession(t.Context(), mustURL(t, root+"/public"), &ra.Callbacks{})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Reparent(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	committed.Store(true)
	if head, err := session.LatestRevision(t.Context()); err != nil || head != 2 {
		t.Fatalf("after external commit: %d %v", head, err)
	}
	if session.URL() != root {
		t.Fatalf("editor anchor changed to %q", session.URL())
	}
}

func TestDiscoveryRejectsMalformedYoungestRevision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("SVN-Youngest-Rev", "bad")
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	_, _, err := openSession(context.Background(), mustURL(t, server.URL), &ra.Callbacks{})
	if !errors.Is(err, svn.ErrRADAVResponseHeaderBadness) {
		t.Fatalf("error=%v", err)
	}
}

func TestResponseErrorUsesSVNCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(writer, `<D:error xmlns:D="DAV:" xmlns:S="svn:"><S:human-readable errcode="160013">missing path</S:human-readable></D:error>`)
	}))
	defer server.Close()
	transport, err := newTransport(nil, "example.test")
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.request(context.Background(), "GET", server.URL, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = responseError(response)
	drainAndClose(response.Body)
	if !errors.Is(err, svn.Code(160013)) || !strings.Contains(err.Error(), "missing path") {
		t.Fatalf("error=%v", err)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestCloseIdlePool(t *testing.T) {
	for _, shared := range []bool{false, true} {
		closed := make(chan struct{}, 1)
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("SVN-Repository-Root", "/repo")
			w.Header().Set("SVN-Repository-UUID", "uuid")
			w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
		}))
		srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
			if s == http.StateClosed {
				select {
				case closed <- struct{}{}:
				default:
				}
			}
		}
		srv.Start()
		defer srv.Close()
		cb := &ra.Callbacks{}
		if shared {
			cb.HTTP = srv.Client()
		}
		session, _, err := openSession(t.Context(), mustURL(t, srv.URL+"/repo"), cb)
		if err != nil {
			t.Fatal(err)
		}
		session.Close()
		if shared {
			select {
			case <-closed:
				t.Fatal("closed shared pool")
			case <-time.After(50 * time.Millisecond):
			}
		} else {
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("idle pool still open")
			}
		}
	}
}
