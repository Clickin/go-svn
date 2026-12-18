package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

func (client *Client) Commit(ctx context.Context, targetPath string, options wc.CommitOptions) (*ra.CommitInfo, error) {
	return client.CommitTargets(ctx, []string{targetPath}, options)
}

// CommitTargets commits the selected paths in one working copy as one revision.
func (client *Client) CommitTargets(ctx context.Context, targets []string, options wc.CommitOptions) (_ *ra.CommitInfo, resultErr error) {
	if len(targets) == 0 {
		return nil, svn.ErrIncorrectParams
	}
	database, session, err := client.openWorkingCopy(ctx, targets[0])
	if err != nil {
		return nil, err
	}
	defer database.Close()
	defer session.Close()
	// commit.c: acquire the WC write lock before harvesting any changes.
	anchor := database.RootPath()
	if len(targets) == 1 {
		info, err := database.InfoIncludingConflicts(ctx, targets[0])
		if err == nil {
			anchor = info.Path
			if info.Kind != svn.NodeDir || info.Schedule != wc.ScheduleNormal {
				anchor = filepath.Dir(anchor)
			}
		}
	}
	lock, err := database.AcquireLock(ctx, anchor, -1)
	if errors.Is(err, svn.ErrWCLocked) {
		return nil, svn.Wrap(svn.ErrWCLocked, fmt.Sprintf("Working copy '%s' locked", anchor), err)
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := lock.Release(context.WithoutCancel(ctx)); err != nil && resultErr == nil {
			resultErr = err
		}
	}()
	var externalCommit *ra.CommitInfo
	if options.IncludeExternals && options.Depth != svn.DepthEmpty && options.Depth != svn.DepthFiles {
		externals, err := database.Externals(ctx)
		if err != nil {
			return nil, err
		}
		externalOptions := options
		externalOptions.IncludeExternals = false
		if options.Depth == svn.DepthImmediates {
			externalOptions.Depth = svn.DepthEmpty
		}
		for _, external := range externals {
			if external.Kind != svn.NodeDir || external.Peg.Kind != svn.RevisionUnspecified || external.Operative.Kind != svn.RevisionUnspecified {
				continue
			}
			externalPath, err := database.ExternalPath(external.LocalPath)
			if err != nil {
				return nil, err
			}
			selected := false
			for _, target := range targets {
				absolute, err := filepath.Abs(target)
				if err != nil {
					return nil, err
				}
				rel, err := filepath.Rel(absolute, externalPath)
				if err == nil && filepath.IsLocal(rel) && rel != "." && (options.Depth != svn.DepthImmediates || filepath.Dir(rel) == ".") {
					selected = true
					break
				}
			}
			if !selected {
				continue
			}
			if _, err := os.Stat(filepath.Join(externalPath, ".svn", "wc.db")); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			info, err := client.WorkingInfo(ctx, externalPath)
			if err != nil {
				return nil, err
			}
			if info.RepositoryUUID != database.RepositoryUUID() || info.WorkingCopyRoot != externalPath {
				continue
			}
			committed, err := client.Commit(ctx, externalPath, externalOptions)
			if errors.Is(err, svn.ErrClientNoVersionedParent) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if committed != nil {
				externalCommit = committed
			}
		}
	}
	options.Notify = client.combineNotify(options.Notify)
	committed, err := database.CommitTargets(ctx, session, targets, options)
	if err != nil && externalCommit != nil && errors.Is(err, svn.ErrClientNoVersionedParent) {
		return externalCommit, nil
	}
	return committed, err
}
