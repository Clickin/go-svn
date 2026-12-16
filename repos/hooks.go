package repos

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/otuschhoff/go-svn/svn"
)

// Ported from subversion/libsvn_repos/hooks.c (1.15.0): check_hook_cmd
func hookExtensions(goos string) []string {
	if goos == "windows" {
		return []string{".exe", ".cmd", ".bat", ".wsf"}
	}
	return []string{""}
}

// Ported from subversion/libsvn_repos/hooks.c (1.15.0): check_hook_cmd, hook_symlink_error
func checkHookCmd(path string) (string, error) {
	for _, ext := range hookExtensions(runtime.GOOS) {
		candidate := path + ext
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
		if info, err := os.Lstat(candidate); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", svn.NewError(svn.ErrReposHookFailure, fmt.Sprintf("Failed to run '%s' hook; broken symlink", candidate))
		}
	}
	return "", nil
}

// Ported from subversion/libsvn_repos/hooks.c (1.15.0): run_hook_cmd, svn_repos__hooks_pre_revprop_change
func (repository *Repository) RunHook(ctx context.Context, name string, arguments []string, stdin []byte) (string, error) {
	hookPath, err := checkHookCmd(filepath.Join(repository.path, "hooks", name))
	if err != nil {
		return "", err
	}
	if hookPath == "" {
		if name == "pre-revprop-change" {
			return "", svn.NewError(svn.ErrReposDisabledFeature, "Repository has not been enabled to accept revision propchanges;\n"+
				"ask the administrator to create a pre-revprop-change hook")
		}
		return "", nil
	}
	command := exec.CommandContext(ctx, hookPath, arguments...)
	command.Env, err = repository.hookEnvironment(name)
	if err != nil {
		return "", err
	}
	command.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Start(); err != nil {
		// APR reports a failed Unix exec in the child as exit status 255.
		if runtime.GOOS != "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOEXEC)) {
			return "", hookFailure(name, 255, "")
		}
		return "", svn.Wrap(svn.ErrReposBadArgs, fmt.Sprintf("Failed to start '%s' hook", hookPath), err)
	}
	if err := command.Wait(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", hookFailure(name, exit.ExitCode(), stderr.String())
		}
		return "", svn.Wrap(svn.ErrReposHookFailure, fmt.Sprintf("Failed to collect result of '%s' hook", name), err)
	}
	return stdout.String(), nil
}

// Ported from subversion/libsvn_repos/hooks.c (1.15.0): check_hook_result
func hookFailure(name string, code int, stderr string) error {
	action := map[string]string{
		"start-commit":       "Commit",
		"pre-commit":         "Commit",
		"pre-revprop-change": "Revprop change",
		"pre-lock":           "Lock",
		"pre-unlock":         "Unlock",
	}[name]
	var message string
	switch {
	case code < 0:
		message = fmt.Sprintf("'%s' hook failed (did not exit cleanly)", name)
	case action != "":
		message = fmt.Sprintf("%s blocked by %s hook (exit code %d)", action, name, code)
	default:
		message = fmt.Sprintf("%s hook failed (exit code %d)", name, code)
	}
	if stderr == "" {
		message += " with no output."
	} else {
		message += " with output:\n" + stderr
	}
	return svn.NewError(svn.ErrReposHookFailure, message)
}

func (repository *Repository) hookEnvironment(hookName string) ([]string, error) {
	environment := os.Environ()
	file, err := os.Open(filepath.Join(repository.path, "conf", "hooks-env"))
	if errors.Is(err, os.ErrNotExist) {
		return environment, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	sections := map[string]map[string]string{"default": {}, hookName: {}}
	section := ""
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found || sections[section] == nil {
			continue
		}
		sections[section][strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	values := make(map[string]string)
	for _, entry := range environment {
		if name, value, found := strings.Cut(entry, "="); found {
			values[name] = value
		}
	}
	for _, selected := range []string{"default", hookName} {
		for name, value := range sections[selected] {
			values[name] = value
		}
	}
	environment = environment[:0]
	for name, value := range values {
		environment = append(environment, name+"="+value)
	}
	return environment, nil
}
