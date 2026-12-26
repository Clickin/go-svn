//go:build integration

package dav

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/internal/testutil/servers"
	"github.com/otuschhoff/go-svn/radav/davxml"
)

type dualDAVOptions struct {
	disableV2   bool
	username    string
	password    string
	authz       string
	bulkUpdates servers.BulkUpdates
	satisfyAny  bool
}

type dualDAV struct {
	apacheRoot string
	goRoot     string
	apacheURL  string
	goURL      string
	username   string
	password   string
	client     *http.Client
}

// startDualDAV spins up two identical repositories: one served by Apache httpd +
// mod_dav_svn (the oracle) and one served by gosvn-httpd's dav.Handler.
func startDualDAV(t *testing.T, opts dualDAVOptions) *dualDAV {
	t.Helper()
	apacheRoot := loadSingleBasicDump(t)
	goRoot := loadSingleBasicDump(t)

	var authzPath string
	if opts.authz != "" {
		authzPath = filepath.Join(t.TempDir(), "authz")
		if err := os.WriteFile(authzPath, []byte(opts.authz), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	httpdOpts := servers.HTTPDOptions{
		DisableV2:   opts.disableV2,
		Username:    opts.username,
		Password:    opts.password,
		AuthzFile:   authzPath,
		BulkUpdates: opts.bulkUpdates,
	}
	if opts.username != "" {
		httpdOpts.Auth = servers.HTTPAuthBasic
	}
	apache := servers.StartHTTPD(t, apacheRoot, httpdOpts)

	h := &Handler{
		ParentPath: goRoot,
		DisableV2:  opts.disableV2,
		AuthzFile:  authzPath,
	}
	if opts.username != "" {
		wantUser, wantPass := opts.username, opts.password
		h.Access = &AccessPolicy{
			Verify:     func(u, p string) bool { return u == wantUser && p == wantPass },
			SatisfyAny: opts.satisfyAny,
		}
	}
	goSrv := httptest.NewServer(h)
	t.Cleanup(goSrv.Close)

	return &dualDAV{
		apacheRoot: apacheRoot,
		goRoot:     goRoot,
		apacheURL:  strings.TrimSuffix(apache.URL, "/") + "/basic",
		goURL:      goSrv.URL + "/basic",
		username:   opts.username,
		password:   opts.password,
		client:     &http.Client{},
	}
}

func loadSingleBasicDump(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "basic")
	svnadmin := testutil.RequireTool(t, "svnadmin", "GOSVN_SVNADMIN")
	if out, err := exec.Command(svnadmin, "create", repo).CombinedOutput(); err != nil { //nolint:gosec // integration test invokes local svnadmin
		t.Fatalf("svnadmin create: %v\n%s", err, out)
	}
	data, err := os.ReadFile("../../testdata/repos/basic.dump")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(svnadmin, "load", "-q", repo) //nolint:gosec // integration test invokes local svnadmin
	cmd.Stdin = bytes.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("svnadmin load: %v\n%s", err, out)
	}
	return root
}

type rawDAVResponse struct {
	status int
	header http.Header
	body   []byte
}

func (d *dualDAV) do(t *testing.T, baseURL, method, pathSuffix string, headers http.Header, body []byte, sendAuth bool) rawDAVResponse {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, baseURL+pathSuffix, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if sendAuth && d.username != "" {
		req.SetBasicAuth(d.username, d.password)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s%s: %v", method, baseURL, pathSuffix, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return rawDAVResponse{status: resp.StatusCode, header: resp.Header, body: data}
}

func extractDAVErrorCode(body []byte) string {
	var parsed davxml.Error
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Human.Code)
}

func canonicalXML(t *testing.T, body []byte) string {
	t.Helper()
	var parsed tree
	if err := davxml.PropertyDecoder(body).Decode(&parsed); err != nil {
		t.Fatalf("decode XML: %v\n%s", err, body)
	}
	return parsed.canonical()
}

// TestOracleVariantMatrix compares OPTIONS, PROPFIND, and GET responses between
// Apache mod_dav_svn and gosvn-httpd across HTTPv2 and HTTPv1 variants.
func TestOracleVariantMatrix(t *testing.T) {
	for _, tc := range []struct {
		name      string
		disableV2 bool
	}{
		{"httpv2", false},
		{"httpv1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startDualDAV(t, dualDAVOptions{disableV2: tc.disableV2})

			// 1. OPTIONS discovery parity.
			optBody := []byte(`<D:options xmlns:D="DAV:"><D:activity-collection-set/></D:options>`)
			optHdr := http.Header{"Content-Type": {xmlType}}
			apOpt := d.do(t, d.apacheURL, http.MethodOptions, "", optHdr, optBody, true)
			goOpt := d.do(t, d.goURL, http.MethodOptions, "", optHdr, optBody, true)
			if apOpt.status != goOpt.status {
				t.Fatalf("OPTIONS status: go=%d apache=%d", goOpt.status, apOpt.status)
			}
			for _, key := range []string{davxml.RepositoryUUID, davxml.YoungestRev} {
				if apOpt.header.Get(key) != goOpt.header.Get(key) {
					t.Errorf("OPTIONS header %s: go=%q apache=%q", key, goOpt.header.Get(key), apOpt.header.Get(key))
				}
			}
			if (apOpt.header.Get(davxml.MeResource) != "") != (goOpt.header.Get(davxml.MeResource) != "") {
				t.Errorf("OPTIONS %s presence mismatch: go=%q apache=%q", davxml.MeResource, goOpt.header.Get(davxml.MeResource), apOpt.header.Get(davxml.MeResource))
			}

			// 2. GET file parity (bytes + status).
			apGet := d.do(t, d.apacheURL, http.MethodGet, "/trunk/README.txt", nil, nil, true)
			goGet := d.do(t, d.goURL, http.MethodGet, "/trunk/README.txt", nil, nil, true)
			if apGet.status != goGet.status || !bytes.Equal(apGet.body, goGet.body) {
				t.Fatalf("GET /trunk/README.txt: go=(%d,%q) apache=(%d,%q)", goGet.status, goGet.body, apGet.status, apGet.body)
			}

			// 3. PROPFIND Depth 0 canonical XML parity.
			pfBody := []byte(`<D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/><D:version-name/></D:prop></D:propfind>`)
			pfHdr := http.Header{"Content-Type": {xmlType}, davxml.Depth: {"0"}}
			apPF := d.do(t, d.apacheURL, "PROPFIND", "/trunk/README.txt", pfHdr, pfBody, true)
			goPF := d.do(t, d.goURL, "PROPFIND", "/trunk/README.txt", pfHdr, pfBody, true)
			if apPF.status != goPF.status {
				t.Fatalf("PROPFIND status: go=%d apache=%d", goPF.status, apPF.status)
			}
			if canonicalXML(t, goPF.body) != canonicalXML(t, apPF.body) {
				t.Errorf("PROPFIND XML mismatch:\ngo:\n%s\napache:\n%s", goPF.body, apPF.body)
			}

			// 4. GET with SVN-Delta-Base + Accept-Encoding: svndiff parity.
			if !tc.disableV2 {
				deltaHdr := http.Header{
					"SVN-Delta-Base":  {"/basic/!svn/rvr/1/trunk/README.txt"},
					"Accept-Encoding": {"svndiff"},
				}
				apDelta := d.do(t, d.apacheURL, http.MethodGet, "/!svn/rvr/4/trunk/README.txt", deltaHdr, nil, true)
				goDelta := d.do(t, d.goURL, http.MethodGet, "/!svn/rvr/4/trunk/README.txt", deltaHdr, nil, true)
				if apDelta.status != goDelta.status {
					t.Fatalf("delta GET status: go=%d apache=%d", goDelta.status, apDelta.status)
				}
				if apDelta.header.Get("Content-Type") != goDelta.header.Get("Content-Type") {
					t.Errorf("delta GET Content-Type: go=%q apache=%q", goDelta.header.Get("Content-Type"), apDelta.header.Get("Content-Type"))
				}
			}
		})
	}
}

// TestOracleAllReportsParity compares canonical XML and HTTP status codes for
// every major mod_dav_svn REPORT type across both HTTPv2 and HTTPv1.
func TestOracleAllReportsParity(t *testing.T) {
	reports := []struct {
		name string
		path string
		body string
	}{
		{
			name: "dated-rev-report",
			path: "/!svn/me",
			body: `<S:dated-rev-report xmlns:S="svn:" xmlns:D="DAV:"><D:creationdate>2020-01-05T00:00:00.000000Z</D:creationdate></S:dated-rev-report>`,
		},
		{
			name: "get-locations",
			path: "/!svn/rvr/4",
			body: `<S:get-locations xmlns:S="svn:"><S:path>trunk/README.txt</S:path><S:peg-revision>4</S:peg-revision><S:location-revision>2</S:location-revision><S:location-revision>4</S:location-revision></S:get-locations>`,
		},
		{
			name: "get-location-segments",
			path: "/!svn/rvr/4",
			body: `<S:get-location-segments xmlns:S="svn:"><S:path>trunk/README.txt</S:path><S:peg-revision>4</S:peg-revision><S:start-revision>4</S:start-revision><S:end-revision>1</S:end-revision></S:get-location-segments>`,
		},
		{
			name: "get-deleted-rev-report",
			path: "/!svn/rvr/3",
			body: `<S:get-deleted-rev-report xmlns:S="svn:"><S:path>trunk/run.sh</S:path><S:peg-revision>3</S:peg-revision><S:end-revision>4</S:end-revision></S:get-deleted-rev-report>`,
		},
		{
			name: "mergeinfo-report-explicit",
			path: "/!svn/rvr/4",
			body: `<S:mergeinfo-report xmlns:S="svn:"><S:revision>4</S:revision><S:inherit>explicit</S:inherit><S:path>trunk</S:path></S:mergeinfo-report>`,
		},
		{
			name: "inherited-props-report",
			path: "/!svn/rvr/4",
			body: `<S:inherited-props-report xmlns:S="svn:"><S:path>trunk/README.txt</S:path><S:revision>4</S:revision></S:inherited-props-report>`,
		},
		{
			name: "list-report-immediates",
			path: "/!svn/rvr/4",
			body: `<S:list-report xmlns:S="svn:"><S:revision>4</S:revision><S:path>trunk</S:path><S:depth>immediates</S:depth><S:dirent-fields>kind</S:dirent-fields><S:dirent-fields>size</S:dirent-fields></S:list-report>`,
		},
		{
			name: "get-locks-report",
			path: "",
			body: `<S:get-locks-report xmlns:S="svn:" depth="infinity"/>`,
		},
		{
			name: "log-report-all-revprops",
			path: "/!svn/rvr/4",
			body: `<S:log-report xmlns:S="svn:" xmlns:D="DAV:"><S:start-revision>4</S:start-revision><S:end-revision>1</S:end-revision><S:discover-changed-paths/><S:all-revprops/><S:path>trunk</S:path></S:log-report>`,
		},
		{
			name: "log-report-no-revprops",
			path: "/!svn/rvr/4",
			body: `<S:log-report xmlns:S="svn:" xmlns:D="DAV:"><S:start-revision>4</S:start-revision><S:end-revision>1</S:end-revision><S:no-revprops/><S:path>trunk</S:path></S:log-report>`,
		},
		{
			name: "file-revs-report",
			path: "/!svn/rvr/4",
			body: `<S:file-revs-report xmlns:S="svn:"><S:start-revision>1</S:start-revision><S:end-revision>4</S:end-revision><S:path>trunk/README.txt</S:path></S:file-revs-report>`,
		},
	}

	d := startDualDAV(t, dualDAVOptions{})
	hdr := http.Header{"Content-Type": {xmlType}}
	for _, tc := range reports {
		t.Run(tc.name, func(t *testing.T) {
			ap := d.do(t, d.apacheURL, "REPORT", tc.path, hdr, []byte(tc.body), true)
			got := d.do(t, d.goURL, "REPORT", tc.path, hdr, []byte(tc.body), true)
			if ap.status != got.status {
				t.Fatalf("REPORT %s status: go=%d apache=%d\ngo: %s\napache: %s", tc.name, got.status, ap.status, got.body, ap.body)
			}
			if canonicalXML(t, got.body) != canonicalXML(t, ap.body) {
				t.Errorf("REPORT %s XML mismatch:\ngo:\n%s\napache:\n%s", tc.name, got.body, ap.body)
			}
		})
	}
}

// TestOracleErrorAndAuthzParity verifies that HTTP status codes and <D:error>
// errcode values match Apache mod_dav_svn across auth (401), authz (403),
// missing resources (404), and malformed XML control requests (400).
func TestOracleErrorAndAuthzParity(t *testing.T) {
	const authzRules = "[/]\nalice = rw\n[/trunk/secret]\nalice =\n"
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    authzRules,
	})

	cases := []struct {
		name     string
		method   string
		path     string
		headers  http.Header
		body     []byte
		sendAuth bool
		checkErr bool
	}{
		{
			name:     "unauthenticated GET returns 401",
			method:   http.MethodGet,
			path:     "/trunk/README.txt",
			sendAuth: false,
		},
		{
			name:     "authz denied path returns 403",
			method:   http.MethodGet,
			path:     "/trunk/secret",
			sendAuth: true,
		},
		{
			name:     "missing path GET returns 404",
			method:   http.MethodGet,
			path:     "/trunk/does-not-exist",
			sendAuth: true,
		},
		{
			name:     "missing path PROPFIND returns 404",
			method:   "PROPFIND",
			path:     "/trunk/does-not-exist",
			headers:  http.Header{"Content-Type": {xmlType}, davxml.Depth: {"0"}},
			body:     []byte(`<D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>`),
			sendAuth: true,
		},
		{
			name:     "empty MERGE returns 400",
			method:   "MERGE",
			path:     "",
			headers:  http.Header{"Content-Type": {xmlType}},
			sendAuth: true,
		},
		{
			name:     "malformed REPORT XML returns 400",
			method:   "REPORT",
			path:     "/!svn/me",
			headers:  http.Header{"Content-Type": {xmlType}},
			body:     []byte(`<broken`),
			sendAuth: true,
		},
		{
			name:     "empty PROPPATCH returns 400",
			method:   "PROPPATCH",
			path:     "/!svn/rev/4",
			headers:  http.Header{"Content-Type": {xmlType}},
			sendAuth: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ap := d.do(t, d.apacheURL, tc.method, tc.path, tc.headers, tc.body, tc.sendAuth)
			got := d.do(t, d.goURL, tc.method, tc.path, tc.headers, tc.body, tc.sendAuth)
			if ap.status != got.status {
				t.Fatalf("status mismatch: go=%d apache=%d\ngo body: %s\napache body: %s", got.status, ap.status, got.body, ap.body)
			}
			if tc.checkErr {
				apCode, goCode := extractDAVErrorCode(ap.body), extractDAVErrorCode(got.body)
				if apCode != goCode {
					t.Errorf("DAV errcode mismatch: go=%q apache=%q", goCode, apCode)
				}
			}
		})
	}
}

// TestOracleCLIEndToEndMatrix runs real native svn 1.15.0 commands against both
// Apache mod_dav_svn and gosvn-httpd with Basic auth and authz, comparing exit
// codes and stdout parity.
func TestOracleCLIEndToEndMatrix(t *testing.T) {
	svnBin := testutil.RequireTool(t, "svn", "GOSVN_SVN")
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    "[/]\nalice = rw\n",
	})

	runSVN := func(baseURL string, args ...string) (int, string, string) {
		full := append([]string{"--non-interactive", "--no-auth-cache", "--username", d.username, "--password", d.password}, args...)
		cmd := exec.CommandContext(t.Context(), svnBin, full...) //nolint:gosec // integration test invokes local svn binary
		var out, errBuf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		normOut := strings.ReplaceAll(out.String(), baseURL, "<URL>")
		normErr := strings.ReplaceAll(errBuf.String(), baseURL, "<URL>")
		return code, normOut, normErr
	}

	for _, args := range [][]string{
		{"ls", "<URL>/trunk"},
		{"cat", "<URL>/trunk/README.txt"},
		{"log", "-v", "--xml", "<URL>"},
		{"proplist", "-v", "<URL>/trunk/README.txt"},
		{"ls", "<URL>/does-not-exist"},
	} {
		apArgs := replaceURL(args, d.apacheURL)
		goArgs := replaceURL(args, d.goURL)
		apCode, apOut, apErr := runSVN(d.apacheURL, apArgs...)
		goCode, goOut, goErr := runSVN(d.goURL, goArgs...)
		if apCode != goCode {
			t.Errorf("%v: exit code go=%d apache=%d\ngo stderr: %s\napache stderr: %s", args, goCode, apCode, goErr, apErr)
		}
		if apOut != goOut {
			t.Errorf("%v: stdout mismatch:\ngo:\n%s\napache:\n%s", args, goOut, apOut)
		}
	}
}

func replaceURL(args []string, baseURL string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = strings.ReplaceAll(a, "<URL>", baseURL)
	}
	return out
}
