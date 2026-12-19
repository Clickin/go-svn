// Command gosvnsync is a non-interactive svnsync client.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/ra"
	_ "github.com/otuschhoff/go-svn/ra/ralocal"
	_ "github.com/otuschhoff/go-svn/radav"
	_ "github.com/otuschhoff/go-svn/rasvn"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/svnsync"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "svnsync:", err)
		os.Exit(1)
	}
}

// svnsync.c (1.15.0): resolve_revnums.
func revisions(value string) (svn.Revnum, svn.Revnum, error) {
	if value == "" {
		return 0, svn.InvalidRevnum, nil
	}
	rr, err := svn.ParseRevisionRange(value)
	if err != nil {
		return 0, 0, err
	}
	for _, r := range []*svn.Revision{&rr.Start, &rr.End} {
		switch r.Kind {
		case svn.RevisionHead:
			r.Number = svn.InvalidRevnum
		case svn.RevisionNumber:
		default:
			return 0, 0, svn.NewError(svn.ErrCLArgParsingError, fmt.Sprintf("Invalid revision range '%s'", value))
		}
	}
	return rr.Start.Number, rr.End.Number, nil
}

type credentials struct{ user, pass string }

func (c credentials) open(ctx context.Context, url string, cfg *config.Config, cache string) (ra.Session, error) {
	cb := &ra.Callbacks{Config: cfg}
	if c.user != "" || c.pass != "" {
		prompt := func(context.Context, string, string, bool) (*auth.Credentials, error) {
			return &auth.Credentials{Username: c.user, Password: c.pass}, nil
		}
		cb.Auth.Prompt.Simple = prompt
		cb.Auth.Prompt.Username = prompt
	} else if cache != "" {
		cb.Auth.Providers = []auth.Provider{auth.NewDiskProvider(cache)}
	}
	session, _, err := ra.Open(ctx, url, cb)
	return session, err
}

const usage = `usage: svnsync SUBCOMMAND [ARGS & OPTIONS ...]
  initialize (init) DEST_URL SOURCE_URL [--allow-non-empty]
  synchronize (sync) DEST_URL [SOURCE_URL]
  copy-revprops DEST_URL [SOURCE_URL] [-r REV[:REV2]]
  info DEST_URL
  help [SUBCOMMAND]`

func run(ctx context.Context, args []string, out io.Writer) error {
	var m svnsync.Mirror
	var quiet, allow, help, noCache bool
	var dir, rev string
	var source, dest, both credentials
	f := flag.NewFlagSet("svnsync", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	for prefix, c := range map[string]*credentials{"source-": &source, "sync-": &dest, "": &both} {
		f.StringVar(&c.user, prefix+"username", "", "authentication username")
		f.StringVar(&c.pass, prefix+"password", "", "authentication password")
	}
	f.StringVar(&dir, "config-dir", "", "configuration directory")
	f.BoolVar(&noCache, "no-auth-cache", false, "disable credential cache")
	f.Bool("non-interactive", false, "never prompt (default)")
	f.BoolVar(&allow, "allow-non-empty", false, "accept existing matching history")
	f.BoolVar(&m.DisableLocking, "disable-locking", false, "use external locking")
	f.BoolVar(&m.StealLock, "steal-lock", false, "steal a stale lock")
	f.BoolVar(&m.SkipUnchanged, "skip-unchanged", false, "skip identical revprops")
	f.StringVar(&m.SourcePropEncoding, "source-prop-encoding", "", "source svn:* property encoding")
	for _, k := range []string{"q", "quiet"} {
		f.BoolVar(&quiet, k, false, "suppress progress")
	}
	for _, k := range []string{"r", "revision"} {
		f.StringVar(&rev, k, "", "revision or range")
	}
	f.BoolVar(&help, "help", false, "show help")
	f.BoolVar(&help, "h", false, "show help")
	var positional []string
	for len(args) > 0 {
		if strings.HasPrefix(args[0], "-r") && len(args[0]) > 2 && args[0][2] != '=' {
			args[0] = "-r=" + args[0][2:]
		}
		if err := f.Parse(args); err != nil {
			return err
		}
		args = f.Args()
		if len(args) > 0 {
			positional = append(positional, args[0])
			args = args[1:]
		}
	}
	if help || len(positional) > 0 && positional[0] == "help" {
		fmt.Fprintln(out, usage)
		f.SetOutput(out)
		f.PrintDefaults()
		return nil
	}
	if len(positional) < 2 || len(positional) > 3 {
		return errors.New(usage)
	}
	cmd, url := positional[0], positional[1]
	var src string
	if len(positional) == 3 {
		src = positional[2]
	}
	switch cmd {
	case "init", "initialize":
		if src == "" {
			return errors.New(usage)
		}
	case "sync", "synchronize":
	case "copy-revprops":
		if src != "" && !svnpath.IsURL(src) {
			if rev != "" {
				return svn.NewError(svn.ErrCLArgParsingError, "Multiple revision arguments encountered")
			}
			rev, src = src, ""
		}
	case "info":
		if src != "" {
			return errors.New(usage)
		}
	default:
		//lint:ignore ST1005 Preserve CLI text; svnsync.c:2301-2306 exits without an SVN error.
		return fmt.Errorf("Unknown command: '%s'", cmd)
	}
	if rev != "" && cmd != "copy-revprops" {
		return svn.NewError(svn.ErrCLArgParsingError, fmt.Sprintf("Subcommand '%s' doesn't accept option '-r'", cmd))
	}
	start, end, err := revisions(rev)
	if err != nil {
		return err
	}
	if both != (credentials{}) {
		if source != (credentials{}) || dest != (credentials{}) {
			return svn.NewError(svn.ErrCLArgParsingError, "Cannot mix shared and source/sync credentials")
		}
		source, dest = both, both
	}
	if !quiet {
		m.Notify = func(s string) { fmt.Fprint(out, s) }
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".subversion")
	}
	cfg, err := config.Load(dir)
	if err != nil {
		return err
	}
	var cache string
	if !noCache {
		cache = filepath.Join(dir, "auth")
	}
	m.Destination, err = dest.open(ctx, url, cfg, cache)
	if err != nil {
		return err
	}
	defer m.Destination.Close()
	if src == "" {
		info, err := svnsync.Info(ctx, m.Destination)
		if err != nil {
			return err
		}
		if cmd == "info" {
			_, err = fmt.Fprintf(out, "Source URL: %s\nSource Repository UUID: %s\nLast Merged Revision: %d\n", info.URL, info.UUID, info.LastMerged)
			return err
		}
		src = info.URL
	}
	m.Source, err = source.open(ctx, src, cfg, cache)
	if err != nil {
		return err
	}
	defer m.Source.Close()
	switch cmd {
	case "init", "initialize":
		return m.Init(ctx, allow)
	case "copy-revprops":
		return m.CopyRevProps(ctx, start, end)
	default:
		return m.Sync(ctx)
	}
}
