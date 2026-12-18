package client

import (
	"context"
	"fmt"
	"strings"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	"github.com/otuschhoff/go-svn/wc"
)

// CheckoutAt follows the source's peg revision to the requested operative revision.
func (client *Client) CheckoutAt(ctx context.Context, source, destination string, revision svn.Revision, options wc.UpdateOptions) (svn.Revnum, error) {
	url, peg, err := splitPegTarget(source)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	if peg.Kind == svn.RevisionUnspecified && (revision.Kind == svn.RevisionUnspecified || revision.Kind == svn.RevisionNumber || revision.Kind == svn.RevisionHead) {
		rev := svn.InvalidRevnum
		if revision.Kind == svn.RevisionNumber {
			rev = revision.Number
		}
		return client.Checkout(ctx, url, destination, rev, options)
	}
	if revision.Kind == svn.RevisionUnspecified {
		revision = peg
	}
	target, err := client.resolveTarget(ctx, source, InfoOptions{Revision: revision})
	if err != nil {
		return svn.InvalidRevnum, err
	}
	defer target.close()
	return client.checkout(ctx, target.session, destination, target.revision, options)
}

func (client *Client) Checkout(ctx context.Context, repositoryURL, destination string, revision svn.Revnum, options wc.UpdateOptions) (svn.Revnum, error) {
	session, _, err := ra.Open(ctx, repositoryURL, client.Callbacks)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	defer session.Close()
	return client.checkout(ctx, session, destination, revision, options)
}
func (client *Client) checkout(ctx context.Context, session ra.Session, destination string, revision svn.Revnum, options wc.UpdateOptions) (svn.Revnum, error) {
	options.Notify = client.combineNotify(options.Notify)
	if options.Format == 0 {
		format, err := client.WorkingCopyFormat("")
		if err != nil {
			return svn.InvalidRevnum, err
		}
		options.Format = format
	}
	options.Callbacks = client.Callbacks
	database, err := wc.Checkout(ctx, session, destination, revision, options)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	defer database.Close()
	info, err := database.Info(ctx, destination)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	if !options.IgnoreExternals {
		if err := client.processExternals(ctx, database, destination, options, make(map[string]bool)); err != nil {
			return svn.InvalidRevnum, err
		}
	}
	return info.Revision, nil
}

func (client *Client) Update(ctx context.Context, targetPath string, revision svn.Revnum, options wc.UpdateOptions) (svn.Revnum, error) {
	options.Notify = client.combineNotify(options.Notify)
	database, session, err := client.openWorkingCopy(ctx, targetPath)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	defer database.Close()
	defer session.Close()
	previous, err := database.Externals(ctx)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	uuid, err := session.UUID(ctx)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	if uuid != database.RepositoryUUID() {
		return svn.InvalidRevnum, svn.ErrRAUUIDMismatch
	}
	updated, err := database.Update(ctx, session, targetPath, revision, options)
	if err == nil && updated.IsValid() && !options.IgnoreExternals {
		err = client.reconcileExternals(ctx, database, targetPath, previous, options)
	}
	return updated, err
}

func (client *Client) Switch(ctx context.Context, targetPath, switchURL string, revision svn.Revnum, options wc.UpdateOptions) (svn.Revnum, error) {
	options.Notify = client.combineNotify(options.Notify)
	database, session, err := client.openWorkingCopy(ctx, targetPath)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	defer database.Close()
	defer session.Close()
	previous, err := database.Externals(ctx)
	if err != nil {
		return svn.InvalidRevnum, err
	}
	if strings.HasPrefix(switchURL, "^/") {
		switchURL = database.RepositoryRoot() + switchURL[1:]
	}
	if !options.IgnoreAncestry || strings.Contains(switchURL, "@") {

		from, err := client.resolveTarget(ctx, targetPath, InfoOptions{})
		if err != nil {
			return svn.InvalidRevnum, err
		}
		defer from.close()
		var opts InfoOptions
		if revision.IsValid() {
			opts.Revision = numericRevision(revision)
		}
		to, err := client.resolveTarget(ctx, switchURL, opts)
		if err != nil {
			return svn.InvalidRevnum, err
		}
		defer to.close()
		if from.repositoryRoot != to.repositoryRoot {
			return svn.InvalidRevnum, svn.ErrRAReposRootURLMismatch
		}
		if !options.IgnoreAncestry {
			common, err := youngestCommonLocation(ctx, from, to)
			if err != nil {
				return svn.InvalidRevnum, err
			}
			if !common.IsValid() {
				return svn.InvalidRevnum, svn.NewError(svn.ErrClientUnrelatedResources, fmt.Sprintf("'%s' shares no common ancestry with '%s'", switchURL, targetPath))
			}
		}
		revision, switchURL = to.revision, to.url
	}
	updated, err := database.Switch(ctx, session, targetPath, switchURL, revision, options)
	if err == nil && !options.IgnoreExternals {
		err = client.reconcileExternals(ctx, database, targetPath, previous, options)
	}
	return updated, err
}

func (client *Client) combineNotify(existing notify.Func) notify.Func {
	return func(event notify.Notify) {
		if existing != nil {
			existing(event)
		}
		client.notify(event)
	}
}
