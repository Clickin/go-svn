package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/server/authz"
	"github.com/otuschhoff/go-svn/server/userdb"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

// Access is the repository-wide access level before path authorization.
type Access uint8

const (
	NoAccess Access = iota
	ReadAccess
	WriteAccess
)

// RepoConfig holds the svnserve.conf settings for one repository. Treat the
// returned snapshot as read-only. Absent databases are nil.
type RepoConfig struct {
	AnonAccess, AuthAccess Access
	Realm                  string
	Users                  *userdb.DB
	Authz                  *authz.Authz
	ForceUsernameCase      string
	UseSASL                bool
	HooksEnv               string
}

func access(value string) Access {
	switch value {
	case "write":
		return WriteAccess
	case "read":
		return ReadAccess
	default:
		return NoAccess
	}
}

func configPath(base, name string) string {
	return svnpath.DirentLocalStyle(svnpath.DirentJoin(base, name))
}

// LoadRepoConfig loads configFile (--config-file) or the repository's optional
// conf/svnserve.conf. Relative database paths use the config file's directory.
// Errors include operator diagnostics. Protocol front-ends must send clients
// only the generic error, never the wrapped detail.
//
// Ported from subversion/svnserve/serve.c (1.15.0): find_repos, load_pwdb_config,
// load_authz_config, handle_config_error, set_access.
func LoadRepoConfig(ctx context.Context, loc *Location, configFile string) (*RepoConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conf := filepath.Join(loc.ReposRoot, "conf")
	local := configFile == ""
	if local {
		configFile = filepath.Join(conf, "svnserve.conf")
	}
	data, err := os.ReadFile(configFile)
	if err != nil && !(local && errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}
	doc, err := config.Parse(bytes.NewReader(data))
	if err != nil {
		// config.Parse can quote a whole line containing credentials.
		if reason, _, quoted := strings.Cut(err.Error(), ` "`); quoted {
			err = errors.New(reason)
		}
		return nil, fmt.Errorf("%w: %s: %w", svn.ErrMalformedFile, configFile, err)
	}
	base := filepath.Dir(configFile)
	c := &RepoConfig{}
	if name, ok := doc.Lookup("general", "password-db"); ok {
		path := configPath(base, name)
		c.Users, err = userdb.Load(path)
		// Like load_pwdb_config, omit password authentication in these two cases.
		if err != nil && !errors.Is(err, os.ErrPermission) && !errors.Is(err, svn.ErrBadFilename) {
			return nil, fmt.Errorf("%w: %s: %w", svn.ErrAuthnFailed, path, err)
		}
	}
	if name, ok := doc.Lookup("general", "authz-db"); ok {
		path := accessPath(base, name)
		rules, err := readAccessFile(ctx, loc, path)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", svn.ErrAuthzInvalidConfig, path, err)
		}
		var groups io.Reader
		if name, ok := doc.Lookup("general", "groups-db"); ok {
			groupPath := accessPath(base, name)
			groups, err = readAccessFile(ctx, loc, groupPath)
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", svn.ErrAuthzInvalidConfig, groupPath, err)
			}
			path += " (groups: " + groupPath + ")"
		}
		c.Authz, err = authz.Parse(rules, groups)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", svn.ErrAuthzInvalidConfig, path, err)
		}
		force := doc.Get("general", "force-username-case", "")
		if force == "upper" || force == "lower" {
			c.ForceUsernameCase = force
		}
	}
	switch strings.ToLower(doc.Get("sasl", "use-sasl", "false")) {
	case "true", "yes", "on", "1":
		return nil, svn.NewError(svn.ErrBadConfigValue, "SASL requested but not compiled in; set 'use-sasl' to 'false' or recompile svnserve with SASL support")
	case "false", "no", "off", "0":
	default:
		return nil, svn.ErrBadConfigValue
	}
	uuid, err := loc.Repository.UUID(ctx)
	if err != nil {
		return nil, err
	}
	c.Realm = doc.Get("general", "realm", uuid)
	c.AnonAccess = access(doc.Get("general", "anon-access", "read"))
	c.AuthAccess = access(doc.Get("general", "auth-access", "write"))
	if name, ok := doc.Lookup("general", "hooks-env"); ok {
		// svn_repos_hooks_setenv always uses the repository's conf directory.
		c.HooksEnv = configPath(conf, name)
	}
	return c, nil
}

func accessPath(base, name string) string {
	if strings.HasPrefix(name, "^/") || svnpath.IsURL(name) {
		return name
	}
	return configPath(base, name)
}

// canonicalize_access_file and get_repos_config: file URLs identify versioned
// files at HEAD, possibly in a different repository, never plain disk files.
func readAccessFile(ctx context.Context, loc *Location, name string) (io.Reader, error) {
	if strings.HasPrefix(name, "^/") {
		name = loc.Repository.URL() + name[1:]
	} else if !svnpath.IsURL(name) {
		data, err := os.ReadFile(name)
		return bytes.NewReader(data), err
	}
	path, err := svnpath.URIToDirent(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", svn.ErrBadURL, err)
	}
	if !svnpath.DirentIsAbsolute(path) {
		return nil, svn.ErrBadURL
	}
	repo := loc.Repository
	root := filepath.ToSlash(loc.ReposRoot)
	if !svnpath.DirentIsAncestor(root, path) {
		root, err = findRoot(ctx, path)
		if err != nil {
			return nil, err
		}
		if root == "" {
			return nil, svn.ErrRASvnReposNotFound
		}
		repo, err = repos.Open(ctx, filepath.FromSlash(root))
		if err != nil {
			return nil, err
		}
	}
	rel, ok := svnpath.DirentIsChild(root, path)
	if !ok || !validPath(rel) {
		return nil, svn.ErrBadFilename
	}
	head, _, err := repo.Root(ctx, svn.InvalidRevnum)
	if err != nil {
		return nil, err
	}
	data, err := repos.ReadFile(ctx, head, "/"+rel)
	return bytes.NewReader(data), err
}
