package main

import (
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	"github.com/otuschhoff/go-svn/wc"
)

const version = "0.1.0"

type command struct {
	stdin            io.Reader
	stdout           io.Writer
	stderr           io.Writer
	client           *client.Client
	global           globalOptions
	commitDeltas     int
	commitBase       string
	updateChanged    bool
	shallowCopyDepth svn.Depth
}

func programName() string {
	return strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
}

func diagnosticName() string {
	if programName() == "svn" {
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
	options, remaining, err := parseOptions(args, stdin)
	if _, ok := err.(*optionError); ok {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(err), err)
		return 1
	}
	if len(remaining) == 0 {
		fmt.Fprintf(stderr, "Type '%s help' for usage.\n", programName())
		return 1
	}
	callbacks, err := makeCallbacks(options, stdin, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(err), err)
		return 1
	}
	cmd := &command{stdin: stdin, stdout: stdout, stderr: stderr, global: options}
	if options.quiet && remaining[0] != "version" {
		cmd.stdout = io.Discard
	} else {
		callbacks.Notify = cmd.notify
	}
	cmd.client = client.New(callbacks)
	if err := cmd.execute(ctx, remaining); err != nil {
		if errors.Is(err, svn.ErrWCUpgradeRequired) {
			fmt.Fprintf(stderr, "%s: E155036: Please see the 'svn upgrade' command\n", diagnosticName())
		}
		fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(err), err)
		var e *svn.Error
		if errors.As(err, &e) && (e.Code == svn.ErrRACannotCreateSession || e.Code == svn.ErrMergeinfoParseError || e.Code == svn.ErrWCNotUpToDate || e.Code == svn.ErrWCCorruptTextBase || e.Code == svn.ErrReposPostLockHookFailed || e.Code == svn.ErrReposPostUnlockHookFailed) && e.Child != nil {
			fmt.Fprintf(stderr, "%s: E%06d: %v\n", diagnosticName(), errorCode(e.Child), e.Child)
		}
		return 1
	}
	return 0
}

func (cmd *command) execute(ctx context.Context, args []string) error {
	if canonicalCommand(args[0]) != "propset" && !cmd.global.forceLog {
		if err := cmd.checkLogSource(ctx, args[0] == "lock"); err != nil {
			return err
		}
	}
	switch args[0] {
	case "help":
		cmd.help(args[1:])
		return nil
	case "auth":
		return cmd.listAuth(ctx, args[1:])
	case "version":
		return cmd.printVersion()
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
	case "blame", "praise", "annotate", "ann":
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

func canonicalCommand(name string) string {
	canonical := map[string]string{
		"?": "help", "h": "help", "ann": "blame",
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

func (cmd *command) info(ctx context.Context, args []string) error {
	flags := newFlagSet("info", cmd.stderr)
	viewspec := flags.String("x-viewspec", "", "working copy layout")
	human := flags.Bool("human-readable", false, "show human-readable sizes")
	incremental := flags.Bool("incremental", false, "omit XML wrapper")
	depth := depthFlag(flags, svn.DepthEmpty)
	includeExternals := flags.Bool("include-externals", false, "visit external working copies")
	var changelists stringListFlag
	flags.Var(&changelists, "changelist", "restrict to changelist")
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
	if err := cmd.client.ResolveRelativeTargets(ctx, targets); err != nil {
		return err
	}
	if *viewspec != "" {
		return cmd.viewspec(ctx, targets, *viewspec)
	}
	multiple := len(targets) > 1 || *depth > svn.DepthEmpty
	if *xmlOutput && *item != "" {
		return svn.NewError(svn.ErrCLArgParsingError, "--show-item is not valid in --xml mode")
	}
	if *incremental && !*xmlOutput {
		return svn.NewError(svn.ErrCLArgParsingError, "--incremental is only valid in --xml mode")
	}
	if *raw && (*item == "" || multiple) {
		return svn.NewError(svn.ErrCLArgParsingError, "--no-newline is only available for single-target, non-recursive info operations")
	}
	missing := false
	entries := make([]infoXMLEntry, 0, len(targets))
	for _, target := range targets {
		parsedRevision, err := parseRevision(*revision)
		if err != nil {
			return err
		}
		err = cmd.client.WalkInfo(ctx, target, parsedRevision, *depth, *includeExternals, func(info *client.Info) error {
			if len(changelists) != 0 && (info.WorkingCopy == nil || !slices.Contains(changelists, info.WorkingCopy.Changelist)) {
				return nil
			}
			if *item != "" {
				if *item == "repos-size" && (info.Kind != svn.NodeFile || info.Size < 0 && multiple) {
					return nil
				}
				v, err := infoItem(ctx, info, *item, *human)
				if err != nil {
					return err
				}
				if multiple {
					fmt.Fprintf(cmd.stdout, "%-10s %s\n", v, displayPath(info.Path))
				} else {
					fmt.Fprint(cmd.stdout, v)
					if !*raw {
						fmt.Fprintln(cmd.stdout)
					}
				}
			} else if *xmlOutput {
				entries = append(entries, makeInfoXMLEntry(info))
			} else {
				printInfo(cmd.stdout, info, *human)
			}
			return nil
		})
		if errors.Is(err, svn.ErrWCPathNotFound) {
			abs, err := filepath.Abs(target)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.stderr, "%s: warning: W155010: The node '%s' was not found.\n\n", diagnosticName(), abs)
			missing = true
			continue
		}
		if errors.Is(err, svn.ErrFSNotFound) && isURL(target) {
			fmt.Fprintf(cmd.stderr, "%s: warning: W170000: %v\n\n", diagnosticName(), err)
			missing = true
			continue
		}
		if err != nil {
			return err
		}
	}
	if *incremental {
		enc := xml.NewEncoder(cmd.stdout)
		for _, entry := range entries {
			if err := enc.EncodeElement(entry, xml.StartElement{Name: xml.Name{Local: "entry"}}); err != nil {
				return err
			}
		}
	} else if *xmlOutput {
		if err := writeXML(cmd.stdout, infoXML{Entries: entries}); err != nil {
			return err
		}
	}
	if missing {
		return svn.NewError(svn.ErrIllegalTarget, "Could not display info for all targets because some targets don't exist")
	}
	return nil
}

func infoSize(size int64, human bool) string {
	if !human {
		return fmt.Sprint(size)
	}
	value := float64(size)
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	for value >= 1000 && len(units) > 1 {
		value /= 1024
		units = units[1:]
	}
	if units[0] != "B" && value < 9.95 {
		return fmt.Sprintf("%.1f %s", value, units[0])
	}
	return fmt.Sprintf("%.0f %s", value, units[0])
}

func infoItem(ctx context.Context, i *client.Info, item string, human bool) (string, error) {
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
			return infoSize(i.Size, human), nil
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
		return formatXMLTime(i.ChangedDate), nil
	case "last-changed-author":
		return i.ChangedAuthor, nil
	case "schedule", "depth", "changelist", "wc-root", "wc-format", "wc-compatible-version", "store-pristine":
		w := i.WorkingCopy
		if w == nil {
			return "", nil
		}
		switch item {
		case "store-pristine":
			return makeInfoXMLEntry(i).WC.Store, nil
		case "schedule":
			return string(w.Schedule), nil
		case "depth":
			return w.Depth.String(), nil
		case "changelist":
			return w.Changelist, nil
		}
		if item == "wc-root" {
			return i.WorkingCopyRoot, nil
		}
		if item == "wc-compatible-version" {
			return makeInfoXMLEntry(i).WC.Compatible, nil
		}
		return fmt.Sprint(i.WorkingCopyFormat), nil
	default:
		message := fmt.Sprintf("'%s' is not a valid value for --show-item", item)
		for _, candidate := range []string{"wc-root", "wc-format", "repos-size", "repos-uuid", "repos-root-url", "last-changed-author", "last-changed-date", "last-changed-revision"} {
			if strings.HasSuffix(candidate, "-"+item) {
				message += fmt.Sprintf("; did you mean '%s'?", candidate)
				break
			}
		}
		return "", svn.NewError(svn.ErrCLArgParsingError, message)
	}
	return "", nil
}

func (cmd *command) cat(ctx context.Context, args []string) error {
	flags := newFlagSet("cat", cmd.stderr)
	ignoreKeywords := flags.Bool("ignore-keywords", false, "do not expand keywords")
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
	var failure error
	for _, target := range flags.Args() {
		err := cmd.client.Cat(ctx, target, cmd.stdout, client.CatOptions{InfoOptions: client.InfoOptions{Revision: parsedRevision}, IgnoreKeywords: *ignoreKeywords})
		var reason string
		switch {
		case err == nil:
			continue
		case errors.Is(err, svn.ErrClientIsDirectory):
			reason = "are directories"
		case errors.Is(err, svn.ErrUnversionedResource):
			reason = "are not versioned"
		case errors.Is(err, svn.ErrFSNotFound), errors.Is(err, svn.ErrEntryNotFound):
			reason = "don't exist"
		default:
			return err
		}
		if !cmd.global.quiet {
			fmt.Fprintf(cmd.stderr, "%s: warning: W%06d: %v\n", diagnosticName(), errorCode(err), err)
		}
		failure = svn.NewError(svn.ErrIllegalTarget, "Could not cat all targets because some targets "+reason)
	}
	return failure
}

func (cmd *command) list(ctx context.Context, args []string) error {
	flags := newFlagSet("list", cmd.stderr)
	human := flags.Bool("human-readable", false, "show human-readable sizes")
	incremental := flags.Bool("incremental", false, "omit XML wrapper")
	include := flags.Bool("include-externals", false, "list externals")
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

	if err := cmd.client.ResolveRelativeTargets(ctx, targets); err != nil {
		return err
	}
	if *incremental && !*xmlOutput {
		return svn.NewError(svn.ErrCLArgParsingError, "--incremental is only valid in --xml mode")
	}
	if *xmlOutput && *verbose {
		return svn.NewError(svn.ErrCLArgParsingError, "--verbose is not valid in --xml mode")
	}
	if *xmlOutput && *human {
		return svn.NewError(svn.ErrCLArgParsingError, "--human-readable is not valid in --xml mode")
	}
	authorWidth, maxAuthorWidth, sizeWidth := 8, 16, 10
	if *human {
		authorWidth, maxAuthorWidth, sizeWidth = 14, 22, 4
	}
	result := listXML{}
	missing := false
	for _, target := range targets {
		list := listXMLList{Path: target}
		var parent, external string
		err := cmd.client.List(ctx, target, client.ListOptions{IncludeExternals: *include, FetchLocks: *verbose, Patterns: patterns, InfoOptions: client.InfoOptions{Revision: parsedRevision}, Depth: *depth}, func(entry client.ListEntry) error {
			if entry.ExternalTarget != "" && (parent != entry.ExternalParentURL || external != entry.ExternalTarget) {
				parent, external = entry.ExternalParentURL, entry.ExternalTarget
				if *xmlOutput {
					list.Externals = append(list.Externals, listXMLExternal{Parent: parent, Target: external})
				} else {
					fmt.Fprintf(cmd.stdout, "Listing external '%s' defined on '%s':\n", external, parent)
				}
			}
			if *xmlOutput && entry.ExternalTarget != "" {
				group := &list.Externals[len(list.Externals)-1]
				group.Entries = append(group.Entries, makeListXMLEntry(entry))
			} else if *xmlOutput {
				list.Entries = append(list.Entries, makeListXMLEntry(entry))
			} else if *verbose {
				lock, size := " ", ""
				if entry.Lock != nil {
					lock = "O"
				}
				if entry.Entry.Kind == svn.NodeFile {
					size = infoSize(entry.Entry.Size, *human)
					if *human {
						n, unit, _ := strings.Cut(size, " ")
						size = n + unit[:1]
					}
				}
				author := firstNonempty(entry.Entry.LastAuthor, " ? ")
				authorWidth = min(max(authorWidth, len(author)), maxAuthorWidth)
				fmt.Fprintf(cmd.stdout, "%7d %-*.*s %s %*s %12s %s\n", entry.Entry.CreatedRev, authorWidth, authorWidth, author, lock, sizeWidth, size, formatHumanTime(entry.Entry.Time), displayListPath(entry))
			} else {
				fmt.Fprintln(cmd.stdout, displayListPath(entry))
			}
			return nil
		})
		if errors.Is(err, svn.ErrWCPathNotFound) || errors.Is(err, svn.ErrFSNotFound) {
			fmt.Fprintf(cmd.stderr, "%s: warning: W%06d: %v\n", diagnosticName(), errorCode(err), err)
			missing = true
			continue
		}
		if err != nil {
			return err
		}
		result.Lists = append(result.Lists, list)
	}
	if *xmlOutput {
		if err := writeListXML(cmd.stdout, result, *incremental); err != nil {
			return err
		}
	}
	if missing {
		return svn.NewError(svn.ErrIllegalTarget, "Could not list all targets because some targets don't exist")
	}
	return nil
}

func (cmd *command) status(ctx context.Context, args []string) error {
	flags := newFlagSet("status", cmd.stderr)
	incremental := flags.Bool("incremental", false, "omit XML wrapper")
	var filters stringListFlag
	flags.Var(&filters, "changelist", "restrict to changelist")
	depth := depthFlag(flags, svn.DepthUnknown)
	xmlOutput := flags.Bool("xml", false, "output in XML")
	verbose := flags.Bool("verbose", false, "show revision information")
	flags.BoolVar(verbose, "v", false, "show revision information")
	updates := flags.Bool("show-updates", false, "contact the repository for updates")
	revision := flags.String("revision", "", "revision to compare against")
	ignoreExternals := flags.Bool("ignore-externals", false, "skip external working copies")
	noIgnore := flags.Bool("no-ignore", false, "include ignored items")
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
	if *incremental && !*xmlOutput {
		return svn.NewError(svn.ErrCLArgParsingError, "'incremental' option only valid in XML mode")
	}
	groups := map[string][]*wc.Status{}
	result := statusXML{}
	count, summarize := cmd.conflictSummary()
	for _, target := range targets {
		targetAbs, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		var statuses []*wc.Status
		type externalStatus struct {
			path    string
			against svn.Revnum
			entries []*wc.Status
		}
		var externals []externalStatus
		against, err := cmd.client.Status(ctx, target, rev, wc.StatusOptions{Config: cmd.client.Callbacks.Config, ExternalStatus: func(p string, r svn.Revnum) {
			if *xmlOutput {
				return
			}
			group := externalStatus{path: displayPath(p), against: r}
			for len(statuses) > 0 {
				s := statuses[len(statuses)-1]
				if s.NodeStatus == wc.StatusExternal || s.Path != group.path && !strings.HasPrefix(s.Path, group.path+string(filepath.Separator)) {
					break
				}
				group.entries = append(group.entries, s)
				statuses = statuses[:len(statuses)-1]
			}
			externals = append(externals, group)
		}, Depth: *depth, Verbose: *verbose, ShowUpdates: *updates, NoIgnore: *noIgnore, IncludeExternals: !*ignoreExternals}, func(status *wc.Status) error {
			if len(filters) > 0 && !slices.Contains(filters, status.Changelist) {
				return nil
			}
			copy := *status
			rel, err := filepath.Rel(targetAbs, status.Path)
			if err != nil {
				return err
			}
			copy.Path = filepath.Join(target, rel)
			for _, partner := range []*string{&copy.MovedFrom, &copy.MovedTo} {
				if *partner == "" {
					continue
				}
				if rel, err := filepath.Rel(targetAbs, *partner); err == nil {
					if filepath.IsLocal(rel) {
						*partner = filepath.Join(target, rel)
					} else {
						*partner = rel
					}
				}
			}
			if copy.Changelist != "" {
				groups[copy.Changelist] = append(groups[copy.Changelist], &copy)
			} else {
				statuses = append(statuses, &copy)
			}
			return nil
		})
		if errors.Is(err, svn.ErrWCPathNotFound) {
			fmt.Fprintf(cmd.stderr, "%s: warning: W155010: The node '%s' was not found.\n", diagnosticName(), targetAbs)
			continue
		}
		if errors.Is(err, svn.ErrWCNotWorkingCopy) {
			fmt.Fprintf(cmd.stderr, "%s: warning: W155007: '%s' is not a working copy\n", diagnosticName(), targetAbs)
			continue
		}
		if err != nil {
			return err
		}
		sort.SliceStable(statuses, func(i, j int) bool {
			if *updates && statuses[i].Path != statuses[j].Path && (statuses[i].Path == target || statuses[j].Path == target) {
				return statuses[j].Path == target
			}
			return statuses[i].Path < statuses[j].Path
		})
		targetXML := statusXMLTarget{Path: target}
		printEntry := func(status *wc.Status) {
			if *quiet && !status.Conflicted && (status.NodeStatus == wc.StatusUnversioned || status.NodeStatus == wc.StatusNone || status.NodeStatus == wc.StatusExternal && !*verbose && status.RepositoryStatus == wc.StatusNone) {
				return
			}
			if *xmlOutput {
				targetXML.Entries = append(targetXML.Entries, makeStatusXMLEntry(status))
			} else {
				printStatus(cmd.stdout, status, *verbose, *updates)
				if c := status.Conflict; c != nil {
					if c.Tree {
						count(notify.Notify{Action: notify.ActionTreeConflict})
					}
					n := notify.Notify{Action: notify.ActionUpdateUpdate}
					if c.Text {
						n.ContentState = 'C'
					}
					if c.Property {
						n.PropertyState = 'C'
					}
					count(n)
				}
			}
		}
		for _, status := range statuses {
			printEntry(status)
		}
		if *updates {
			targetXML.Against = &commitXML{Revision: against}
			if !*xmlOutput {
				fmt.Fprintf(cmd.stdout, "Status against revision: %6d\n", against)
			}
		}
		for _, ext := range externals {
			fmt.Fprintf(cmd.stdout, "\nPerforming status on external item at '%s':\n", ext.path)
			for i := len(ext.entries) - 1; i >= 0; i-- {
				printEntry(ext.entries[i])
			}
			if *updates {
				fmt.Fprintf(cmd.stdout, "Status against revision: %6d\n", ext.against)
			}
		}
		result.Targets = append(result.Targets, targetXML)
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		group := statusXMLGroup{Name: name}
		if !*xmlOutput {
			fmt.Fprintf(cmd.stdout, "\n--- Changelist '%s':\n", name)
		}
		for _, status := range groups[name] {
			if *xmlOutput {
				group.Entries = append(group.Entries, makeStatusXMLEntry(status))
			} else {
				printStatus(cmd.stdout, status, *verbose, *updates)
			}
		}
		result.Groups = append(result.Groups, group)
	}
	if *incremental {
		encoder := xml.NewEncoder(cmd.stdout)
		if err := encoder.Encode(result.Targets); err != nil {
			return err
		}
		return encoder.Encode(result.Groups)
	}
	if *xmlOutput {
		return writeXML(cmd.stdout, result)
	}
	if !*quiet {
		summarize()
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
	Path       string            `xml:"path,attr"`
	Kind       string            `xml:"kind,attr"`
	Revision   string            `xml:"revision,attr"`
	Size       *int64            `xml:"size,attr,omitempty"`
	URL        string            `xml:"url,omitempty"`
	Relative   string            `xml:"relative-url,omitempty"`
	Repository repositoryXML     `xml:"repository"`
	WC         *infoWCXML        `xml:"wc-info,omitempty"`
	Commit     *commitXML        `xml:"commit,omitempty"`
	Lock       *statusLockXML    `xml:"lock,omitempty"`
	Tree       *infoConflictXML  `xml:"tree-conflict,omitempty"`
	Conflicts  []infoConflictXML `xml:"conflict,omitempty"`
}

type infoConflictXML struct {
	Type      string           `xml:"type,attr,omitempty"`
	Victim    string           `xml:"victim,attr,omitempty"`
	Kind      string           `xml:"kind,attr,omitempty"`
	Operation string           `xml:"operation,attr"`
	Action    string           `xml:"action,attr,omitempty"`
	Reason    string           `xml:"reason,attr,omitempty"`
	Versions  []infoVersionXML `xml:"version"`
	Old       string           `xml:"prev-base-file,omitempty"`
	Working   string           `xml:"prev-wc-file,omitempty"`
	New       string           `xml:"cur-base-file,omitempty"`
	Prop      string           `xml:"prop-file,omitempty"`
}
type infoVersionXML struct {
	Side     string     `xml:"side,attr"`
	Kind     string     `xml:"kind,attr"`
	Revision svn.Revnum `xml:"revision,attr"`
	Path     string     `xml:"path-in-repos,attr"`
	URL      string     `xml:"repos-url,attr"`
}

type infoWCXML struct {
	Root       string      `xml:"wcroot-abspath"`
	Compatible string      `xml:"wc-compatible-version"`
	Format     int         `xml:"wc-format"`
	Store      string      `xml:"store-pristine"`
	Schedule   wc.Schedule `xml:"schedule"`
	Depth      string      `xml:"depth"`
	CopyURL    string      `xml:"copy-from-url,omitempty"`
	CopyRev    string      `xml:"copy-from-rev,omitempty"`
	Updated    string      `xml:"text-updated,omitempty"`
	Checksum   string      `xml:"checksum,omitempty"`
	Changelist string      `xml:"changelist,omitempty"`
	MovedFrom  string      `xml:"moved-from,omitempty"`
	MovedTo    string      `xml:"moved-to,omitempty"`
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
	entryPath := displayPath(info.Path)
	if isURL(info.Path) {
		if u, err := url.Parse(info.URL); err == nil {
			entryPath = path.Base(path.Clean(u.Path))
		}
	}
	entry := infoXMLEntry{Path: entryPath, Kind: info.Kind.String(), Revision: fmt.Sprint(info.Revision), URL: info.URL, Repository: repositoryXML{Root: info.RepositoryRoot, UUID: info.RepositoryUUID}, Lock: statusLock(info.Lock)}
	if info.URL != "" {
		entry.Relative = "^/" + strings.TrimPrefix(strings.TrimPrefix(info.URL, info.RepositoryRoot), "/")
	}
	if !info.Revision.IsValid() {
		entry.Revision = "Resource is not under version control."
	}
	if info.ChangedRevision.IsValid() {
		entry.Commit = &commitXML{Revision: info.ChangedRevision, Author: info.ChangedAuthor, Date: formatXMLTime(info.ChangedDate)}
	}
	if w := info.WorkingCopy; w != nil {
		x := &infoWCXML{Root: info.WorkingCopyRoot, Compatible: "1.8", Format: info.WorkingCopyFormat, Store: "yes", Schedule: w.Schedule, Depth: w.Depth.String(), CopyURL: info.CopyFromURL, Updated: formatXMLTime(w.LastModified), Changelist: w.Changelist}
		if info.WorkingCopyFormat == wc.MaxFormat {
			x.Compatible = "1.15"
		}
		if info.OptionalPristines {
			x.Store = "no"
		}
		if x.CopyURL != "" {
			x.CopyRev = fmt.Sprint(w.CopyFromRevision)
		}
		if w.Checksum != nil {
			x.Checksum = w.Checksum.Hex()
		}
		if w.MovedFrom != "" {
			x.MovedFrom = displayPath(w.MovedFrom)
		}
		if w.MovedTo != "" {
			x.MovedTo = displayPath(w.MovedTo)
		}
		entry.WC = x
		if c := w.Conflict; c != nil {
			var versions []infoVersionXML
			for i, v := range []wc.ConflictVersion{c.Left, c.Right} {
				if v.Root != "" {
					versions = append(versions, infoVersionXML{Side: []string{"source-left", "source-right"}[i], Kind: v.Kind.String(), Revision: v.Revision, Path: v.Path, URL: v.Root})
				}
			}
			if c.Tree {
				kind := victimKind(c, info.Path, info.Kind)
				entry.Tree = &infoConflictXML{Victim: filepath.Base(info.Path), Kind: kind.String(), Operation: c.Operation, Action: conflictWord(c.TreeAction), Reason: conflictWord(c.TreeReason), Versions: versions}
			} else {
				if c.Text {
					entry.Conflicts = append(entry.Conflicts, infoConflictXML{Type: "text", Operation: c.Operation, Versions: versions, Old: c.OldPath, Working: c.WorkingPath, New: c.NewPath})
				}
				if c.Property {
					entry.Conflicts = append(entry.Conflicts, infoConflictXML{Type: "property", Operation: c.Operation, Versions: versions, Prop: c.PropertyPath})
				}
			}
		}
	}
	if info.Kind == svn.NodeFile && info.Size >= 0 {
		entry.Size = &info.Size
	}
	return entry
}

func conflictWord(s string) string {
	switch s {
	case "edited":
		return "edit"
	case "deleted":
		return "delete"
	case "added":
		return "add"
	case "replaced":
		return "replace"
	case "obstructed":
		return "obstruction"
	}
	return s
}

func victimKind(c *wc.Conflict, name string, kind svn.NodeKind) svn.NodeKind {
	if c.TreeReason == "unversioned" {
		if st, err := os.Lstat(name); err == nil {
			if st.IsDir() {
				return svn.NodeDir
			}
			return svn.NodeFile
		}
	}
	if kind == svn.NodeNone {
		return c.Left.Kind
	}
	return kind
}

func treeDescription(c *wc.Conflict, kind svn.NodeKind) string {
	local := kind.String() + " " + strings.ReplaceAll(conflictWord(c.TreeReason), "-", " ")
	switch c.TreeReason {
	case "missing":
		local = "missing or deleted or moved away"
	case "unversioned":
		if kind == svn.NodeNone || kind == svn.NodeUnknown {
			local = "unversioned"
		}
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

func printInfo(output io.Writer, info *client.Info, human bool) {
	e := makeInfoXMLEntry(info)
	field := func(label, value string) {
		if value != "" {
			fmt.Fprintf(output, "%s: %s\n", label, value)
		}
	}
	date := func(label string, t time.Time) {
		if !t.IsZero() {
			field(label, t.Local().Format("2006-01-02 15:04:05 -0700 (Mon, 02 Jan 2006)"))
		}
	}
	field("Path", e.Path)
	if info.Kind != svn.NodeDir {
		field("Name", filepath.Base(e.Path))
	} else {
		e.Kind = "directory"
	}
	if w := e.WC; w != nil {
		field("Working Copy Root Path", w.Root)
		field("Working Copy Compatible With Version", w.Compatible)
		field("Working Copy Format", fmt.Sprint(w.Format))
		field("Working Copy Store Pristine", w.Store)
	}
	field("URL", e.URL)
	field("Relative URL", e.Relative)
	field("Repository Root", info.RepositoryRoot)
	field("Repository UUID", info.RepositoryUUID)
	if info.Revision.IsValid() {
		field("Revision", e.Revision)
	}
	field("Node Kind", e.Kind)
	if e.Size != nil {
		field("Size in Repository", infoSize(*e.Size, human))
	}
	if w := e.WC; w != nil {
		field("Schedule", string(w.Schedule))
		if w.Depth != "infinity" && w.Depth != "unknown" {
			field("Depth", w.Depth)
		}
		field("Copied From URL", w.CopyURL)
		field("Copied From Rev", w.CopyRev)
		field("Moved From", w.MovedFrom)
		field("Moved To", w.MovedTo)
	}
	field("Last Changed Author", info.ChangedAuthor)
	if info.ChangedRevision.IsValid() {
		field("Last Changed Rev", fmt.Sprint(info.ChangedRevision))
	}
	date("Last Changed Date", info.ChangedDate)
	if w := info.WorkingCopy; w != nil {
		date("Text Last Updated", w.LastModified)
		field("Checksum", e.WC.Checksum)
		if c := w.Conflict; c != nil {
			if c.Text {
				if c.OldPath != "" {
					field("Conflict Previous Base File", displayPath(c.OldPath))
				}
				if c.WorkingPath != "" {
					field("Conflict Previous Working File", displayPath(c.WorkingPath))
				}
				if c.NewPath != "" {
					field("Conflict Current Base File", displayPath(c.NewPath))
				}
			}
			if c.Tree {
				field("Tree conflict", treeDescription(c, victimKind(c, info.Path, info.Kind)))
			}
			field("Conflicted Properties", strings.Join(c.PropertyNames, ", "))
			if !c.Tree {
				field("Conflict Details", fmt.Sprintf("incoming %s edit upon %s", info.Kind, c.Operation))
			}
			if c.Left.Root == "" {
				fmt.Fprintln(output, "  Source  left: (none)")
			} else {
				fmt.Fprintf(output, "  Source  left: (%s) ^/%s@%d\n", c.Left.Kind, c.Left.Path, c.Left.Revision)
			}
			fmt.Fprintf(output, "  Source right: (%s) ^/%s@%d\n", c.Right.Kind, c.Right.Path, c.Right.Revision)
		}
	}
	if l := info.Lock; l != nil {
		field("Lock Token", l.Token)
		field("Lock Owner", l.Owner)
		date("Lock Created", l.CreationDate)
		date("Lock Expires", l.ExpirationDate)
		if l.Comment != "" {
			lines := 1 + strings.Count(l.Comment, "\n")
			unit := "line"
			if lines > 1 {
				unit += "s"
			}
			fmt.Fprintf(output, "Lock Comment (%d %s):\n%s\n", lines, unit, l.Comment)
		}
	}
	if e.WC != nil {
		field("Changelist", e.WC.Changelist)
	}
	fmt.Fprintln(output)
}

func writeListXML(output io.Writer, result listXML, incremental bool) error {
	var value any = result
	if incremental {
		value = result.Lists
	} else if _, err := io.WriteString(output, xml.Header); err != nil {
		return err
	}
	data, err := xml.Marshal(value)
	if err != nil || len(data) == 0 {
		return err
	}
	lines := strings.ReplaceAll(string(data), "><", ">\n<")
	tags := strings.NewReplacer("<list path=", "<list\n   path=", "<entry kind=", "<entry\n   kind=", "<commit revision=", "<commit\n   revision=", "<external parent_url=", "<external\n   parent_url=", `" target="`, "\"\n   target=\"")
	_, err = fmt.Fprintln(output, tags.Replace(lines))
	return err
}

type listXML struct {
	XMLName xml.Name      `xml:"lists"`
	Lists   []listXMLList `xml:"list"`
}

type listXMLExternal struct {
	Parent  string         `xml:"parent_url,attr"`
	Target  string         `xml:"target,attr"`
	Entries []listXMLEntry `xml:"entry"`
}

type listXMLList struct {
	XMLName   xml.Name          `xml:"list"`
	Path      string            `xml:"path,attr"`
	Entries   []listXMLEntry    `xml:"entry"`
	Externals []listXMLExternal `xml:"external"`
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
	Groups  []statusXMLGroup  `xml:"changelist"`
}

type statusXMLGroup struct {
	XMLName xml.Name         `xml:"changelist"`
	Name    string           `xml:"name,attr"`
	Entries []statusXMLEntry `xml:"entry"`
}
type statusXMLTarget struct {
	XMLName xml.Name         `xml:"target"`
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
	MovedFrom string         `xml:"moved-from,attr,omitempty"`
	MovedTo   string         `xml:"moved-to,attr,omitempty"`
	Item      string         `xml:"item,attr"`
	Props     string         `xml:"props,attr"`
	Revision  *svn.Revnum    `xml:"revision,attr,omitempty"`
	Copied    bool           `xml:"copied,attr,omitempty"`
	Switched  bool           `xml:"switched,attr,omitempty"`
	Tree      bool           `xml:"tree-conflicted,attr,omitempty"`
	Commit    *commitXML     `xml:"commit,omitempty"`
	Lock      *statusLockXML `xml:"lock,omitempty"`
}

func makeStatusXMLEntry(status *wc.Status) statusXMLEntry {
	entry := statusXMLEntry{Path: status.Path, WCStatus: wcStatusXML{Item: string(statusItem(status)), Props: string(status.PropertyStatus), Copied: status.Copied, Switched: status.Switched, Tree: status.TreeConflicted}}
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

func statusItem(s *wc.Status) wc.StatusKind {
	if s.NodeStatus == wc.StatusConflicted && s.Kind != svn.NodeNone {
		return s.TextStatus
	}
	return s.NodeStatus
}
func printStatus(output io.Writer, status *wc.Status, verbose, updates bool) {
	line := []byte("       ")
	line[0] = statusCode(statusItem(status))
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
			defer fmt.Fprintf(output, "      >   %s\n", treeDescription(status.Conflict, victimKind(status.Conflict, status.Path, status.Kind)))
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
	case wc.StatusMissing, wc.StatusIncomplete:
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
	if time.Since(value).Abs() >= 365*12*time.Hour {
		return value.Local().Format("Jan 02  2006")
	}
	return value.Local().Format("Jan 02 15:04")
}
