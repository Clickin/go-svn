package client

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
	"github.com/otuschhoff/go-svn/wc"
)

const maxDiffWalkDepth = 1024

type walkOptions struct {
	depth     svn.Depth
	text      bool
	summarize bool
	dirsOnly  bool
}

type boundedDiffBuffer struct {
	ctx   context.Context
	limit int
	buf   bytes.Buffer
}

func (b *boundedDiffBuffer) Write(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > b.limit-b.buf.Len() {
		return 0, svn.NewError(svn.ErrMalformedFile, "diff file exceeds maximum size")
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

type diffTree struct {
	*resolvedTarget
	working bool
	infos   map[string]*wc.Info
}

// preloadWorking loads the working-copy metadata for the diff subtree in a
// single SQLite scan instead of issuing per-entry Info queries during walkDiff.
func (t *diffTree) preloadWorking(ctx context.Context, depth svn.Depth) error {
	if !t.working || t.infos != nil || t.resolvedTarget == nil || t.workingInfo == nil {
		return nil
	}
	if t.workingInfo.Kind != svn.NodeDir || depth == svn.DepthEmpty {
		t.infos = map[string]*wc.Info{t.workingInfo.Path: t.workingInfo}
		return nil
	}
	walkDepth := depth
	if walkDepth == svn.DepthFiles {
		walkDepth = svn.DepthImmediates
	}
	infos := make(map[string]*wc.Info)
	err := t.workingCopy.WalkInfo(ctx, t.workingInfo.Path, walkDepth, func(info *wc.Info) error {
		if info.Kind != svn.NodeNone {
			infos[info.Path] = info
		}
		return nil
	})
	if err != nil {
		return err
	}
	t.infos = infos
	return nil
}

func (t diffTree) rev() svn.Revnum {
	if t.working || t.resolvedTarget == nil {
		return svn.InvalidRevnum
	}
	return t.revision
}

func (t diffTree) rootKind(ctx context.Context) (svn.NodeKind, error) {
	if t.resolvedTarget == nil {
		return svn.NodeNone, nil
	}
	if t.working {
		if t.workingInfo == nil {
			return svn.NodeNone, svn.ErrWCPathNotFound
		}
		return t.workingInfo.Kind, nil
	}
	if t.session == nil {
		return svn.NodeNone, svn.ErrRAIllegalURL
	}
	kind, err := t.session.CheckPath(ctx, t.path, t.revision)
	if err == nil && kind == svn.NodeNone {
		err = svn.ErrFSNotFound
	}
	return kind, err
}

func (t diffTree) read(ctx context.Context, name string, kind svn.NodeKind, text, skipFileRead bool, depth svn.Depth) (diffNode, []svn.Dirent, error) {
	n := diffNode{kind: kind}
	if kind == svn.NodeNone {
		return n, nil, nil
	}
	if t.resolvedTarget == nil {
		return n, nil, svn.ErrRAIllegalURL
	}
	rel := t.path
	if name != "." {
		rel = path.Join(rel, name)
	}
	n.displayPath, n.repositoryPath = name, name
	if t.workingInfo != nil {
		n.displayPath = filepath.Join(t.workingInfo.Path, filepath.FromSlash(name))
		n.repositoryPath = path.Join(t.workingInfo.RepositoryPath, name)
	} else if name == "." && kind == svn.NodeFile {
		n.displayPath = svnpath.URIBasename(t.url)
		n.repositoryPath = n.displayPath
	}
	if skipFileRead && kind == svn.NodeFile {
		return n, nil, nil
	}
	if t.working {
		return t.readWorking(ctx, n, text, depth)
	}
	if t.session == nil {
		return n, nil, svn.ErrRAIllegalURL
	}
	if kind == svn.NodeDir {
		entries, _, p, err := t.session.GetDir(ctx, rel, t.revision, svn.DirentKind)
		n.properties = regularProps(p)
		return n, entries, err
	}
	content := boundedDiffBuffer{ctx: ctx, limit: maxDiffFileBytes}
	var dst io.Writer
	if text {
		dst = &content
	}
	_, p, err := t.session.GetFile(ctx, rel, t.revision, dst, true)
	n.content = content.buf.Bytes()
	n.properties = regularProps(p)
	return n, nil, err
}

func (t diffTree) readWorking(ctx context.Context, n diffNode, text bool, depth svn.Depth) (diffNode, []svn.Dirent, error) {
	info, ok := t.infos[n.displayPath]
	if !ok {
		if t.workingCopy == nil {
			return n, nil, svn.ErrWCPathNotFound
		}
		var err error
		info, err = t.workingCopy.Info(ctx, n.displayPath)
		if err != nil {
			return n, nil, err
		}
	}
	n.properties, n.repositoryPath = info.WorkingProperties, info.RepositoryPath
	n.copied, n.copyFromPath = info.Copied, info.CopyFromPath
	if n.kind == svn.NodeFile {
		var err error
		if text {
			n.content, err = canonicalDiffWorking(ctx, info)
		}
		return n, nil, err
	}
	if depth == svn.DepthEmpty {
		return n, nil, nil
	}
	entries, err := t.workingEntries(ctx, n.displayPath)
	return n, entries, err
}

func (t diffTree) workingEntries(ctx context.Context, dir string) ([]svn.Dirent, error) {
	children, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read working directory: %w", err)
	}
	entries := make([]svn.Dirent, 0, len(children))
	for _, child := range children {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if child.Name() == ".svn" {
			continue
		}
		item, ok := t.infos[filepath.Join(dir, child.Name())]
		if ok && item.Presence == wc.PresenceNormal && matchingWorkingEntry(child, item.Kind) {
			entries = append(entries, svn.Dirent{Path: child.Name(), Kind: item.Kind})
		}
	}
	return entries, nil
}

// matchingWorkingEntry verifies the on-disk entry matches the recorded WC node
// kind while rejecting FIFOs, sockets, and device nodes that could block os.Open.
func matchingWorkingEntry(child os.DirEntry, kind svn.NodeKind) bool {
	mode := child.Type()
	if mode == os.ModeIrregular {
		fi, err := child.Info()
		if err != nil {
			return false
		}
		mode = fi.Mode().Type()
	}
	if kind == svn.NodeDir {
		return mode.IsDir()
	}
	return mode.IsRegular() || mode&os.ModeSymlink != 0
}

type diffWalker struct {
	left, right diffTree
	opts        walkOptions
	visit       func(string, diffNode, diffNode) error
}

// Keep directory listings on the open stack. Add parents before children,
// delete them afterwards, and split replacements into delete then add.
func walkDiff(ctx context.Context, left, right diffTree, opts walkOptions, visit func(string, diffNode, diffNode) error) error {
	if opts.depth == svn.DepthUnknown {
		opts.depth = svn.DepthInfinity
	}
	if err := left.preloadWorking(ctx, opts.depth); err != nil {
		return err
	}
	if err := right.preloadWorking(ctx, opts.depth); err != nil {
		return err
	}
	a, err := left.rootKind(ctx)
	if err != nil {
		return err
	}
	b, err := right.rootKind(ctx)
	if err != nil {
		return err
	}
	if opts.dirsOnly && a != svn.NodeDir && b != svn.NodeDir {
		return nil
	}
	w := &diffWalker{left: left, right: right, opts: opts, visit: visit}
	return w.walk(ctx, ".", a, b, opts.depth, 0)
}

func (w *diffWalker) walk(ctx context.Context, name string, a, b svn.NodeKind, depth svn.Depth, walkDepth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if walkDepth > maxDiffWalkDepth {
		return svn.NewError(svn.ErrMalformedFile, "diff directory nesting exceeds maximum depth")
	}
	if a != b && a != svn.NodeNone && b != svn.NodeNone {
		if err := w.walk(ctx, name, a, svn.NodeNone, depth, walkDepth); err != nil {
			return err
		}
		return w.walk(ctx, name, svn.NodeNone, b, depth, walkDepth)
	}
	old, next, l, r, err := w.readPair(ctx, name, a, b, depth)
	if err != nil {
		return err
	}
	if b != svn.NodeNone {
		if err := w.visit(name, old, next); err != nil {
			return err
		}
	}
	if depth != svn.DepthEmpty {
		if err := w.children(ctx, name, l, r, depth, walkDepth); err != nil {
			return err
		}
	}
	if b == svn.NodeNone {
		return w.visit(name, old, next)
	}
	return ctx.Err()
}

func (w *diffWalker) readPair(ctx context.Context, name string, a, b svn.NodeKind, depth svn.Depth) (diffNode, diffNode, []svn.Dirent, []svn.Dirent, error) {
	// Added/deleted files under --summarize always report status 'A'/'D' with
	// TextModified=true and PropertiesChanged=false without inspecting bytes.
	skipFileRead := w.opts.summarize && (a == svn.NodeNone || b == svn.NodeNone)
	old, l, err := w.left.read(ctx, name, a, w.opts.text, skipFileRead, depth)
	if err != nil {
		return diffNode{}, diffNode{}, nil, nil, err
	}
	next, r, err := w.right.read(ctx, name, b, w.opts.text, skipFileRead, depth)
	if err != nil {
		return diffNode{}, diffNode{}, nil, nil, err
	}
	return old, next, l, r, nil
}

func prepareDiffEntries(entries []svn.Dirent, depth svn.Depth, dirsOnly bool) ([]svn.Dirent, error) {
	switch {
	case dirsOnly:
		entries = slices.DeleteFunc(entries, func(e svn.Dirent) bool { return e.Kind != svn.NodeDir })
	case depth == svn.DepthFiles:
		entries = slices.DeleteFunc(entries, func(e svn.Dirent) bool { return e.Kind != svn.NodeFile })
	}
	slices.SortFunc(entries, func(a, b svn.Dirent) int { return cmp.Compare(a.Path, b.Path) })
	for i := range entries {
		if !safeEntryName(entries[i].Path) || (i > 0 && entries[i].Path == entries[i-1].Path) {
			return nil, svn.ErrBadFilename
		}
	}
	return entries, nil
}

func (w *diffWalker) children(ctx context.Context, name string, l, r []svn.Dirent, depth svn.Depth, walkDepth int) error {
	var err error
	if l, err = prepareDiffEntries(l, depth, w.opts.dirsOnly); err != nil {
		return err
	}
	if r, err = prepareDiffEntries(r, depth, w.opts.dirsOnly); err != nil {
		return err
	}
	if depth != svn.DepthInfinity {
		depth = svn.DepthEmpty
	}
	for i, j := 0, 0; i < len(l) || j < len(r); {
		var key string
		before, after := svn.NodeNone, svn.NodeNone
		switch {
		case j == len(r) || (i < len(l) && l[i].Path < r[j].Path):
			key, before = l[i].Path, l[i].Kind
			i++
		case i == len(l) || r[j].Path < l[i].Path:
			key, after = r[j].Path, r[j].Kind
			j++
		default:
			key, before, after = l[i].Path, l[i].Kind, r[j].Kind
			i++
			j++
		}
		if err := w.walk(ctx, path.Join(name, key), before, after, depth, walkDepth+1); err != nil {
			return err
		}
	}
	return nil
}
