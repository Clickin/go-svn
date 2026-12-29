// Command gosvn is a Subversion command-line client.
package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/wc"
)

const cliLongDateLayout = "2006-01-02 15:04:05 -0700 (Mon, 02 Jan 2006)"

type command struct {
	stdin            io.Reader
	stdout           io.Writer
	stderr           io.Writer
	client           *client.Client
	global           globalOptions
	cwd              string
	commitDeltas     int
	copyToURL        bool // the commit copies working copy nodes
	commitBase       string
	updateChanged    bool
	inExternal       bool
	exporting        bool
	checkingOut      bool
	shallowCopyDepth svn.Depth
	answers          *bufio.Reader // stdin of the conflict resolver, which can run again after a merge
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
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

// flushingWriter keeps the order of stdout and stderr when both go to the same place.
type flushingWriter struct {
	io.Writer
	before *bufio.Writer
}

func (w flushingWriter) Write(data []byte) (int, error) {
	if w.before != nil {
		_ = w.before.Flush() // run reports the error
	}
	if w.Writer == nil {
		return len(data), nil
	}
	return w.Writer.Write(data)
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	options, remaining, err := parseOptions(args, stdin)
	if err != nil {
		reportRunError(stderr, err)
		return 1
	}
	if len(remaining) == 0 {
		fmt.Fprintf(stderr, "Type '%s help' for usage.\n", programName())
		return 1
	}
	callbacks, err := makeCallbacks(options, stdin, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "%s: E%06d: %s\n", diagnosticName(), errorCode(err), errorText(err))
		return 1
	}
	const stdoutBufBytes = 32 << 10
	var bufferedStdout *bufio.Writer
	cmdStdout := stdout
	if options.quiet && remaining[0] != "version" {
		cmdStdout = io.Discard
	} else if stdout != nil {
		bufferedStdout = bufio.NewWriterSize(stdout, stdoutBufBytes)
		cmdStdout = bufferedStdout
		if stderr != nil {
			stderr = flushingWriter{Writer: stderr, before: bufferedStdout}
		}
	}
	cwd, _ := os.Getwd()
	cmd := &command{stdin: stdin, stdout: cmdStdout, stderr: stderr, global: options, cwd: cwd}
	if !options.quiet || remaining[0] == "version" {
		callbacks.Notify = cmd.notify
	}
	cmd.client = client.New(callbacks)
	execErr := cmd.execute(ctx, remaining)
	if bufferedStdout != nil {
		if flushErr := bufferedStdout.Flush(); execErr == nil && flushErr != nil {
			execErr = fmt.Errorf("flush stdout: %w", flushErr)
		}
	}
	if execErr != nil {
		reportRunError(stderr, helpHint(canonicalCommand(remaining[0]), execErr))
		return 1
	}
	return 0
}

func reportRunError(stderr io.Writer, err error) {
	_, option := errors.AsType[*optionError](err)
	_, syntax := errors.AsType[syntaxError](err)
	if option || syntax {
		fmt.Fprintln(stderr, err)
		return
	}
	if errors.Is(err, svn.ErrWCUpgradeRequired) {
		fmt.Fprintf(stderr, "%s: E155036: Please see the 'svn upgrade' command\n", diagnosticName())
	}
	if code, _ := svn.ErrorCode(err); code == svn.ErrWCLocked {
		fmt.Fprintf(stderr, "%s: E155004: Run '%s cleanup' to remove locks (type '%[2]s help cleanup' for details)\n", diagnosticName(), programName())
	}
	const maxErrorChainDepth = 16
	chain := false
	for depth := 0; err != nil && depth < maxErrorChainDepth; depth++ {
		fmt.Fprintf(stderr, "%s: E%06d: %s\n", diagnosticName(), errorCode(err), errorText(err))
		e, ok := errors.AsType[*svn.Error](err)
		chain = chain || ok && (printsCause(e.Code) || sameCode(e) || e.Child == svn.ErrIllegalTarget) //nolint:errorlint // only the bare code, not a cause with a message
		if !chain || !ok {
			return
		}
		if _, ok := svn.ErrorCode(e.Child); !ok && e.Message != "" && !printsCause(e.Code) {
			return // The message already tells the cause.
		}
		err = e.Child
	}
}

// errorText returns the message without the context that Go code adds before it.
func errorText(err error) string {
	if e, ok := errors.AsType[*svn.Error](err); ok && e.Message != "" {
		return e.Message
	}
	return err.Error()
}

// sameCode tells whether an error only adds a line to its cause.
func sameCode(e *svn.Error) bool {
	child, ok := errors.AsType[*svn.Error](e.Child)
	return ok && child.Code == e.Code
}

// printsCause tells whether the cause of an error adds something to its message.
func printsCause(code svn.Code) bool {
	switch code { //nolint:exhaustive // only codes whose wrapped child adds distinct diagnostic detail
	case svn.ErrRACannotCreateSession, svn.ErrMergeinfoParseError, svn.ErrWCNotUpToDate, svn.ErrClientNoLockToken, svn.ErrClientForbiddenByServer, svn.ErrWCCorruptTextBase,
		svn.ErrReposPostLockHookFailed, svn.ErrReposPostUnlockHookFailed, svn.ErrCLArgParsingError, svn.ErrCLInsufficientArgs, svn.ErrWCInvalidOpOnCwd:
		return true
	default:
		return false
	}
}

// helpHint adds the line that svn prints before the wrong arguments of a command.
func helpHint(command string, err error) error {
	if code, _ := svn.ErrorCode(err); code == svn.ErrCLArgParsingError || code == svn.ErrCLInsufficientArgs {
		return svn.Wrap(code, fmt.Sprintf("Try '%s help %s' for more information", programName(), command), err)
	}
	return err
}

func (cmd *command) execute(ctx context.Context, args []string) error {
	if canonicalCommand(args[0]) != "propset" && !cmd.global.forceLog {
		if err := cmd.checkLogSource(ctx, args[0] == "lock"); err != nil {
			return err
		}
	}
	targets := targetOperands(args)
	if err := cmd.client.ResolveRelativeTargets(ctx, targets); err != nil {
		return err
	}
	if literalURLCommand(canonicalCommand(args[0])) {
		for i, target := range targets {
			if isURL(target) {
				targets[i] = strings.TrimSuffix(target, "@")
			}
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
	case "resolve":
		return cmd.resolve(ctx, args[1:], false)
	case "resolved":
		return cmd.resolve(ctx, args[1:], true)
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
		return syntaxError(fmt.Sprintf("Unknown subcommand: '%s'", args[0]))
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

// statusRun holds the status options and the results that targets share.
type statusRun struct {
	cmd        *command
	options    wc.StatusOptions
	filters    stringListFlag
	xml, quiet bool
	count      notify.Func
	groups     map[string][]*wc.Status // by changelist
}

// statusTarget collects the statuses of one target outside changelists.
type statusTarget struct {
	path, abs string
	statuses  []*wc.Status
	externals []externalStatus
}

type externalStatus struct {
	abs     string
	against svn.Revnum
	entries []*wc.Status // in reverse order
}

func (cmd *command) status(ctx context.Context, args []string) error {
	s := &statusRun{cmd: cmd, groups: map[string][]*wc.Status{}}
	flags := newFlagSet("status", cmd.stderr)
	incremental := flags.Bool("incremental", false, "omit XML wrapper")
	flags.Var(&s.filters, "changelist", "restrict to changelist")
	depth := depthFlag(flags, svn.DepthUnknown)
	flags.BoolVar(&s.xml, "xml", false, "output in XML")
	flags.BoolVar(&s.options.Verbose, "verbose", false, "show revision information")
	flags.BoolVar(&s.options.Verbose, "v", false, "show revision information")
	flags.BoolVar(&s.options.ShowUpdates, "show-updates", false, "contact the repository for updates")
	revision := flags.String("revision", "", "revision to compare against")
	ignoreExternals := flags.Bool("ignore-externals", false, "skip external working copies")
	flags.BoolVar(&s.options.NoIgnore, "no-ignore", false, "include ignored items")
	flags.BoolVar(&s.quiet, "quiet", false, "show only locally modified items")
	flags.BoolVar(&s.quiet, "q", false, "show only locally modified items")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse status flags: %w", err)
	}
	s.options.Config, s.options.Depth, s.options.IncludeExternals = cmd.client.Callbacks.Config, *depth, !*ignoreExternals
	rev, err := parseRevision(*revision)
	if err != nil {
		return err
	}
	if !s.options.ShowUpdates && *revision != "" {
		return svn.NewError(svn.ErrCLArgParsingError, "--revision (-r) option valid only with --show-updates (-u) option")
	}
	if *incremental && !s.xml {
		return svn.NewError(svn.ErrCLArgParsingError, "'incremental' option only valid in XML mode")
	}
	return s.run(ctx, defaultTargets(flags.Args()), rev, s.xml && !*incremental)
}

func (s *statusRun) run(ctx context.Context, targets []string, rev svn.Revision, wrapped bool) error {
	if wrapped {
		if _, err := io.WriteString(s.cmd.stdout, xml.Header+"<status>\n"); err != nil {
			return err
		}
	}
	if err := trimUnpeggedTargets(targets); err != nil {
		return err
	}
	count, summarize := s.cmd.conflictSummary()
	s.count = count
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.target(ctx, svnpath.DirentLocalStyle(target), rev); err != nil {
			return err
		}
	}
	if err := s.printGroups(); err != nil {
		return err
	}
	if wrapped {
		_, err := io.WriteString(s.cmd.stdout, "</status>\n")
		return err
	}
	if !s.xml && !s.quiet {
		summarize()
	}
	return nil
}

func (s *statusRun) target(ctx context.Context, target string, rev svn.Revision) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("resolve status target: %w", err)
	}
	t := &statusTarget{path: target, abs: abs}
	options := s.options
	if !s.xml {
		options.ExternalStatus = t.splitExternal
	}
	against, err := s.cmd.client.Status(ctx, target, rev, options, func(status *wc.Status) error {
		return s.collect(t, status)
	})
	// Open the target before its diagnostic. Only fatal errors leave it open.
	if s.xml {
		path := strings.Map(func(r rune) rune {
			if invalidXMLRune(r) {
				return '\uFFFD'
			}
			return r
		}, t.path)
		if _, writeErr := fmt.Fprintf(s.cmd.stdout, "<target\n   path=\"%s\">\n", xmlAttribute.Replace(path)); writeErr != nil {
			return writeErr
		}
	}
	switch {
	case err == nil:
		if err = s.printTarget(t, against); err != nil {
			return err
		}
	case errors.Is(err, svn.ErrWCPathNotFound), errors.Is(err, svn.ErrWCNotWorkingCopy):
		if !s.quiet {
			s.warnTarget(t, err)
		}
	default:
		return err
	}
	if s.xml {
		_, err = io.WriteString(s.cmd.stdout, "</target>\n")
		return err
	}
	return nil
}

func (s *statusRun) warnTarget(t *statusTarget, err error) {
	path := t.abs
	if errors.Is(err, svn.ErrWCPathNotFound) {
		if !s.options.ShowUpdates {
			fmt.Fprintf(s.cmd.stderr, "%s: warning: W155010: The node '%s' was not found.\n", diagnosticName(), path)
			return
		}
		// An update check needs a versioned parent to anchor the report.
		path = t.path
	}
	fmt.Fprintf(s.cmd.stderr, "%s: warning: W155007: '%s' is not a working copy\n", diagnosticName(), path)
}

// splitExternal moves the latest statuses, those of a finished external, to their own group.
func (t *statusTarget) splitExternal(abs string, against svn.Revnum) {
	group := externalStatus{abs: abs, against: against}
	// Entries preserve .. in the target, unlike the external heading.
	path := t.relatedPath(abs)
	for len(t.statuses) > 0 {
		s := t.statuses[len(t.statuses)-1]
		if s.NodeStatus == wc.StatusExternal || s.Path != path && !strings.HasPrefix(s.Path, path+string(filepath.Separator)) {
			break
		}
		group.entries = append(group.entries, s)
		t.statuses = t.statuses[:len(t.statuses)-1]
	}
	t.externals = append(t.externals, group)
}

// collect stores a copy of status with paths relative to the target.
func (s *statusRun) collect(t *statusTarget, status *wc.Status) error {
	// svn preserves .. in versioned operands but resolves it for unversioned targets.
	if status.Path == t.abs && !statusVersioned(status) {
		t.path = filepath.Clean(t.path)
	}
	if len(s.filters) > 0 && !slices.Contains(s.filters, status.Changelist) {
		return nil
	}
	if s.options.ShowUpdates && !s.options.NoIgnore && status.NodeStatus == wc.StatusIgnored && status.RepositoryStatus == wc.StatusNone {
		return nil
	}
	item := *status
	rel, err := filepath.Rel(t.abs, status.Path)
	if err != nil {
		return fmt.Errorf("make status path relative: %w", err)
	}
	item.Path = svnpath.DirentLocalStyle(svnpath.DirentJoin(t.path, rel))
	item.MovedFrom, item.MovedTo = t.relatedPath(item.MovedFrom), t.relatedPath(item.MovedTo)
	if item.Changelist != "" {
		s.groups[item.Changelist] = append(s.groups[item.Changelist], &item)
	} else {
		t.statuses = append(t.statuses, &item)
	}
	return nil
}

// relatedPath formats move partners and external roots relative to the target.
func (t *statusTarget) relatedPath(path string) string {
	if path == "" {
		return ""
	}
	rel, err := filepath.Rel(t.abs, path)
	if err != nil {
		return path
	}
	if filepath.IsLocal(rel) {
		return svnpath.DirentLocalStyle(svnpath.DirentJoin(t.path, rel))
	}
	return rel
}

// sort orders by path. With updates the target itself comes last.
func (t *statusTarget) sort(updates bool) {
	slices.SortStableFunc(t.statuses, func(a, b *wc.Status) int {
		if updates && a.Path != b.Path {
			if b.Path == t.path {
				return -1
			}
			if a.Path == t.path {
				return 1
			}
		}
		return cmp.Compare(a.Path, b.Path)
	})
}

func (s *statusRun) printTarget(t *statusTarget, against svn.Revnum) error {
	updates, silent := s.options.ShowUpdates, s.quiet && !s.options.Verbose
	t.sort(updates)
	if s.xml {
		if err := writeXMLElements(s.cmd.stdout, statusXMLEntries(t.statuses)); err != nil {
			return err
		}
		if updates {
			_, err := fmt.Fprintf(s.cmd.stdout, "<against\n   revision=\"%d\"/>\n", against)
			return err
		}
		return nil
	}
	for _, status := range t.statuses {
		s.print(status)
	}
	if updates && !silent {
		fmt.Fprintf(s.cmd.stdout, "Status against revision: %6d\n", against)
	}
	for _, ext := range t.externals {
		if !silent {
			fmt.Fprintf(s.cmd.stdout, "\nPerforming status on external item at '%s':\n", s.cmd.displayPath(ext.abs))
		}
		for _, status := range slices.Backward(ext.entries) {
			s.print(status)
		}
		if updates && !silent {
			fmt.Fprintf(s.cmd.stdout, "Status against revision: %6d\n", ext.against)
		}
	}
	return nil
}

// unchangedFileExternal tells whether only the "X" of a file external is there to show (svn_cl__print_status).
func unchangedFileExternal(status *wc.Status) bool {
	return status.FileExternal && status.RepositoryStatus == wc.StatusNone && status.NodeStatus == wc.StatusNormal &&
		status.PropertyStatus == wc.StatusNormal && status.Changelist == "" && status.Lock == nil && !status.WCInfoLocked && !status.Conflicted
}

func (s *statusRun) print(status *wc.Status) {
	if s.quiet && !status.Conflicted && !statusVersioned(status) {
		if status.NodeStatus != wc.StatusExternal || !s.options.Verbose && status.RepositoryStatus == wc.StatusNone {
			return
		}
	}
	if s.quiet && !s.options.Verbose && unchangedFileExternal(status) {
		return
	}
	printStatus(s.cmd.stdout, status, s.options.Verbose, s.options.ShowUpdates)
	c := status.Conflict
	if c == nil {
		return
	}
	if c.Tree {
		s.count(notify.Notify{Action: notify.ActionTreeConflict})
	}
	n := notify.Notify{Action: notify.ActionUpdateUpdate}
	if c.Text {
		n.ContentState = 'C'
	}
	if c.Property {
		n.PropertyState = 'C'
	}
	s.count(n)
}

func (s *statusRun) printGroups() error {
	for _, name := range slices.Sorted(maps.Keys(s.groups)) {
		if s.xml {
			group := statusXMLGroup{Name: name, Entries: statusXMLEntries(s.groups[name])}
			if err := writeXMLElements(s.cmd.stdout, group); err != nil {
				return err
			}
			continue
		}
		fmt.Fprintf(s.cmd.stdout, "\n--- Changelist '%s':\n", name)
		for _, status := range s.groups[name] {
			printStatus(s.cmd.stdout, status, s.options.Verbose, s.options.ShowUpdates)
		}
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
	revision, err := svn.ParseRevision(value)
	if _, rangeErr := svn.ParseRevisionRange(value); err != nil && rangeErr == nil {
		return revision, svn.ErrClientRevisionRange
	}
	return revision, err
}

func errorCode(err error) int {
	if code, ok := svn.ErrorCode(err); ok {
		return int(code)
	}
	return int(svn.ErrBase)
}

type statusXMLGroup struct {
	XMLName xml.Name         `xml:"changelist"`
	Name    string           `xml:"name,attr"`
	Entries []statusXMLEntry `xml:"entry"`
}

func statusXMLEntries(statuses []*wc.Status) []statusXMLEntry {
	entries := make([]statusXMLEntry, len(statuses))
	for i, status := range statuses {
		entries[i] = makeStatusXMLEntry(status)
	}
	return entries
}

type statusXMLEntry struct {
	XMLName     xml.Name     `xml:"entry"`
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
	External  bool           `xml:"file-external,attr,omitempty"`
	Tree      bool           `xml:"tree-conflicted,attr,omitempty"`
	Commit    *commitXML     `xml:"commit,omitempty"`
	Lock      *statusLockXML `xml:"lock,omitempty"`
}

func makeStatusXMLEntry(status *wc.Status) statusXMLEntry {
	entry := statusXMLEntry{Path: status.Path, WCStatus: wcStatusXML{Item: string(statusItem(status)), Props: string(status.PropertyStatus), Copied: status.Copied, Switched: status.Switched, External: status.FileExternal, Tree: status.TreeConflicted}}
	entry.WCStatus.MovedFrom, entry.WCStatus.MovedTo = status.MovedFrom, status.MovedTo
	entry.WCStatus.Lock = statusLock(status.Lock)
	if status.NodeStatus == wc.StatusDeleted || status.PropertyStatus == wc.StatusNormal && !status.HasProperties {
		entry.WCStatus.Props = "none"
	}
	versioned := statusVersioned(status)
	if versioned && !status.Copied {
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
	if versioned && status.ChangedRevision.IsValid() {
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

// statusColumnTemplate holds the 7 blank Subversion CLI status columns.
const statusColumnTemplate = "       "

func statusColumns(status *wc.Status, updates bool) []byte {
	line := []byte(statusColumnTemplate)
	line[0] = statusCode(statusItem(status))
	if status.NodeStatus != wc.StatusAdded {
		line[1] = statusCode(status.PropertyStatus)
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
	line[5] = lockCode(status, updates)
	if status.TreeConflicted {
		line[6] = 'C'
	}
	return line
}

func lockCode(status *wc.Status, updates bool) byte {
	remote := updates && status.RepositoryLock != nil
	switch {
	case remote && status.Lock == nil:
		return 'O'
	case remote && status.Lock.Token != status.RepositoryLock.Token:
		return 'T'
	case updates && !remote && status.Lock != nil:
		return 'B'
	case status.Lock != nil:
		return 'K'
	default:
		return ' '
	}
}

func statusVersioned(status *wc.Status) bool {
	switch status.NodeStatus { //nolint:exhaustive // every other kind has a revision
	case wc.StatusUnversioned, wc.StatusNone, wc.StatusExternal, wc.StatusIgnored:
		return false
	}
	return true
}

// statusRevisions returns the working revision, the last changed revision and its author.
func statusRevisions(status *wc.Status) (string, string, string) {
	if !statusVersioned(status) || status.TreeConflicted && status.Kind == svn.NodeNone {
		return "", "", ""
	}
	working, changed, author := fmt.Sprint(status.Revision), fmt.Sprint(status.ChangedRevision), status.ChangedAuthor
	if status.Copied || !status.Revision.IsValid() {
		working = "-"
	}
	if !status.ChangedRevision.IsValid() {
		changed = " ? "
	}
	if author == "" {
		author = " ? "
	}
	return working, changed, author
}

func printStatus(output io.Writer, status *wc.Status, verbose, updates bool) {
	line := statusColumns(status, updates)
	if status.TreeConflicted && status.Conflict != nil {
		defer fmt.Fprintf(output, "      >   %s\n", treeDescription(status.Conflict, victimKind(status.Conflict, status.Path, status.Kind)))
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
	working, changed, author := statusRevisions(status)
	if verbose {
		fmt.Fprintf(output, "%s %c %8s %8s %-12s %s\n", line, star, working, changed, author, status.Path)
	} else {
		fmt.Fprintf(output, "%s %c %8s   %s\n", line, star, working, status.Path)
	}
}

func statusCode(status wc.StatusKind) byte {
	switch status { //nolint:exhaustive // the other kinds have no code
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
