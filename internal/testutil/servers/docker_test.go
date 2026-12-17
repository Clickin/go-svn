package servers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDockerDAVReadiness(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("DAV", "1,2")
		if r.Method != http.MethodOptions || r.URL.Path != "/svn/repo" || attempts == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := waitForAddress(ctx, server.URL+"/svn/repo", server.Client(), DockerOptions{})
	server.Close()
	if err != nil || attempts < 2 {
		t.Fatalf("DAV readiness after %d attempts: %v", attempts, err)
	}
}

func TestDockerComposePath(t *testing.T) {
	t.Setenv("GOSVN_DOCKER_COMPOSE", "")
	path := dockerComposePath(t)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "svnserve:") || !strings.Contains(string(content), "httpd:") {
		t.Fatalf("compose file does not define both services:\n%s", content)
	}
}

func TestDockerComposeOverride(t *testing.T) {
	path := t.TempDir() + "/oracle.yaml"
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOSVN_DOCKER_COMPOSE", path)
	if got := dockerComposePath(t); got != path {
		t.Fatalf("got %q, want %q", got, path)
	}
}

func TestDockerRequested(t *testing.T) {
	for _, value := range []string{"1", "true", "YES"} {
		t.Setenv("GOSVN_DOCKER", value)
		if !dockerRequested() {
			t.Fatalf("dockerRequested() is false for %q", value)
		}
	}
	t.Setenv("GOSVN_DOCKER", "0")
	if dockerRequested() {
		t.Fatal("dockerRequested() is true for 0")
	}
}
