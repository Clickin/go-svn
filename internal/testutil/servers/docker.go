package servers

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/repos"
)

type DockerOptions struct {
	TLS            bool
	DisableV2      bool
	AuthzFile      string
	Username       string
	Password       string
	StartupTimeout time.Duration
}

type DockerServers struct {
	SvnURL   string
	HTTPURL  string
	Username string
	Password string
	close    func()
	output   func() string
	once     sync.Once
}

func StartDockerServers(t testing.TB, repositoriesRoot string, options DockerOptions) *DockerServers {
	t.Helper()
	return startDockerServers(t, repositoriesRoot, options, "")
}

// StartAnonymousDockerServers enables the Satisfy Any variant used by
// davautocheck so mod_authz_svn can allow reads without a Basic challenge.
func StartAnonymousDockerServers(t testing.TB, repositoriesRoot string, options DockerOptions) *DockerServers {
	t.Helper()
	return startDockerServers(t, repositoriesRoot, options, "  Satisfy Any\n")
}

func startDockerServers(t testing.TB, repositoriesRoot string, options DockerOptions, access string) *DockerServers {
	t.Helper()
	docker := testutil.RequireTool(t, "docker", "GOSVN_DOCKER_BIN")
	if options.Username == "" {
		options.Username = "fixture"
	}
	if options.Password == "" {
		options.Password = "fixture"
	}
	if options.StartupTimeout <= 0 {
		options.StartupTimeout = 2 * time.Minute
	}
	repositoriesRoot = absoluteDirectory(t, repositoriesRoot)
	composePath := dockerComposePath(t)

	if output, err := exec.Command(docker, "info", "--format", "{{.ServerVersion}}").CombinedOutput(); err != nil {
		t.Skipf("Docker daemon is unavailable: %v: %s", err, output)
	}
	_, svnPort, err := reserveAddress("127.0.0.1")
	if err != nil {
		t.Fatalf("reserve Docker svnserve port: %v", err)
	}
	_, httpPort, err := reserveAddress("127.0.0.1")
	if err != nil {
		t.Fatalf("reserve Docker httpd port: %v", err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	scheme := "http"
	if options.TLS {
		scheme = "https"
		cert, _ := writeTestCertificate(t, dir, "127.0.0.1")
		pem, err := os.ReadFile(cert)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			t.Fatal("invalid Docker test certificate")
		}
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
		write("tls.conf", []byte("SSLEngine On\nSSLCertificateFile /run/go-svn/options/server-cert.pem\nSSLCertificateKeyFile /run/go-svn/options/server-key.pem\n"))
	}
	var authzFile string
	if options.AuthzFile != "" {
		data, err := os.ReadFile(options.AuthzFile)
		if err != nil {
			t.Fatal(err)
		}
		write("authz", data)
		authzFile = "/run/go-svn/options/authz"
	}
	write("dav.conf", []byte(davDirectives(options.DisableV2, authzFile)+access))
	project := "gosvn-" + strconv.Itoa(os.Getpid()) + "-" + svnPort
	environment := append(os.Environ(),
		"GOSVN_REPOS_ROOT="+repositoriesRoot,
		"GOSVN_SVNSERVE_PORT="+svnPort,
		"GOSVN_HTTPD_PORT="+httpPort,
		"GOSVN_HTTPD_OPTIONS="+dir,
		"GOSVN_USERNAME="+options.Username,
		"GOSVN_PASSWORD="+options.Password,
	)
	composeArgs := []string{"compose", "-f", composePath, "-p", project}
	up := exec.Command(docker, append(composeArgs, "up", "-d", "--build")...)
	up.Env = environment
	if output, err := up.CombinedOutput(); err != nil {
		t.Fatalf("start Docker integration servers: %v:\n%s", err, output)
	}

	closeServers := func() {
		down := exec.Command(docker, append(composeArgs, "down", "--volumes", "--remove-orphans")...)
		down.Env = environment
		_, _ = down.CombinedOutput()
	}
	serverOutput := func() string {
		logs := exec.Command(docker, append(composeArgs, "logs", "--no-color")...)
		logs.Env = environment
		composeOutput, _ := logs.CombinedOutput()
		errorLog := exec.Command(docker, append(composeArgs, "exec", "-T", "httpd", "cat", "/var/log/apache2/error.log")...)
		errorLog.Env = environment
		apacheOutput, _ := errorLog.CombinedOutput()
		return string(composeOutput) + string(apacheOutput)
	}
	servers := &DockerServers{
		SvnURL:   "svn://127.0.0.1:" + svnPort + "/",
		HTTPURL:  scheme + "://127.0.0.1:" + httpPort + "/svn/",
		Username: options.Username,
		Password: options.Password,
		close:    closeServers,
		output:   serverOutput,
	}
	t.Cleanup(servers.Close)

	ctx, cancel := context.WithTimeout(context.Background(), options.StartupTimeout)
	defer cancel()
	if err := waitForAddress(ctx, net.JoinHostPort("127.0.0.1", svnPort), nil, options); err != nil {
		t.Fatalf("wait for Docker svnserve: %v", err)
	}
	// SVNParentPath itself returns 500 for OPTIONS. Replay fixtures start empty.
	probe := "probe-" + rand.Text()
	probePath := filepath.Join(repositoriesRoot, probe)
	if _, err := repos.Create(ctx, probePath, repos.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(probePath)
	if err := waitForAddress(ctx, servers.HTTPURL+probe, client, options); err != nil {
		t.Fatalf("wait for Docker httpd: %v\n%s", err, servers.Output())
	}
	return servers
}

func (s *DockerServers) Output() string {
	if s == nil || s.output == nil {
		return ""
	}
	return s.output()
}

func (s *DockerServers) Close() {
	if s != nil && s.close != nil {
		s.once.Do(s.close)
	}
}

func dockerComposePath(t testing.TB) string {
	t.Helper()
	// Set GOSVN_DOCKER_COMPOSE to an absolute compose file path to run
	// StartDockerServers against another oracle with the same service layout.
	path := os.Getenv("GOSVN_DOCKER_COMPOSE")
	if path == "" {
		_, source, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatal("locate docker.go")
		}
		path = filepath.Join(filepath.Dir(source), "..", "..", "..", "testdata", "docker", "compose.yaml")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("locate Docker Compose file: %v", err)
	}
	return path
}

func waitForAddress(ctx context.Context, address string, client *http.Client, options DockerOptions) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		// Docker may accept TCP connections before httpd is listening.
		if client != nil {
			req, err := http.NewRequestWithContext(ctx, http.MethodOptions, address, nil)
			if err != nil {
				return err
			}
			req.SetBasicAuth(options.Username, options.Password)
			if resp, err := client.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK && resp.Header.Get("DAV") != "" {
					return nil
				}
			}
		} else if conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address); err == nil {
			conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w", address, ctx.Err())
		case <-ticker.C:
		}
	}
}

func dockerRequested() bool {
	value := strings.TrimSpace(strings.ToLower(os.Getenv("GOSVN_DOCKER")))
	return value == "1" || value == "true" || value == "yes"
}
