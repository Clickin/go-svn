package svnproto

import (
	"context"

	"github.com/otuschhoff/go-svn/rasvn"
	"github.com/otuschhoff/go-svn/svn"
)

// svnserve/serve.c: lock_many. svn lock uses the batch command even for
// a single file. Apply each target once, then reply in request order.
func (c *connection) lockMany(ctx context.Context, params []rasvn.Item) error {
	var comment string
	var steal bool
	var requests []rasvn.Item
	if err := rasvn.ParseTuple(params, "(?c)bl", &comment, &steal, &requests); err != nil {
		return err
	}
	if err := c.mustHaveAccess(ctx, "", true, true); err != nil {
		return err
	}
	names := make([]string, len(requests))
	targets := make(map[string]svn.Revnum, len(requests))
	for i, item := range requests {
		if item.Kind != rasvn.ListKind {
			return svn.ErrRASvnMalformedData
		}
		var name string
		var rev svn.Revnum
		if err := rasvn.ParseTuple(item.List, "c(?r)", &name, &rev); err != nil {
			return err
		}
		name, err := readName(name)
		if err != nil {
			return err
		}
		names[i], targets[name] = name, rev
	}
	type result struct {
		lock *svn.Lock
		err  error
	}
	results := make(map[string]result, len(targets))
	err := c.session.Lock(ctx, targets, comment, steal, func(name string, lock *svn.Lock, err error) error {
		results[name] = result{lock, err}
		return nil
	})
	for _, name := range names {
		r := results[name]
		if r.lock == nil && r.err == nil {
			r.err = svn.ErrFSLockOperationFailed
		}
		if r.err != nil {
			if e := c.failure(r.err); e != nil {
				return e
			}
		} else if e := c.reply("wl", "success", lockItem(r.lock).List); e != nil {
			return e
		}
	}
	return c.done(err)
}
