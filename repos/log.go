package repos

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

// Ported from subversion/libsvn_repos/log.c (1.15.0): svn_repos_get_logs5, do_logs.
func (repository *Repository) Log(ctx context.Context, options ra.LogOptions, handler func(*svn.LogEntry) error) error {
	head, err := repository.Youngest(ctx)
	if err != nil {
		return err
	}
	start, end := resolve(options.Start, head), resolve(options.End, head)
	high, low := max(start, end), min(start, end)
	if high > head {
		return fmt.Errorf("%w: revision %d", svn.ErrFSNoSuchRevision, high)
	}
	rootLog := len(options.Paths) == 1 && clean(options.Paths[0]) == "" || len(options.Paths) == 0 && !options.IncludeMerged
	if rootLog {
		if err := repository.requireReadable(ctx, "/"); err != nil {
			return err
		}
	}
	var natural []ra.LocationSegment
	if options.IncludeMerged {
		for _, name := range options.Paths {
			err := repository.GetLocationSegments(ctx, name, high, high, low, func(segment ra.LocationSegment) error {
				if segment.Path != "" || clean(name) == "" {
					natural = append(natural, segment)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	var paths map[svn.Revnum][]string
	if !rootLog {
		paths, err = repository.logHistory(ctx, options.Paths, low, high, options.StrictNodeHistory, false)
		if err != nil {
			return err
		}
	}
	step := svn.Revnum(1)
	if start > end {
		step = -1
	}
	walk := logWalk{
		Repository: repository, options: options, natural: natural, handler: handler,
		seen: make(map[svn.Revnum]bool), active: make(map[svn.Revnum]bool),
	}
	if start >= end {
		walk.processed = make(mergeinfo.Mergeinfo)
	}
	count := 0
	for rev := start; ; rev += step {
		if err := ctx.Err(); err != nil {
			return err
		}
		targets := paths[rev]
		if rootLog {
			targets = []string{"/"}
		}
		if len(targets) > 0 {
			if err := walk.sendLog(ctx, rev, targets, false, false); err != nil {
				return err
			}
			count++
			if options.Limit > 0 && count >= options.Limit {
				return nil
			}
		}
		if rev == end {
			return nil
		}
	}
}

// Ported from subversion/libsvn_repos/log.c (1.15.0): get_path_histories, get_history, check_history.
func (repository *Repository) logHistory(ctx context.Context, paths []string, low, high svn.Revnum, strict, merged bool) (map[svn.Revnum][]string, error) {
	root, _, err := repository.Root(ctx, high)
	if err != nil {
		return nil, err
	}
	result := make(map[svn.Revnum][]string)
	for _, name := range paths {
		if err := repository.requireReadable(ctx, name); err != nil {
			return nil, err
		}
		history, err := root.NodeHistory(ctx, name, !strict)
		if merged && errors.Is(err, svn.ErrFSNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for i, item := range history {
			if item.Revision < low {
				break
			}
			ok, err := repository.readable(ctx, item.Path)
			if err != nil {
				return nil, err
			}
			if !ok {
				break
			}
			// check_history advances to the predecessor before looking up mergeinfo.
			target := item.Path
			if i+1 < len(history) {
				target = history[i+1].Path
			}
			result[item.Revision] = append(result[item.Revision], target)
		}
	}
	return result, nil
}

// Ported from subversion/libsvn_repos/log.c (1.15.0): interesting_merge.
func interestingMerge(rev svn.Revnum, changes map[string]fs.PathChange, natural []ra.LocationSegment) bool {
outer:
	for name := range changes {
		for _, seg := range natural {
			if seg.RangeStart <= rev && rev <= seg.RangeEnd && svnpath.FspathIsAncestor(seg.Path, name) {
				continue outer
			}
		}
		return true
	}
	return false
}

type logWalk struct {
	*Repository
	options   ra.LogOptions
	natural   []ra.LocationSegment
	seen      map[svn.Revnum]bool
	active    map[svn.Revnum]bool
	processed mergeinfo.Mergeinfo
	pending   []svn.ChangedPath
	handler   func(*svn.LogEntry) error
}

// Ported from subversion/libsvn_repos/log.c (1.15.0): send_log, handle_merged_revisions.
func (walk *logWalk) sendLog(ctx context.Context, rev svn.Revnum, targets []string, nested, subtractive bool) error {
	// Mergeinfo is user supplied and may refer back to this revision.
	if walk.active[rev] {
		return nil
	}
	options := walk.options
	var err error
	var root fs.Root
	var changes map[string]fs.PathChange
	if options.DiscoverChangedPaths || options.IncludeMerged || walk.readHistory != nil && rev > 0 {
		root, _, err = walk.Root(ctx, rev)
		if err != nil {
			return err
		}
		changes, err = root.PathsChanged(ctx)
		if err != nil {
			return err
		}
	}
	var merged map[string]mergeinfoChange
	if options.IncludeMerged && rev > 0 {
		merged, err = walk.mergeinfoChanges(ctx, root, changes, targets)
		if err != nil {
			return err
		}
	}
	access, err := walk.detectChanged(ctx, changes)
	if err != nil {
		return err
	}
	// svnserve/serve.c:path_change_receiver streams changes before send_log
	// can suppress a revision. The next revision_receiver closes the list.
	if options.DiscoverChangedPaths {
		walk.pending = append(walk.pending, svnChanges(changes)...)
	}
	send := !nested || !walk.seen[rev] && interestingMerge(rev, changes, walk.natural)
	if send {
		if nested {
			walk.seen[rev] = true
		}
		props, err := walk.visibleProps(ctx, rev, access)
		if err != nil {
			return err
		}
		props = filterProps(props, options.RevProps)
		entry := &svn.LogEntry{
			Revision: rev, RevProps: props, Author: string(props["svn:author"]), Message: string(props["svn:log"]),
			SubtractiveMerge: subtractive, HasChildren: len(merged) > 0, ChangedPaths: walk.pending,
		}
		walk.pending = nil
		entry.Date, _ = revisionDate(props)
		if err := walk.handler(entry); err != nil {
			return err
		}
	}
	if len(merged) == 0 {
		return nil
	}
	walk.active[rev] = true
	err = walk.sendChildren(ctx, merged)
	delete(walk.active, rev)
	if err != nil || !send {
		return err
	}
	marker := &svn.LogEntry{Revision: svn.InvalidRevnum, RevProps: svn.Props{}, ChangedPaths: walk.pending}
	walk.pending = nil
	return walk.handler(marker)
}

// Ported from subversion/libsvn_repos/log.c (1.15.0): reduce_search, store_search.
func (walk *logWalk) reduceSearch(source string, span mergeinfo.Range) (svn.Revnum, svn.Revnum) {
	// Keep the common endpoint of partially overlapping searches.
	low, high := span.Start+1, span.End
	for _, prev := range walk.processed[source] {
		if prev.Start <= low && prev.End > high {
			return high, low - 1
		}
		if prev.Start <= low && prev.End > low {
			low = prev.End - 1
			break
		}
		if prev.Start <= high && prev.End > high {
			high = prev.Start
			break
		}
	}
	if walk.processed != nil {
		visited := mergeinfo.Rangelist{{Start: low, End: high + 1, Inheritable: true}}
		walk.processed[source] = mergeinfo.MergeRangelists(walk.processed[source], visited)
	}
	return low, high
}

// libsvn_repos/log.c: combine_mergeinfo_path_lists, handle_merged_revisions.
// Search one band at a time: a newer revision may recursively merge a
// lower band before we reach it. Do not mark that band processed yet.
func (walk *logWalk) sendChildren(ctx context.Context, merged map[string]mergeinfoChange) error {
	type event struct {
		source             string
		subtractive, enter bool
	}
	events := make(map[svn.Revnum][]event)
	for source, delta := range merged {
		for i, ranges := range []mergeinfo.Rangelist{delta.added, delta.deleted} {
			for _, span := range ranges {
				events[span.End] = append(events[span.End], event{source, i == 1, true})
				events[span.Start] = append(events[span.Start], event{source, i == 1, false})
			}
		}
	}
	bounds := slices.Sorted(maps.Keys(events))
	active := map[bool]map[string]bool{false: {}, true: {}}
	for i := len(bounds) - 1; i > 0; i-- {
		span := mergeinfo.Range{Start: bounds[i-1], End: bounds[i]}
		for _, e := range events[span.End] {
			if e.enter {
				active[e.subtractive][e.source] = true
			} else {
				delete(active[e.subtractive], e.source)
			}
		}
		for _, subtractive := range []bool{false, true} {
			children := make(map[svn.Revnum][]string)
			var revisions []svn.Revnum
			for source := range active[subtractive] {
				low, high := walk.reduceSearch(source, span)
				if low > high {
					continue
				}
				history, err := walk.logHistory(ctx, []string{source}, low, high, walk.options.StrictNodeHistory, true)
				if err != nil {
					return err
				}
				for r, paths := range history {
					if _, ok := children[r]; !ok {
						revisions = append(revisions, r)
					}
					children[r] = append(children[r], paths...)
				}
			}
			slices.Sort(revisions)
			for _, r := range slices.Backward(revisions) {
				if err := walk.sendLog(ctx, r, children[r], true, subtractive); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
