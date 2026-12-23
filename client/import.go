package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

type ImportOptions struct {
	RevisionProperties svn.Props
	Depth              svn.Depth
	Force              bool
	NoIgnore           bool
	Parents            bool
	GlobalIgnores      []string
	AutoProps          map[string]svn.Props
	ConfigAutoProps    map[string]string
	NoAutoProps        bool
}

func (client *Client) Import(ctx context.Context, source, repositoryURL, destination string, options ImportOptions) (*ra.CommitInfo, error) {
	stat, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil, svn.NewError(svn.ErrIllegalTarget, fmt.Sprintf("Can't stat '%s': %v", source, err))
	}
	if err != nil {
		return nil, err
	}
	// import.c:966: read rules once at the nearest existing directory.
	var sources [][]byte
	var localIgnores []string
	if !options.NoAutoProps || !options.NoIgnore {
		session, _, err := ra.Open(ctx, repositoryURL, client.Callbacks)
		if err != nil {
			return nil, err
		}
		defer session.Close()
		rev, err := session.LatestRevision(ctx)
		if err != nil {
			return nil, err
		}
		dir := strings.Trim(destination, "/")
		if !stat.IsDir() {
			dir = path.Dir(dir)
		}
		if dir == "." {
			dir = ""
		}
		requested := dir
		for dir != "." && dir != "" {
			kind, err := session.CheckPath(ctx, dir, rev)
			if err != nil {
				return nil, err
			}
			if kind == svn.NodeDir {
				break
			}
			parent := path.Dir(dir)
			if parent == dir {
				return nil, svn.ErrRAIllegalURL
			}
			dir = parent
		}
		if dir == "." {
			dir = ""
		}
		ancestors, err := session.GetInheritedProps(ctx, dir, rev)
		if err != nil {
			return nil, err
		}
		_, _, p, err := session.GetDir(ctx, dir, rev, 0)
		if err != nil {
			return nil, err
		}
		if dir == requested {
			localIgnores = strings.Fields(string(p[props.Ignore]))
		}
		options.GlobalIgnores = append([]string(nil), options.GlobalIgnores...)
		for _, item := range append(ancestors, ra.InheritedProps{Props: p}) {
			sources = append(sources, item.Props[props.AutoProps])
			options.GlobalIgnores = append(options.GlobalIgnores, strings.Fields(string(item.Props[props.GlobalIgnores]))...)
		}
	}
	actions := make([]Action, 0)
	seenDirectories := make(map[string]bool)
	addDirectory := func(name string) {
		name = strings.TrimPrefix(path.Clean("/"+name), "/")
		if name != "" && name != "." && !seenDirectories[name] {
			actions = append(actions, Action{Kind: ActionMkdir, Path: name, AllowExisting: true})
			seenDirectories[name] = true
		}
	}
	if options.Parents {
		parentDestination := destination
		if !stat.IsDir() {
			parentDestination = path.Dir(destination)
		}
		parts := strings.Split(strings.Trim(parentDestination, "/"), "/")
		for index := range parts {
			addDirectory(strings.Join(parts[:index+1], "/"))
		}
	} else if stat.IsDir() {
		addDirectory(destination)
	}
	err = filepath.WalkDir(source, func(filename string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		relative, err := filepath.Rel(source, filename)
		if err != nil || relative == "." {
			return err
		}
		if entry.Name() == ".svn" && entry.IsDir() {
			return filepath.SkipDir
		}
		if !options.NoIgnore && (importIgnored(entry.Name(), options.GlobalIgnores) || filepath.Dir(relative) == "." && importIgnored(entry.Name(), localIgnores)) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		level := strings.Count(filepath.ToSlash(relative), "/") + 1
		if options.Depth == svn.DepthEmpty || options.Depth == svn.DepthFiles && (entry.IsDir() || level > 1) || options.Depth == svn.DepthImmediates && level > 1 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := path.Join(destination, filepath.ToSlash(relative))
		if entry.IsDir() {
			addDirectory(name)
			return nil
		}
		fileActions, err := importFileActions(filename, name, entry.Name(), options, sources)
		if err != nil {
			return err
		}
		actions = append(actions, fileActions...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !stat.IsDir() {
		name := filepath.Base(source)
		if !options.NoIgnore && (importIgnored(name, options.GlobalIgnores) || importIgnored(name, localIgnores)) {
			return &ra.CommitInfo{Revision: svn.InvalidRevnum}, nil
		}
		fileActions, err := importFileActions(source, destination, name, options, sources)
		if err != nil {
			return nil, err
		}
		actions = append(actions, fileActions...)
	}
	if len(actions) == 0 {
		return &ra.CommitInfo{Revision: svn.InvalidRevnum}, nil
	}
	return client.Mucc(ctx, repositoryURL, actions, MuccOptions{RevisionProperties: options.RevisionProperties, BaseRevision: svn.InvalidRevnum})
}

func importFileActions(filename, destination, basename string, options ImportOptions, sources [][]byte) ([]Action, error) {
	info, err := os.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink == 0 && !info.Mode().IsRegular() {
		if options.Force {
			return nil, nil
		}
		return nil, svn.NewError(svn.ErrNodeUnexpectedKind, fmt.Sprintf("unsupported filesystem node %s", filename))
	}
	properties := make(svn.Props)
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(filename)
		if err != nil {
			return nil, err
		}
		properties[props.Special] = []byte("*")
		content := props.EncodeSpecial(target)
		return buildImportActions(destination, properties, Action{Kind: ActionPut, Path: destination, Content: content, RequireNew: true}), nil
	}
	sample, err := readImportSample(filename)
	if err != nil {
		return nil, err
	}
	const importOwnerExecBit os.FileMode = 0o100
	if info.Mode()&importOwnerExecBit != 0 {
		properties[props.Executable] = []byte{}
	}
	if detected := props.DetectMIMEType("", sample); props.IsBinaryMIMEType(detected) {
		properties[props.MIMEType] = []byte(detected)
	}
	if !options.NoAutoProps {
		if err := wc.ApplyAutoProps(basename, properties, options.ConfigAutoProps, sources); err != nil {
			return nil, err
		}
		for pattern, values := range options.AutoProps {
			if matched, _ := path.Match(pattern, basename); matched {
				for propertyName, value := range values {
					properties[propertyName] = append([]byte(nil), value...)
				}
			}
		}
	}
	style := string(properties[props.EOLStyle])
	if style == "native" {
		style = "LF"
	}
	keywordSpec := string(properties[props.Keywords])
	if style != "" {
		// Validate inconsistent EOLs up front before opening a repository commit editor.
		if err := validateImportEOL(filename, basename, style, keywordSpec); err != nil {
			return nil, err
		}
	}
	openFn := func() (io.ReadCloser, error) {
		return openImportStream(filename, basename, style, keywordSpec)
	}
	return buildImportActions(destination, properties, Action{Kind: ActionPut, Path: destination, OpenContent: openFn, RequireNew: true}), nil
}

func buildImportActions(destination string, properties svn.Props, put Action) []Action {
	actions := make([]Action, 0, 1+len(properties))
	actions = append(actions, put)
	for propertyName, value := range properties {
		actions = append(actions, Action{Kind: ActionSetProperty, Path: destination, PropertyName: propertyName, PropertyValue: value})
	}
	return actions
}

func readImportSample(filename string) ([]byte, error) {
	const binarySniffBytes = 8192
	f, err := os.Open(filename) //nolint:gosec // user-selected import source file
	if err != nil {
		return nil, fmt.Errorf("open import sample %s: %w", filename, err)
	}
	defer func() { _ = f.Close() }()
	var buf [binarySniffBytes]byte
	n, readErr := io.ReadFull(f, buf[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read import sample %s: %w", filename, readErr)
	}
	return append([]byte(nil), buf[:n]...), nil
}

func validateImportEOL(filename, basename, style, keywordSpec string) error {
	f, err := os.Open(filename) //nolint:gosec // user-selected import source file
	if err != nil {
		return fmt.Errorf("open import file %s: %w", filename, err)
	}
	defer func() { _ = f.Close() }()
	keywords := props.ParseKeywords(keywordSpec, props.KeywordContext{Basename: basename})
	if err := props.DetranslateFile(f, io.Discard, style, keywords, true); err != nil {
		return fmt.Errorf("detranslate import file %s: %w", filename, err)
	}
	return nil
}

func openImportStream(filename, basename, style, keywordSpec string) (io.ReadCloser, error) {
	f, err := os.Open(filename) //nolint:gosec // user-selected import source file
	if err != nil {
		return nil, fmt.Errorf("open import stream %s: %w", filename, err)
	}
	if style == "" && keywordSpec == "" {
		return f, nil
	}
	pr, pw := io.Pipe()
	go func() {
		var detranslateErr error
		defer func() {
			_ = f.Close()
			if recover() != nil {
				detranslateErr = errors.New("client: import detranslate panic")
			}
			_ = pw.CloseWithError(detranslateErr)
		}()
		keywords := props.ParseKeywords(keywordSpec, props.KeywordContext{Basename: basename})
		detranslateErr = props.DetranslateFile(f, pw, style, keywords, true)
	}()
	return pr, nil
}

func importIgnored(name string, patterns []string) bool {
	for _, pattern := range patterns {
		if matched, _ := path.Match(pattern, name); matched {
			return true
		}
	}
	return false
}
