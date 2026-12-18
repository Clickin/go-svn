package client

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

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
	start, end, gapEnd            svn.Revnum
	pendingDeletes                []notify.Notify
	newMergeinfo                  []string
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
	current                        mergeinfo.Mergeinfo
	remaining, recordable          mergeinfo.Rangelist
	children, operative            bool
	inheritable, switched, touched bool
}

func (m *mergeDriver) header(action notify.Action, local string) {
	n := notify.Notify{Action: action, Path: local, Revision: m.end}
	if m.single {
		n.MergeRange = &svn.RevisionRange{Start: numericRevision(max(m.start, m.gapEnd)), End: numericRevision(max(m.end, m.gapEnd))}
	}
	m.options.Notify(n)
}

func (m *mergeDriver) notify(n notify.Notify) {
	if n.Action == notify.ActionTreeConflict || n.Action == notify.ActionUpdateUpdate && (n.ContentState == 'C' || n.PropertyState == 'C') {
		m.conflicted = true
	}
	if len(m.paths) > 1 {
		if rel, err := filepath.Rel(m.root, n.Path); err == nil {
			for name := filepath.ToSlash(rel); name != "." && name != ".." && name != "/"; name = path.Dir(name) {
				if p := m.paths[name]; p != nil {
					p.touched = true
				}
			}
		}
	}
	if n.Action == notify.ActionUpdateDelete {
		m.pendingDeletes = append(m.pendingDeletes, n)
		return
	}
	if n.Action == notify.ActionUpdateAdd {
		for i, d := range m.pendingDeletes {
			if d.Path == n.Path {
				n.Action = notify.ActionUpdateReplace
				m.pendingDeletes = slices.Delete(m.pendingDeletes, i, i+1)
				break
			}
		}
	}
	m.emit(n)
}

func (m *mergeDriver) emit(n notify.Notify) {
	if !m.began {
		action := notify.ActionMergeBegin
		if !m.sameRepository {
			action = notify.ActionForeignMergeBegin
		}
		m.header(action, m.root)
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
	var nodes []*wc.Status
	switchedParents := make(map[string]bool)
	err := m.db.Status(ctx, m.root, wc.StatusOptions{Depth: m.options.Depth, Verbose: true}, func(s *wc.Status) error {
		if s.NodeStatus == wc.StatusUnversioned || s.NodeStatus == wc.StatusIgnored || s.NodeStatus == wc.StatusDeleted {
			return nil
		}
		if s.NodeStatus == wc.StatusMissing {
			return svn.ErrClientNotReadyToMerge
		}
		nodes = append(nodes, s)
		if s.Switched && s.Path != target.Path {
			switchedParents[filepath.Dir(s.Path)] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	collect := func(s *wc.Status) error {
		rel, err := filepath.Rel(target.Path, s.Path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		limited := s.Kind == svn.NodeDir && (m.options.Depth == svn.DepthEmpty || m.options.Depth == svn.DepthFiles || m.options.Depth == svn.DepthImmediates && name != ".")
		parent := m.paths[path.Dir(name)]
		child := parent != nil && parent.children || switchedParents[filepath.Dir(s.Path)] || switchedParents[s.Path]
		if !child && name != "." && s.Kind != svn.NodeDir && !s.Switched && !s.HasProperties && !limited && m.options.Depth != svn.DepthFiles {
			return nil
		}
		info, err := m.db.Info(ctx, s.Path)
		if err != nil {
			return err
		}
		sparse := s.Kind == svn.NodeDir && (info.Depth == svn.DepthEmpty || info.Depth == svn.DepthFiles)
		limited = limited || sparse
		_, explicit := info.WorkingProperties[props.Mergeinfo]
		if !child && name != "." && !s.Switched && !explicit && !limited && m.options.Depth != svn.DepthFiles {
			return nil
		}
		wcInfo, err := c.WorkingCopyMergeinfo(ctx, s.Path, mergeinfo.InheritanceInherited)
		if err != nil {
			return err
		}
		if s.Switched && !explicit {
			wcInfo.Mergeinfo = make(mergeinfo.Mergeinfo)
		}
		p := &mergePath{current: wcInfo.Mergeinfo, inheritable: !limited || sparse && m.options.Depth == svn.DepthInfinity, switched: s.Switched}
		p.children = sparse || explicit && strings.Contains(string(info.WorkingProperties[props.Mergeinfo]), "*")
		p.recordable = mergeinfo.Rangelist{{Start: min(m.start, m.end), End: max(m.start, m.end), Inheritable: true}}
		if m.single && m.start < m.end {
			// A mixed-revision boundary can hide inherited mergeinfo at BASE.
			lookup := name == "." && !explicit && !wcInfo.Inherited && info.Path != m.db.RootPath()
			if (info.Revision > m.start || lookup) && info.Schedule == wc.ScheduleNormal && !info.Copied {
				t, err := c.resolveTarget(ctx, s.Path, InfoOptions{})
				if err != nil {
					return err
				}
				defer t.close()
				if lookup {
					catalog, err := c.mergeinfoCatalog(ctx, t, false)
					if err != nil {
						return err
					}
					p.current = catalog["."]
				}
				if info.Revision > m.start {
					history, err := branchHistory(ctx, t, m.start)
					if err != nil {
						return err
					}
					p.recordable = mergeinfo.RemoveRangelist(history[path.Join(m.source, name)], p.recordable, false)
				}
			}
			// A shallow merge did not cover the descendants of a later full merge.
			p.remaining = mergeinfo.RemoveRangelist(p.current[path.Join(m.source, name)], p.recordable, p.inheritable)
		} else {
			p.remaining = p.recordable
		}
		names = append(names, name)
		m.paths[name] = p
		return nil
	}
	for _, s := range nodes {
		if err := collect(s); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// merge.c:get_operative_immediate_children. Only changes outside the
// requested depth require non-inheritable mergeinfo.
func (m *mergeDriver) shallowRanges(ctx context.Context, source *resolvedTarget) error {
	depth := m.options.Depth
	if depth != svn.DepthFiles && depth != svn.DepthEmpty && depth != svn.DepthImmediates {
		return nil
	}
	for _, p := range m.paths {
		p.inheritable = true
	}
	return source.session.Log(ctx, ra.LogOptions{Paths: []string{source.path}, Start: max(m.start, m.end), End: min(m.start, m.end) + 1, DiscoverChangedPaths: true}, func(entry *svn.LogEntry) error {
		for _, change := range entry.ChangedPaths {
			rel, ok := svnpath.FspathIsChild(m.source, change.Path)
			if !ok || rel == "" {
				continue
			}
			child, _, below := strings.Cut(rel, "/")
			name := "."
			if depth == svn.DepthImmediates {
				if !below {
					continue
				}
				name = child
			} else if depth == svn.DepthFiles && !below && change.NodeKind != svn.NodeDir {
				continue
			}
			if p := m.paths[name]; p != nil {
				p.inheritable = false
				p.operative = true
			}
		}
		return nil
	})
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
		if single && target.Kind == svn.NodeDir {
			if err := m.shallowRanges(ctx, younger); err != nil {
				return err
			}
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
	sourceStart := m.start
	if len(names) == 1 && len(m.paths["."].remaining) > 0 && m.start < m.end {
		sourceStart = m.paths["."].remaining[0].Start
	}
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
		for _, d := range m.pendingDeletes {
			m.emit(d)
		}
		m.pendingDeletes = nil
		// merge.c:6006,9630. A subtree start splits our reports, not Apache's range.
		if !ends[m.end] {
			continue
		}
		if m.conflicted && (m.moreRanges || i+1 < len(bounds)) {
			if err := m.recordRange(ctx, c, names, sourceStart); err != nil {
				return err
			}
			return fmt.Errorf("%w: One or more conflicts were produced while merging r%d:%d into '%s' -- resolve all conflicts and rerun the merge to apply the remaining unmerged revisions", svn.ErrWCFoundConflict, rangeStart, m.end, m.root)
		}
		rangeStart = svn.InvalidRevnum
	}
	m.end = bounds[len(bounds)-1]
	return m.recordRange(ctx, c, names, sourceStart)
}

// merge.c:9685 records once per source, not once per editor drive.
func (m *mergeDriver) recordRange(ctx context.Context, c *Client, names []string, start svn.Revnum) error {
	if m.options.DryRun || len(names) == 0 {
		return nil
	}
	m.start = start
	// merge.c:process_children_with_new_mergeinfo. Snapshot inheritance before
	// recording the parent, including for newly explicit subtrees.
	for _, name := range m.newMergeinfo {
		if m.paths[name] != nil || m.deleted[name] || m.blocked[name] {
			continue
		}
		local := mergeLocalPath(m.root, name)
		parent, err := c.WorkingCopyMergeinfo(ctx, filepath.Dir(local), mergeinfo.InheritanceInherited)
		if err != nil {
			return err
		}
		inherited := adjustInheritedMergeinfo(parent.Mergeinfo, filepath.Base(local), true)
		m.paths[name] = &mergePath{current: inherited, recordable: m.paths["."].recordable, inheritable: true, touched: true}
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if p := m.paths[name]; p.switched && p.touched && name != "." {
			if parent := m.paths[path.Dir(name)]; parent != nil {
				parent.inheritable = false
			}
		}
	}
	for _, name := range names {
		p := m.paths[name]
		if m.deleted[name] || m.blocked[name] {
			continue
		}
		if name == "." || m.options.RecordOnly || p.touched || p.operative {
			if len(p.recordable) != 0 {
				if err := m.record(ctx, c, name); err != nil {
					return err
				}
			}
		} else if !p.switched {
			info, err := m.db.Info(ctx, mergeLocalPath(m.root, name))
			if err != nil {
				return err
			}
			if value, ok := info.WorkingProperties[props.Mergeinfo]; ok {
				if err := m.elide(ctx, c, info, string(value)); err != nil {
					return err
				}
			}
		}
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
	recordable := p.recordable
	if m.cousin != nil {
		recordable = m.cousin.sourceHistory[m.source]
	}
	r := mergeinfo.IntersectRangelists(recordable, mergeinfo.Rangelist{{Start: max(m.gapEnd, min(start, m.end)), End: max(start, m.end), Inheritable: true}}, false)
	if len(r) == 0 {
		return nil
	}
	for i := range r {
		r[i].Inheritable = p.inheritable
	}
	info, err := m.db.Info(ctx, local)
	if err != nil {
		return err
	}
	if incoming, ok := info.WorkingProperties[props.Mergeinfo]; ok {
		parsed, err := mergeinfo.Parse(string(incoming))
		if err != nil {
			return err
		}
		if slices.Contains(m.newMergeinfo, name) {
			parsed = mergeinfo.Merge(parsed, p.current)
		}
		p.current = parsed
	}
	old := mergeinfo.String(p.current)
	if start < m.end {
		p.current[key] = mergeinfo.MergeRangelists(p.current[key], r)
	} else {
		p.current[key] = mergeinfo.RemoveRangelist(r, p.current[key], false)
	}
	value := mergeinfo.String(p.current)
	_, explicit := info.WorkingProperties[props.Mergeinfo]
	if value == old && start < m.end && (info.Kind == svn.NodeFile || name == "." && len(m.paths) == 1 && explicit) {
		return nil
	}
	state := byte('U')
	base, pristine := info.BaseProperties[props.Mergeinfo]
	if pristine != explicit || !bytes.Equal(base, info.WorkingProperties[props.Mergeinfo]) || !explicit && old != "" {
		state = 'G'
	}
	m.header(notify.ActionMergeRecordBegin, local)
	data := []byte(value)
	if err := m.db.SetProperty(ctx, local, props.Mergeinfo, data, false); err != nil {
		return err
	}
	m.options.Notify(notify.Notify{Action: notify.ActionUpdateUpdate, Path: local, PropertyState: state})
	if p.switched {
		return nil
	}
	return m.elide(ctx, c, info, value)
}

func (m *mergeDriver) elide(ctx context.Context, c *Client, info *wc.Info, value string) error {
	local := info.Path
	elide := value == "" && info.Path == m.db.RootPath()
	if info.Path != m.db.RootPath() {
		parent, err := c.WorkingCopyMergeinfo(ctx, filepath.Dir(info.Path), mergeinfo.InheritanceInherited)
		if err != nil {
			return err
		}
		elide = value == mergeinfo.String(adjustInheritedMergeinfo(parent.Mergeinfo, filepath.Base(info.Path), true))
	}
	if elide {
		if err := m.db.SetProperty(ctx, local, props.Mergeinfo, nil, false); err != nil {
			return err
		}
		m.options.Notify(notify.Notify{Action: notify.ActionMergeElide, Path: local})
		m.options.Notify(notify.Notify{Action: notify.ActionUpdateUpdate, Path: local, PropertyState: 'U'})
	}
	return nil
}
