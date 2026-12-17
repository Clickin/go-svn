// Command gosvn-httpd serves a Subversion repository or parent directory over HTTP.
package main

import (
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/otuschhoff/go-svn/server/dav"
)

func main() {
	var h dav.Handler
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP listen address")
	flag.StringVar(&h.ParentPath, "parent-path", "", "directory of repositories")
	flag.StringVar(&h.MountPath, "mount-path", "", "decoded URL prefix, e.g. /svn")
	flag.StringVar(&h.RootPath, "root-path", "", "single repository")
	flag.StringVar(&h.AuthzFile, "authz-file", "", "Subversion access rules")
	flag.BoolVar(&h.DisableV2, "disable-v2", false, "advertise HTTPv1 only")
	file := flag.String("password-file", "", "htpasswd {SHA} file for Basic authentication")
	flag.Parse()
	if (h.ParentPath == "") == (h.RootPath == "") {
		log.Fatal("specify exactly one of --parent-path and --root-path")
	}
	var handler http.Handler = &h
	if *file != "" {
		data, e := os.ReadFile(*file)
		if e != nil {
			log.Fatal(e)
		}
		handler = basic(h, string(data))
	}
	s := http.Server{Addr: *addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(s.ListenAndServe())
}

const realm = `Basic realm="Subversion Repository"`

type challenge struct{ http.ResponseWriter }

func (w challenge) WriteHeader(n int) {
	if n == 403 {
		w.Header().Set("WWW-Authenticate", realm)
		n = 401
	}
	w.ResponseWriter.WriteHeader(n)
}

func basic(h dav.Handler, data string) http.Handler {
	users := map[string][]byte{}
	for line := range strings.Lines(data) {
		name, value, ok := strings.Cut(strings.TrimSpace(line), ":{SHA}")
		if !ok || name == "" {
			continue
		}
		if sum, e := base64.StdEncoding.DecodeString(value); e == nil && len(sum) == sha1.Size {
			users[name] = sum
		}
	}
	h.User = func(r *http.Request) string { user, _, _ := r.BasicAuth(); return user }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep anonymous reads, but require a known author for commits when
		// a password file is configured (davautocheck.sh:605-609).
		if r.Header.Get("Authorization") == "" {
			switch r.Method {
			case "POST", "PUT", "MKCOL", "DELETE", "COPY", "PROPPATCH", "MERGE":
			default:
				h.ServeHTTP(challenge{w}, r)
				return
			}
		}
		name, password, ok := r.BasicAuth()
		sum := sha1.Sum([]byte(password))
		if !ok || subtle.ConstantTimeCompare(sum[:], users[name]) != 1 {
			w.Header().Set("WWW-Authenticate", realm)
			w.WriteHeader(401)
			return
		}
		h.ServeHTTP(w, r)
	})
}
