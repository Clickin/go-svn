//go:build integration

package dav

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil/servers"
	"github.com/otuschhoff/go-svn/radav/davxml"
)

func TestCLICommit(t *testing.T) {
	root := loadDumps(t)
	u := startCLI(t, root, false) + "basic"
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "f"), []byte("content"), 0644); e != nil {
		t.Fatal(e)
	}
	for _, args := range []string{"svn mkdir @/new -m mkdir", "svn import f @/new/f -m import", "svn cp @/new @/copy -m copy", "svn mv @/copy/f @/copy/g -m move", "svn rm @/copy -m delete", "svn checkout @/new wc", "svn propset custom:key val wc/f", "svn commit wc -m props", "svnmucc -m batch mkdir @/batch put f @/batch/f propset custom:p val @/batch/f"} {
		a := strings.Fields(strings.ReplaceAll(args, "@", u))
		c := exec.Command(a[0], append([]string{"--non-interactive", "--username", "fixture", "--password", "fixture", "--config-dir", "cfg"}, a[1:]...)...)
		c.Dir = dir
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("%s: %v: %s", args, e, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "basic/hooks/pre-commit"), []byte("#!/bin/sh\necho 'blocked <message> &' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("svn", "mkdir", u+"/blocked", "-m", "blocked", "--non-interactive", "--username", "fixture", "--password", "fixture", "--config-dir", "cfg")
	c.Dir = dir
	if out, e := c.CombinedOutput(); e == nil || !bytes.Contains(out, []byte("blocked <message> &")) {
		t.Fatalf("pre-commit: %v: %s", e, out)
	}
}
func TestApacheCommit(t *testing.T) {
	roots := []string{loadDumps(t), loadDumps(t)}
	if err := filepath.Walk(roots[0], func(p string, i os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		return os.Chmod(p, i.Mode()|0666)
	}); err != nil {
		t.Fatal(err)
	}
	rules := filepath.Join(t.TempDir(), "authz")
	if err := os.WriteFile(rules, []byte("[/]\nfixture = rw\n[basic:/tags]\nfixture = r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	a := servers.StartDockerServers(t, roots[0], servers.DockerOptions{AuthzFile: rules})
	g := httptest.NewServer(&Handler{ParentPath: roots[1], MountPath: "/svn", AuthzFile: rules, User: func(*http.Request) string { return "fixture" }})
	defer g.Close()
	date := regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z`)
	var want []result
	var dump []byte
	for i, base := range []string{a.HTTPURL + "basic", g.URL + "/svn/basic"} {
		repo := filepath.Join(roots[i], "basic")
		out, e := exec.Command("svn", "info", "--xml", "file://"+repo+"/trunk/README.txt").Output()
		if e != nil {
			t.Fatal(e)
		}
		token := strings.Split(strings.Split(string(out), "<token>")[1], "</token>")[0]
		txn := ""
		index := 0
		do := func(method, p, body string, h ...string) {
			t.Helper()
			expand := func(s string) string { return strings.NewReplacer("@", base, "$", txn, "#", token).Replace(s) }
			r, e := http.NewRequest(method, expand("@"+p), strings.NewReader(expand(body)))
			if e != nil {
				t.Fatal(e)
			}
			r.SetBasicAuth("fixture", "fixture")
			r.Header.Set("User-Agent", "SVN/1.15.0")
			r.Header.Set("Accept-Encoding", "identity")
			if body != "" {
				r.Header.Set("Content-Type", "text/xml")
			}
			for j := 0; j < len(h); j += 2 {
				r.Header.Set(h[j], expand(h[j+1]))
			}
			resp, e := http.DefaultClient.Do(r)
			if e != nil {
				t.Fatal(e)
			}
			defer resp.Body.Close()
			data, e := io.ReadAll(resp.Body)
			if e != nil {
				t.Fatal(e)
			}
			hdr := http.Header{}
			for _, key := range []string{"SVN-Txn-Name", "SVN-VTxn-Name", "X-SVN-Result-Fulltext-MD5", "Location"} {
				if v := resp.Header.Get(key); v != "" {
					hdr.Set(key, strings.ReplaceAll(v, base, "@"))
				}
			}
			if method == "POST" {
				txn = hdr.Get("SVN-Txn-Name")
				if txn == "" {
					txn = hdr.Get("SVN-VTxn-Name")
				}
				if txn == "" {
					t.Fatalf("POST %d: %s", resp.StatusCode, data)
				}
			}
			x := result{status: resp.StatusCode, headers: hdr}
			if resp.StatusCode >= 400 && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
				x.body = regexp.MustCompile(`<address>.*</address>\n`).ReplaceAllString(string(data), "")
			}
			if strings.Contains(resp.Header.Get("Content-Type"), "xml") && len(data) > 0 {
				var doc tree
				if e = davxml.PropertyDecoder(data).Decode(&doc); e != nil {
					t.Fatal(e, string(data))
				}
				x.body = strings.ReplaceAll(date.ReplaceAllString(doc.canonical(), "DATE"), token, "TOKEN")
			}
			if i == 0 {
				want = append(want, x)
			} else if !reflect.DeepEqual(want[index], x) {
				t.Errorf("%s %s Apache %+v Go %+v", method, p, want[index], x)
			}
			index++
		}
		const post = "application/vnd.svn-skel"
		const merge = `<D:merge xmlns:D="DAV:" xmlns:S="svn:"><D:source><D:href>/svn/basic/!svn/txn/$</D:href></D:source><D:no-auto-merge/><D:no-checkout/>`
		const tx = "/!svn/txr/$"
		const patch = `<D:propertyupdate xmlns:D="DAV:" xmlns:C="http://subversion.tigris.org/xmlns/custom/"><D:set><D:prop><C:test>value</C:test></D:prop></D:set></D:propertyupdate>`
		do("PROPPATCH", "/!svn/rev/4", patch)
		if e = os.WriteFile(filepath.Join(repo, "hooks/pre-revprop-change"), []byte("#!/bin/sh\necho 'no <way> &' >&2\nexit 1\n"), 0755); e != nil {
			t.Fatal(e)
		}
		do("PROPPATCH", "/!svn/rev/4", patch)
		if e = os.WriteFile(filepath.Join(repo, "hooks/pre-revprop-change"), []byte("#!/bin/sh\nexit 0\n"), 0755); e != nil {
			t.Fatal(e)
		}
		do("PROPPATCH", "/!svn/rev/4", patch)
		do("PROPPATCH", "/!svn/rev/4", strings.NewReplacer("custom/", "svn/", "C:test", "C:date", "value", "Sat May 10 12:12:31 2008").Replace(patch))
		const cas = `<D:propertyupdate xmlns:D="DAV:" xmlns:C="http://subversion.tigris.org/xmlns/custom/" xmlns:V="http://subversion.tigris.org/xmlns/dav/"><D:set><D:prop><C:test V:absent="1"><V:old-value>wrong</V:old-value></C:test></D:prop></D:set></D:propertyupdate>`
		do("PROPPATCH", "/!svn/rev/4", cas)
		do("PROPPATCH", "/!svn/rev/4", strings.Replace(cas, "wrong", "value", 1))
		// posts/create_txn.c:84-99 doesn't apply the client property-name grammar.
		do("POST", "/!svn/me", "(create-txn-with-props (8 odd name value))", "Content-Type", post)
		do("DELETE", "/!svn/txn/$", "")
		do("POST", "/!svn/me", "(create-txn)", "Content-Type", post, "SVN-VTxn-Name", "test-id")
		do("PROPPATCH", "/!svn/vtxn/$", patch)
		do("PROPPATCH", "/!svn/vtxn/$", strings.ReplaceAll(strings.Replace(patch, "custom/", "svn/", 1), "C:test", "C:author"))
		do("MKCOL", "/!svn/vtxr/$/temp", "")
		do("PROPFIND", "/!svn/vtxn/$", `<D:propfind xmlns:D="DAV:" xmlns:C="http://subversion.tigris.org/xmlns/custom/"><D:prop><C:test/></D:prop></D:propfind>`, "Depth", "0")
		do("PROPFIND", "/!svn/vtxr/$/temp", "", "Depth", "0")
		do("PROPFIND", "/!svn/vtxr/$/trunk/run.sh", "", "Depth", "0")
		do("PROPFIND", "/!svn/vtxr/$/trunk/README.txt", "", "Depth", "0")
		do("PUT", "/!svn/vtxr/$/temp/f", "hello", "X-SVN-Result-Fulltext-MD5", "900150983cd24fb0d6963f7d28e17f72")
		do("PUT", "/!svn/vtxr/$/temp/f", "hello", "X-SVN-Base-Fulltext-MD5", "900150983cd24fb0d6963f7d28e17f72")
		do("COPY", "/trunk", "", "Destination", "@/!svn/vtxr/$/public", "Depth", "0")
		do("COPY", "/!svn/bc/4/trunk", "", "Destination", "@/!svn/vtxr/$/baseline", "Depth", "infinity")
		do("MKCOL", "/!svn/vtxr/$/trunk/child", "")
		do("PROPPATCH", "/!svn/vtxr/$/trunk", patch, "X-SVN-Version-Name", "2")
		do("DELETE", "/!svn/vtxn/$", "")
		do("POST", "/!svn/me", "(create-txn-with-props (svn:log test svn:txn-user-agent agent))", "Content-Type", post)
		do("MKCOL", tx+"/tags/no", "")
		do("MKCOL", tx+"/new", "")
		do("MKCOL", tx+"/new", "")
		do("DELETE", tx+"/absent", "")
		do("COPY", "/!svn/bc/4/trunk", "", "Destination", "@"+tx+"/tags/forbidden", "Depth", "infinity")
		do("PUT", tx+"/new/f", "hello", "Content-Type", "text/plain")
		do("PROPPATCH", tx+"/new/f", patch)
		do("PROPFIND", tx+"/new/f", "", "Depth", "0")
		do("PROPFIND", tx+"/new/f", `<D:propfind xmlns:D="DAV:" xmlns:C="http://subversion.tigris.org/xmlns/custom/"><D:prop><C:test/><D:getcontentlength/></D:prop></D:propfind>`, "Depth", "0")
		do("COPY", "/!svn/rvr/2/trunk/README.txt", "", "Destination", "@"+tx+"/missing/child", "Overwrite", "F")
		do("COPY", "/!svn/rvr/2/trunk/README.txt", "", "Destination", "@"+tx+"/new/copy", "Overwrite", "F")
		do("DELETE", tx+"/branches", "")
		do("PUT", tx+"/trunk/README.txt", "bad", "X-SVN-Version-Name", "0")
		do("PUT", tx+"/trunk/README.txt", "bad")
		do("PUT", tx+"/trunk/README.txt", "SVN\x00\x00\x00\x03\x01\x03\x83abc", "Content-Type", davxml.Svndiff, "If", "<@/trunk/README.txt> (<#>)", "X-SVN-Result-Fulltext-MD5", "900150983cd24fb0d6963f7d28e17f72")
		do("MERGE", "", merge+`<S:lock-token-list><S:lock><S:lock-path>trunk/README.txt</S:lock-path><S:lock-token>#</S:lock-token></S:lock></S:lock-token-list></D:merge>`, "X-SVN-Options", "release-locks no-merge-response")
		out, e = exec.Command("svn", "info", "--xml", "file://"+repo+"/trunk/README.txt").Output()
		if e != nil || bytes.Contains(out, []byte("<lock>")) {
			t.Fatalf("release-locks: %v %s", e, out)
		}
		if e = os.WriteFile(filepath.Join(repo, "hooks/post-commit"), []byte("#!/bin/sh\necho warning >&2\nexit 1\n"), 0755); e != nil {
			t.Fatal(e)
		}
		do("POST", "/!svn/me", "(create-txn)", "Content-Type", post)
		do("PUT", tx+"/new/f", "first")
		first := txn
		do("POST", "/!svn/me", "(create-txn)", "Content-Type", post)
		do("PUT", tx+"/new/f", "second")
		do("MERGE", "", merge+"</D:merge>")
		txn = first
		do("MERGE", "", merge+"</D:merge>")
		do("DELETE", "/!svn/txn/$", "")
		if e = os.WriteFile(filepath.Join(repo, "hooks/pre-commit"), []byte("#!/bin/sh\necho rejected >&2\nexit 1\n"), 0755); e != nil {
			t.Fatal(e)
		}
		do("POST", "/!svn/me", "(create-txn)", "Content-Type", post)
		do("MKCOL", tx+"/reject", "")
		do("MERGE", "", merge+"</D:merge>")
		data, e := exec.Command("svnadmin", "dump", "-q", "-r5:HEAD", "--incremental", repo).Output()
		if e != nil {
			t.Fatal(e)
		}
		data = date.ReplaceAll(data, []byte("DATE"))
		if i == 0 {
			dump = data
		} else if !bytes.Equal(dump, data) {
			t.Errorf("Apache dump %s\nGo %s", dump, data)
		}
	}
}
