package radav

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/svn"
)

func TestListCancellationInsideFilteredDirectory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("SVN-Repository-Root", "/repo")
			w.Header().Set("SVN-Repository-UUID", "uuid")
			w.Header().Set("SVN-Youngest-Rev", "3")
			w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
			return
		}
		const dir = `<D:resourcetype><D:collection/></D:resourcetype>`
		const file = `<D:resourcetype/><D:getcontentlength>9</D:getcontentlength>`
		p := r.URL.Path
		body := propResponseXML(p, dir)
		if p == "/repo/!svn/rvr/3/trunk" {
			body += propResponseXML(p+"/sub", dir)
		} else {
			body += propResponseXML(p+"/a.txt", file) + propResponseXML(p+"/b.txt", file)
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, multistatusXML(body))
	}))
	defer server.Close()
	session := openTestSession(t, server.URL+"/repo")
	defer testutil.Close(t, session)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := session.List(ctx, "trunk", 3, []string{"*.txt"}, svn.DepthInfinity, svn.DirentKind, func(name string, entry *svn.Dirent) error {
		if name != "/trunk/sub/a.txt" || entry.Path != name || entry.Kind != svn.NodeFile || entry.Size != 0 {
			t.Fatalf("unexpected entry %q: %+v", name, entry)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("List returned %v, want cancellation", err)
	}
}

func TestReparentRejectsQueryAndFragment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("SVN-Repository-Root", "/repo")
			w.Header().Set("SVN-Repository-UUID", "uuid")
			w.Header().Set("SVN-Youngest-Rev", "1")
			w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	session := openTestSession(t, server.URL+"/repo")
	defer testutil.Close(t, session)
	for _, bad := range []string{server.URL + "/repo/trunk?p=1", server.URL + "/repo/trunk#frag"} {
		if err := session.Reparent(t.Context(), bad); !errors.Is(err, svn.ErrRAIllegalURL) {
			t.Fatalf("Reparent(%q) = %v, want ErrRAIllegalURL", bad, err)
		}
	}
	if err := session.Unlock(t.Context(), map[string]string{"file.txt": "tok>en"}, false, nil); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("Unlock with invalid token = %v, want ErrIncorrectParams", err)
	}
}

func TestEmptyOldRevpropCASAndStrictLockTimeout(t *testing.T) {
	t.Parallel()
	// Empty []byte{} oldValue must not turn into V:absent="true" in atomic PROPPATCH.
	xmlBody, err := revisionPropertyUpdateXML("custom:empty", []byte("next"), []byte{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(xmlBody), "absent") || !strings.Contains(string(xmlBody), "old-value") {
		t.Fatalf("empty oldValue XML = %s", xmlBody)
	}

	// RFC 4918 Second-<uint32> rejects negative and Go duration suffixes.
	for _, badTimeout := range []string{"Second--5", "Second-1h30m"} {
		resp := &http.Response{
			Header: make(http.Header),
			Body:   io.NopCloser(strings.NewReader(`<?xml version="1.0"?><D:prop xmlns:D="DAV:"><D:lockdiscovery><D:activelock><D:timeout>` + badTimeout + `</D:timeout><D:locktoken><D:href>opaquelocktoken:1</D:href></D:locktoken></D:activelock></D:lockdiscovery></D:prop>`)),
		}
		if _, decodeErr := decodeLock(resp, "f"); !errors.Is(decodeErr, svn.ErrRADAVMalformedData) {
			t.Fatalf("decodeLock(%q) = %v, want ErrRADAVMalformedData", badTimeout, decodeErr)
		}
	}
}
