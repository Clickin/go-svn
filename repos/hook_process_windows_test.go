package repos

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestWindowsBatchCommand(t *testing.T) {
	t.Setenv("COMSPEC", `C:\Windows\System32\cmd.exe`)
	cmd := hookCommand(t.Context(), `C:\repo space\hooks\pre-lock.cmd`, []string{"", "a b", "a&b", "line\nbreak", `x"y`})
	const want = `C:\Windows\System32\cmd.exe /C ""C:\repo space\hooks\pre-lock.cmd" ^"^" ^"a b^" a^&b ^"line break^" x^"y"`
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CmdLine != want {
		t.Fatalf("command: %+v", cmd.SysProcAttr)
	}
}

func TestWindowsBatchHookEnvironment(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARENT_ONLY", "inherited")
	writeHook(t, root, "pre-lock.bat", "@echo parent:%PARENT_ONLY%\r\n")
	repo := &Repository{path: root, hooksEnv: filepath.Join(root, "env")}
	check := func(want string) {
		t.Helper()
		got, err := repo.RunHook(t.Context(), "pre-lock", nil, nil)
		if err != nil || strings.TrimSpace(got) != want {
			t.Fatalf("bat: %q, %v, want %q", got, err, want)
		}
	}
	check("parent:inherited")
	if err := os.WriteFile(repo.hooksEnv, []byte("[pre-commit]\nOTHER=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("parent:inherited")
	if err := os.WriteFile(repo.hooksEnv, []byte("[default]\nOTHER=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("parent:")
}

func TestWindowsBatchHooks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo space")
	if err := os.MkdirAll(filepath.Join(root, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(root, "env")
	if err := os.WriteFile(env, []byte("[default]\nSELECTED=default\n[pre-lock]\nSELECTED=specific\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := &Repository{path: root, hooksEnv: env}
	t.Setenv("PARENT_ONLY", "unexpected")
	writeHook(t, root, "pre-lock.bat", "@echo veto %SELECTED% >&2\r\n@exit /b 17\r\n")
	writeHook(t, root, "pre-lock.cmd", "@echo off\r\nset /p input=\r\necho %SELECTED%:%~1:%input%:%PARENT_ONLY%\r\nexit /b 0\r\n")
	run := func() (string, error) {
		return repo.RunHook(t.Context(), "pre-lock", []string{"two words"}, []byte("payload\r\n"))
	}
	if got, err := run(); err != nil || strings.TrimSpace(got) != "specific:two words:payload:" {
		t.Fatalf("cmd: %q, %v", got, err)
	}
	if err := os.Remove(filepath.Join(root, "hooks", "pre-lock.cmd")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(); !errors.Is(err, svn.ErrReposHookFailure) || !strings.Contains(err.Error(), "exit code 17") || !strings.Contains(err.Error(), "veto specific") {
		t.Fatalf("bat: %v", err)
	}
}
