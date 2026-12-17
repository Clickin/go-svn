package client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	internaldiff "github.com/otuschhoff/go-svn/internal/diff"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

type DiffTarget struct {
	Target   string
	Revision svn.Revision
}

type DiffOptions struct {
	Depth             svn.Depth
	IgnoreAllSpace    bool
	IgnoreSpaceChange bool
	IgnoreEOL         bool
	ContextLines      int
	ContextSet        bool
	IgnoreProperties  bool
	PropertiesOnly    bool
	NoDiffAdded       bool
	NoDiffDeleted     bool
	Git               bool
	PatchCompatible   bool
	ShowCopiesAsAdds  bool
	workingCopy       bool
}

type DiffSummary struct {
	Path              string
	Kind              svn.NodeKind
	NodeStatus        byte
	TextModified      bool
	PropertiesChanged bool
}

type diffNode struct {
	kind           svn.NodeKind
	content        []byte
	properties     svn.Props
	displayPath    string
	labelSuffix    string
	incomingText   bool
	repositoryPath string
	copied         bool
	copyFromPath   string
}

// Diff writes incrementally. On error the caller must discard any partial output.
func (client *Client) Diff(ctx context.Context, left, right DiffTarget, output io.Writer, options DiffOptions) error {
	if output == nil {
		return fmt.Errorf("%w: nil diff output", svn.ErrIncorrectParams)
	}
	return client.runDiff(ctx, left, right, output, options, nil)
}

func applyWorkingCopyCopyBases(left, right map[string]diffNode) {
	for name, destination := range right {
		if !destination.copied || destination.copyFromPath == "" {
			continue
		}
		for _, source := range left {
			if strings.Trim(source.repositoryPath, "/") != strings.Trim(destination.copyFromPath, "/") {
				continue
			}
			source.displayPath = destination.displayPath
			source.repositoryPath = destination.repositoryPath
			source.copied = true
			source.copyFromPath = destination.copyFromPath
			left[name] = source
			break
		}
	}
}

// DiffSummarize stops on callback error. Earlier callbacks are not rolled back.
func (client *Client) DiffSummarize(ctx context.Context, left, right DiffTarget, options DiffOptions, callback func(DiffSummary) error) error {
	if callback == nil {
		return fmt.Errorf("%w: nil diff summary callback", svn.ErrIncorrectParams)
	}
	return client.runDiff(ctx, left, right, io.Discard, options, callback)
}

func (client *Client) runDiff(ctx context.Context, left, right DiffTarget, out io.Writer, o DiffOptions, summary func(DiffSummary) error) error {
	a, err := client.resolveTarget(ctx, left.Target, InfoOptions{Revision: left.Revision})
	if err != nil {
		return err
	}
	defer a.close()
	b, err := client.resolveTarget(ctx, right.Target, InfoOptions{Revision: right.Revision})
	if err != nil {
		return err
	}
	defer b.close()
	if o.Depth == svn.DepthUnknown {
		o.Depth = svn.DepthInfinity
	}
	if a.repositoryRoot == b.repositoryRoot {
		aw, bw := isWorkingDiff(a, left), isWorkingDiff(b, right)
		switch {
		case !aw && !bw:
			return repositoryDiff(ctx, a, b, out, o, summary)
		case !aw:
			return workingDiff(ctx, a, b, false, left.Revision.Kind == svn.RevisionBase && left.Target == right.Target, out, o, summary)
		case !bw:
			return workingDiff(ctx, b, a, true, right.Revision.Kind == svn.RevisionBase && left.Target == right.Target, out, o, summary)
		}
	}
	old, r1, err := resolvedDiffSnapshot(ctx, a, left, o.Depth)
	if err != nil {
		return err
	}
	next, r2, err := resolvedDiffSnapshot(ctx, b, right, o.Depth)
	if err != nil {
		return err
	}
	if !r2.IsValid() && summary == nil {
		o.workingCopy = true
		if !o.ShowCopiesAsAdds && !o.PatchCompatible {
			applyWorkingCopyCopyBases(old, next)
		}
	}
	return emitDiff(ctx, diffWriter{ctx, out}, old, next, r1, r2, o, summary)
}
func isWorkingDiff(t *resolvedTarget, v DiffTarget) bool {
	return t.workingInfo != nil && (v.Revision.Kind == svn.RevisionUnspecified || v.Revision.Kind == svn.RevisionWorking)
}

func (client *Client) diffSnapshot(ctx context.Context, value DiffTarget, depth svn.Depth) (map[string]diffNode, svn.Revnum, error) {
	target, err := client.resolveTarget(ctx, value.Target, InfoOptions{Revision: value.Revision})
	if err != nil {
		return nil, svn.InvalidRevnum, err
	}
	defer target.close()
	return resolvedDiffSnapshot(ctx, target, value, depth)
}
func resolvedDiffSnapshot(ctx context.Context, target *resolvedTarget, value DiffTarget, depth svn.Depth) (map[string]diffNode, svn.Revnum, error) {
	if depth == svn.DepthUnknown {
		depth = svn.DepthInfinity
	}
	if isWorkingDiff(target, value) {
		nodes, err := workingDiffSnapshot(ctx, target, depth)
		return nodes, svn.InvalidRevnum, err
	}
	nodes := make(map[string]diffNode)
	kind, err := target.session.CheckPath(ctx, target.path, target.revision)
	if err != nil {
		return nil, svn.InvalidRevnum, err
	}
	if kind == svn.NodeFile {
		var content bytes.Buffer
		_, properties, err := target.session.GetFile(ctx, target.path, target.revision, &content, true)
		if err != nil {
			return nil, svn.InvalidRevnum, err
		}
		displayPath := path.Base(target.url)
		repositoryPath := path.Base(target.url)
		if target.workingInfo != nil {
			displayPath = target.workingInfo.Path
			repositoryPath = target.workingInfo.RepositoryPath
		}
		nodes[path.Base(target.url)] = diffNode{kind: kind, content: content.Bytes(), properties: regularProps(properties), displayPath: displayPath, repositoryPath: repositoryPath}
		return nodes, target.revision, nil
	}
	_, _, rootProperties, err := target.session.GetDir(ctx, target.path, target.revision, 0)
	if err != nil {
		return nil, svn.InvalidRevnum, err
	}
	displayPath := "."
	if target.workingInfo != nil {
		displayPath = target.workingInfo.Path
	}
	rootRepositoryPath := "."
	if target.workingInfo != nil {
		rootRepositoryPath = target.workingInfo.RepositoryPath
	}
	nodes["."] = diffNode{kind: svn.NodeDir, properties: regularProps(rootProperties), displayPath: displayPath, repositoryPath: rootRepositoryPath}
	// Finish the streaming List response before reusing its RA session.
	var children []string
	err = target.listChildren(ctx, nil, depth, svn.DirentKind, func(name string, entry *svn.Dirent) error {
		nodeDisplayPath := name
		if target.workingInfo != nil {
			nodeDisplayPath = filepath.Join(target.workingInfo.Path, filepath.FromSlash(name))
		}
		nodeRepositoryPath := name
		if target.workingInfo != nil {
			nodeRepositoryPath = path.Join(rootRepositoryPath, name)
		}
		node := diffNode{kind: entry.Kind, displayPath: nodeDisplayPath, repositoryPath: nodeRepositoryPath}
		nodes[name] = node
		children = append(children, name)
		return ctx.Err()
	})
	if err != nil {
		return nil, svn.InvalidRevnum, err
	}
	for _, name := range children {
		if err := ctx.Err(); err != nil {
			return nil, svn.InvalidRevnum, err
		}
		node := nodes[name]
		if node.kind == svn.NodeFile {
			var content bytes.Buffer
			_, properties, err := target.session.GetFile(ctx, path.Join(target.path, name), target.revision, &content, true)
			if err != nil {
				return nil, svn.InvalidRevnum, err
			}
			node.content, node.properties = content.Bytes(), regularProps(properties)
		} else {
			_, _, properties, err := target.session.GetDir(ctx, path.Join(target.path, name), target.revision, 0)
			if err != nil {
				return nil, svn.InvalidRevnum, err
			}
			node.properties = regularProps(properties)
		}
		nodes[name] = node
	}
	return nodes, target.revision, nil
}

func workingDiffSnapshot(ctx context.Context, target *resolvedTarget, depth svn.Depth) (map[string]diffNode, error) {
	root := target.workingInfo.Path
	rootStat, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]diffNode)
	if !rootStat.IsDir() {
		info, err := target.workingCopy.Info(ctx, root)
		if err != nil {
			return nil, err
		}
		content, err := canonicalDiffWorking(info)
		if err != nil {
			return nil, err
		}
		nodes[filepath.Base(root)] = diffNode{
			kind: svn.NodeFile, content: content, properties: info.WorkingProperties.Clone(), displayPath: root, repositoryPath: info.RepositoryPath,
			copied: info.Copied, copyFromPath: info.CopyFromPath,
		}
		return nodes, nil
	}
	rootInfo, err := target.workingCopy.Info(ctx, root)
	if err != nil {
		return nil, err
	}
	nodes["."] = diffNode{kind: svn.NodeDir, properties: rootInfo.WorkingProperties.Clone(), displayPath: root, repositoryPath: rootInfo.RepositoryPath}
	err = filepath.WalkDir(root, func(filename string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, filename)
		if err != nil || relative == "." {
			return err
		}
		if entry.IsDir() && entry.Name() == ".svn" {
			return filepath.SkipDir
		}
		name := filepath.ToSlash(relative)
		level := strings.Count(name, "/") + 1
		if depth == svn.DepthEmpty || depth == svn.DepthFiles && entry.IsDir() || depth == svn.DepthImmediates && level > 1 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := target.workingCopy.Info(ctx, filename)
		if err != nil {
			return nil
		}
		node := diffNode{
			kind: info.Kind, properties: info.WorkingProperties.Clone(), displayPath: filename, repositoryPath: info.RepositoryPath,
			copied: info.Copied, copyFromPath: info.CopyFromPath,
		}
		if info.Kind == svn.NodeFile {
			node.content, err = canonicalDiffWorking(info)
			if err != nil {
				return err
			}
		}
		nodes[name] = node
		return nil
	})
	return nodes, err
}

func canonicalDiffWorking(info *wc.Info) ([]byte, error) {
	if len(info.WorkingProperties[props.Special]) != 0 {
		target, err := os.Readlink(info.Path)
		if err != nil {
			return nil, err
		}
		return props.EncodeSpecial(target), nil
	}
	contents, err := os.Open(info.Path)
	if err != nil {
		return nil, err
	}
	defer contents.Close()
	keywords := props.ParseKeywords(string(info.WorkingProperties[props.Keywords]), props.KeywordContext{
		Author: info.ChangedAuthor, Basename: filepath.Base(info.Path), Date: info.ChangedDate, Path: info.RepositoryPath,
		Revision: info.ChangedRevision, RootURL: info.RepositoryRoot, URL: info.URL,
	})
	var canonical bytes.Buffer
	if err := props.DetranslateFile(contents, &canonical, string(info.WorkingProperties[props.EOLStyle]), keywords, false); err != nil {
		return nil, err
	}
	return canonical.Bytes(), nil
}

func emitDiff(ctx context.Context, output io.Writer, left, right map[string]diffNode, leftRevision, rightRevision svn.Revnum, options DiffOptions, summary func(DiffSummary) error) error {
	paths := make(map[string]bool)
	for name := range left {
		paths[name] = true
	}
	for name := range right {
		paths[name] = true
	}
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	sort.Slice(names, func(first, second int) bool {
		if options.workingCopy {
			return names[first] < names[second]
		}
		firstRank := diffPathRank(names[first], left, right)
		secondRank := diffPathRank(names[second], left, right)
		if firstRank != secondRank {
			return firstRank < secondRank
		}
		return names[first] < names[second]
	})
	for _, name := range names {
		if err := emitDiffNode(ctx, output, name, left[name], right[name], leftRevision, rightRevision, options, summary); err != nil {
			return err
		}
	}
	return nil
}

func emitDiffNode(ctx context.Context, output io.Writer, name string, oldNode, newNode diffNode, leftRevision, rightRevision svn.Revnum, options DiffOptions, summary func(DiffSummary) error) error {
	if options.PatchCompatible {
		options.IgnoreProperties = true
	}
	oldExists, newExists := oldNode.kind != svn.NodeNone, newNode.kind != svn.NodeNone
	diffOptions := internaldiff.Options{
		IgnoreAllSpace: options.IgnoreAllSpace, IgnoreSpaceChange: options.IgnoreSpaceChange, IgnoreEOL: options.IgnoreEOL,
		ContextLines: options.ContextLines, ContextSet: options.ContextSet,
	}
	displayName := newNode.displayPath
	if displayName == "" {
		displayName = oldNode.displayPath
	}
	if displayName == "" {
		displayName = name
	}
	status := byte('M')
	if !oldExists {
		status = 'A'
	} else if !newExists {
		status = 'D'
	}
	propertiesChanged := !equalProps(oldNode.properties, newNode.properties)
	textChanged := !bytes.Equal(oldNode.content, newNode.content) || oldExists != newExists || options.Git && (oldNode.incomingText || newNode.incomingText)
	if !textChanged && !propertiesChanged && !(options.Git && newNode.copied) {
		if options.workingCopy && newNode.copied {
			if _, err := fmt.Fprintf(output, "Index: %s\n===================================================================\n", displayName); err != nil {
				return err
			}
		}
		return nil
	}
	kind := newNode.kind
	if !newExists {
		kind = oldNode.kind
	}
	if summary != nil {
		if err := summary(DiffSummary{Path: displayName, Kind: kind, NodeStatus: status, TextModified: textChanged, PropertiesChanged: propertiesChanged}); err != nil {
			return err
		}
		return nil
	}
	wroteHeader := false
	if kind == svn.NodeFile && textChanged && (status == 'A' && options.NoDiffAdded || status == 'D' && options.NoDiffDeleted) {
		marker := "added"
		if status == 'D' {
			marker = "deleted"
		}
		if _, err := fmt.Fprintf(output, "Index: %s (%s)\n===================================================================\n", displayName, marker); err != nil {
			return err
		}
		wroteHeader = true
	}
	oldPath, newPath := displayName+oldNode.labelSuffix, displayName+newNode.labelSuffix
	propName := displayName
	if options.Git {
		propName = newNode.repositoryPath
		if propName == "" {
			propName = oldNode.repositoryPath
		}
		if propName == "" && name != "." {
			propName = name
		}
		oldPath, newPath = "a/"+propName, "b/"+propName
		if newNode.copied {
			oldPath = "a/" + strings.TrimPrefix(newNode.copyFromPath, "/")
		}
	}
	label := func(p string, r svn.Revnum, exists bool) string {
		if !exists {
			return p + "\t(nonexistent)"
		}
		if !r.IsValid() {
			return p + "\t(working copy)"
		}
		return p + "\t(revision " + revisionString(r) + ")"
	}
	oldLabel, newLabel := label(oldPath, leftRevision, oldExists), label(newPath, rightRevision, newExists)
	start := func() error {
		wroteHeader = true
		if _, err := fmt.Fprintf(output, "Index: %s\n===================================================================\n", displayName); err != nil {
			return err
		}
		if options.Git {
			if _, err := fmt.Fprintf(output, "diff --git %s %s\n", oldPath, newPath); err != nil {
				return err
			}
			if newNode.copied {
				if _, err := fmt.Fprintf(output, "copy from %s@%d\ncopy to %s\n", oldPath[2:], leftRevision, propName); err != nil {
					return err
				}
			} else if kind == svn.NodeFile && !options.PropertiesOnly && status == 'A' {
				if _, err := fmt.Fprintf(output, "new file mode %s\n", gitFileMode(newNode)); err != nil {
					return err
				}
			} else if kind == svn.NodeFile && !options.PropertiesOnly && status == 'D' {
				if _, err := fmt.Fprintf(output, "deleted file mode %s\n", gitFileMode(oldNode)); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if kind == svn.NodeFile && (textChanged || options.Git && newNode.copied) && !options.PropertiesOnly && !wroteHeader {
		oldMIME, newMIME := string(oldNode.properties[props.MIMEType]), string(newNode.properties[props.MIMEType])
		oldBinary, newBinary := props.IsBinaryMIMEType(oldMIME), props.IsBinaryMIMEType(newMIME)
		binary := oldBinary || newBinary
		if !binary {
			if err := internaldiff.WriteUnified(ctx, output, oldNode.content, newNode.content, oldLabel, newLabel, diffOptions, start); err != nil {
				return err
			}
		}
		if !wroteHeader && (binary || options.Git || !oldExists) {
			if err := start(); err != nil {
				return err
			}
		}
		if binary && options.Git {
			if err := writeBinaryPatch(ctx, output, oldNode.content, newNode.content); err != nil {
				return err
			}
		} else if binary {
			mime := newMIME
			if oldBinary && !newBinary {
				mime = oldMIME
			} else if oldBinary && oldMIME != newMIME {
				mime = fmt.Sprintf("(%s, %s)", oldMIME, newMIME)
			}
			if _, err := fmt.Fprintf(output, "Cannot display: file marked as a binary type.\nsvn:mime-type = %s\n", mime); err != nil {
				return err
			}
		}
	}
	if propertiesChanged && !options.IgnoreProperties {
		if !wroteHeader {
			if err := start(); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(output, "--- %s\n+++ %s\n", oldLabel, newLabel); err != nil {
				return err
			}
		}
		if err := emitPropertyDiff(ctx, output, propName, oldNode.properties, newNode.properties); err != nil {
			return err
		}
	}
	return nil
}

func diffPathRank(name string, left, right map[string]diffNode) int {
	_, oldExists := left[name]
	_, newExists := right[name]
	if oldExists && !newExists {
		return 0
	}
	return 1
}

func gitFileMode(node diffNode) string {
	if len(node.properties[props.Special]) != 0 {
		return "120000"
	}
	if len(node.properties[props.Executable]) != 0 {
		return "100755"
	}
	return "100644"
}

func equalProps(left, right svn.Props) bool {
	if len(left) != len(right) {
		return false
	}
	for name, value := range left {
		if other, ok := right[name]; !ok || !bytes.Equal(value, other) {
			return false
		}
	}
	return true
}

func emitPropertyDiff(ctx context.Context, output io.Writer, name string, oldProperties, newProperties svn.Props) error {
	propertyNames := make(map[string]bool)
	for propertyName := range oldProperties {
		propertyNames[propertyName] = true
	}
	for propertyName := range newProperties {
		propertyNames[propertyName] = true
	}
	names := make([]string, 0, len(propertyNames))
	for propertyName := range propertyNames {
		names = append(names, propertyName)
	}
	sort.Strings(names)
	wroteHeader := false
	for _, propertyName := range names {
		oldValue, oldExists := oldProperties[propertyName]
		newValue, newExists := newProperties[propertyName]
		if oldExists == newExists && bytes.Equal(oldValue, newValue) {
			continue
		}
		if !wroteHeader {
			if _, err := fmt.Fprintf(output, "\nProperty changes on: %s\n___________________________________________________________________\n", name); err != nil {
				return err
			}
			wroteHeader = true
		}
		action := "Modified"
		if !oldExists {
			action = "Added"
		} else if !newExists {
			action = "Deleted"
		}
		if _, err := fmt.Fprintf(output, "%s: %s\n", action, propertyName); err != nil {
			return err
		}
		if err := internaldiff.WriteProperty(ctx, output, oldValue, newValue); err != nil {
			return err
		}
	}
	return nil
}
