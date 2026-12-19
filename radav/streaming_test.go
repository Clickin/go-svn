package radav

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/ra"
)

func TestFileRevsStreamsLargeDelta(t *testing.T) {
	content := bytes.Repeat([]byte("0123456789abcdef"), (11<<20)/16+1)
	content = content[:11<<20]
	var svndiff bytes.Buffer
	writer := delta.NewSvndiffWriter(&svndiff, 1, zlib.BestSpeed)
	if _, err := delta.SendContents(content, writer); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method == "OPTIONS" {
			response.Header().Set("SVN-Repository-Root", "/repo")
			response.Header().Set("SVN-Repository-UUID", "uuid")
			response.Header().Set("SVN-Youngest-Rev", "1")
			response.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
			return
		}
		_, _ = io.WriteString(response, `<S:file-revs-report xmlns:S="svn:"><S:file-rev path="/large" rev="1"><S:txdelta>`)
		encoder := base64.NewEncoder(base64.StdEncoding, response)
		_, _ = encoder.Write(svndiff.Bytes())
		_ = encoder.Close()
		_, _ = io.WriteString(response, `</S:txdelta></S:file-rev></S:file-revs-report>`)
	}))
	defer server.Close()
	session := openTestSession(t, server.URL+"/repo")
	var output bytes.Buffer
	err := session.GetFileRevs(context.Background(), "large", 1, 1, false, func(_ context.Context, revision ra.FileRevision) error {
		if revision.Delta == nil {
			t.Fatal("missing delta")
		}
		_, err := delta.Apply(nil, &output, revision.Delta, nil)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.Bytes(), content) {
		t.Fatalf("content length=%d, want %d", output.Len(), len(content))
	}
}

func TestReportRejectsExcessiveXMLNesting(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method == "OPTIONS" {
			response.Header().Set("SVN-Repository-Root", "/repo")
			response.Header().Set("SVN-Repository-UUID", "uuid")
			response.Header().Set("SVN-Youngest-Rev", "1")
			response.Header().Set("SVN-Rev-Root-Stub", "/repo/!svn/rvr")
			return
		}
		_, _ = io.WriteString(response, strings.Repeat("<a>", 10_001)+strings.Repeat("</a>", 10_001))
	}))
	defer server.Close()
	session := openTestSession(t, server.URL+"/repo")
	if _, err := session.DatedRevision(context.Background(), time.Now()); err == nil {
		t.Fatal("deeply nested response was accepted")
	}
}

func FuzzMultistatusXML(fuzzer *testing.F) {
	fuzzer.Add([]byte(multistatusXML(propResponseXML("/repo", `<D:version-name>1</D:version-name>`))))
	fuzzer.Add([]byte(`<D:multistatus xmlns:D="DAV:"><D:response>`))
	fuzzer.Fuzz(func(t *testing.T, data []byte) {
		var response multistatus
		_ = xml.Unmarshal(data, &response)
		for _, item := range response.Responses {
			_, _ = versionedProps(successfulProperties(item))
		}
	})
}

func TestDriveRejectsBadDeltaBeforeReadingWholeElement(t *testing.T) {
	body := strings.NewReader(`<S:update-report xmlns:S="svn:" send-all="true"><S:open-directory rev="1"><S:add-file name="f"><S:txdelta>` + strings.Repeat("A", 1<<20) + `</S:txdelta></S:add-file></S:open-directory></S:update-report>`)
	r := bufio.NewReader(body)
	err := (&Session{}).driveEditor(t.Context(), r, xml.NewDecoder(r), delta.Noop(), "update", true)
	if err == nil || body.Len() < 512<<10 {
		t.Fatalf("unread=%d err=%v", body.Len(), err)
	}
}

func TestEditorDeltaXMLBoundaries(t *testing.T) {
	for _, s := range []string{" U1ZOAA==  ", "U1Z<!--split-->OAA==", "U1ZOAA=&#61;", "<![CDATA[U1ZOAA==]]>"} {
		r := bufio.NewReader(strings.NewReader("<delta>" + s + "</delta><next/>"))
		decoder := xml.NewDecoder(r)
		if _, err := decoder.Token(); err != nil {
			t.Fatal(err)
		}
		text := &deltaText{r: r, decoder: decoder}
		if err := applyEncodedDelta(t.Context(), &recordingDAVFile{editor: &recordingDAVEditor{}}, "", text); err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if tok, err := decoder.Token(); err != nil || tok.(xml.StartElement).Name.Local != "next" {
			t.Errorf("after %q: %v %v", s, tok, err)
		}
	}
}
