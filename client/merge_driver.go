package client

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/wc"
)

type mergeDriver struct {
	conflicted, moreRanges        bool
	cousin                        *automaticMerge
	base                          ra.Session
	left, right                   mergeSourceVersion
	db                            *wc.Database
	options                       MergeOptions
	root, source                  string
	start, end                    svn.Revnum
	paths                         map[string]*mergePath
	blocked, added, deleted       map[string]bool
	began, single, sameRepository bool
}

type mergeSourceVersion wc.ConflictVersion

func (v mergeSourceVersion) child(name string, kind svn.NodeKind) wc.ConflictVersion {
	if name != "." {
		v.Path = path.Join(v.Path, name)
	}
	v.Kind = kind
	return wc.ConflictVersion(v)
}

type mergePath struct {
	current               mergeinfo.Mergeinfo
	remaining             mergeinfo.Rangelist
	inheritable, switched bool
}

func (m *mergeDriver) header(action notify.Action, local string) {
	n := notify.Notify{Action: action, Path: local, Revision: m.end}
	if m.single {
		n.MergeRange = &svn.RevisionRange{Start: numericRevision(m.start), End: numericRevision(m.end)}
	}
	m.options.Notify(n)
}

func (m *mergeDriver) notify(n notify.Notify) {
	if n.Action == notify.ActionTreeConflict || n.Action == notify.ActionUpdateUpdate && (n.ContentState == 'C' || n.PropertyState == 'C') {
		m.conflicted = true
	}
	if !m.began {
		m.header(notify.ActionMergeBegin, m.root)
		m.began = true
	}
	m.options.Notify(n)
}

func (m *mergeDriver) skip(name string, state byte) error {
	for parent := path.Dir(name); ; parent = path.Dir(parent) {
		if p := m.paths[parent]; p != nil {
			p.inheritable = false
			break
		}
		if parent == "." {
			break
		}
	}
	m.blocked[name] = true
	m.notify(notify.Notify{Action: notify.ActionSkip, ContentState: state, Path: mergeLocalPath(m.root, name)})
	return nil
}

func (m *mergeDriver) eligible(name string) bool {
	var nearest *mergePath
	for ; ; name = path.Dir(name) {
		if m.blocked[name] || m.deleted[name] {
			return false
		}
		if nearest == nil {
			nearest = m.paths[name]
		}
		if name == "." {
			break
		}
	}
	if nearest == nil {
		return true
	}
	for _, r := range nearest.remaining {
		if r.Start <= min(m.start, m.end) && r.End >= max(m.start, m.end) {
			return true
		}
	}
	return false
}

// merge.c:6478,7470. Snapshot inherited ranges before writing any parent.
func (m *mergeDriver) collect(ctx context.Context, c *Client, target *wc.Info) ([]string, error) {
	m.paths = make(map[string]*mergePath)
	var names []string
	err := m.db.Status(ctx, m.root, wc.StatusOptions{Depth: m.options.Depth, Verbose: true}, func(s *wc.Status) error {
		if s.NodeStatus == wc.StatusUnversioned || s.NodeStatus == wc.StatusIgnored || s.NodeStatus == wc.StatusDeleted {
			return nil
		}
		if s.NodeStatus == wc.StatusMissing {
			return svn.ErrClientNotReadyToMerge
		}
		rel, err := filepath.Rel(target.Path, s.Path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		limited := s.Kind == svn.NodeDir && (m.options.Depth == svn.DepthEmpty || m.options.Depth == svn.DepthFiles || m.options.Depth == svn.DepthImmediates && name != ".")
		if name != "." && s.Kind != svn.NodeDir && !s.Switched && !s.HasProperties && !limited && m.options.Depth != svn.DepthFiles {
			return nil
		}
		info, err := m.db.Info(ctx, s.Path)
		if err != nil {
			return err
		}
		limited = limited || s.Kind == svn.NodeDir && (info.Depth == svn.DepthEmpty || info.Depth == svn.DepthFiles)
		_, explicit := info.WorkingProperties[props.Mergeinfo]
		if name != "." && !s.Switched && !explicit && !limited && m.options.Depth != svn.DepthFiles {
			return nil
		}
		wcInfo, err := c.WorkingCopyMergeinfo(ctx, s.Path, mergeinfo.InheritanceInherited)
		if err != nil {
			return err
		}
		if s.Switched && !explicit {
			wcInfo.Mergeinfo = make(mergeinfo.Mergeinfo)
		}
		p := &mergePath{current: wcInfo.Mergeinfo, inheritable: !limited, switched: s.Switched}
		p.remaining = mergeinfo.Rangelist{{Start: min(m.start, m.end), End: max(m.start, m.end), Inheritable: true}}
		if m.single && m.start < m.end {
			if info.Revision > m.start && info.Schedule != wc.ScheduleAdd && !info.Copied {
				t, err := c.resolveTarget(ctx, s.Path, InfoOptions{})
				if err != nil {
					return err
				}
				history, err := branchHistory(ctx, t, m.start)
				t.close()
				if err != nil {
					return err
				}
				p.remaining = mergeinfo.RemoveRangelist(history[path.Join(m.source, name)], p.remaining, false)
			}
			// A shallow merge did not cover the descendants of a later full merge.
			p.remaining = mergeinfo.RemoveRangelist(p.current[path.Join(m.source, name)], p.remaining, p.inheritable)
		}
		names = append(names, name)
		m.paths[name] = p
		return nil
	})
	return names, err
}

// merge.c:9192. Only inspect intervals that the root already covers.
func (m *mergeDriver) removeNoopSubtreeRanges(ctx context.Context, source *resolvedTarget) error {
	root := m.paths["."]
	if root == nil || len(m.paths) < 2 || m.options.RecordOnly {
		return nil
	}
	var gaps mergeinfo.Rangelist
	for _, p := range m.paths {
		gaps = mergeinfo.MergeRangelists(gaps, p.remaining)
	}
	gaps = mergeinfo.RemoveRangelist(root.remaining, gaps, false)
	if len(gaps) == 0 {
		return nil
	}
	var operative mergeinfo.Rangelist
	err := source.session.Log(ctx, ra.LogOptions{Paths: []string{source.path}, Start: gaps[len(gaps)-1].End, End: gaps[0].Start + 1, DiscoverChangedPaths: true}, func(entry *svn.LogEntry) error {
		for _, change := range entry.ChangedPaths {
			rel, ok := svnpath.FspathIsChild(m.source, change.Path)
			if !ok {
				continue
			}
			for name := rel; name != "."; name = path.Dir(name) {
				if p := m.paths[name]; p != nil {
					for _, r := range p.remaining {
						if r.Start < entry.Revision && entry.Revision <= r.End {
							operative = append(operative, mergeinfo.Range{Start: entry.Revision - 1, End: entry.Revision, Inheritable: true})
							return nil
						}
					}
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	noop := mergeinfo.RemoveRangelist(operative, gaps, false)
	for _, p := range m.paths {
		p.remaining = mergeinfo.RemoveRangelist(noop, p.remaining, false)
	}
	return nil
}

// Split the report only where a subtree's eligibility changes. Each delta
// must be based on the left endpoint of its own outstanding interval.
func (m *mergeDriver) drive(ctx context.Context, c *Client, a, b *resolvedTarget, single bool) error {
	m.single = single
	target, err := m.db.Info(ctx, m.root)
	if err != nil {
		return err
	}
	stat, err := os.Lstat(m.root)
	if err != nil {
		return err
	}
	if stat.IsDir() != (target.Kind == svn.NodeDir) || !stat.IsDir() && !stat.Mode().IsRegular() {
		return svn.ErrClientNotReadyToMerge
	}
	m.sameRepository = target.RepositoryRoot == b.repositoryRoot
	track := !m.options.IgnoreAncestry && m.sameRepository && (m.start != m.end || m.cousin != nil)
	var names []string
	bounds := []svn.Revnum{m.start, m.end}
	ends := map[svn.Revnum]bool{m.end: true}
	if track {
		younger := b
		if m.cousin == nil && m.start > m.end {
			younger = a
		}
		rel, ok := svnpath.URISkipAncestor(younger.repositoryRoot, younger.url)
		if !ok {
			return svn.ErrRAIllegalURL
		}
		m.source = "/" + rel
		names, err = m.collect(ctx, c, target)
		if err != nil {
			return err
		}
		if single && m.start < m.end {
			if err := m.removeNoopSubtreeRanges(ctx, b); err != nil {
				return err
			}
			for _, p := range m.paths {
				for _, r := range p.remaining {
					bounds = append(bounds, r.Start, r.End)
					ends[r.End] = true
				}
			}
			slices.Sort(bounds)
			bounds = slices.Compact(bounds)
		}
	}
	m.added = map[string]bool{}
	m.deleted = map[string]bool{}
	rangeStart := svn.InvalidRevnum
	for i := 1; i < len(bounds); i++ {
		m.start, m.end = bounds[i-1], bounds[i]
		m.began = false
		if track && !slices.ContainsFunc(names, m.eligible) {
			continue
		}
		if !rangeStart.IsValid() {
			rangeStart = m.start
		}
		if !m.options.RecordOnly || track {
			if len(bounds) > 2 {
				if err := m.interval(ctx, c, b); err != nil {
					return err
				}
			} else if err := driveRepositoryDiff(ctx, a, b, nil, DiffOptions{Depth: m.options.Depth}, nil, m); err != nil {
				return err
			}
		}
		if !m.options.DryRun {
			for _, name := range names {
				if m.eligible(name) {
					if err := m.record(ctx, c, name); err != nil {
						return err
					}
				}
			}
		}
		// merge.c:6006,9630. A subtree start splits our reports, not Apache's range.
		if !ends[m.end] {
			continue
		}
		if m.conflicted && (m.moreRanges || i+1 < len(bounds)) {
			return fmt.Errorf("%w: One or more conflicts were produced while merging r%d:%d into '%s' -- resolve all conflicts and rerun the merge to apply the remaining unmerged revisions", svn.ErrWCFoundConflict, rangeStart, m.end, m.root)
		}
		rangeStart = svn.InvalidRevnum
	}
	return nil
}

func (m *mergeDriver) interval(ctx context.Context, c *Client, peg *resolvedTarget) error {
	resolve := func(rev svn.Revnum) (*resolvedTarget, error) {
		return c.resolveTarget(ctx, peg.url, InfoOptions{Revision: numericRevision(rev), PegRevision: numericRevision(peg.revision)})
	}
	a, err := resolve(m.start)
	if err != nil {
		return err
	}
	defer a.close()
	b, err := resolve(m.end)
	if err != nil {
		return err
	}
	defer b.close()
	return driveRepositoryDiff(ctx, a, b, nil, DiffOptions{Depth: m.options.Depth}, nil, m)
}

// merge.c:8587. Record parents first so elision compares with new inheritance.
func (m *mergeDriver) record(ctx context.Context, c *Client, name string) error {
	p := m.paths[name]
	local := mergeLocalPath(m.root, name)
	key := path.Join(m.source, name)
	start := m.start
	if m.cousin != nil {
		start = m.cousin.Ancestor
	}
	r := mergeinfo.Rangelist{{Start: min(start, m.end), End: max(start, m.end), Inheritable: p.inheritable}}
	info, err := m.db.Info(ctx, local)
	if err != nil {
		return err
	}
	if incoming, ok := info.WorkingProperties[props.Mergeinfo]; ok {
		p.current, err = mergeinfo.Parse(string(incoming))
		if err != nil {
			return err
		}
	}
	old := mergeinfo.String(p.current)
	if start < m.end {
		p.current[key] = mergeinfo.MergeRangelists(p.current[key], r)
	} else {
		p.current[key] = mergeinfo.RemoveRangelist(r, p.current[key], false)
	}
	value := mergeinfo.String(p.current)
	if value == old {
		return nil
	}
	state := byte('U')
	if !equalProps(info.BaseProperties, info.WorkingProperties) {
		state = 'G'
	}
	m.header(notify.ActionMergeRecordBegin, local)
	var data []byte
	if value != "" || info.Path != m.db.RootPath() {
		data = []byte(value)
	}
	if err := m.db.SetProperty(ctx, local, props.Mergeinfo, data, false); err != nil {
		return err
	}
	m.options.Notify(notify.Notify{Action: notify.ActionUpdateUpdate, Path: local, PropertyState: state})
	if !p.switched && info.Path != m.db.RootPath() {
		parent, err := c.WorkingCopyMergeinfo(ctx, filepath.Dir(info.Path), mergeinfo.InheritanceInherited)
		if err != nil {
			return err
		}
		if value == mergeinfo.String(adjustInheritedMergeinfo(parent.Mergeinfo, filepath.Base(info.Path), true)) && data != nil {
			if err := m.db.SetProperty(ctx, local, props.Mergeinfo, nil, false); err != nil {
				return err
			}
			m.options.Notify(notify.Notify{Action: notify.ActionMergeElide, Path: local})
			m.options.Notify(notify.Notify{Action: notify.ActionUpdateUpdate, Path: local, PropertyState: 'U'})
		}
	}
	return nil
}
