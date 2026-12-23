package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/otuschhoff/go-svn/internal/flightlru"
	"github.com/otuschhoff/go-svn/server/dav"
	"github.com/otuschhoff/go-svn/server/userdb"
)

type location struct {
	Prefix, Parent, Mode, AuthzFile              string
	GroupFile, Group                             string
	Header, Value                                string
	Lowercase, ListParentPath, DenyRecursiveRoot bool
}

type redirect struct {
	From, To string
	Status   int
}

func configure(file string, base dav.Handler, passwords string, mount func(string, http.Handler) error, next http.Handler) (http.Handler, error) {
	var cfg struct {
		Locations []location
		Redirects []redirect
	}
	data, err := os.ReadFile(file) //nolint:gosec // operator-configured locations.json path
	if err != nil {
		return nil, fmt.Errorf("read locations config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode locations config: %w", err)
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) {
		return nil, errors.New("trailing location configuration")
	}
	verify := userdb.HTPasswdFile(passwords)
	for _, loc := range cfg.Locations {
		if err := mountLocation(loc, base, passwords, verify, mount); err != nil {
			return nil, err
		}
	}
	for _, rule := range cfg.Redirects {
		if rule.Status != http.StatusMovedPermanently && rule.Status != http.StatusFound ||
			!strings.HasPrefix(rule.From, "/") || !strings.HasPrefix(rule.To, "/") || strings.HasPrefix(rule.To, "//") {
			return nil, errors.New("invalid redirect")
		}
	}
	return redirects(cfg.Redirects, next), nil
}

func mountLocation(loc location, base dav.Handler, passwords string, verify func(string, string) bool, mount func(string, http.Handler) error) error {
	if loc.Prefix == "" {
		return errors.New("missing location prefix")
	}
	if loc.Mode == "plain" {
		return mount(loc.Prefix, http.HandlerFunc(plain))
	}
	if loc.Parent == "" || loc.Mode != "anonymous" && passwords == "" {
		return fmt.Errorf("missing parent or password file for %s", loc.Prefix)
	}
	h := dav.Handler{ParentPath: loc.Parent, MountPath: loc.Prefix, AuthzFile: base.AuthzFile, DisableV2: base.DisableV2, ListParentPath: loc.ListParentPath, HideSignature: true, DenyRecursiveRoot: loc.DenyRecursiveRoot}
	if loc.AuthzFile != "" {
		h.AuthzFile = loc.AuthzFile
	}
	if name, ok := strings.CutPrefix(h.AuthzFile, "^/"); ok && (name == "" || path.Clean("/"+name) != "/"+name) {
		return errors.New("invalid repository authz path")
	}
	if h.AuthzFile == "" {
		return errors.New("DAV locations require authz rules")
	}
	policy, err := buildLocationPolicy(loc, verify)
	if err != nil {
		return err
	}
	h.Access = &policy
	return mount(loc.Prefix, &h)
}

func buildLocationPolicy(loc location, verify func(string, string) bool) (dav.AccessPolicy, error) {
	a := dav.AccessPolicy{Verify: verify, Lowercase: loc.Lowercase}
	switch loc.Mode {
	case "anonymous":
		a.Verify = nil
	case "mixed":
		a.SatisfyAny = true
	case "no-auth-when-anonymous":
		a.NoAuthWhenAnonymousAllowed = true
	case "user", "anonymous-off": // Require valid-user with Satisfy All in either case.
	case "group":
		if loc.Group == "" || loc.GroupFile == "" {
			return dav.AccessPolicy{}, errors.New("missing group or group file")
		}
		a.GroupFallback = func(user string) bool { return member(loc.GroupFile, loc.Group, user) }
	case "any", "all":
		a.Header, a.Value, a.RequireAll = loc.Header, loc.Value, loc.Mode == "all"
		if loc.Header == "" || loc.Value == "" {
			return dav.AccessPolicy{}, errors.New("missing required header or value")
		}
	default:
		return dav.AccessPolicy{}, fmt.Errorf("invalid location mode %q", loc.Mode)
	}
	return a, nil
}

//nolint:gochecknoglobals // process-wide bounded LRU cache and read buffers for Apache group files
var (
	parsedGroupFiles flightlru.Shard[[sha256.Size]byte, map[string]map[string]struct{}]
	groupReadBuffers = sync.Pool{
		New: func() any {
			buf := make([]byte, 0, 8<<10)
			return &buf
		},
	}
)

func readGroupBytes(f *os.File, maxBytes int) (*[]byte, error) {
	const minCap = 8 << 10
	bufPtr, ok := groupReadBuffers.Get().(*[]byte)
	if !ok || bufPtr == nil {
		buf := make([]byte, 0, minCap)
		bufPtr = &buf
	}
	b := (*bufPtr)[:0]
	limit := maxBytes + 1
	for len(b) < limit {
		if len(b) == cap(b) {
			nextCap := min(max(2*cap(b), minCap), limit)
			grown := make([]byte, len(b), nextCap)
			copy(grown, b)
			b = grown
		}
		n, err := f.Read(b[len(b):min(cap(b), limit)])
		b = b[:len(b)+n]
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			*bufPtr = b
			releaseGroupBytes(bufPtr)
			return nil, fmt.Errorf("read group file: %w", err)
		}
	}
	*bufPtr = b
	return bufPtr, nil
}

func releaseGroupBytes(bufPtr *[]byte) {
	if bufPtr == nil || cap(*bufPtr) == 0 || cap(*bufPtr) > 256<<10 {
		return
	}
	*bufPtr = (*bufPtr)[:0]
	groupReadBuffers.Put(bufPtr)
}

func member(file, group, user string) bool {
	const maxGroupFileBytes = 16 << 20
	const maxCachedGroupFiles = 32
	f, err := os.Open(file) //nolint:gosec // operator-configured locations.json group file
	if err != nil {
		return false
	}
	bufPtr, readErr := readGroupBytes(f, maxGroupFileBytes)
	_ = f.Close()
	if readErr != nil {
		return false
	}
	defer releaseGroupBytes(bufPtr)
	data := *bufPtr
	if len(data) > maxGroupFileBytes {
		return false
	}
	digest := sha256.Sum256(data)
	groups, err := parsedGroupFiles.Do(digest, maxCachedGroupFiles, func() (map[string]map[string]struct{}, int, error) {
		parsed := make(map[string]map[string]struct{})
		for line := range bytes.Lines(data) {
			name, users, ok := bytes.Cut(line, []byte(":"))
			if !ok {
				continue
			}
			key := string(bytes.TrimSpace(name))
			set := parsed[key]
			if set == nil {
				set = make(map[string]struct{})
				parsed[key] = set
			}
			for u := range bytes.FieldsSeq(users) {
				set[string(u)] = struct{}{}
			}
		}
		return parsed, 1, nil
	})
	if err != nil {
		return false
	}
	_, ok := groups[group][user]
	return ok
}

func plain(w http.ResponseWriter, r *http.Request) {
	if r.Method == "OPTIONS" {
		w.Header().Set("Allow", "GET,POST,OPTIONS,HEAD,TRACE")
		return
	}
	http.NotFound(w, r)
}

func redirects(rules []redirect, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, rule := range rules {
			if suffix, ok := strings.CutPrefix(r.URL.Path, rule.From); ok {
				if !validRedirectHost(r.Host) {
					http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
					return
				}
				u := url.URL{Scheme: "http", Host: r.Host, Path: rule.To + suffix, RawQuery: r.URL.RawQuery}
				if r.TLS != nil {
					u.Scheme = "https"
				}
				http.Redirect(w, r, u.String(), rule.Status)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// validRedirectHost rejects empty or malformed Host headers (e.g., userinfo,
// path separators, whitespace, or control bytes) before constructing an
// absolute Location header for Subversion clients.
func validRedirectHost(host string) bool {
	if host == "" || strings.ContainsAny(host, "/\\@? \t\r\n") {
		return false
	}
	parsed, err := url.Parse("http://" + host)
	return err == nil && parsed.Host == host && parsed.User == nil && parsed.Path == "" && parsed.RawQuery == ""
}
