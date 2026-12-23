package client

import (
	"bytes"
	"context"
	"errors"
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
	var entries []svn.Dirent
	var err error
	if !t.working {
		var p svn.Props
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
	info, err := t.workingCopy.Info(ctx, n.displayPath)
	if err != nil {
		return n, nil, err
	}
	n.properties, n.repositoryPath = info.WorkingProperties, info.RepositoryPath
	n.copied, n.copyFromPath = info.Copied, info.CopyFromPath
	if kind == svn.NodeFile {
		if text {
			n.content, err = canonicalDiffWorking(info)
		}
		return n, nil, err
	}
	if depth == svn.DepthEmpty {
		return n, nil, nil
	}
	children, err := os.ReadDir(n.displayPath)
	if err != nil {
		return n, nil, err
	}
	entries = make([]svn.Dirent, 0, len(children))
	for _, child := range children {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return n, nil, ctxErr
		}
		if child.Name() == ".svn" {
			continue
		}
		item, err := t.workingCopy.Info(ctx, filepath.Join(n.displayPath, child.Name()))
		if errors.Is(err, svn.ErrWCPathNotFound) {
			continue
		}
		if err != nil {
			return n, nil, err
		}
		if item.Presence == wc.PresenceNormal && (item.Kind == svn.NodeDir) == child.IsDir() {
			entries = append(entries, svn.Dirent{Path: child.Name(), Kind: item.Kind})
		}
	}
	return n, entries, nil
}

// Keep directory listings on the open stack. Add parents before children,
// delete them afterwards, and split replacements into delete then add.
func walkDiff(ctx context.Context, left, right diffTree, depth svn.Depth, text bool, visit func(string, diffNode, diffNode) error) error {
	if depth == svn.DepthUnknown {
		depth = svn.DepthInfinity
	}
	a, err := left.rootKind(ctx)
	if err != nil {
		return err
	}
	b, err := right.rootKind(ctx)
	if err != nil {
		return err
	}
	var walk func(string, svn.NodeKind, svn.NodeKind, svn.Depth) error
	walk = func(name string, a, b svn.NodeKind, d svn.Depth) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if a != b && a != svn.NodeNone && b != svn.NodeNone {
			if err := walk(name, a, svn.NodeNone, d); err != nil {
				return err
			}
			return walk(name, svn.NodeNone, b, d)
		}
		old, l, err := left.read(ctx, name, a, text, d)
		if err != nil {
			return err
		}
		next, r, err := right.read(ctx, name, b, text, d)
		if err != nil {
			return err
		}
		if b != svn.NodeNone {
			if err := visit(name, old, next); err != nil {
				return err
			}
		}
		if d != svn.DepthEmpty && (a == svn.NodeDir || b == svn.NodeDir) {
			if d == svn.DepthFiles {
				notFile := func(entry svn.Dirent) bool { return entry.Kind != svn.NodeFile }
				l = slices.DeleteFunc(l, notFile)
				r = slices.DeleteFunc(r, notFile)
			}
			for _, entries := range [][]svn.Dirent{l, r} {
				slices.SortFunc(entries, func(a, b svn.Dirent) int { return strings.Compare(a.Path, b.Path) })
			}
			sub := svn.DepthEmpty
			if d == svn.DepthInfinity {
				sub = d
			}
			for len(l)+len(r) > 0 {
				var key string
				if len(r) == 0 || len(l) > 0 && l[0].Path < r[0].Path {
					key = l[0].Path
				} else {
					key = r[0].Path
				}
				if !filepath.IsLocal(key) || key == "." || strings.ContainsAny(key, "/\\") || strings.EqualFold(key, ".svn") {
					return svn.ErrBadFilename
				}
				var before, after svn.NodeKind
				if len(l) > 0 && l[0].Path == key {
					before, l = l[0].Kind, l[1:]
				}
				if len(r) > 0 && r[0].Path == key {
					after, r = r[0].Kind, r[1:]
				}
				if err := walk(path.Join(name, key), before, after, sub); err != nil {
					return err
				}
			}
		}
		if b == svn.NodeNone {
			return visit(name, old, next)
		}
		return ctx.Err()
	}
	return walk(".", a, b, depth)
}
