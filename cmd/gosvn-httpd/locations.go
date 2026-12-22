package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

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

func configure(file string, base dav.Handler, passwords string, mount func(string, http.Handler), next http.Handler) http.Handler {
	var cfg struct {
		Locations []location
		Redirects []redirect
	}
	data, err := os.ReadFile(file)
	if err != nil {
		log.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err != nil {
		log.Fatal(err)
	}
	if dec.Decode(new(any)) != io.EOF {
		log.Fatal("trailing location configuration")
	}
	verify := userdb.HTPasswdFile(passwords)
	for _, loc := range cfg.Locations {
		if loc.Prefix == "" {
			log.Fatal("missing location prefix")
		}
		if loc.Mode == "plain" {
			mount(loc.Prefix, http.HandlerFunc(plain))
			continue
		}
		if loc.Parent == "" || loc.Mode != "anonymous" && passwords == "" {
			log.Fatalf("missing parent or password file for %s", loc.Prefix)
		}
		h := dav.Handler{ParentPath: loc.Parent, MountPath: loc.Prefix, AuthzFile: base.AuthzFile, DisableV2: base.DisableV2, ListParentPath: loc.ListParentPath, HideSignature: true, DenyRecursiveRoot: loc.DenyRecursiveRoot}
		if loc.AuthzFile != "" {
			h.AuthzFile = loc.AuthzFile
		}
		if name, ok := strings.CutPrefix(h.AuthzFile, "^/"); ok && (name == "" || path.Clean("/"+name) != "/"+name) {
			log.Fatal("invalid repository authz path")
		}
		if h.AuthzFile == "" {
			log.Fatal("DAV locations require authz rules")
		}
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
				log.Fatal("missing group or group file")
			}
			a.GroupFallback = func(user string) bool { return member(loc.GroupFile, loc.Group, user) }
		case "any", "all":
			a.Header, a.Value, a.RequireAll = loc.Header, loc.Value, loc.Mode == "all"
			if loc.Header == "" || loc.Value == "" {
				log.Fatal("missing required header or value")
			}
		default:
			log.Fatalf("invalid location mode %q", loc.Mode)
		}
		h.Access = &a
		mount(loc.Prefix, &h)
	}
	for _, rule := range cfg.Redirects {
		if rule.Status != 301 && rule.Status != 302 || !strings.HasPrefix(rule.From, "/") || !strings.HasPrefix(rule.To, "/") {
			log.Fatal("invalid redirect")
		}
	}
	return redirects(cfg.Redirects, next)
}

//nolint:gochecknoglobals // process-wide bounded LRU cache for parsed Apache group files
var parsedGroupFiles flightlru.Shard[[sha256.Size]byte, map[string]map[string]struct{}]

func member(file, group, user string) bool {
	const maxGroupFileBytes = 16 << 20
	const maxCachedGroupFiles = 32
	f, err := os.Open(file) //nolint:gosec // operator-configured locations.json group file
	if err != nil {
		return false
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxGroupFileBytes+1))
	_ = f.Close()
	if readErr != nil || len(data) > maxGroupFileBytes {
		return false
	}
	digest := sha256.Sum256(data)
	groups, err := parsedGroupFiles.Do(digest, maxCachedGroupFiles, func() (map[string]map[string]struct{}, int, error) {
		parsed := make(map[string]map[string]struct{})
		for line := range strings.Lines(string(data)) {
			name, users, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			key := strings.TrimSpace(name)
			set := parsed[key]
			if set == nil {
				set = make(map[string]struct{})
				parsed[key] = set
			}
			for u := range strings.FieldsSeq(users) {
				set[u] = struct{}{}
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
