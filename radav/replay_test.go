package radav

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/svn"
)

func TestReplayXML(t *testing.T) {
	const start = `<editor-report xmlns="svn:">`
	const root = `<open-root rev="-1"/>`
	const file = root + `<add-file name="f"/>`
	const closeFile = `<close-file/><close-directory/>`
	const end = `</editor-report>`
	for name, report := range map[string]string{
		"wrong root":          `<update-report xmlns="svn:"/>`,
		"truncated":           start + root,
		"extra root":          start + end + start + end,
		"unclosed":            start + root + end,
		"duplicate root":      start + root + `<close-directory/>` + root + `<close-directory/>` + end,
		"missing rev":         start + `<target-revision/>` + end,
		"bad rev":             start + `<open-root rev="x"/><close-directory/>` + end,
		"missing name":        start + root + `<add-file/>` + closeFile + end,
		"missing copy rev":    start + root + `<add-file name="f" copyfrom-path="/src"/>` + closeFile + end,
		"missing prop name":   start + file + `<change-file-prop/>` + closeFile + end,
		"wrong node":          start + file + `<change-dir-prop name="p"/>` + closeFile + end,
		"absent outside root": start + `<absent-file name="f"/>` + end,
		"bad base64":          start + file + `<apply-textdelta>!!!!</apply-textdelta>` + closeFile + end,
		"truncated delta":     start + file + `<apply-textdelta>U1ZOAAAB</apply-textdelta>` + closeFile + end,
		// svndiff0, one new-data window containing "abc".
		"valid": start + file + "<apply-textdelta>U1ZOAAAA\nAwEDg2FiYw==</apply-textdelta>" + closeFile + end,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "OPTIONS" {
					w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
					return
				}
				_, _ = io.WriteString(w, report)
			}))
			defer server.Close()
			editor := &recordingDAVEditor{}
			err := openTestSession(t, server.URL+"/repo").Replay(t.Context(), 1, 0, true, editor)
			calls := strings.Join(editor.calls, ",")
			if name == "valid" {
				if err != nil || calls != "root:-1,add-file:f,delta:3,delta-close,close-file,close-dir" {
					t.Fatalf("calls=%s err=%v", calls, err)
				}
			} else if err == nil || !strings.HasSuffix(calls, "abort") {
				t.Fatalf("calls=%s err=%v", calls, err)
			}
		})
	}
}

func TestReplayRangeResource(t *testing.T) {
	for _, advertised := range []bool{false, true} {
		const resource = "/repo/!svn/rev/3"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "OPTIONS":
				w.Header().Set("SVN-Repository-Root", "/repo")
				w.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
				w.Header().Set("SVN-Rev-Stub", "/repo/!svn/rev")
				if advertised {
					w.Header().Set("DAV", "http://subversion.tigris.org/xmlns/dav/svn/replay-rev-resource")
				}
			case "PROPFIND":
				if r.URL.Path != resource {
					t.Errorf("PROPFIND %s", r.URL)
				}
				w.WriteHeader(http.StatusMultiStatus)
				_, _ = io.WriteString(w, multistatusXML(propResponseXML(resource, `<C:id V:encoding="base64">AAE=</C:id>`)))
			case "REPORT":
				body, _ := io.ReadAll(r.Body)
				path, include, exclude := "/repo/a & b", "<S:revision>3</S:revision>", "<S:include-path>"
				if advertised {
					path, include, exclude = resource, "<S:include-path>a &amp; b</S:include-path>", "<S:revision>"
				}
				if r.URL.Path != path || !strings.Contains(string(body), include) || strings.Contains(string(body), exclude) {
					t.Errorf("REPORT %s %s", r.URL, body)
				}
				_, _ = io.WriteString(w, `<editor-report xmlns="svn:"><target-revision rev="3"/></editor-report>`)
			}
		}))
		defer server.Close()
		s := openTestSession(t, server.URL+"/repo/a%20%26%20b")
		e := &recordingDAVEditor{}
		finished := false
		err := s.ReplayRange(t.Context(), 3, 3, 0, true, func(r svn.Revnum, p svn.Props) (delta.Editor, error) {
			if r != 3 || string(p["id"]) != "\x00\x01" {
				t.Fatalf("begin %d %v", r, p)
			}
			p["id"][0] = 1
			return e, nil
		}, func(r svn.Revnum, p svn.Props, editor delta.Editor) error {
			if r != 3 || string(p["id"]) != "\x00\x01" || editor != e || strings.Join(e.calls, ",") != "target:3" {
				t.Fatalf("finish %d %v %v", r, p, e.calls)
			}
			finished = true
			return nil
		})
		if err != nil || !finished {
			t.Fatalf("finished=%t err=%v", finished, err)
		}
	}
}
