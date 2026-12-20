package server_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/server"
	"github.com/otuschhoff/go-svn/server/authz"
)

func TestConfigCache(t *testing.T) {
	loc := configRepo(t)
	conf := func(name string) string { return filepath.Join(loc.ReposRoot, "conf", name) }
	writeConfig(t, conf("svnserve.conf"), "[general]\npassword-db=users\nauthz-db=rules\ngroups-db=groups\n")
	writeConfig(t, conf("users"), "[users]\na=x\n")
	writeConfig(t, conf("groups"), "[groups]\ng=a\n")
	writeConfig(t, conf("rules"), "[/]\n@g=r\n")
	get := func() *server.RepoConfig {
		c, err := server.LoadRepoConfig(t.Context(), loc, "")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a := get()
	a.AnonAccess = server.NoAccess
	b := get()
	if a.Authz != b.Authz || a.Users != b.Users || b.AnonAccess != server.ReadAccess {
		t.Error("expected fresh snapshot sharing parsed databases")
	}
	info, err := os.Stat(conf("groups"))
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, conf("groups"), "[groups]\ng=b\n")
	if err := os.Chtimes(conf("groups"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if get().Authz.Check("", "/", "a", authz.Read) {
		t.Fatal("stale groups")
	}
	writeConfig(t, conf("rules"), "[/]\na=rw\n")
	if !get().Authz.Check("", "/", "a", authz.Write) {
		t.Fatal("stale authz")
	}
	writeConfig(t, conf("users"), "[users]\na=y\n")
	if get().Users == b.Users {
		t.Fatal("stale passwords")
	}
	writeConfig(t, conf("svnserve.conf"), "[general]\nanon-access=none\n")
	if c := get(); c.Users != nil || c.AnonAccess != server.NoAccess {
		t.Fatal("stale config")
	}
}
