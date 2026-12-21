package client

import (
	"context"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/wc"
)

type MergeSummary struct {
	SourcePath, TargetPath                         string
	SourceRevision, TargetRevision, Ancestor, Base svn.Revnum
	Reintegrate                                    bool
}

func (client *Client) MergeSummary(ctx context.Context, source, target string) (MergeSummary, error) {
	plan, err := client.findAutomaticMerge(ctx, source, target)
	return plan.MergeSummary, err
}

type automaticMerge struct {
	MergeSummary
	sourceHistory, targetHistory mergeinfo.Mergeinfo
	sourceURL, targetURL         string
	targetBase                   svn.Revnum
	targetGap, localAdd          bool
	missing                      svn.Revnum
	missingPath                  string
}

func (client *Client) findAutomaticMerge(ctx context.Context, source, target string) (automaticMerge, error) {
	var s automaticMerge
	resolve := func(value string) (*resolvedTarget, error) {
		_, peg, err := splitPegTarget(value)
		if err != nil {
			return nil, err
		}
		return client.resolveTarget(ctx, value, InfoOptions{Revision: peg})
	}
	a, err := resolve(source)
	if err != nil {
		return s, err
	}
	defer a.close()
	b, err := resolve(target)
	if err != nil {
		return s, err
	}
	defer b.close()
	if b.workingInfo != nil && b.workingInfo.Schedule == wc.ScheduleAdd && !b.workingInfo.Copied {
		s.localAdd = true
		return s, svn.ErrClientUnrelatedResources
	}
	if a.repositoryRoot != b.repositoryRoot {
		return s, svn.ErrClientUnrelatedResources
	}
	sourceHistory, err := branchHistory(ctx, a, 0)
	if err != nil {
		return s, err
	}
	s.targetHistory, err = branchHistory(ctx, b, 0)
	if err != nil {
		return s, err
	}
	s.sourceHistory = sourceHistory
	s.Ancestor = commonRevision(sourceHistory, s.targetHistory)
	if !s.Ancestor.IsValid() {
		return s, svn.ErrClientUnrelatedResources
	}
	s.sourceURL, s.targetURL = a.url, b.url
	s.SourcePath, _ = svnpath.URISkipAncestor(a.repositoryRoot, a.url)
	s.TargetPath, _ = svnpath.URISkipAncestor(b.repositoryRoot, b.url)
	s.SourceRevision, s.TargetRevision = a.revision, b.revision
	s.Base, _, err = lastMergedLocation(ctx, a, b, sourceHistory, s.Ancestor, nil)
	if err != nil {
		return s, err
	}
	s.targetBase, s.targetGap, err = lastMergedLocation(ctx, b, a, s.targetHistory, s.Ancestor, &s)
	if s.targetBase > s.Base {
		s.Base = s.targetBase
		s.Reintegrate = true
	}
	return s, err
}

// merge.c:12414-12657. Only operative revisions count; a cherry-pick
// beyond a hole cannot advance the base past that hole.
func lastMergedLocation(ctx context.Context, source, target *resolvedTarget, history mergeinfo.Mergeinfo, yca svn.Revnum, plan *automaticMerge) (svn.Revnum, bool, error) {
	if source.revision <= yca {
		return yca, false, nil
	}
	catalog, err := target.session.GetMergeinfo(ctx, []string{target.path}, target.revision, mergeinfo.InheritanceInherited, true)
	if err != nil {
		return 0, false, err
	}
	var merged mergeinfo.Rangelist
	for name, info := range catalog {
		if strings.Trim(name, "/") != "" {
			continue
		}
		for key, ranges := range history {
			merged = append(merged, mergeinfo.IntersectRangelists(mergeinfo.Inheritable(info[key]), ranges, false)...)
		}
	}
	current, ok := svnpath.URISkipAncestor(source.repositoryRoot, source.url)
	if !ok {
		return 0, false, svn.ErrRAIllegalURL
	}
	subtrees := false
	for name, info := range catalog {
		if name != "" && len(info[path.Join("/", current, name)]) > 0 {
			subtrees = true
			break
		}
	}
	if len(merged) == 0 && !subtrees {
		return yca, false, nil
	}
	youngest, oldest, unsynced := yca, svn.InvalidRevnum, svn.InvalidRevnum
	err = source.session.Log(ctx, ra.LogOptions{Paths: []string{source.path}, Start: source.revision, End: yca + 1, DiscoverChangedPaths: subtrees}, func(entry *svn.LogEntry) error {
		rev := entry.Revision
		for _, span := range merged {
			if span.Start < rev && rev <= span.End {
				youngest = max(youngest, rev)
				if plan != nil && subtrees {
					// Explicit subtree mergeinfo overrides coverage inherited from the root.
					for _, change := range entry.ChangedPaths {
						rel, ok := svnpath.FspathSkipAncestor("/"+current, change.Path)
						if !ok {
							continue
						}
						for p := path.Clean(rel); p != "."; p = path.Dir(p) {
							mi, ok := catalog[p]
							if !ok {
								continue
							}
							ranges := mi[path.Join("/", current, p)]
							if len(ranges) > 0 && !slices.ContainsFunc(ranges, func(r mergeinfo.Range) bool { return r.Start < rev && rev <= r.End && (p == rel || r.Inheritable) }) {
								plan.missing, plan.missingPath = rev, p
							}
							break
						}
					}
				}
				return nil
			}
		}
		// A gap at the root may have been synchronized by subtree merges.
		if subtrees && subtreeRevisionMerged(catalog, "/"+current, entry) {
			youngest = max(youngest, rev)
			return nil
		}
		// The readiness check concerns missing changes on the current target path.
		for _, span := range history["/"+current] {
			if span.Start < rev && rev <= span.End && (!unsynced.IsValid() || unsynced > rev) {
				unsynced = rev
			}
		}
		if !oldest.IsValid() || oldest > rev {
			oldest = rev
		}
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	if oldest.IsValid() && oldest < youngest {
		base := yca
		for _, ranges := range history {
			for _, span := range ranges {
				if span.Start < oldest-1 {
					base = max(base, min(oldest-1, span.End))
				}
			}
		}
		if plan != nil && unsynced.IsValid() && unsynced < youngest {
			plan.missing, plan.missingPath = unsynced, ""
		}
		return base, unsynced.IsValid() && unsynced < youngest, nil
	}
	return youngest, plan != nil && plan.missing > 0, nil
}

func subtreeRevisionMerged(catalog mergeinfo.Catalog, source string, entry *svn.LogEntry) bool {
	found := false
	for _, change := range entry.ChangedPaths {
		rel, ok := svnpath.FspathSkipAncestor(source, change.Path)
		if !ok {
			continue
		}
		covered := false
		for p := path.Clean(rel); p != "."; p = path.Dir(p) {
			info, ok := catalog[p]
			if !ok {
				continue
			}
			for _, r := range info[path.Join(source, p)] {
				if (r.Inheritable || p == rel) && r.Start < entry.Revision && entry.Revision <= r.End {
					covered = true
					break
				}
			}
			break
		}
		if !covered {
			return false
		}
		found = true
	}
	return found
}

type WCMergeinfo struct {
	Mergeinfo mergeinfo.Mergeinfo
	Path      string
	Inherited bool
}

func (client *Client) WorkingCopyMergeinfo(ctx context.Context, targetPath string, inheritance mergeinfo.Inheritance) (*WCMergeinfo, error) {
	database, err := wc.Open(ctx, targetPath, wc.Options{})
	if err != nil {
		return nil, err
	}
	defer database.Close()
	root := database.RootPath()
	target, err := filepath.Abs(targetPath)
	if err != nil {
		return nil, err
	}
	base := svn.InvalidRevnum
	var child *wc.Info
	for current := target; ; current = filepath.Dir(current) {
		info, infoErr := database.Info(ctx, current)
		if infoErr == nil {
			// mergeinfo.c:get_wc_mergeinfo: don't inherit across a revision gap.
			if current == target {
				if info.OperationDepth == 0 {
					base = info.Revision
				}
			} else if base.IsValid() && (base < info.ChangedRevision || base > info.Revision) {
				break
			}
			if child != nil && child.OperationDepth == 0 && child.RepositoryPath != path.Join(info.RepositoryPath, filepath.Base(child.Path)) {
				break // A switched subtree has a different repository parent.
			}
			child = info
			if value, ok := info.WorkingProperties[props.Mergeinfo]; ok && (current != target || inheritance != mergeinfo.InheritanceNearestAncestor) {
				parsed, err := mergeinfo.Parse(string(value))
				if err != nil {
					return nil, err
				}
				inherited := current != target
				if inherited {
					relative, err := filepath.Rel(current, target)
					if err != nil {
						return nil, err
					}
					parsed = adjustInheritedMergeinfo(parsed, filepath.ToSlash(relative), inheritance == mergeinfo.InheritanceInherited)
				}
				return &WCMergeinfo{Mergeinfo: parsed, Path: current, Inherited: inherited}, nil
			}
		}
		if inheritance == mergeinfo.InheritanceExplicit || current == root {
			break
		}
	}
	return &WCMergeinfo{Mergeinfo: make(mergeinfo.Mergeinfo), Path: target}, nil
}

func adjustInheritedMergeinfo(info mergeinfo.Mergeinfo, suffix string, inheritableOnly bool) mergeinfo.Mergeinfo {
	result := make(mergeinfo.Mergeinfo)
	for source, ranges := range info {
		if inheritableOnly {
			ranges = mergeinfo.Inheritable(ranges)
		}
		if len(ranges) != 0 {
			result[path.Join(source, suffix)] = append(mergeinfo.Rangelist(nil), ranges...)
		}
	}
	return result
}

func (client *Client) SetWorkingCopyMergeinfo(ctx context.Context, targetPath string, value mergeinfo.Mergeinfo, elide bool) error {
	database, err := wc.Open(ctx, targetPath, wc.Options{Writable: true})
	if err != nil {
		return err
	}
	defer database.Close()
	if elide {
		ancestor, err := client.WorkingCopyMergeinfo(ctx, targetPath, mergeinfo.InheritanceNearestAncestor)
		if err != nil {
			return err
		}
		if ancestor.Inherited && mergeinfo.String(mergeinfo.InheritableMergeinfo(ancestor.Mergeinfo)) == mergeinfo.String(value) {
			return database.SetProperty(ctx, targetPath, props.Mergeinfo, nil, false)
		}
	}
	text := mergeinfo.String(value)
	if text == "" {
		return database.SetProperty(ctx, targetPath, props.Mergeinfo, nil, false)
	}
	return database.SetProperty(ctx, targetPath, props.Mergeinfo, []byte(text), false)
}
