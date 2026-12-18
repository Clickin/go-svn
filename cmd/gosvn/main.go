package main

import (
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

const version = "0.1.0"

type command struct {
	stdin        io.Reader
	stdout       io.Writer
	stderr       io.Writer
	client       *client.Client
	global       globalOptions
	commitDeltas int
}

func diagnosticName() string {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "svn" {
		return "svn"
	}
	return "gosvn"
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	options, remaining, err := parseGlobalOptions(args)
	if _, ok := err.(*optionError); ok {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(err), err)
		return 1
	}
	callbacks, err := makeCallbacks(options, stdin, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(err), err)
		return 1
	}
	cmd := &command{stdin: stdin, stdout: stdout, stderr: stderr, global: options}
	if options.quiet && len(remaining) != 0 && remaining[0] != "version" {
		cmd.stdout = io.Discard
	} else {
		callbacks.Notify = cmd.notify
	}
	cmd.client = client.New(callbacks)
	if err := cmd.execute(ctx, remaining); err != nil {
		fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(err), err)
		return 1
	}
	return 0
}

func (cmd *command) execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		cmd.usage()
		return nil
	}
	switch args[0] {
	case "help", "--help", "-h":
		if len(args) > 1 {
			return cmd.commandHelp(args[1])
		}
		cmd.usage()
		return nil
	case "version", "--version":
		if cmd.global.quiet {
			fmt.Fprintln(cmd.stdout, version)
		} else {
			fmt.Fprintf(cmd.stdout, "gosvn, version %s\n", version)
		}
		return nil
	case "info":
		return cmd.info(ctx, args[1:])
	case "cat":
		return cmd.cat(ctx, args[1:])
	case "list", "ls":
		return cmd.list(ctx, args[1:])
	case "status", "stat", "st":
		return cmd.status(ctx, args[1:])
	case "log":
		return cmd.log(ctx, args[1:])
	case "blame", "praise", "annotate":
		return cmd.blame(ctx, args[1:])
	case "diff", "di":
		return cmd.diff(ctx, args[1:])
	case "proplist", "plist", "pl":
		return cmd.readProps(ctx, args[1:], false)
	case "propget", "pget", "pg":
		return cmd.readProps(ctx, args[1:], true)
	case "checkout", "co":
		return cmd.checkout(ctx, args[1:])
	case "update", "up":
		return cmd.update(ctx, args[1:])
	case "switch", "sw":
		return cmd.switchWorkingCopy(ctx, args[1:])
	case "commit", "ci":
		return cmd.commit(ctx, args[1:])
	case "add":
		return cmd.add(ctx, args[1:])
	case "delete", "del", "remove", "rm":
		return cmd.delete(ctx, args[1:])
	case "copy", "cp":
		return cmd.copy(ctx, args[1:])
	case "move", "mv", "rename", "ren":
		return cmd.move(ctx, args[1:])
	case "mkdir":
		return cmd.mkdir(ctx, args[1:])
	case "propset", "pset", "ps":
		return cmd.propset(ctx, args[1:], false)
	case "propdel", "pdel", "pd":
		return cmd.propset(ctx, args[1:], true)
	case "revert":
		return cmd.revert(ctx, args[1:])
	case "resolve", "resolved":
		return cmd.resolve(ctx, args[1:])
	case "cleanup":
		return cmd.cleanup(ctx, args[1:])
	case "upgrade":
		return cmd.upgrade(ctx, args[1:])
	case "lock":
		return cmd.lock(ctx, args[1:])
	case "unlock":
		return cmd.unlock(ctx, args[1:])
	case "export":
		return cmd.export(ctx, args[1:])
	case "import":
		return cmd.importPath(ctx, args[1:])
	case "mergeinfo":
		return cmd.mergeinfo(ctx, args[1:])
	case "relocate":
		return cmd.relocate(ctx, args[1:])
	case "propedit", "pedit", "pe":
		return cmd.propedit(ctx, args[1:])
	case "patch":
		return cmd.patch(ctx, args[1:])
	case "merge":
		return cmd.merge(ctx, args[1:])
	case "changelist", "cl":
		return cmd.changelist(ctx, args[1:])
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func (cmd *command) usage() {
	fmt.Fprintln(cmd.stdout, "usage: gosvn <subcommand> [options] [args]")
	fmt.Fprintln(cmd.stdout, "subcommands: add, blame, cat, changelist, checkout, cleanup, commit, copy, delete, diff, export, import, info, list, lock, log, merge, mergeinfo, mkdir, move, relocate, propedit, propdel, propget, proplist, propset, resolve, revert, status, switch, unlock, update, upgrade, help, version")
}

func canonicalCommand(name string) string {
	canonical := map[string]string{
		"co": "checkout", "up": "update", "sw": "switch", "ci": "commit",
		"del": "delete", "remove": "delete", "rm": "delete", "cp": "copy",
		"mv": "move", "rename": "move", "ren": "move", "pset": "propset", "ps": "propset",
		"pe": "propedit", "pedit": "propedit", "pdel": "propdel", "pd": "propdel", "cl": "changelist",
		"ls": "list", "stat": "status", "st": "status", "praise": "blame", "annotate": "blame",
		"di": "diff", "plist": "proplist", "pl": "proplist", "pget": "propget", "pg": "propget",
	}
	if resolved := canonical[name]; resolved != "" {
		name = resolved
	}
	return name
}

func (cmd *command) commandHelp(name string) error {
	name = canonicalCommand(name)
	if name == "resolved" {
		name = "resolve"
	}
	known := map[string]bool{
		"add": true, "blame": true, "cat": true, "changelist": true, "checkout": true,
		"cleanup": true, "commit": true, "copy": true, "delete": true, "diff": true,
		"export": true, "import": true, "info": true, "list": true, "lock": true,
		"log": true, "mergeinfo": true, "relocate": true, "propedit": true, "merge": true, "patch": true, "mkdir": true, "move": true, "propdel": true,
		"propget": true, "proplist": true, "propset": true, "resolve": true, "revert": true,
		"status": true, "switch": true, "unlock": true, "update": true, "upgrade": true,
	}
	if !known[name] {
		return fmt.Errorf("unknown subcommand %q", name)
	}
	fmt.Fprintf(cmd.stdout, "usage: gosvn %s [options] [args]\n", name)
	return nil
}

func (cmd *command) info(ctx context.Context, args []string) error {
	flags := newFlagSet("info", cmd.stderr)
	depth := depthFlag(flags, svn.DepthEmpty)
	item := flags.String("show-item", "", "information field")
	raw := flags.Bool("no-newline", false, "omit newline")
	xmlOutput := flags.Bool("xml", false, "output in XML")
	revision := flags.String("revision", "", "operative revision")
	flags.StringVar(revision, "r", "", "operative revision")
	if err := flags.Parse(args); err != nil {
		return err
	}
	targets := flags.Args()
	if len(targets) == 0 {
		targets = []string{"."}
	}
	multiple := len(targets) > 1 || *depth > svn.DepthEmpty
	if *raw && (*item == "" || multiple) || *xmlOutput && *item != "" {
		return svn.ErrCLArgParsingError
	}
	entries := make([]infoXMLEntry, 0, len(targets))
	for _, target := range targets {
		parsedRevision, err := parseRevision(*revision)
		if err != nil {
			return err
		}
		err = cmd.client.WalkTargets(ctx, target, parsedRevision, *depth, func(target string) error {
			var info *client.Info
			var err error
			if *item != "" && !isURL(target) && *revision == "" {
				info, err = cmd.client.WorkingInfo(ctx, target)
			} else {
				info, err = cmd.client.Info(ctx, target, client.InfoOptions{Revision: parsedRevision})
				if errors.Is(err, svn.ErrWCPathNotFound) && *revision == "" && !isURL(target) {
					info, err = cmd.client.WorkingInfo(ctx, target)
				}
			}
			if err != nil {
				return err
			}
			if *item != "" {
				if *item == "repos-size" && (info.Kind != svn.NodeFile || info.Size < 0 && multiple) {
					return nil
				}
				v, err := infoItem(ctx, info, *item)
				if err != nil {
					return err
				}
				if multiple {
					fmt.Fprintf(cmd.stdout, "%-10s %s\n", v, displayPath(target))
				} else {
					fmt.Fprint(cmd.stdout, v)
					if !*raw {
						fmt.Fprintln(cmd.stdout)
					}
				}
			} else if *xmlOutput {
				entries = append(entries, makeInfoXMLEntry(info))
			} else {
				printInfo(cmd.stdout, info)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if *xmlOutput {
		return writeXML(cmd.stdout, infoXML{Entries: entries})
	}
	return nil
}

func infoItem(ctx context.Context, i *client.Info, item string) (string, error) {
	switch item {
	case "kind":
		return i.Kind.String(), nil
	case "url":
		return i.URL, nil
	case "relative-url":
		return "^/" + strings.TrimPrefix(strings.TrimPrefix(i.URL, i.RepositoryRoot), "/"), nil
	case "repos-root-url":
		return i.RepositoryRoot, nil
	case "repos-uuid":
		return i.RepositoryUUID, nil
	case "repos-size":
		if i.Size < 0 {
			return "", svn.NewError(svn.ErrUnsupportedFeature, fmt.Sprintf("can't show in-repository size of working copy file '%s'", displayPath(i.Path)))
		}
		if i.Kind == svn.NodeFile {
			return fmt.Sprint(i.Size), nil
		}
	case "revision":
		if !i.Revision.IsValid() {
			return "", nil
		}
		return fmt.Sprint(i.Revision), nil
	case "last-changed-revision":
		if !i.ChangedRevision.IsValid() {
			return "", nil
		}
		return fmt.Sprint(i.ChangedRevision), nil
	case "last-changed-date":
		return svn.FormatDate(i.ChangedDate), nil
	case "last-changed-author":
		return i.ChangedAuthor, nil
	case "schedule", "depth", "changelist", "wc-root", "wc-format", "wc-compatible-version":
		w := i.WorkingCopy
		if w == nil {
			return "", nil
		}
		switch item {
		case "schedule":
			return string(w.Schedule), nil
		case "depth":
			return w.Depth.String(), nil
		case "changelist":
			return w.Changelist, nil
		}
		db, err := wc.Open(ctx, w.Path, wc.Options{})
		if err != nil {
			return "", err
		}
		defer db.Close()
		if item == "wc-root" {
			return db.RootPath(), nil
		}
		if item == "wc-compatible-version" && db.Format() == 31 {
			return "1.8", nil
		}
		return fmt.Sprint(db.Format()), nil
	default:
		return "", fmt.Errorf("invalid --show-item value %q", item)
	}
	return "", nil
}

func (cmd *command) cat(ctx context.Context, args []string) error {
	flags := newFlagSet("cat", cmd.stderr)
	revision := flags.String("revision", "", "operative revision")
	flags.StringVar(revision, "r", "", "operative revision")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("cat requires at least one target")
	}
	parsedRevision, err := parseRevision(*revision)
	if err != nil {
		return err
	}
	for _, target := range flags.Args() {
		if err := cmd.client.Cat(ctx, target, cmd.stdout, client.CatOptions{InfoOptions: client.InfoOptions{Revision: parsedRevision}}); err != nil {
			return err
		}
	}
	return nil
}

func (cmd *command) list(ctx context.Context, args []string) error {
	flags := newFlagSet("list", cmd.stderr)
	var patterns []string
	flags.Func("search", "match entry names against a glob", func(pattern string) error {
		// svn/list-cmd.c:452-457 uses substring matching on Windows.
		if runtime.GOOS == "windows" {
			pattern = "*" + pattern + "*"
		}
		patterns = append(patterns, pattern)
		return nil
	})
	xmlOutput := flags.Bool("xml", false, "output in XML")
	verbose := flags.Bool("verbose", false, "show detailed information")
	flags.BoolVar(verbose, "v", false, "show detailed information")
	revision := flags.String("revision", "", "operative revision")
	depth := depthFlag(flags, svn.DepthImmediates)
	if err := flags.Parse(args); err != nil {
		return err
	}
	targets := flags.Args()
	if len(targets) == 0 {
		targets = []string{"."}
	}
	parsedRevision, err := parseRevision(*revision)
	if err != nil {
		return err
	}

	result := listXML{}
	for _, target := range targets {
		list := listXMLList{Path: target}
		err := cmd.client.List(ctx, target, client.ListOptions{Patterns: patterns, InfoOptions: client.InfoOptions{Revision: parsedRevision}, Depth: *depth}, func(entry client.ListEntry) error {
			if *xmlOutput {
				list.Entries = append(list.Entries, makeListXMLEntry(entry))
			} else if *verbose {
				fmt.Fprintf(cmd.stdout, "%7d %-8s %10d %s %s\n", entry.Entry.CreatedRev, entry.Entry.LastAuthor, entry.Entry.Size, formatHumanTime(entry.Entry.Time), displayListPath(entry))
			} else {
				fmt.Fprintln(cmd.stdout, displayListPath(entry))
			}
			return nil
		})
		if err != nil {
			return err
		}
		result.Lists = append(result.Lists, list)
	}
	if *xmlOutput {
		return writeXML(cmd.stdout, result)
	}
	return nil
}

func (cmd *command) status(ctx context.Context, args []string) error {
	flags := newFlagSet("status", cmd.stderr)
	depth := depthFlag(flags, svn.DepthInfinity)
	xmlOutput := flags.Bool("xml", false, "output in XML")
	verbose := flags.Bool("verbose", false, "show revision information")
	flags.BoolVar(verbose, "v", false, "show revision information")
	updates := flags.Bool("show-updates", false, "contact the repository for updates")
	revision := flags.String("revision", "", "revision to compare against")
	quiet := flags.Bool("quiet", false, "show only locally modified items")
	flags.BoolVar(quiet, "q", false, "show only locally modified items")
	if err := flags.Parse(args); err != nil {
		return err
	}
	targets := flags.Args()
	if len(targets) == 0 {
		targets = []string{"."}
	}
	rev, err := parseRevision(*revision)
	if err != nil {
		return err
	}
	if !*updates && *revision != "" {
		return errors.New("--revision (-r) option valid only with --show-updates (-u) option")
	}
	result := statusXML{}
	for _, target := range targets {
		targetAbs, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		var statuses []*wc.Status
		against, err := cmd.client.Status(ctx, target, rev, wc.StatusOptions{Depth: *depth, Verbose: *verbose, ShowUpdates: *updates}, func(status *wc.Status) error {
			copy := *status
			rel, err := filepath.Rel(targetAbs, status.Path)
			if err != nil {
				return err
			}
			copy.Path = filepath.Join(target, rel)
			if !filepath.IsAbs(target) {
				if copy.MovedFrom != "" {
					copy.MovedFrom = displayPath(copy.MovedFrom)
				}
				if copy.MovedTo != "" {
					copy.MovedTo = displayPath(copy.MovedTo)
				}
			}
			statuses = append(statuses, &copy)
			return nil
		})
		if err != nil {
			return err
		}
		sort.Slice(statuses, func(i, j int) bool { return statuses[i].Path < statuses[j].Path })
		targetXML := statusXMLTarget{Path: target}
		for _, status := range statuses {
			if *quiet && !status.Conflicted && (status.NodeStatus == wc.StatusUnversioned || status.NodeStatus == wc.StatusNone || status.NodeStatus == wc.StatusExternal && !*verbose && status.RepositoryStatus == wc.StatusNone) {
				continue
			}
			if *xmlOutput {
				targetXML.Entries = append(targetXML.Entries, makeStatusXMLEntry(status))
			} else {
				printStatus(cmd.stdout, status, *verbose, *updates)
			}
		}
		if *updates {
			targetXML.Against = &commitXML{Revision: against}
			if !*xmlOutput {
				fmt.Fprintf(cmd.stdout, "Status against revision: %6d\n", against)
			}
		}
		result.Targets = append(result.Targets, targetXML)
	}
	if *xmlOutput {
		return writeXML(cmd.stdout, result)
	}
	return nil
}

func depthFlag(flags *flag.FlagSet, depth svn.Depth) *svn.Depth {
	flags.Func("depth", "operation depth", func(value string) error {
		d, err := svn.ParseDepth(value)
		if err != nil {
			return err
		}
		if d < svn.DepthEmpty {
			return fmt.Errorf("invalid depth %q", value)
		}
		depth = d
		return nil
	})
	return &depth
}

func newFlagSet(name string, output io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(output)
	return flags
}

func parseRevision(value string) (svn.Revision, error) {
	if value == "" {
		return svn.Revision{}, nil
	}
	return svn.ParseRevision(value)
}

func errorCode(err error) int {
	if code, ok := svn.ErrorCode(err); ok {
		return int(code)
	}
	return int(svn.ErrBase)
}

func writeXML(output io.Writer, value any) error {
	if _, err := io.WriteString(output, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"); err != nil {
		return err
	}
	encoder := xml.NewEncoder(output)
	encoder.Indent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return err
	}
	return encoder.Flush()
}

type infoXML struct {
	XMLName xml.Name       `xml:"info"`
	Entries []infoXMLEntry `xml:"entry"`
}

type infoXMLEntry struct {
	Kind       string        `xml:"kind,attr"`
	Path       string        `xml:"path,attr"`
	Revision   svn.Revnum    `xml:"revision,attr"`
	Size       *int64        `xml:"size,attr,omitempty"`
	URL        string        `xml:"url"`
	Relative   string        `xml:"relative-url"`
	Repository repositoryXML `xml:"repository"`
	Commit     commitXML     `xml:"commit"`
}

type repositoryXML struct {
	Root string `xml:"root"`
	UUID string `xml:"uuid"`
}

type commitXML struct {
	Revision svn.Revnum `xml:"revision,attr"`
	Author   string     `xml:"author,omitempty"`
	Date     string     `xml:"date,omitempty"`
}

func makeInfoXMLEntry(info *client.Info) infoXMLEntry {
	entryPath := info.Path
	if parsed, err := url.Parse(info.Path); err == nil && parsed.Scheme != "" {
		entryPath = path.Base(parsed.Path)
	}
	entry := infoXMLEntry{Kind: info.Kind.String(), Path: entryPath, Revision: info.Revision, URL: info.URL,
		Relative:   "^/" + strings.TrimPrefix(info.URL, strings.TrimSuffix(info.RepositoryRoot, "/")+"/"),
		Repository: repositoryXML{Root: info.RepositoryRoot, UUID: info.RepositoryUUID},
		Commit:     commitXML{Revision: info.ChangedRevision, Author: info.ChangedAuthor, Date: formatXMLTime(info.ChangedDate)}}
	if info.Kind == svn.NodeFile && info.Size >= 0 {
		entry.Size = &info.Size
	}
	return entry
}

func treeDescription(c *wc.Conflict, kind svn.NodeKind) string {
	if kind == svn.NodeNone {
		kind = c.Left.Kind
	}
	local := kind.String() + " " + map[string]string{"added": "add", "deleted": "delete", "edited": "edit", "obstructed": "obstruction", "replaced": "replace", "moved-away": "moved away", "moved-here": "moved here"}[c.TreeReason]
	switch c.TreeReason {
	case "missing":
		local = "missing or deleted or moved away"
	case "unversioned":
		local = "unversioned"
	}
	incoming := c.Right.Kind.String() + " edit"
	switch c.TreeAction {
	case "added":
		incoming = c.Right.Kind.String() + " add"
	case "deleted":
		incoming = c.Left.Kind.String() + " delete or move"
	case "replaced":
		incoming = "replace with " + c.Right.Kind.String()
	}
	return fmt.Sprintf("local %s, incoming %s upon %s", local, incoming, c.Operation)
}

func printInfo(output io.Writer, info *client.Info) {
	fmt.Fprintf(output, "Path: %s\n", info.Path)
	fmt.Fprintf(output, "Name: %s\n", filepath.Base(info.Path))
	fmt.Fprintf(output, "URL: %s\n", info.URL)
	fmt.Fprintf(output, "Relative URL: ^/%s\n", strings.TrimPrefix(info.URL, strings.TrimSuffix(info.RepositoryRoot, "/")+"/"))
	fmt.Fprintf(output, "Repository Root: %s\n", info.RepositoryRoot)
	fmt.Fprintf(output, "Repository UUID: %s\n", info.RepositoryUUID)
	fmt.Fprintf(output, "Revision: %d\n", info.Revision)
	fmt.Fprintf(output, "Node Kind: %s\n", info.Kind)
	fmt.Fprintf(output, "Last Changed Author: %s\n", info.ChangedAuthor)
	fmt.Fprintf(output, "Last Changed Rev: %d\n", info.ChangedRevision)
	if !info.ChangedDate.IsZero() {
		fmt.Fprintf(output, "Last Changed Date: %s\n", info.ChangedDate.Local().Format("2006-01-02 15:04:05 -0700 (Mon, 02 Jan 2006)"))
	}
	if w := info.WorkingCopy; w != nil && w.Conflict != nil && w.Conflict.Tree {
		c := w.Conflict
		fmt.Fprintf(output, "Tree conflict: %s\n", treeDescription(c, info.Kind))
		fmt.Fprintf(output, "  Source  left: (%s) ^/%s@%d\n", c.Left.Kind, c.Left.Path, c.Left.Revision)
		fmt.Fprintf(output, "  Source right: (%s) ^/%s@%d\n", c.Right.Kind, c.Right.Path, c.Right.Revision)
	}
	if info.Size >= 0 && info.Kind == svn.NodeFile {
		fmt.Fprintf(output, "Size in Repository: %d\n", info.Size)
	}
	fmt.Fprintln(output)
}

type listXML struct {
	XMLName xml.Name      `xml:"lists"`
	Lists   []listXMLList `xml:"list"`
}

type listXMLList struct {
	Path    string         `xml:"path,attr"`
	Entries []listXMLEntry `xml:"entry"`
}

type listXMLEntry struct {
	Kind   string    `xml:"kind,attr"`
	Name   string    `xml:"name"`
	Size   int64     `xml:"size,omitempty"`
	Commit commitXML `xml:"commit"`
}

func makeListXMLEntry(entry client.ListEntry) listXMLEntry {
	return listXMLEntry{Kind: entry.Entry.Kind.String(), Name: entry.Path, Size: entry.Entry.Size,
		Commit: commitXML{Revision: entry.Entry.CreatedRev, Author: entry.Entry.LastAuthor, Date: formatXMLTime(entry.Entry.Time)}}
}

func displayListPath(entry client.ListEntry) string {
	if entry.Entry.Kind == svn.NodeDir {
		return entry.Path + "/"
	}
	return entry.Path
}

type statusXML struct {
	XMLName xml.Name          `xml:"status"`
	Targets []statusXMLTarget `xml:"target"`
}

type statusXMLTarget struct {
	Path    string           `xml:"path,attr"`
	Entries []statusXMLEntry `xml:"entry"`
	Against *commitXML       `xml:"against,omitempty"`
}

type statusXMLEntry struct {
	Path        string       `xml:"path,attr"`
	WCStatus    wcStatusXML  `xml:"wc-status"`
	ReposStatus *wcStatusXML `xml:"repos-status,omitempty"`
}

type statusLockXML struct {
	Token   string `xml:"token"`
	Owner   string `xml:"owner"`
	Comment string `xml:"comment,omitempty"`
	Created string `xml:"created"`
	Expires string `xml:"expires,omitempty"`
}

func statusLock(lock *svn.Lock) *statusLockXML {
	if lock == nil {
		return nil
	}
	return &statusLockXML{Token: lock.Token, Owner: lock.Owner, Comment: lock.Comment, Created: formatXMLTime(lock.CreationDate), Expires: formatXMLTime(lock.ExpirationDate)}
}

type wcStatusXML struct {
	MovedFrom  string         `xml:"moved-from,attr,omitempty"`
	MovedTo    string         `xml:"moved-to,attr,omitempty"`
	Item       string         `xml:"item,attr"`
	Props      string         `xml:"props,attr"`
	Revision   *svn.Revnum    `xml:"revision,attr,omitempty"`
	Copied     bool           `xml:"copied,attr,omitempty"`
	Switched   bool           `xml:"switched,attr,omitempty"`
	Tree       bool           `xml:"tree-conflicted,attr,omitempty"`
	Commit     *commitXML     `xml:"commit,omitempty"`
	Lock       *statusLockXML `xml:"lock,omitempty"`
	Changelist string         `xml:"changelist,omitempty"`
}

func makeStatusXMLEntry(status *wc.Status) statusXMLEntry {
	entry := statusXMLEntry{Path: status.Path, WCStatus: wcStatusXML{Item: string(status.NodeStatus), Props: string(status.PropertyStatus), Copied: status.Copied, Switched: status.Switched, Tree: status.TreeConflicted, Changelist: status.Changelist}}
	entry.WCStatus.MovedFrom, entry.WCStatus.MovedTo = status.MovedFrom, status.MovedTo
	entry.WCStatus.Lock = statusLock(status.Lock)
	if status.NodeStatus == wc.StatusDeleted || status.PropertyStatus == wc.StatusNormal && !status.HasProperties {
		entry.WCStatus.Props = "none"
	}
	if status.NodeStatus != wc.StatusNone && status.NodeStatus != wc.StatusUnversioned && !status.Copied {
		entry.WCStatus.Revision = &status.Revision
	}
	if status.RepositoryStatus != wc.StatusNone || status.RepositoryLock != nil {
		item, props := status.RepositoryStatus, status.RepositoryPropertyStatus
		if item == wc.StatusModified {
			item = status.RepositoryTextStatus
		}
		if item == "" {
			item = wc.StatusNone
		}
		if props == "" {
			props = wc.StatusNone
		}
		entry.ReposStatus = &wcStatusXML{Item: string(item), Props: string(props), Lock: statusLock(status.RepositoryLock)}
	}
	if status.ChangedRevision.IsValid() && status.NodeStatus != wc.StatusUnversioned {
		entry.WCStatus.Commit = &commitXML{Revision: status.ChangedRevision, Author: status.ChangedAuthor, Date: formatXMLTime(status.ChangedDate)}
	}
	return entry
}

func printStatus(output io.Writer, status *wc.Status, verbose, updates bool) {
	line := []byte("       ")
	line[0] = statusCode(status.NodeStatus)
	if status.NodeStatus != wc.StatusAdded {
		line[1] = statusCode(status.PropertyStatus)
	}
	switch {
	case updates && status.RepositoryLock != nil:
		if status.Lock == nil {
			line[5] = 'O'
		} else if status.Lock.Token != status.RepositoryLock.Token {
			line[5] = 'T'
		} else {
			line[5] = 'K'
		}
	case updates && status.Lock != nil:
		line[5] = 'B'
	case status.Lock != nil:
		line[5] = 'K'
	}
	if status.WCInfoLocked {
		line[2] = 'L'
	}
	if status.Copied {
		line[3] = '+'
	}
	if status.FileExternal {
		line[4] = 'X'
	} else if status.Switched {
		line[4] = 'S'
	}
	if status.TreeConflicted {
		line[6] = 'C'
		if status.Conflict != nil {
			defer fmt.Fprintf(output, "      >   %s\n", treeDescription(status.Conflict, status.Kind))
		}
	}
	if status.MovedTo != "" {
		defer fmt.Fprintf(output, "        > moved to %s\n", status.MovedTo)
	}
	if status.MovedFrom != "" {
		defer fmt.Fprintf(output, "        > moved from %s\n", status.MovedFrom)
	}
	if !verbose && !updates {
		fmt.Fprintf(output, "%s %s\n", line, status.Path)
		return
	}
	star := ' '
	if status.RepositoryStatus != wc.StatusNone {
		star = '*'
	}
	var working, changed, author string
	switch status.NodeStatus {
	case wc.StatusUnversioned, wc.StatusNone, wc.StatusExternal, wc.StatusIgnored:
	default:
		working, changed, author = fmt.Sprint(status.Revision), fmt.Sprint(status.ChangedRevision), status.ChangedAuthor
		if status.Copied || !status.Revision.IsValid() {
			working = "-"
		}
		if !status.ChangedRevision.IsValid() {
			changed = " ? "
		}
		if author == "" {
			author = " ? "
		}
	}
	if status.TreeConflicted && status.Kind == svn.NodeNone {
		working, changed, author = "", "", ""
	}
	if verbose {
		fmt.Fprintf(output, "%s %c %8s %8s %-12s %s\n", line, star, working, changed, author, status.Path)
	} else {
		fmt.Fprintf(output, "%s %c %8s   %s\n", line, star, working, status.Path)
	}
}

func statusCode(status wc.StatusKind) byte {
	switch status {
	case wc.StatusModified:
		return 'M'
	case wc.StatusAdded:
		return 'A'
	case wc.StatusDeleted:
		return 'D'
	case wc.StatusReplaced:
		return 'R'
	case wc.StatusMissing:
		return '!'
	case wc.StatusObstructed:
		return '~'
	case wc.StatusConflicted:
		return 'C'
	case wc.StatusIgnored:
		return 'I'
	case wc.StatusUnversioned:
		return '?'
	case wc.StatusExternal:
		return 'X'
	default:
		return ' '
	}
}

func formatXMLTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func formatHumanTime(value time.Time) string {
	if value.IsZero() {
		return "                   "
	}
	return value.Local().Format("Jan 02 15:04")
}
