package dav

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"

	"github.com/otuschhoff/go-svn/server/authz"
)

// AccessPolicy combines Basic authentication with mod_authz_svn-style access checks.
// A nil verifier means no authentication provider (ignore Authorization).
type AccessPolicy struct {
	Verify                     func(user, password string) bool
	SatisfyAny                 bool
	NoAuthWhenAnonymousAllowed bool
	Lowercase                  bool
	GroupFallback              func(user string) bool
	Header, Value              string // Optional header expression combined with valid-user.
	RequireAll                 bool
}

const basicRealm = `Basic realm="Subversion Repository"`

// mod_authz_svn.c:949-1105. Explicit credentials force authentication
// under Satisfy Any; check_user_id runs before Basic for NoAuthWhenAnonymousAllowed.
func (h *Handler) login(w http.ResponseWriter, r *http.Request, anonOK bool) (string, bool) {
	a := h.Access
	if a.Header != "" {
		match := r.Header.Get(a.Header) == a.Value
		if a.RequireAll && !match {
			h.sendHTML(w, r, 403, "")
			return "", false
		}
		if !a.RequireAll && match && r.Header.Get("Authorization") == "" {
			return "", true
		}
	}
	if a.NoAuthWhenAnonymousAllowed && anonOK {
		// httpd 2.4 rejects OK with a null user (mod_authz_svn_tests.py:325-330).
		h.sendHTML(w, r, 500, "")
		return "", false
	}
	if a.Verify == nil || a.SatisfyAny && r.Header.Get("Authorization") == "" && anonOK {
		return "", true
	}
	name, pw, ok := r.BasicAuth()
	if !ok || !a.Verify(name, pw) {
		w.Header().Set("WWW-Authenticate", basicRealm)
		h.sendHTML(w, r, 401, "")
		return "", false
	}
	return name, true
}

func (q *request) loadRules(file string) (*authz.Authz, error) {
	// mod_authz_svn.c:414-536. Resolve ^/ against this repository, not the request path.
	if name, ok := strings.CutPrefix(file, "^/"); ok {
		var data bytes.Buffer
		root, _, err := q.repository.Root(q.ctx, q.youngest)
		if err != nil {
			return nil, err
		}
		if err = root.FileContents(q.ctx, "/"+name, &data); err != nil {
			return nil, err
		}
		return authz.Parse(&data, nil)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return authz.Parse(f, nil)
}

func (a *AccessPolicy) member(user string) bool {
	return a != nil && a.GroupFallback != nil && a.GroupFallback(user)
}

func (a *AccessPolicy) username(user string) string {
	if a != nil && a.Lowercase {
		// apr_tolower operates on bytes, not Unicode (mod_authz_svn.c:540-565).
		b := []byte(user)
		for i, c := range b {
			if c >= 'A' && c <= 'Z' {
				b[i] += 'a' - 'A'
			}
		}
		return string(b)
	}
	return user
}

func (q *request) authorize(h *Handler) bool {
	var err error
	if h.AuthzFile != "" {
		q.rules, err = q.loadRules(h.AuthzFile)
	}
	allowed := func(user string) bool {
		q.authzUser = user
		return err == nil && q.requestAllowed()
	}
	user := ""
	a := h.Access
	if a != nil {
		var ok bool
		user, ok = h.login(q.w, q.r, (a.SatisfyAny || a.NoAuthWhenAnonymousAllowed) && allowed(""))
		if !ok {
			return false
		}
	} else if h.User != nil {
		user = h.User(q.r)
	}
	q.SetUser(user)
	q.repository = q.repository.WithUser(user)
	if a.member(user) {
		// Non-authoritative: group membership grants every denied subrequest too.
		q.rules = nil
		return true
	}
	if !allowed(a.username(user)) {
		status := 403
		if a != nil && user != "" {
			q.w.Header().Set("WWW-Authenticate", basicRealm)
			if a.GroupFallback != nil {
				status = 401
			}
		}
		h.sendHTML(q.w, q.r, status, "")
		return false
	}
	if q.rules != nil {
		q.SetAuthz(func(_ context.Context, p string, write, recursive bool) (bool, error) {
			need := authz.Read
			if recursive {
				need |= authz.Recursive
			}
			if write {
				need |= authz.Write
			}
			return q.allowed(p, need), nil
		})
	}
	return true
}
