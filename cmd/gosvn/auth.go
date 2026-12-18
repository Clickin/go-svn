package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/svn"
)

// svn/auth-cmd.c: list cache metadata only. Never print a secret.
func (cmd *command) listAuth(ctx context.Context, patterns []string) error {
	dir := cmd.client.Callbacks.Config.Directory()
	disk := auth.NewDiskProvider(filepath.Join(dir, "auth"))
	entries, err := disk.List(ctx)
	if err != nil {
		return err
	}
	count := 0
	for _, entry := range entries {
		matched := true
		for _, pattern := range patterns {
			if !strings.Contains(entry.Realm, pattern) && !strings.Contains(entry.Username, pattern) && !strings.Contains(string(entry.Kind), pattern) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		count++
		fmt.Fprintln(cmd.stdout, strings.Repeat("-", 72))
		fmt.Fprintf(cmd.stdout, "Credential kind: %s\nAuthentication realm: %s\n", entry.Kind, entry.Realm)
		if entry.PasswordType != "" {
			fmt.Fprintln(cmd.stdout, "Password cache:", entry.PasswordType)
		}
		if entry.HasPassword {
			fmt.Fprintln(cmd.stdout, "Password: [not shown]")
		}
		if entry.Username != "" {
			fmt.Fprintln(cmd.stdout, "Username:", entry.Username)
		}
		fmt.Fprintln(cmd.stdout)
	}
	matching, plural := "", "s"
	if len(patterns) > 0 {
		if count == 0 {
			return svn.NewError(svn.ErrIllegalTarget, fmt.Sprintf("Credentials cache in '%s' contains no matching credentials", dir))
		}
		matching = "matching "
	}
	if count == 0 {
		fmt.Fprintf(cmd.stdout, "Credentials cache in '%s' is empty\n", dir)
		return nil
	}
	if count == 1 {
		plural = ""
	}
	fmt.Fprintf(cmd.stdout, "Credentials cache in '%s' contains %d %scredential%s\n", dir, count, matching, plural)
	return nil
}
