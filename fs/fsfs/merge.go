package fsfs

import (
	"context"
	"fmt"
	"maps"
	"path"
	"strings"

	fsapi "github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/svn"
)

func (transaction *Transaction) mergeYoungest(ctx context.Context, youngest svn.Revnum) error {
	for revision := transaction.base + 1; revision <= youngest; revision++ {
		rootValue, err := transaction.filesystem.RevisionRoot(ctx, revision)
		if err != nil {
			return err
		}
		upstream, err := rootValue.PathsChanged(ctx)
		if err != nil {
			return err
		}
		for localPath, localChange := range transaction.changes {
			for upstreamPath, upstreamChange := range upstream {
				if changesConflict(localPath, localChange, upstreamPath, upstreamChange) {
					// libsvn_fs_fs/tree.c:1716.
					return svn.NewError(svn.ErrFSConflict, fmt.Sprintf("Conflict at '%s'", conflictPath(localPath, upstreamPath)))
				}
			}
		}
	}
	rootValue, err := transaction.filesystem.RevisionRoot(ctx, youngest)
	if err != nil {
		return err
	}
	latest := rootValue.(*Root)
	merged := *transaction.root.node
	if err := mergeTxnDirectory(ctx, &merged, latest, "/"); err != nil {
		return err
	}
	transaction.root.node = &merged
	transaction.base = youngest
	return nil
}

func changesConflict(localPath string, local fsapi.PathChange, upstreamPath string, upstream fsapi.PathChange) bool {
	localPath, upstreamPath = path.Clean(localPath), path.Clean(upstreamPath)
	if localPath == upstreamPath {
		if local.Kind != fsapi.ChangeModify || upstream.Kind != fsapi.ChangeModify {
			return true
		}
		return local.TextModified && upstream.TextModified || local.PropsModified && upstream.PropsModified
	}
	if isPathAncestor(upstreamPath, localPath) {
		return upstream.Kind == fsapi.ChangeDelete || upstream.Kind == fsapi.ChangeReplace
	}
	if isPathAncestor(localPath, upstreamPath) {
		return local.Kind == fsapi.ChangeAdd || local.Kind == fsapi.ChangeDelete || local.Kind == fsapi.ChangeReplace
	}
	return false
}

func isPathAncestor(parent, child string) bool {
	return parent == "/" || strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

func conflictPath(left, right string) string {
	if len(left) <= len(right) {
		return left
	}
	return right
}

func mergeTxnDirectory(ctx context.Context, node *txnNode, latest *Root, nodePath string) error {
	latestNode, err := latest.nodeAt(ctx, nodePath)
	if err != nil {
		return err
	}
	if node.kind != latestNode.Kind {
		return fmt.Errorf("%w: node kind changed at %s", svn.ErrFSConflict, nodePath)
	}
	if node.kind != svn.NodeDir {
		if !node.newNode {
			node.base, node.baseNode, node.basePath = latest, latestNode, nodePath
		}
		return nil
	}
	if err := node.loadChildren(ctx); err != nil {
		return err
	}
	entries, err := latest.directoryEntries(ctx, latestNode)
	if err != nil {
		return err
	}
	ancestor, err := node.base.directoryEntries(ctx, node.baseNode)
	if err != nil {
		return err
	}
	// Only copy directories and dirty children touched by the merge.
	node.children = maps.Clone(node.children)
	// tree.c:merge leaves the target alone when the source ID is unchanged.
	for name := range ancestor {
		if _, exists := entries[name]; !exists {
			delete(node.children, name)
		}
	}
	for name, entry := range entries {
		if old, exists := ancestor[name]; exists && entry.id == old.id {
			continue
		}
		childPath := path.Join(nodePath, name)
		if child := node.children[name]; child != nil && child.dirty {
			copyChild := *child
			node.children[name] = &copyChild
			if err := mergeTxnDirectory(ctx, &copyChild, latest, childPath); err != nil {
				return err
			}
			continue
		}
		current, err := latest.filesystem.readNode(entry.id)
		if err != nil {
			return err
		}
		node.children[name] = newTxnNode(latest, childPath, current)
	}
	if !node.newNode {
		node.base, node.baseNode, node.basePath = latest, latestNode, nodePath
	}
	return nil
}
