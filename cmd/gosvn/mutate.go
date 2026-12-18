package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/wc"
	"golang.org/x/term"
)

func (cmd *command) checkout(ctx context.Context, args []string) error {
	flags := newFlagSet("checkout", cmd.stderr)
	version := flags.String("compatible-version", "", "compatible client version")
	store := flags.String("store-pristine", "", "store pristine texts")
	revision := flags.String("revision", "", "revision")
	flags.StringVar(revision, "r", "", "revision")
	depthValue := flags.String("depth", "unknown", "checkout depth")
	ignoreExternals := flags.Bool("ignore-externals", false, "ignore externals")
	force := flags.Bool("force", false, "force obstructions")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() < 1 || flags.NArg() > 2 {
		return fmt.Errorf("checkout requires a URL and optional destination")
	}
	source, peg, err := client.SplitPegTarget(flags.Arg(0))
	if err != nil {
		return err
	}
	destination := filepath.Base(strings.TrimSuffix(source, "/"))
	if flags.NArg() == 2 {
		destination = flags.Arg(1)
	}
	operative, err := parseRevision(*revision)
	if err != nil {
		return err
	}
	if operative.Kind == svn.RevisionUnspecified {
		operative = peg
	}
	depth := svn.DepthUnknown
	if *depthValue != "unknown" {
		depth, err = svn.ParseDepth(*depthValue)
	}
	if err != nil {
		return err
	}
	format, err := cmd.client.WorkingCopyFormat(*version)
	if err != nil {
		return err
	}
	var setting *bool
	switch strings.ToLower(*store) {
	case "":
	case "yes", "true", "on", "1":
		setting = new(true)
	case "no", "false", "off", "0":
		setting = new(false)
	default:
		return svn.NewError(svn.ErrCLArgParsingError, fmt.Sprintf("Unknown value '%s' for --store-pristine.\nSupported values: yes, no", *store))
	}
	rev, err := cmd.client.CheckoutAt(ctx, flags.Arg(0), destination, operative, wc.UpdateOptions{Depth: depth, IgnoreExternals: *ignoreExternals, Force: *force, Format: format, StorePristine: setting})
	if err == nil {
		fmt.Fprintf(cmd.stdout, "Checked out revision %d.\n", rev)
	}
	return err
}

func (cmd *command) conflictSummary() (notify.Func, func()) {
	var texts, properties, trees, skipped, acceptedTexts, acceptedProps int
	var resolved, resolvedTrees []string
	count := func(n notify.Notify) {
		switch n.Action {
		case notify.ActionResolved:
			if n.ContentState == 'C' {
				acceptedTexts++
			}
			if n.PropertyState == 'C' {
				acceptedProps++
			}
		case notify.ActionResolvedTree:
			resolvedTrees = append(resolvedTrees, displayPath(n.Path))
		case notify.ActionResolvedText:
			resolved = append(resolved, displayPath(n.Path))
		case notify.ActionUpdateUpdate:
			if n.ContentState == 'C' {
				texts++
			}
			if n.PropertyState == 'C' {
				properties++
			}
		case notify.ActionTreeConflict:
			trees++
		case notify.ActionSkip:
			skipped++
		}
	}
	return count, func() {
		if texts+properties+trees+skipped == 0 {
			return
		}
		for _, p := range resolved {
			fmt.Fprintf(cmd.stdout, "Merge conflicts in '%s' marked as resolved.\n", p)
		}
		for _, p := range resolvedTrees {
			fmt.Fprintf(cmd.stdout, "Tree conflict at '%s' marked as resolved.\n", p)
		}
		fmt.Fprintln(cmd.stdout, "Summary of conflicts:")
		if count := len(resolved) + acceptedTexts; count > 0 {
			fmt.Fprintf(cmd.stdout, "  Text conflicts: %d remaining (and %d already resolved)\n", texts-count, count)
		} else if texts != 0 {
			fmt.Fprintf(cmd.stdout, "  Text conflicts: %d\n", texts)
		}
		if acceptedProps > 0 {
			fmt.Fprintf(cmd.stdout, "  Property conflicts: %d remaining (and %d already resolved)\n", properties-acceptedProps, acceptedProps)
		} else if properties != 0 {
			fmt.Fprintf(cmd.stdout, "  Property conflicts: %d\n", properties)
		}
		if len(resolvedTrees) > 0 {
			fmt.Fprintf(cmd.stdout, "  Tree conflicts: %d remaining (and %d already resolved)\n", trees-len(resolvedTrees), len(resolvedTrees))
		} else if trees != 0 {
			fmt.Fprintf(cmd.stdout, "  Tree conflicts: %d\n", trees)
		}
		if skipped != 0 {
			fmt.Fprintf(cmd.stdout, "  Skipped paths: %d\n", skipped)
		}
	}
}

func (cmd *command) update(ctx context.Context, args []string) error {
	flags := newFlagSet("update", cmd.stderr)
	diff3 := flags.String("diff3-cmd", "", "external merge executable")
	var changelists stringListFlag
	flags.Var(&changelists, "changelist", "restrict to changelist")
	revision := flags.String("revision", "", "revision")
	flags.StringVar(revision, "r", "", "revision")
	depthValue := flags.String("depth", "unknown", "update depth")
	setDepthValue := flags.String("set-depth", "", "sticky depth")
	ignoreExternals := flags.Bool("ignore-externals", false, "ignore externals")
	force := flags.Bool("force", false, "force obstructions")
	parents := flags.Bool("parents", false, "create parents")
	adopt := flags.Bool("adds-as-modification", false, "merge plain local additions with incoming additions")
	acceptValue := flags.String("accept", "postpone", "conflict choice")
	if err := flags.Parse(args); err != nil {
		return err
	}
	targets := defaultTargets(flags.Args())
	rev, err := parseRevnum(*revision)
	if err != nil {
		return err
	}
	accept := *acceptValue
	external := accept == "edit" || accept == "launch"
	if external {
		if cmd.global.nonInteractive {
			return svn.NewError(svn.ErrCLArgParsingError, "Cannot use an external conflict tool in non-interactive mode")
		}
		accept = "postpone"
	}
	options, err := updateOptions(*depthValue, *setDepthValue, accept)
	if err != nil {
		return err
	}
	options.IgnoreExternals, options.Force, options.Parents = *ignoreExternals, *force, *parents
	options.ExternalDiff3 = *diff3
	options.AddsAsModification = *adopt
	if len(changelists) > 0 {
		var selected []string
		for _, target := range targets {
			_, err := cmd.client.Status(ctx, target, svn.Revision{}, wc.StatusOptions{Verbose: true, Depth: options.Depth}, func(s *wc.Status) error {
				if slices.Contains(changelists, s.Changelist) {
					selected = append(selected, s.Path)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		targets = selected
	}
	count, summarize := cmd.conflictSummary()
	defer summarize()
	var summary strings.Builder
	missing := 0
	for _, target := range targets {
		started := false
		cmd.updateChanged = false
		var conflicts []string
		options.Notify = func(n notify.Notify) {
			if external && n.Action == notify.ActionUpdateUpdate && n.ContentState == 'C' {
				conflicts = append(conflicts, n.Path)
			}
			if !started && n.Action != notify.ActionSkip && (options.SetDepth == nil || *options.SetDepth != svn.DepthExclude) {
				fmt.Fprintf(cmd.stdout, "Updating '%s':\n", displayPath(target))
				started = true
			}
			count(n)
		}
		updated, err := cmd.client.Update(ctx, target, rev, options)
		if errors.Is(err, svn.ErrWCNotWorkingCopy) && !started {
			fmt.Fprintf(cmd.stdout, "Skipped '%s'\n", displayPath(target))
			missing++
			if len(targets) > 1 {
				count(notify.Notify{Action: notify.ActionSkip})
			}
			continue
		}
		if err != nil {
			return err
		}
		if !updated.IsValid() {
			continue
		}
		if cmd.updateChanged {
			fmt.Fprintf(cmd.stdout, "Updated to revision %d.\n", updated)
		} else {
			fmt.Fprintf(cmd.stdout, "At revision %d.\n", updated)
		}
		for _, p := range conflicts {
			if err := cmd.externalConflict(ctx, p, *acceptValue, count); err != nil {
				return err
			}
		}
		if len(targets) > 1 {
			fmt.Fprintf(&summary, "  Updated '%s' to r%d.\n", displayPath(target), updated)
		}
	}
	if missing == len(targets) {
		return svn.NewError(svn.ErrWCNotWorkingCopy, "None of the targets are working copies")
	}
	if summary.Len() > 0 {
		fmt.Fprintf(cmd.stdout, "Summary of updates:\n%s", summary.String())
	}
	return nil
}

func (cmd *command) switchWorkingCopy(ctx context.Context, args []string) error {
	flags := newFlagSet("switch", cmd.stderr)
	diff3 := flags.String("diff3-cmd", "", "external merge executable")
	ignore := flags.Bool("ignore-ancestry", false, "allow unrelated targets")
	relocate := flags.Bool("relocate", false, "relocate working copy")
	setDepth := flags.String("set-depth", "", "sticky depth")
	accept := flags.String("accept", "postpone", "conflict choice")
	revision := flags.String("revision", "", "revision")
	flags.StringVar(revision, "r", "", "revision")
	depthValue := flags.String("depth", "unknown", "update depth")
	ignoreExternals := flags.Bool("ignore-externals", false, "ignore externals")
	force := flags.Bool("force", false, "force obstructions")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *relocate {
		if *ignore || *force || *revision != "" || *setDepth != "" || *depthValue != "unknown" {
			return svn.ErrCLArgParsingError
		}
		return cmd.relocateTargets(ctx, flags.Args(), *ignoreExternals)
	}
	if flags.NArg() < 1 || flags.NArg() > 2 {
		return fmt.Errorf("switch requires a URL and optional working-copy path")
	}
	target := "."
	if flags.NArg() == 2 {
		target = flags.Arg(1)
	}
	rev, err := parseRevnum(*revision)
	if err != nil {
		return err
	}
	options, err := updateOptions(*depthValue, *setDepth, *accept)
	if err != nil {
		return err
	}
	options.ExternalDiff3 = *diff3
	options.IgnoreAncestry, options.IgnoreExternals, options.Force = *ignore, *ignoreExternals, *force
	updated, err := cmd.client.Switch(ctx, target, flags.Arg(0), rev, options)
	if err == nil {
		fmt.Fprintf(cmd.stdout, "Updated to revision %d.\n", updated)
	}
	return err
}

func (cmd *command) commit(ctx context.Context, args []string) error {
	flags := newFlagSet("commit", cmd.stderr)
	revprops := commitProperties(flags)
	message := flags.String("message", "", "log message")
	flags.StringVar(message, "m", "", "log message")
	messageFile := flags.String("file", "", "read log message from file")
	flags.StringVar(messageFile, "F", "", "read log message from file")
	flags.StringVar(&cmd.global.editor, "editor-cmd", "", "log message editor")
	forceLog := flags.Bool("force-log", false, "allow a versioned log message file")
	depthValue := flags.String("depth", "infinity", "commit depth")
	keepLocks := flags.Bool("no-unlock", false, "keep locks")
	keepChangelists := flags.Bool("keep-changelists", false, "retain changelists")
	includeExternals := flags.Bool("include-externals", false, "include externals")
	changelists := stringListFlag{}
	flags.Var(&changelists, "changelist", "operate only on changelist")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *messageFile != "" && !*forceLog {
		if _, err := cmd.client.WorkingInfo(ctx, *messageFile); err == nil {
			return svn.NewError(svn.ErrCLLogMessageIsVersionedFile, "Log message file is a versioned file; use '--force-log' to override")
		} else if !errors.Is(err, svn.ErrWCPathNotFound) && !errors.Is(err, svn.ErrWCNotWorkingCopy) {
			return err
		}
	}
	var logMessage func() (string, error)
	logValue := *message
	if *messageFile != "" {
		value, err := cmd.logMessage(*message, *messageFile)
		if err != nil {
			return err
		}
		logValue = value
	} else if !cmd.global.messageSet {
		logMessage = func() (string, error) { return cmd.logMessage("", "") }
	}
	depth, err := svn.ParseDepth(*depthValue)
	if err != nil {
		return err
	}
	targets := defaultTargets(flags.Args())
	cmd.shallowCopyDepth = depth
	if len(targets) == 1 {
		if cwd, err := os.Getwd(); err == nil {
			if base, err := filepath.Abs(targets[0]); err == nil {
				if rel, err := filepath.Rel(base, cwd); err == nil && filepath.IsLocal(rel) {
					cmd.commitBase = base
				}
			}
		}
	}
	info, err := cmd.client.CommitTargets(ctx, targets, wc.CommitOptions{RevisionProperties: revprops(logValue), LogMessage: logMessage, Depth: depth, KeepLocks: *keepLocks, KeepChangelists: *keepChangelists, IncludeExternals: *includeExternals, Changelists: changelists})
	if errors.Is(err, svn.ErrClientNoVersionedParent) {
		return nil
	}
	if err != nil {
		if cmd.commitDeltas > 0 {
			fmt.Fprintf(cmd.stdout, "Transmitting file data %s\n", strings.Repeat(".", cmd.commitDeltas))
		}
		fmt.Fprintf(cmd.stderr, "%s: E%06d: Commit failed (details follow):\n", diagnosticName(), errorCode(err))
	}
	if info != nil && info.PostCommitError != "" {
		fmt.Fprintf(cmd.stdout, "\nWarning: %s\n", info.PostCommitError)
	}
	return err
}

func (cmd *command) addOptions(auto, noAuto bool) (wc.AddOptions, error) {
	if auto && noAuto {
		return wc.AddOptions{}, svn.ErrCLArgParsingError
	}
	cfg := cmd.client.Callbacks.Config
	enabled, err := cfg.GetBool("miscellany", "enable-auto-props", false)
	if err != nil {
		return wc.AddOptions{}, err
	}
	opts := wc.AddOptions{NoAutoProps: noAuto, DetectMIMEType: true, GlobalIgnores: cfg.GetList("miscellany", "global-ignores", nil)}
	if _, ok := cfg.File("config").Lookup("miscellany", "global-ignores"); !ok {
		opts.GlobalIgnores = config.New().GetList("miscellany", "global-ignores", nil)
	}
	if auto || enabled {
		opts.ConfigAutoProps = cfg.File("config").Section("auto-props")
	}
	return opts, nil
}

func (cmd *command) add(ctx context.Context, args []string) error {
	flags := newFlagSet("add", cmd.stderr)
	force := flags.Bool("force", false, "force")
	parents := flags.Bool("parents", false, "create parents")
	noIgnore := flags.Bool("no-ignore", false, "disregard ignores")
	auto := flags.Bool("auto-props", false, "enable automatic properties")
	noAuto := flags.Bool("no-auto-props", false, "disable automatic properties")
	depthValue := flags.String("depth", "infinity", "operation depth")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("add requires a target")
	}
	depth, err := svn.ParseDepth(*depthValue)
	if err != nil {
		return err
	}
	opts, err := cmd.addOptions(*auto, *noAuto)
	if err != nil {
		return err
	}
	opts.Depth, opts.Force, opts.Parents, opts.NoIgnore = depth, *force, *parents, *noIgnore
	var failure error
	for _, target := range flags.Args() {
		if err := cmd.client.Add(ctx, target, opts); err != nil {
			code, _ := svn.ErrorCode(err)
			switch code {
			case svn.ErrEntryExists:
				failure = svn.NewError(svn.ErrIllegalTarget, "Could not add all targets because some targets are already versioned")
			case svn.ErrWCPathNotFound:
				failure = svn.NewError(svn.ErrIllegalTarget, "Could not add all targets because some targets don't exist")
			default:
				return err
			}
			if !cmd.global.quiet {
				fmt.Fprintf(cmd.stderr, "%s: warning: W%06d: %s\n", diagnosticName(), int(code), err)
			}
		}
	}
	return failure
}

func (cmd *command) delete(ctx context.Context, args []string) error {
	flags := newFlagSet("delete", cmd.stderr)
	force := flags.Bool("force", false, "force")
	keepLocal := flags.Bool("keep-local", false, "keep local files")
	revprops := commitProperties(flags)
	message := flags.String("message", "", "log message")
	flags.StringVar(message, "m", "", "log message")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("delete requires a target")
	}
	if allURLs(flags.Args()) {
		logMessage, err := cmd.logMessage(*message, "")
		if err != nil {
			return err
		}
		return cmd.client.DeleteURLs(ctx, flags.Args(), revprops(logMessage), func(info *ra.CommitInfo) {
			fmt.Fprintf(cmd.stdout, "Committing transaction...\nCommitted revision %d.\n", info.Revision)
		})
	}
	for _, target := range flags.Args() {
		if err := cmd.client.Delete(ctx, target, wc.DeleteOptions{KeepLocal: *keepLocal, Force: *force}); err != nil {
			return err
		}
	}
	return nil
}

func (cmd *command) copy(ctx context.Context, args []string) error {
	return cmd.copyOrMove(ctx, args, false)
}

func (cmd *command) move(ctx context.Context, args []string) error {
	return cmd.copyOrMove(ctx, args, true)
}

func (cmd *command) copyOrMove(ctx context.Context, args []string, move bool) error {
	name := "copy"
	if move {
		name = "move"
	}
	flags := newFlagSet(name, cmd.stderr)
	revisionValue := flags.String("revision", "", "copy revision")
	flags.StringVar(revisionValue, "r", "", "copy revision")
	revprops := commitProperties(flags)
	message := flags.String("message", "", "log message")
	flags.StringVar(message, "m", "", "log message")
	messageFile := flags.String("file", "", "log message file")
	ignore := flags.Bool("ignore-externals", false, "skip external checkouts")
	pin := flags.Bool("pin-externals", false, "pin externals")
	parents := flags.Bool("parents", false, "create parents")
	if move {
		flags.Bool("force", false, "force")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() < 2 {
		return fmt.Errorf("%s requires source and destination", name)
	}
	if strings.HasPrefix(flags.Arg(flags.NArg()-1), "^/") {
		if err := cmd.client.ResolveRelativeTargets(ctx, flags.Args()); err != nil {
			return err
		}
	}
	sources := flags.Args()[:flags.NArg()-1]
	dst := strings.TrimSuffix(flags.Arg(flags.NArg()-1), "@")
	rev, err := parseRevision(*revisionValue)
	if err != nil {
		return err
	}
	for _, src := range sources {
		if isURL(src) != isURL(sources[0]) || move && isURL(src) != isURL(dst) {
			return svn.ErrIllegalTarget
		}
	}
	if move && len(sources) == 1 && sources[0] == dst && isURL(dst) {
		return svn.NewError(svn.ErrUnsupportedFeature, fmt.Sprintf("Cannot move URL '%s' into itself", dst))
	}
	if !isURL(dst) {
		return cmd.client.CopyToWCWithOptions(ctx, sources, dst, rev, *parents, move, client.CopyURLOptions{PinExternals: *pin, IgnoreExternals: *ignore})
	}
	msg, err := cmd.logMessage(*message, *messageFile)
	if err != nil {
		return err
	}
	root, dest, _, err := cmd.client.ResolveCommitURL(ctx, dst)
	if err != nil {
		return err
	}
	commit, err := cmd.client.CopyToURL(ctx, root, sources, dest, rev, *parents, move, client.CopyURLOptions{RevisionProperties: revprops(msg), PinExternals: *pin})
	if err == nil {
		cmd.notify(notify.Notify{Action: notify.ActionCommitFinalizing})
		cmd.notify(notify.Notify{Action: notify.ActionCommitCompleted, Revision: commit.Revision})
	}
	return err
}

func (cmd *command) mkdir(ctx context.Context, args []string) error {
	flags := newFlagSet("mkdir", cmd.stderr)
	parents := flags.Bool("parents", false, "create parents")
	revprops := commitProperties(flags)
	message := flags.String("message", "", "log message")
	flags.StringVar(message, "m", "", "log message")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("mkdir requires a target")
	}
	if allURLs(flags.Args()) {
		logMessage, err := cmd.logMessage(*message, "")
		if err != nil {
			return err
		}
		root, paths, _, err := cmd.repositoryTargets(ctx, flags.Args())
		if err != nil {
			return err
		}
		info, err := cmd.client.MkdirURL(ctx, root, paths, *parents, revprops(logMessage))
		if (errors.Is(err, svn.ErrFSNotDirectory) || errors.Is(err, svn.ErrFSNotFound)) && !*parents {
			return svn.NewError(svn.ErrFSNotDirectory, fmt.Sprintf("Try 'svn mkdir --parents' instead? %v", err))
		}
		if err == nil {
			fmt.Fprintf(cmd.stdout, "Committing transaction...\nCommitted revision %d.\n", info.Revision)
		}
		return err
	}
	for _, target := range flags.Args() {
		if err := cmd.client.Mkdir(ctx, target, *parents); err != nil {
			if os.IsNotExist(err) {
				return svn.NewError(svn.ErrWCPathNotFound, fmt.Sprintf("Try 'svn mkdir --parents' instead: %v", err))
			}
			return err
		}
	}
	return nil
}

func (cmd *command) revert(ctx context.Context, args []string) error {
	flags := newFlagSet("revert", cmd.stderr)
	depthValue := flags.String("depth", "empty", "operation depth")
	var changelists stringListFlag
	flags.Var(&changelists, "changelist", "restrict to changelist")
	removeAdded := flags.Bool("remove-added", false, "remove added paths")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("revert requires a target")
	}
	depth, err := svn.ParseDepth(*depthValue)
	if err != nil {
		return err
	}
	for _, target := range flags.Args() {
		err := cmd.client.Revert(ctx, target, wc.RevertOptions{Depth: depth, RemoveAdded: *removeAdded, Changelists: changelists, Skip: func(p string) { cmd.notify(notify.Notify{Action: notify.ActionSkip, Path: p, ContentState: 'W'}) }, Notify: func(p string) { fmt.Fprintf(cmd.stdout, "Reverted '%s'\n", displayPath(p)) }})
		if errors.Is(err, svn.ErrWCPathNotFound) || errors.Is(err, svn.ErrWCNotWorkingCopy) {
			fmt.Fprintf(cmd.stdout, "Skipped '%s'\n", displayPath(target))
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (cmd *command) resolve(ctx context.Context, args []string) error {
	flags := newFlagSet("resolve", cmd.stderr)
	acceptValue := flags.String("accept", "working", "conflict choice")
	depthValue := flags.String("depth", "empty", "operation depth")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *acceptValue == "postpone" || *acceptValue == "edit" || *acceptValue == "launch" {
		return svn.NewError(svn.ErrCLArgParsingError, "invalid 'accept' ARG")
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("resolve requires a target")
	}
	choice, err := parseAccept(*acceptValue)
	if err != nil {
		return err
	}
	depth, err := svn.ParseDepth(*depthValue)
	if err != nil {
		return err
	}
	if choice == wc.ConflictMineConflict && cmd.client.Callbacks.Notify != nil {
		fn := cmd.client.Callbacks.Notify
		defer func() { cmd.client.Callbacks.Notify = fn }()
		cmd.client.Callbacks.Notify = func(n notify.Notify) {
			if n.Action == notify.ActionUpdateCompleted {
				fmt.Fprintf(cmd.stdout, "Updated to revision %d.\n", n.Revision)
				return
			}
			fn(n)
		}
	}
	for _, target := range flags.Args() {
		var victim string
		err := cmd.client.ResolveConflicts(ctx, target, depth, func(_ context.Context, d client.ConflictDescription) (wc.ConflictChoice, error) {
			victim = d.Path
			return choice, nil
		})
		if errors.Is(err, svn.ErrClientConflictOptionNotApplicable) {
			fmt.Fprintf(cmd.stderr, "%s: warning: W195024: Inapplicable conflict resolution option given for conflicted path '%s'\n", diagnosticName(), victim)
			return svn.NewError(svn.ErrWCConflictResolverFailure, "Failure occurred resolving one or more conflicts")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (cmd *command) cleanup(ctx context.Context, args []string) error {
	flags := newFlagSet("cleanup", cmd.stderr)
	vacuum := flags.Bool("vacuum-pristines", false, "remove unused pristines")
	removeUnversioned := flags.Bool("remove-unversioned", false, "remove unversioned paths")
	removeIgnored := flags.Bool("remove-ignored", false, "remove ignored paths")
	includeExternals := flags.Bool("include-externals", false, "include externals")
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, target := range defaultTargets(flags.Args()) {
		opts := wc.CleanupOptions{RemoveUnversioned: *removeUnversioned, RemoveIgnored: *removeIgnored, VacuumPristines: *vacuum || !*removeUnversioned && !*removeIgnored, IncludeExternals: *includeExternals}
		if !cmd.global.quiet {
			opts.Notify = func(name string, external bool) {
				if external {
					fmt.Fprintf(cmd.stdout, "Performing cleanup on external item at '%s'.\n", displayPath(name))
				} else {
					fmt.Fprintf(cmd.stdout, "D         %s\n", displayPath(name))
				}
			}
		}
		if err := cmd.client.CleanupWithOptions(ctx, target, opts); err != nil {
			if errors.Is(err, svn.ErrWCLocked) {
				return svn.NewError(svn.ErrWCLocked, "Working copy locked; run 'svn cleanup' without removal options first")
			}
			return err
		}
	}
	return nil
}

func (cmd *command) upgrade(ctx context.Context, args []string) error {
	flags := newFlagSet("upgrade", cmd.stderr)
	version := flags.String("compatible-version", "", "compatible client version")
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, target := range defaultTargets(flags.Args()) {
		if err := cmd.client.UpgradeTo(ctx, target, *version, func(name string, skipped bool) {
			if !cmd.global.quiet {
				verb := "Upgraded"
				if skipped {
					verb = "Skipped"
				}
				fmt.Fprintf(cmd.stdout, "%s '%s'\n", verb, displayPath(name))
			}
		}); err != nil {
			return err
		}
	}
	return nil
}

func (cmd *command) lock(ctx context.Context, args []string) error {
	flags := newFlagSet("lock", cmd.stderr)
	force := flags.Bool("force", false, "steal lock")
	message := flags.String("message", "", "lock comment")
	flags.StringVar(message, "m", "", "lock comment")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("lock requires a target")
	}
	return cmd.lockTargets(ctx, flags.Args(), "obtained", func(target string) error {
		_, err := cmd.client.Lock(ctx, target, client.LockOptions{Comment: *message, Force: *force})
		return err
	})
}

func (cmd *command) lockTargets(ctx context.Context, targets []string, verb string, operation func(string) error) error {
	if len(targets) == 0 {
		return svn.ErrCLArgParsingError
	}
	if !isURL(targets[0]) {
		valid := targets[:0]
		for _, p := range targets {
			if strings.EqualFold(filepath.Base(p), ".svn") {
				fmt.Fprintf(cmd.stderr, "%s: Skipping argument: E200025: '%s' ends in a reserved name\n", diagnosticName(), p)
				continue
			}
			valid = append(valid, p)
		}
		targets = valid
		if len(targets) == 0 {
			return svn.ErrCLInsufficientArgs
		}
		abs := make([]string, len(targets))
		for i, p := range targets {
			a, err := filepath.Abs(p)
			if err != nil {
				return err
			}
			abs[i] = a
		}
		base, _, err := svnpath.DirentCondense(abs, false)
		if err != nil {
			return err
		}
		if base == abs[0] {
			base = filepath.Dir(base)
		}
		if _, err := wc.FindRoot(ctx, base); err == nil {
			cmd.commitBase = base
		}
		targets = abs
	}
	failed := false
	for _, target := range targets {
		if err := operation(target); err != nil {
			code := errorCode(err)
			if code < 160000 || code >= 170000 && code != int(svn.ErrRANotAuthorized) || code == int(svn.ErrReposPostLockHookFailed) || code == int(svn.ErrReposPostUnlockHookFailed) {
				return err
			}
			fmt.Fprintf(cmd.stderr, "%s: warning: W%06d: %v\n", diagnosticName(), code, err)
			failed = true
		}
	}
	if failed {
		return svn.NewError(svn.ErrIllegalTarget, "One or more locks could not be "+verb)
	}
	return nil
}

func (cmd *command) unlock(ctx context.Context, args []string) error {
	flags := newFlagSet("unlock", cmd.stderr)
	force := flags.Bool("force", false, "break lock")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() == 0 {
		return fmt.Errorf("unlock requires a target")
	}
	return cmd.lockTargets(ctx, flags.Args(), "released", func(target string) error { return cmd.client.Unlock(ctx, target, *force) })
}

func (cmd *command) export(ctx context.Context, args []string) error {
	flags := newFlagSet("export", cmd.stderr)
	native := flags.String("native-eol", "", "native line ending style")
	ignoreKeywords := flags.Bool("ignore-keywords", false, "do not expand keywords")
	depth := depthFlag(flags, svn.DepthInfinity)
	revision := flags.String("revision", "", "revision")
	flags.StringVar(revision, "r", "", "revision")
	force := flags.Bool("force", false, "overwrite")
	ignoreExternals := flags.Bool("ignore-externals", false, "ignore externals")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return fmt.Errorf("export requires source and destination")
	}
	parsed, err := parseRevision(*revision)
	if err != nil {
		return err
	}
	rev, err := cmd.client.Export(ctx, flags.Arg(0), flags.Arg(1), client.ExportOptions{Depth: depth, InfoOptions: client.InfoOptions{Revision: parsed}, Force: *force, IgnoreExternals: *ignoreExternals, NativeEOL: *native, IgnoreKeywords: *ignoreKeywords})
	if errors.Is(err, os.ErrExist) {
		return svn.NewError(svn.Code(17), fmt.Sprintf("Can't create directory '%s': File exists", flags.Arg(1)))
	}
	if err == nil {
		if rev.IsValid() && isURL(flags.Arg(0)) {
			fmt.Fprintf(cmd.stdout, "Exported revision %d.\n", rev)
		} else {
			fmt.Fprintln(cmd.stdout, "Export complete.")
		}
	}
	return err
}

func (cmd *command) importPath(ctx context.Context, args []string) error {
	flags := newFlagSet("import", cmd.stderr)
	auto := flags.Bool("auto-props", false, "enable automatic properties")
	noAuto := flags.Bool("no-auto-props", false, "disable automatic properties")
	force := flags.Bool("force", false, "skip unsupported nodes")
	depth := depthFlag(flags, svn.DepthInfinity)
	revprops := commitProperties(flags)
	message := flags.String("message", "", "log message")
	flags.StringVar(message, "m", "", "log message")
	parents := flags.Bool("parents", true, "create parents")
	noIgnore := flags.Bool("no-ignore", false, "disregard ignores")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return fmt.Errorf("import requires local source and repository URL")
	}
	logMessage, err := cmd.logMessage(*message, "")
	if err != nil {
		return err
	}
	root, destination, _, err := cmd.client.ResolveCommitURL(ctx, flags.Arg(1))
	if err != nil {
		return err
	}
	opts, err := cmd.addOptions(*auto, *noAuto)
	if err != nil {
		return err
	}
	info, err := cmd.client.Import(ctx, flags.Arg(0), root, destination, client.ImportOptions{RevisionProperties: revprops(logMessage), Depth: *depth, Parents: *parents, NoIgnore: *noIgnore, Force: *force, GlobalIgnores: opts.GlobalIgnores, ConfigAutoProps: opts.ConfigAutoProps, NoAutoProps: *noAuto})
	if err == nil && info.Revision.IsValid() {
		fmt.Fprintf(cmd.stdout, "Committing transaction...\nCommitted revision %d.\n", info.Revision)
	}
	return err
}

func (cmd *command) merge(ctx context.Context, args []string) error {
	flags := newFlagSet("merge", cmd.stderr)
	mixed := flags.Bool("allow-mixed-revisions", false, "allow mixed revisions")
	reintegrate := flags.Bool("reintegrate", false, "reintegrate branch")
	depth := depthFlag(flags, svn.DepthUnknown)
	extensions := flags.String("extensions", "", "diff options")
	flags.StringVar(extensions, "x", "", "diff options")
	var ranges []svn.RevisionRange
	addRange := func(value string) error {
		r, err := parseRevisionRanges(value)
		ranges = append(ranges, r...)
		return err
	}
	addChange := func(value string) error {
		r, err := parseChangeRanges([]string{value})
		ranges = append(ranges, r...)
		return err
	}
	flags.Func("revision", "revision range", addRange)
	flags.Func("r", "revision range", addRange)
	flags.Func("change", "change number", addChange)
	flags.Func("c", "change number", addChange)
	recordOnly := flags.Bool("record-only", false, "record mergeinfo only")
	ignoreAncestry := flags.Bool("ignore-ancestry", false, "ignore ancestry")
	dryRun := flags.Bool("dry-run", false, "do not change working copy")
	force := flags.Bool("force", false, "force")
	acceptValue := flags.String("accept", "postpone", "conflict choice")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() < 1 || flags.NArg() > 3 {
		return fmt.Errorf("merge requires source and optional target")
	}
	x, err := diffExtensions(*extensions)
	if err != nil {
		return err
	}
	accept, err := parseAccept(*acceptValue)
	if err != nil {
		return err
	}
	if *reintegrate && (len(ranges) > 0 || *ignoreAncestry || *recordOnly || *depth != svn.DepthUnknown || *force || flags.NArg() == 3 || *mixed) {
		return svn.NewError(svn.ErrCLArgParsingError, "--reintegrate requires a single source without ranges or conflicting options")
	}
	if *depth == svn.DepthUnknown {
		*depth = svn.DepthInfinity
	}
	options := client.MergeOptions{IgnoreSpaceChange: x.IgnoreSpaceChange, IgnoreAllSpace: x.IgnoreAllSpace, IgnoreEOL: x.IgnoreEOL, Ranges: ranges, Depth: *depth, AllowMixedRevisions: *mixed, RecordOnly: *recordOnly, IgnoreAncestry: *ignoreAncestry, DryRun: *dryRun, Force: *force, Accept: accept}
	var summarize func()
	options.Notify, summarize = cmd.conflictSummary()
	input, _ := cmd.stdin.(*os.File)
	if (cmd.global.forceInteractive || input != nil && term.IsTerminal(int(input.Fd()))) && !cmd.global.nonInteractive && !options.DryRun && !slices.ContainsFunc(args, func(arg string) bool { return arg == "--accept" || strings.HasPrefix(arg, "--accept=") }) {
		interactive, err := cmd.client.Callbacks.Config.GetBool("miscellany", "interactive-conflicts", true)
		if err != nil {
			return err
		}
		options.FollowMove = func(missing, previous string) bool {
			if !interactive {
				return false
			}
			fmt.Fprintf(cmd.stderr, "Tree conflict on '%s':\nApplying incoming changes to '%s'.\n", missing, previous)
			return true
		}
	}
	options.Warn = func(err error) {
		fmt.Fprintf(cmd.stderr, "%s: warning: E%06d: %s\n", diagnosticName(), errorCode(err), err)
	}
	defer summarize()
	if flags.NArg() == 3 && len(ranges) > 0 {
		return svn.NewError(svn.ErrCLArgParsingError, "Too many arguments given")
	}
	two := false
	if flags.NArg() >= 2 {
		_, peg, err := client.SplitPegTarget(flags.Arg(1))
		if err != nil {
			return err
		}
		two = flags.NArg() == 3 || isURL(flags.Arg(1)) || peg.Kind != svn.RevisionUnspecified
		if two && isURL(flags.Arg(0)) != isURL(flags.Arg(1)) {
			return svn.NewError(svn.ErrCLArgParsingError, "Merge sources must both be either paths or URLs")
		}
		if two && len(ranges) > 0 {
			return svn.NewError(svn.ErrCLArgParsingError, "Cannot specify a revision range with two URLs")
		}
		if two && !isURL(flags.Arg(0)) {
			for _, arg := range flags.Args()[:2] {
				src, r, err := client.SplitPegTarget(arg)
				if err != nil {
					return err
				}
				switch r.Kind {
				case svn.RevisionHead, svn.RevisionNumber, svn.RevisionDate:
				default:
					return svn.NewError(svn.ErrClientBadRevision, fmt.Sprintf("Invalid merge source '%s'; a working copy path can only be used with a repository revision (a number, a date, or head)", src))
				}
			}
		}
		if !two || flags.NArg() == 3 {
			if flags.Arg(flags.NArg()-1) == "" {
				flags.Args()[flags.NArg()-1] = "."
			}
			p := flags.Arg(flags.NArg() - 1)
			if _, err := os.Lstat(p); os.IsNotExist(err) {
				return svn.NewError(svn.ErrWCPathNotFound, fmt.Sprintf("The node '%s' was not found.", p))
			}
		}
	}
	target := "."
	if two && flags.NArg() == 3 || !two && flags.NArg() == 2 {
		target = flags.Arg(flags.NArg() - 1)
	} else {
		// svn/merge-cmd.c:425-477: matching file basenames can imply the target.
		candidate, _, err := client.SplitPegTarget(flags.Arg(0))
		if err != nil {
			return err
		}
		if isURL(candidate) {
			base, err := url.PathUnescape(path.Base(candidate))
			if err != nil {
				return err
			}
			if !filepath.IsLocal(base) || filepath.Base(base) != base {
				return svn.ErrRAIllegalURL
			}
			candidate = base
			if info, err := cmd.client.WorkingInfo(ctx, "."); err == nil && path.Base(info.URL) == base {
				candidate = "."
			}
		}
		if two {
			other, _, err := client.SplitPegTarget(flags.Arg(1))
			if err != nil {
				return err
			}
			if isURL(other) {
				other, err = url.PathUnescape(path.Base(other))
				if err != nil {
					return err
				}
			}
			if other != candidate {
				candidate = "."
			}
		}
		if stat, err := os.Stat(candidate); err == nil && stat.Mode().IsRegular() {
			target = candidate
		}
	}
	if two {
		return cmd.client.MergeTwoSources(ctx, client.DiffTarget{Target: flags.Arg(0)}, client.DiffTarget{Target: flags.Arg(1)}, target, options)
	}
	if *reintegrate {
		return cmd.client.Reintegrate(ctx, flags.Arg(0), target, options)
	}
	return cmd.client.Merge(ctx, flags.Arg(0), target, options)
}

func (cmd *command) changelist(ctx context.Context, args []string) error {
	flags := newFlagSet("changelist", cmd.stderr)
	depth := depthFlag(flags, svn.DepthEmpty)
	var filters stringListFlag
	flags.Var(&filters, "changelist", "restrict to changelist")
	remove := flags.Bool("remove", false, "remove changelist")
	if err := flags.Parse(args); err != nil {
		return err
	}
	minimum := 2
	if *remove {
		minimum = 1
	}
	if flags.NArg() < minimum {
		return fmt.Errorf("changelist requires a target")
	}
	name := ""
	targets := flags.Args()
	if !*remove {
		name = flags.Arg(0)
		targets = flags.Args()[1:]
	}
	missing := false
	for _, target := range targets {
		err := cmd.client.WalkTargets(ctx, target, svn.Revision{}, *depth, func(p string) error {
			if match, err := cmd.matchesChangelist(ctx, p, filters); !match {
				return err
			}
			return cmd.client.SetChangelist(ctx, p, name)
		})
		if errors.Is(err, svn.ErrWCPathNotFound) {
			p, _ := filepath.Abs(target)
			fmt.Fprintf(cmd.stderr, "%s: warning: W155010: The node '%s' was not found.\n", diagnosticName(), p)
			missing = true
			continue
		}
		if err != nil {
			return err
		}
	}
	if missing {
		return svn.NewError(svn.ErrIllegalTarget, "Could not set changelists on all targets because some targets don't exist")
	}
	return nil
}

func parseChangeRanges(values []string) ([]svn.RevisionRange, error) {
	var ranges []svn.RevisionRange
	for _, value := range values {
		items := strings.Fields(strings.ReplaceAll(value, ",", " "))
		if len(items) == 0 {
			return nil, svn.ErrCLArgParsingError
		}
		for _, item := range items {
			item = strings.TrimLeft(item, "r")
			reverse := strings.HasPrefix(item, "-")
			first, last, span := strings.Cut(strings.TrimPrefix(item, "-"), "-")
			a, err := strconv.ParseInt(strings.TrimLeft(first, "r"), 10, 64)
			if err != nil || a <= 0 || reverse && span {
				return nil, svn.ErrCLArgParsingError
			}
			b := a
			if span {
				b, err = strconv.ParseInt(strings.TrimLeft(last, "r"), 10, 64)
				if err != nil || b <= 0 {
					return nil, svn.ErrCLArgParsingError
				}
			}
			if reverse || a > b {
				b--
			} else {
				a--
			}
			ranges = append(ranges, svn.RevisionRange{Start: svn.Revision{Kind: svn.RevisionNumber, Number: svn.Revnum(a)}, End: svn.Revision{Kind: svn.RevisionNumber, Number: svn.Revnum(b)}})
		}
	}
	return ranges, nil
}

// conflict-callbacks.c: edit accepts the result, launch leaves exit 1 unresolved.
func (cmd *command) externalConflict(ctx context.Context, p, mode string, count notify.Func) error {
	c, err := cmd.client.DescribeConflict(ctx, p)
	if err != nil || c == nil || !c.Text || c.Property || c.Tree {
		return err
	}
	tool := firstNonempty(cmd.global.editor, os.Getenv("SVN_EDITOR"), os.Getenv("VISUAL"), os.Getenv("EDITOR"))
	args := []string{filepath.Base(c.Path)}
	if mode == "launch" {
		if c.BasePath == "" || c.TheirsPath == "" || c.MinePath == "" {
			return nil
		}
		tool = os.Getenv("SVN_MERGE")
		args = []string{c.BasePath, c.TheirsPath, c.MinePath, c.Path, c.Path}
	}
	parts := strings.Fields(tool)
	if len(parts) == 0 {
		return svn.NewError(svn.ErrExternalProgram, "No external conflict tool configured")
	}
	process := exec.CommandContext(ctx, parts[0], append(parts[1:], args...)...)
	if mode == "edit" {
		process.Dir = filepath.Dir(c.Path)
	}
	process.Stdin, process.Stdout, process.Stderr = cmd.stdin, cmd.stdout, cmd.stderr
	if err := process.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() < 0 {
			return fmt.Errorf("%w: %v", svn.ErrExternalProgram, err)
		}
		if mode == "launch" {
			if exit.ExitCode() == 1 {
				return nil
			}
			return fmt.Errorf("%w: %v", svn.ErrExternalProgram, err)
		}
		fmt.Fprintf(cmd.stderr, "system('%s') returned %d\n", strings.Join(process.Args, " "), exit.ExitCode()<<8)
	}
	if err := cmd.client.Resolve(ctx, p); err != nil {
		return err
	}
	count(notify.Notify{Action: notify.ActionResolvedText, Path: p})
	return nil
}

func updateOptions(depthValue, setDepthValue, acceptValue string) (wc.UpdateOptions, error) {
	depth, err := svn.ParseDepth(depthValue)
	if err != nil {
		return wc.UpdateOptions{}, err
	}
	accept, err := parseAccept(acceptValue)
	if err != nil {
		return wc.UpdateOptions{}, err
	}
	options := wc.UpdateOptions{Depth: depth, Accept: accept}
	if setDepthValue != "" {
		setDepth, err := svn.ParseDepth(setDepthValue)
		if err != nil {
			return wc.UpdateOptions{}, err
		}
		options.SetDepth = &setDepth
	}
	return options, nil
}

func parseAccept(value string) (wc.ConflictChoice, error) {
	switch value {
	case "postpone":
		return wc.ConflictPostpone, nil
	case "working":
		return wc.ConflictWorking, nil
	case "base":
		return wc.ConflictBase, nil
	case "mine-full", "mine", "mf":
		return wc.ConflictMine, nil
	case "theirs-full", "theirs", "tf":
		return wc.ConflictTheirs, nil
	case "mine-conflict", "mc":
		return wc.ConflictMineConflict, nil
	case "theirs-conflict", "tc":
		return wc.ConflictTheirsConflict, nil
	default:
		return wc.ConflictPostpone, svn.NewError(svn.ErrCLArgParsingError, fmt.Sprintf("'%s' is not a valid --accept value", value))
	}
}

func parseRevnum(value string) (svn.Revnum, error) {
	if value == "" || strings.EqualFold(value, "HEAD") {
		return svn.InvalidRevnum, nil
	}
	revision, err := svn.ParseRevision(value)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	if revision.Kind != svn.RevisionNumber {
		return svn.InvalidRevnum, fmt.Errorf("revision must be numeric or HEAD")
	}
	return revision.Number, nil
}

func defaultTargets(values []string) []string {
	if len(values) == 0 {
		return []string{"."}
	}
	return values
}

func isURL(value string) bool {
	return svnpath.IsURL(value) || strings.HasPrefix(value, "^/")
}

func allURLs(values []string) bool {
	for _, value := range values {
		if !isURL(value) {
			return false
		}
	}
	return true
}

func (cmd *command) repositoryTargets(ctx context.Context, values []string) (string, []string, svn.Revnum, error) {
	var root string
	var revision svn.Revnum
	paths := make([]string, 0, len(values))
	for _, value := range values {
		itemRoot, itemPath, itemRevision, err := cmd.client.ResolveCommitURL(ctx, value)
		if err != nil {
			return "", nil, svn.InvalidRevnum, err
		}
		if root != "" && root != itemRoot {
			return "", nil, svn.InvalidRevnum, fmt.Errorf("targets are in different repositories")
		}
		root, revision = itemRoot, itemRevision
		paths = append(paths, itemPath)
	}
	return root, paths, revision, nil
}

func commitProperties(flags *flag.FlagSet) func(string) svn.Props {
	p := svn.Props{}
	flags.Func("with-revprop", "revision property NAME[=VALUE]", func(s string) error {
		name, v, _ := strings.Cut(s, "=")
		if !props.ValidPropertyName(name) {
			return invalidPropertyName(name)
		}
		if name == props.Log || name == props.Date || name == "svn:author" {
			return fmt.Errorf("invalid commit revision property %q", name)
		}
		p[name] = []byte(v)
		return nil
	})
	return func(log string) svn.Props { p[props.Log] = []byte(log); return p }
}

func (cmd *command) logMessage(value, filename string) (string, error) {
	if cmd.global.messageSet && filename != "" {
		return "", fmt.Errorf("--message and --file are mutually exclusive")
	}
	if filename != "" {
		contents, err := os.ReadFile(filename)
		if err != nil {
			return "", err
		}
		value = string(contents)
		if strings.IndexByte(value, 0) >= 0 {
			return "", svn.NewError(svn.ErrCLBadLogMessage, "Log message contains a zero byte")
		}
		var normalized strings.Builder
		if err := props.Translate(strings.NewReader(value), &normalized, "LF", nil, false, false); err != nil {
			return "", svn.Wrap(svn.ErrIOInconsistentEol, "Error normalizing log message to internal format", err)
		}
		return normalized.String(), nil
	}
	if cmd.global.messageSet {
		return value, nil
	}
	input, _ := cmd.stdin.(*os.File)
	if cmd.global.nonInteractive || !cmd.global.forceInteractive && (input == nil || !term.IsTerminal(int(input.Fd()))) {
		return "", svn.NewError(svn.ErrCLInsufficientArgs, "Cannot invoke editor to get log message when non-interactive")
	}
	editor := firstNonempty(cmd.global.editor, os.Getenv("SVN_EDITOR"), os.Getenv("VISUAL"), os.Getenv("EDITOR"))
	if editor == "" {
		return "", fmt.Errorf("no editor configured; use --message or --file")
	}
	temporary, err := os.CreateTemp("", "gosvn-commit-*.tmp")
	if err != nil {
		return "", err
	}
	name := temporary.Name()
	if err := temporary.Close(); err != nil {
		return "", err
	}
	defer os.Remove(name)
	parts := strings.Fields(editor)
	process := exec.Command(parts[0], append(parts[1:], name)...)
	process.Stdin, process.Stdout, process.Stderr = cmd.stdin, cmd.stdout, cmd.stderr
	if err := process.Run(); err != nil {
		return "", svn.NewError(svn.ErrExternalProgram, fmt.Sprintf("Commit failed (details follow): %v", err))
	}
	contents, err := os.ReadFile(name)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(contents)) == "" {
		return "", fmt.Errorf("empty log message")
	}
	return string(contents), nil
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

type stringListFlag []string

func (values *stringListFlag) String() string { return strings.Join(*values, ",") }
func (values *stringListFlag) Set(value string) error {
	*values = append(*values, value)
	return nil
}
