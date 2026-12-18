package client

import "testing"

func TestExternalSiblingRepository(t *testing.T) {
	got, err := resolveExternalURL("svn://host/repos/main", "../other/a #b")
	if err != nil || got != "svn://host/repos/other/a%20%23b" {
		t.Fatalf("resolved %q: %v", got, err)
	}
}

func TestTargetIsURLRejectsWindowsDrivePaths(t *testing.T) {
	for _, value := range []string{`C:\working\file`, "C:/working/file", `c:working\file`} {
		if targetIsURL(value, "windows") {
			t.Errorf("targetIsURL(%q, windows) = true", value)
		}
	}
	for _, value := range []string{"file:///C:/working/file", "https://example.test/repository"} {
		if !targetIsURL(value, "windows") {
			t.Errorf("targetIsURL(%q, windows) = false", value)
		}
	}
}
