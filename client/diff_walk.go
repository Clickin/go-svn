package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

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
	if t.working {
		return svn.InvalidRevnum
	}
	return t.revision
}

func (t diffTree) rootKind(ctx context.Context) (svn.NodeKind, error) {
	if t.resolvedTarget == nil {
		return svn.NodeNone, nil
	}
	if t.working {
		return t.workingInfo.Kind, nil
	}
	kind, err := t.session.CheckPath(ctx, t.path, t.revision)
	if err == nil && kind == svn.NodeNone {
		err = svn.ErrFSNotFound
	}
	return kind, err
}

func (t diffTree) read(ctx context.Context, name string, kind svn.NodeKind, text bool, depth svn.Depth) (diffNode, []svn.Dirent, error) {
	n := diffNode{kind: kind}
	if kind == svn.NodeNone {
		return n, nil, nil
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
		n.displayPath = path.Base(t.url)
		n.repositoryPath = n.displayPath
	}
	if t.working {
		return t.readWorking(ctx, n, text, depth)
	}
	var entries []svn.Dirent
	var p svn.Props
	var err error
	if kind == svn.NodeDir {
		entries, _, p, err = t.session.GetDir(ctx, rel, t.revision, svn.DirentKind)
	} else {
		var buf bytes.Buffer
		var dst io.Writer
		if text {
			dst = diffWriter{ctx, &buf}
		}
		_, p, err = t.session.GetFile(ctx, rel, t.revision, dst, true)
		n.content = buf.Bytes()
	}
	n.properties = regularProps(p)
	return n, entries, err
}

func (t diffTree) readWorking(ctx context.Context, n diffNode, text bool, depth svn.Depth) (diffNode, []svn.Dirent, error) {
	info, ok := t.infos[n.displayPath]
	if !ok {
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
			n.content, err = canonicalDiffWorking(info)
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
		if ok && item.Presence == wc.PresenceNormal && (item.Kind == svn.NodeDir) == child.IsDir() {
			entries = append(entries, svn.Dirent{Path: child.Name(), Kind: item.Kind})
		}
	}
	return entries, nil
}

type diffWalker struct {
	left, right diffTree
	text        bool
	visit       func(string, diffNode, diffNode) error
}

// Keep directory listings on the open stack. Add parents before children,
// delete them afterwards, and split replacements into delete then add.
func walkDiff(ctx context.Context, left, right diffTree, depth svn.Depth, text bool, visit func(string, diffNode, diffNode) error) error {
	if depth == svn.DepthUnknown {
		depth = svn.DepthInfinity
	}
	if err := left.preloadWorking(ctx, depth); err != nil {
		return err
	}
	if err := right.preloadWorking(ctx, depth); err != nil {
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
	w := &diffWalker{left: left, right: right, text: text, visit: visit}
	return w.walk(ctx, ".", a, b, depth)
}

func (w *diffWalker) walk(ctx context.Context, name string, a, b svn.NodeKind, depth svn.Depth) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a != b && a != svn.NodeNone && b != svn.NodeNone {
		if err := w.walk(ctx, name, a, svn.NodeNone, depth); err != nil {
			return err
		}
		return w.walk(ctx, name, svn.NodeNone, b, depth)
	}
	old, l, err := w.left.read(ctx, name, a, w.text, depth)
	if err != nil {
		return err
	}
	next, r, err := w.right.read(ctx, name, b, w.text, depth)
	if err != nil {
		return err
	}
	if b != svn.NodeNone {
		if err := w.visit(name, old, next); err != nil {
			return err
		}
	}
	if depth != svn.DepthEmpty {
		if err := w.children(ctx, name, l, r, depth); err != nil {
			return err
		}
	}
	if b == svn.NodeNone {
		return w.visit(name, old, next)
	}
	return ctx.Err()
}

func (w *diffWalker) children(ctx context.Context, name string, l, r []svn.Dirent, depth svn.Depth) error {
	for _, entries := range []*[]svn.Dirent{&l, &r} {
		if depth == svn.DepthFiles {
			*entries = slices.DeleteFunc(*entries, func(entry svn.Dirent) bool { return entry.Kind != svn.NodeFile })
		}
		slices.SortFunc(*entries, func(a, b svn.Dirent) int { return strings.Compare(a.Path, b.Path) })
	}
	if depth != svn.DepthInfinity {
		depth = svn.DepthEmpty
	}
	for len(l)+len(r) > 0 {
		var key string
		if len(r) == 0 || len(l) > 0 && l[0].Path < r[0].Path {
			key = l[0].Path
		} else {
			key = r[0].Path
		}
		if !safeEntryName(key) {
			return svn.ErrBadFilename
		}
		before, after := takeEntry(&l, key), takeEntry(&r, key)
		if err := w.walk(ctx, path.Join(name, key), before, after, depth); err != nil {
			return err
		}
	}
	return nil
}

// takeEntry removes the first entry if it is called name and returns its kind.
func takeEntry(entries *[]svn.Dirent, name string) svn.NodeKind {
	if len(*entries) == 0 || (*entries)[0].Path != name {
		return svn.NodeNone
	}
	kind := (*entries)[0].Kind
	*entries = (*entries)[1:]
	return kind
}
