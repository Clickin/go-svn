// Command gosvn-httpd serves a Subversion repository or parent directory over HTTP.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/otuschhoff/go-svn/internal/buildinfo"
	"github.com/otuschhoff/go-svn/internal/cacheflags"
	"github.com/otuschhoff/go-svn/server/dav"
	"github.com/otuschhoff/go-svn/server/userdb"
)

const (
	maxRequestMiB          = 1 << 43
	readHeaderTimeout      = 10 * time.Second
	idleTimeout            = 60 * time.Second
	shutdownTimeout        = 10 * time.Second
	passwordReloadInterval = 2 * time.Second
)

func main() {
	var h dav.Handler
	showVersion := flag.Bool("version", false, "print program version and exit")
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP listen address")
	flag.StringVar(&h.ParentPath, "parent-path", "", "directory of repositories")
	flag.StringVar(&h.MountPath, "mount-path", "", "decoded URL prefix, e.g. /svn")
	flag.StringVar(&h.RootPath, "root-path", "", "single repository")
	flag.StringVar(&h.AuthzFile, "authz-file", "", "Subversion access rules")
	flag.BoolVar(&h.DisableV2, "disable-v2", false, "advertise HTTPv1 only")
	file := flag.String("password-file", "", "htpasswd file (bcrypt or {SHA}) for Basic authentication")
	require := flag.Bool("require-user", false, "require Basic authentication for reads as well as writes")
	config := flag.String("locations", "", "JSON location and redirect configuration (see cmd/gosvn-httpd/README.md)")
	maxReq := flag.Uint64("max-request-size", 0, "maximum HTTP request body in MiB (0 disables)")
	maxConcurrentRequests := flag.Int("max-concurrent-requests", 0, "maximum concurrent HTTP requests (0 unlimited)")
	tlsCert := flag.String("tls-cert", "", "TLS certificate file (PEM)")
	tlsKey := flag.String("tls-key", "", "TLS private key file (PEM)")
	readTimeout := flag.Duration("read-timeout", 0, "HTTP read timeout (0 unlimited)")
	writeTimeout := flag.Duration("write-timeout", 0, "HTTP write timeout (0 unlimited)")
	var locations []string
	flag.Func("location", "repeatable /mount=parent:DIR or /mount=repo:DIR", func(s string) error { locations = append(locations, s); return nil })
	buildCache := cacheflags.Register(flag.CommandLine)
	flag.Parse()
	if *showVersion {
		_, _ = fmt.Fprintf(os.Stdout, "gosvn-httpd, version %s\n", buildinfo.String())
		return
	}
	h.Cache = buildCache()
	if *maxReq >= maxRequestMiB {
		log.Fatal("--max-request-size out of range")
	}
	h.MaxRequestSize = int64(*maxReq << 20)
	if *require && *file == "" {
		log.Fatal("--require-user needs --password-file")
	}
	if h.ParentPath != "" && h.RootPath != "" || *config == "" && len(locations) == 0 && h.ParentPath == "" && h.RootPath == "" {
		log.Fatal("specify exactly one of --parent-path and --root-path")
	}
	var passwords string
	var verify func(string, string) bool
	if *file != "" {
		var e error
		passwords, verify, e = reloadingVerifier(*file)
		if e != nil {
			log.Fatal(e)
		}
	}
	wrap := func(loc dav.Handler) http.Handler {
		if verify != nil {
			return basicWithVerifier(loc, verify, *require)
		}
		return &loc
	}
	var handler http.Handler
	if len(locations) == 0 && *config == "" {
		handler = wrap(h)
	} else {
		mux := http.NewServeMux()
		mount := func(prefix string, next http.Handler) {
			prefix = strings.TrimSuffix(prefix, "/")
			if prefix != "" && (!strings.HasPrefix(prefix, "/") || path.Clean(prefix) != prefix) {
				log.Fatalf("invalid mount %q", prefix)
			}
			pattern := (&url.URL{Path: prefix}).EscapedPath()
			if pattern != "" {
				mux.Handle(pattern, next)
			}
			mux.Handle(pattern+"/", next)
		}
		if h.RootPath != "" || h.ParentPath != "" {
			mount(h.MountPath, wrap(h))
		}
		for _, spec := range locations {
			loc := h
			prefix, target, _ := strings.Cut(spec, "=")
			kind, dir, _ := strings.Cut(target, ":")
			if prefix == "" || dir == "" || (kind != "repo" && kind != "parent") {
				log.Fatalf("invalid location %q", spec)
			}
			loc.MountPath, loc.RootPath, loc.ParentPath = prefix, "", ""
			if kind == "repo" {
				loc.RootPath = dir
			} else {
				loc.ParentPath = dir
			}
			mount(prefix, wrap(loc))
		}
		handler = mux
		if *config != "" {
			var cfgErr error
			handler, cfgErr = configure(*config, h, passwords, mount, mux)
			if cfgErr != nil {
				log.Fatal(cfgErr)
			}
		}
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("specify both --tls-cert and --tls-key")
	}
	if *maxConcurrentRequests < 0 || *readTimeout < 0 || *writeTimeout < 0 {
		log.Fatal("concurrency limit and timeouts must not be negative")
	}
	if *maxConcurrentRequests > 0 {
		handler = limitConcurrency(*maxConcurrentRequests, handler)
	}
	s := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       *readTimeout,
		WriteTimeout:      *writeTimeout,
		IdleTimeout:       idleTimeout,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = s.Shutdown(shutdownCtx)
	}()
	var err error
	if *tlsCert != "" {
		err = s.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		err = s.ListenAndServe()
	}
	stop()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func limitConcurrency(limit int, next http.Handler) http.Handler {
	sem := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
			next.ServeHTTP(w, r)
		default:
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		}
	})
}

const realm = `Basic realm="Subversion Repository"`

type challenge struct{ http.ResponseWriter }

func (w challenge) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w challenge) WriteHeader(n int) {
	if n == http.StatusForbidden {
		w.Header().Set("WWW-Authenticate", realm)
		n = http.StatusUnauthorized
	}
	w.ResponseWriter.WriteHeader(n)
}

type passwordReloader struct {
	filePath    string
	mu          sync.RWMutex
	modTime     time.Time
	size        int64
	lastChecked time.Time
	verify      func(string, string) bool
}

func (r *passwordReloader) check(name, password string) bool {
	now := time.Now()
	r.mu.RLock()
	fn := r.verify
	stale := now.Sub(r.lastChecked) >= passwordReloadInterval
	r.mu.RUnlock()
	if stale {
		fn = r.refresh(now)
	}
	return fn(name, password)
}

func (r *passwordReloader) refresh(now time.Time) func(string, string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Sub(r.lastChecked) < passwordReloadInterval {
		return r.verify
	}
	r.lastChecked = now
	st, statErr := os.Stat(r.filePath)
	if statErr != nil || (st.ModTime().Equal(r.modTime) && st.Size() == r.size) {
		return r.verify
	}
	if raw, readErr := os.ReadFile(r.filePath); readErr == nil {
		r.verify = userdb.HTPasswdFile(string(raw))
		r.modTime, r.size = st.ModTime(), st.Size()
	}
	return r.verify
}

// reloadingVerifier loads filePath once and hot-reloads it at most once per
// passwordReloadInterval using a RWMutex fast path so concurrent requests do
// not serialize on os.Stat.
func reloadingVerifier(filePath string) (string, func(string, string) bool, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return "", nil, fmt.Errorf("stat password file: %w", err)
	}
	data, err := os.ReadFile(filePath) //nolint:gosec // operator-configured --password-file
	if err != nil {
		return "", nil, fmt.Errorf("read password file: %w", err)
	}
	initial := string(data)
	reloader := &passwordReloader{
		filePath:    filePath,
		modTime:     info.ModTime(),
		size:        info.Size(),
		lastChecked: time.Now(),
		verify:      userdb.HTPasswdFile(initial),
	}
	return initial, reloader.check, nil
}

func basic(h dav.Handler, data string, require bool) http.Handler {
	return basicWithVerifier(h, userdb.HTPasswdFile(data), require)
}

func basicWithVerifier(h dav.Handler, verify func(string, string) bool, require bool) http.Handler {
	h.User = func(r *http.Request) string { user, _, _ := r.BasicAuth(); return user }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep anonymous reads, but require a known author for commits when
		// a password file is configured (davautocheck.sh:605-609).
		if !require && r.Header.Get("Authorization") == "" && !dav.IsWriteMethod(r.Method) {
			h.ServeHTTP(challenge{w}, r)
			return
		}
		name, password, ok := r.BasicAuth()
		if !ok || !verify(name, password) {
			w.Header().Set("WWW-Authenticate", realm)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}
