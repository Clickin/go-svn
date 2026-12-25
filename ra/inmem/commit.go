package inmem

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

type commitEditor struct {
	session      *Session
	root         *Node
	props        svn.Props
	lockTokens   map[string]string
	keepLocks    bool
	callback     func(*ra.CommitInfo) error
	baseYoungest svn.Revnum
	changes      []svn.ChangedPath
	done         bool
}

type commitDir struct {
	editor *commitEditor
	node   *Node
	path   string
}

type commitFile struct {
	editor *commitEditor
	node   *Node
	path   string
	base   []byte
	target bytes.Buffer
	delta  bool
}

type commitWindows struct {
	file    *commitFile
	scratch []byte
	closed  bool
}

func (session *Session) newCommitEditor(props svn.Props, lockTokens map[string]string, keepLocks bool, callback func(*ra.CommitInfo) error) (delta.Editor, error) {
	session.repository.mu.RLock()
	defer session.repository.mu.RUnlock()
	youngest := svn.Revnum(len(session.repository.revisions) - 1)
	root := cloneNode(session.repository.revisions[youngest].Root)
	tokens := make(map[string]string, len(lockTokens))
	base := session.basePath()
	for name, token := range lockTokens {
		tokens["/"+join(base, name)] = token
	}
	return &commitEditor{session: session, root: root, props: props.Clone(), lockTokens: tokens, keepLocks: keepLocks, callback: callback, baseYoungest: youngest}, nil
}

func (*commitEditor) SetTargetRevision(context.Context, svn.Revnum) error { return nil }

func (editor *commitEditor) OpenRoot(_ context.Context, revision svn.Revnum) (delta.DirEditor, error) {
	if editor.done || !revision.IsValid() || revision > editor.baseYoungest {
		return nil, svn.NewError(svn.ErrIncorrectParams, "invalid commit root revision")
	}
	root := findNode(editor.root, editor.session.basePath())
	if root == nil || root.Kind != svn.NodeDir {
		return nil, svn.NewError(svn.ErrFSNotFound, "session root")
	}
	return &commitDir{editor: editor, node: root}, nil
}

func (editor *commitEditor) CloseEdit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if editor.done {
		return svn.NewError(svn.ErrIncorrectParams, "commit editor complete")
	}
	editor.done = true
	repository := editor.session.repository
	changed := changedPathSet(editor.changes)
	deletedDirs := deletedDirPaths(editor.changes)
	repository.mu.Lock()
	if svn.Revnum(len(repository.revisions)-1) != editor.baseYoungest {
		repository.mu.Unlock()
		return svn.NewError(svn.ErrFSOutOfDate, "repository changed during commit")
	}
	if err := editor.checkCommitLocksLocked(repository.locks, changed, deletedDirs); err != nil {
		repository.mu.Unlock()
		return err
	}
	now := time.Now().UTC()
	revProps := editor.props.Clone()
	if revProps == nil {
		revProps = make(svn.Props)
	}
	revProps[props.Date] = []byte(svn.FormatDate(now))
	revision := svn.Revnum(len(repository.revisions))
	stampMetadata(editor.root, revision, now, string(revProps[props.Author]))
	repository.revisions = append(repository.revisions, Revision{Root: editor.root, Props: revProps, Time: now, Changes: slices.Clone(editor.changes)})
	if !editor.keepLocks {
		for lockPath := range repository.locks {
			if _, ok := changed[lockPath]; (ok || underAnyDir(lockPath, deletedDirs)) && editor.lockTokens[lockPath] != "" {
				delete(repository.locks, lockPath)
			}
		}
	}
	repository.mu.Unlock()
	if editor.callback != nil {
		return editor.callback(&ra.CommitInfo{Revision: revision, Date: now, Author: string(revProps[props.Author]), ReposRoot: repository.rootURL})
	}
	return nil
}

func (editor *commitEditor) checkCommitLocksLocked(locks map[string]*svn.Lock, changed map[string]struct{}, deletedDirs []string) error {
	for lockPath, lock := range locks {
		if lock == nil {
			continue
		}
		_, direct := changed[lockPath]
		if !direct && !underAnyDir(lockPath, deletedDirs) {
			continue
		}
		if editor.lockTokens[lockPath] != lock.Token {
			return svn.NewError(svn.ErrFSBadLockToken, lockPath)
		}
	}
	return nil
}

func deletedDirPaths(changes []svn.ChangedPath) []string {
	var dirs []string
	for _, c := range changes {
		if c.Action == svn.LogDeleted && c.NodeKind == svn.NodeDir {
			dirs = append(dirs, c.Path)
		}
	}
	return dirs
}

func underAnyDir(lockPath string, dirs []string) bool {
	for _, dir := range dirs {
		if _, ok := svnpath.FspathIsChild(dir, lockPath); ok {
			return true
		}
	}
	return false
}

func (editor *commitEditor) AbortEdit(context.Context) error { editor.done = true; return nil }

func commitEntryBase(name string) (string, error) {
	if name == "" || strings.Contains("/"+name+"/", "/../") {
		return "", svn.NewError(svn.ErrIncorrectParams, fmt.Sprintf("invalid editor path %q", name))
	}
	base := path.Base(clean(name))
	if base == "" || base == "." || base == "/" || base == ".." {
		return "", svn.NewError(svn.ErrIncorrectParams, fmt.Sprintf("invalid editor path %q", name))
	}
	return base, nil
}

func (directory *commitDir) DeleteEntry(_ context.Context, name string, revision svn.Revnum) error {
	base, err := commitEntryBase(name)
	if err != nil {
		return err
	}
	node := directory.node.Children[base]
	if node == nil {
		return svn.NewError(svn.ErrFSNotFound, name)
	}
	if revision.IsValid() && node.CreatedRev > revision {
		return svn.NewError(svn.ErrFSOutOfDate, name)
	}
	delete(directory.node.Children, base)
	directory.editor.touch(directory.node)
	directory.editor.change(name, svn.LogDeleted, node.Kind, nil)
	return nil
}

func (directory *commitDir) AddDirectory(_ context.Context, name string, source *delta.CopySource) (delta.DirEditor, error) {
	base, err := commitEntryBase(name)
	if err != nil {
		return nil, err
	}
	if directory.node.Children[base] != nil {
		return nil, svn.NewError(svn.ErrFSAlreadyExists, name)
	}
	node, err := directory.editor.copyNode(source, svn.NodeDir)
	if err != nil {
		return nil, err
	}
	if directory.node.Children == nil {
		directory.node.Children = make(map[string]*Node)
	}
	directory.node.Children[base] = node
	directory.editor.touch(directory.node)
	directory.editor.change(name, svn.LogAdded, svn.NodeDir, source)
	return &commitDir{editor: directory.editor, node: node, path: name}, nil
}

func (directory *commitDir) OpenDirectory(_ context.Context, name string, revision svn.Revnum) (delta.DirEditor, error) {
	base, err := commitEntryBase(name)
	if err != nil {
		return nil, err
	}
	node := directory.node.Children[base]
	if node == nil || node.Kind != svn.NodeDir {
		return nil, svn.NewError(svn.ErrFSNotFound, name)
	}
	if revision.IsValid() && node.CreatedRev > revision {
		return nil, svn.NewError(svn.ErrFSOutOfDate, name)
	}
	return &commitDir{editor: directory.editor, node: node, path: name}, nil
}

func (directory *commitDir) ChangeProp(_ context.Context, name string, value []byte) error {
	changeNodeProp(directory.node, name, value)
	directory.editor.touch(directory.node)
	directory.editor.change(directory.path, svn.LogModified, svn.NodeDir, nil)
	return nil
}

func (*commitDir) AbsentDirectory(context.Context, string) error { return nil }

func (directory *commitDir) AddFile(_ context.Context, name string, source *delta.CopySource) (delta.FileEditor, error) {
	base, err := commitEntryBase(name)
	if err != nil {
		return nil, err
	}
	if directory.node.Children[base] != nil {
		return nil, svn.NewError(svn.ErrFSAlreadyExists, name)
	}
	node, err := directory.editor.copyNode(source, svn.NodeFile)
	if err != nil {
		return nil, err
	}
	if directory.node.Children == nil {
		directory.node.Children = make(map[string]*Node)
	}
	directory.node.Children[base] = node
	directory.editor.touch(directory.node)
	directory.editor.change(name, svn.LogAdded, svn.NodeFile, source)
	return &commitFile{editor: directory.editor, node: node, path: name, base: bytes.Clone(node.Content)}, nil
}

func (directory *commitDir) OpenFile(_ context.Context, name string, revision svn.Revnum) (delta.FileEditor, error) {
	base, err := commitEntryBase(name)
	if err != nil {
		return nil, err
	}
	node := directory.node.Children[base]
	if node == nil || node.Kind != svn.NodeFile {
		return nil, svn.NewError(svn.ErrFSNotFound, name)
	}
	if revision.IsValid() && node.CreatedRev > revision {
		return nil, svn.NewError(svn.ErrFSOutOfDate, name)
	}
	return &commitFile{editor: directory.editor, node: node, path: name, base: bytes.Clone(node.Content)}, nil
}

func (*commitDir) AbsentFile(context.Context, string) error { return nil }
func (*commitDir) Close(context.Context) error              { return nil }

func (file *commitFile) ApplyTextDelta(_ context.Context, checksum *svn.Checksum) (delta.WindowHandler, error) {
	if checksum != nil && !svn.Sum(checksum.Kind, file.base).Equal(*checksum) {
		return nil, svn.NewError(svn.ErrChecksumMismatch, "base checksum")
	}
	file.delta = true
	file.target.Reset()
	return &commitWindows{file: file}, nil
}

func (file *commitFile) ChangeProp(_ context.Context, name string, value []byte) error {
	changeNodeProp(file.node, name, value)
	file.editor.touch(file.node)
	file.editor.change(file.path, svn.LogModified, svn.NodeFile, nil)
	return nil
}

func (file *commitFile) Close(_ context.Context, checksum *svn.Checksum) error {
	candidate := file.node.Content
	if file.delta {
		candidate = file.target.Bytes()
	}
	if checksum != nil && !svn.Sum(checksum.Kind, candidate).Equal(*checksum) {
		return svn.NewError(svn.ErrChecksumMismatch, "result checksum")
	}
	if file.delta {
		file.node.Content = bytes.Clone(candidate)
		file.editor.touch(file.node)
		file.editor.change(file.path, svn.LogModified, svn.NodeFile, nil)
	}
	return nil
}

var (
	errTextDeltaClosed        = errors.New("text delta is closed")
	errTextDeltaAlreadyClosed = errors.New("text delta is already closed")
)

func (windows *commitWindows) Window(window *delta.Window) error {
	if windows.closed {
		return errTextDeltaClosed
	}
	if window == nil {
		return windows.Close()
	}
	if window.SourceLength < 0 || window.SourceLength > len(windows.file.base) || window.SourceOffset < 0 || window.SourceOffset > int64(len(windows.file.base)-window.SourceLength) {
		return svn.NewError(svn.ErrSvndiffInvalidOps, "source view")
	}
	start := int(window.SourceOffset)
	content, err := delta.ApplyWindowInto(windows.scratch[:0], windows.file.base[start:start+window.SourceLength], *window)
	if err != nil {
		return err
	}
	windows.scratch = content
	windows.file.target.Write(content) // bytes.Buffer.Write always returns a nil error.
	return nil
}

func (windows *commitWindows) Close() error {
	if windows.closed {
		return errTextDeltaAlreadyClosed
	}
	windows.closed = true
	return nil
}

func (editor *commitEditor) copyNode(source *delta.CopySource, kind svn.NodeKind) (*Node, error) {
	if source == nil {
		if kind == svn.NodeDir {
			return Directory(), nil
		}
		return File(nil), nil
	}
	name := source.Path
	if relative, ok := relativeURL(editor.session.repository.rootURL, name); ok {
		// libsvn_repos/commit.c: add_file_or_directory decodes URLs, not raw paths.
		var err error
		name, err = svnpath.URIDecode(relative)
		if err != nil {
			return nil, svn.ErrRAIllegalURL
		}
	}
	revision, _, err := editor.session.revision(source.Rev)
	if err != nil {
		return nil, err
	}
	node := cloneNode(findNode(revision.Root, clean(name)))
	if node == nil || node.Kind != kind {
		return nil, svn.NewError(svn.ErrFSNotFound, "copy source "+source.Path)
	}
	editor.touch(node)
	return node, nil
}

func (editor *commitEditor) change(name string, action svn.LogChangeAction, kind svn.NodeKind, source *delta.CopySource) {
	changed := svn.ChangedPath{Path: "/" + join(editor.session.basePath(), name), Action: action, NodeKind: kind, CopyfromRev: svn.InvalidRevnum}
	if source != nil {
		changed.CopyfromPath = source.Path
		changed.CopyfromRev = source.Rev
	}
	for index := range editor.changes {
		if editor.changes[index].Path == changed.Path {
			if editor.changes[index].Action == svn.LogDeleted && action == svn.LogAdded {
				changed.Action = svn.LogReplaced
			} else if action == svn.LogModified && (editor.changes[index].Action == svn.LogAdded || editor.changes[index].Action == svn.LogReplaced) {
				return
			}
			editor.changes[index] = changed
			return
		}
	}
	editor.changes = append(editor.changes, changed)
}

func (*commitEditor) touch(node *Node) {
	node.CreatedRev = svn.InvalidRevnum
	node.Time = time.Time{}
	node.Author = ""
}

func changedPathSet(changes []svn.ChangedPath) map[string]struct{} {
	result := make(map[string]struct{}, len(changes))
	for _, change := range changes {
		result[change.Path] = struct{}{}
	}
	return result
}

func changeNodeProp(node *Node, name string, value []byte) {
	if value == nil {
		delete(node.Props, name)
		return
	}
	if node.Props == nil {
		node.Props = make(svn.Props)
	}
	node.Props[name] = bytes.Clone(value)
}
