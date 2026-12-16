package servers

import (
	"os"
	"strings"
	"testing"
)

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
