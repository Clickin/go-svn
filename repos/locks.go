package repos

import (
	"context"

	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/otuschhoff/go-svn/internal/fsaccess"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

// libsvn_fs/fs-loader.c: svn_fs_lock_many. Printable ASCII is XML-safe.
func validateLockToken(token string) error {
	if !strings.HasPrefix(token, "opaquelocktoken:") {
		return svn.NewError(svn.ErrFSBadLockToken, fmt.Sprintf("Lock token URI '%s' has bad scheme; expected 'opaquelocktoken'", token))
	}
	for i := 0; i < len(token); i++ {
		if token[i] < 32 || token[i] >= 127 {
			return svn.NewError(svn.ErrFSBadLockToken, fmt.Sprintf("Lock token '%s' is not ASCII or is a control character at byte %d", token, i))
		}
	}
	return nil
}

type lockTarget struct {
	name, path, token string
	revision          svn.Revnum
}

func (repository *Repository) Lock(ctx context.Context, nodePath, token, owner, comment string, expiration time.Time, steal bool) (*svn.Lock, error) {
	var lock *svn.Lock
	target := lockTarget{path: "/" + strings.TrimPrefix(nodePath, "/"), token: token, revision: svn.InvalidRevnum}
	err := repository.changeLocks(ctx, []lockTarget{target}, owner, comment, expiration, false, steal, false, func(_ string, l *svn.Lock, err error) error { lock = l; return err })
	return lock, err
}

func (repository *Repository) Unlock(ctx context.Context, nodePath, token string, breakLock bool) error {
	target := lockTarget{path: "/" + strings.TrimPrefix(nodePath, "/"), token: token}
	return repository.changeLocks(ctx, []lockTarget{target}, "", "", time.Time{}, true, breakLock, false, nil)
}

// LockMany locks files relative to base. WithUser overrides owner. The callback
// receives per-path results before the single post-lock hook runs.
func (repository *Repository) LockMany(ctx context.Context, base string, revisions map[string]svn.Revnum, owner, comment string, steal bool, callback ra.LockCallback) error {
	targets := make([]lockTarget, 0, len(revisions))
	for _, name := range slices.Sorted(maps.Keys(revisions)) {
		if invalidEditPath(base) || invalidEditPath(name) {
			return svn.ErrFSPathSyntax
		}
		targets = append(targets, lockTarget{name, path.Join("/", base, name), fsaccess.NewLockToken(), revisions[name]})
	}
	return repository.changeLocks(ctx, targets, owner, comment, time.Time{}, false, steal, true, callback)
}

// UnlockMany unlocks paths relative to base, reporting post-unlock failure
// separately from the per-path callback results.
func (repository *Repository) UnlockMany(ctx context.Context, base string, tokens map[string]string, breakLock bool, callback ra.LockCallback) error {
	targets := make([]lockTarget, 0, len(tokens))
	for _, name := range slices.Sorted(maps.Keys(tokens)) {
		if invalidEditPath(base) || invalidEditPath(name) {
			return svn.ErrFSPathSyntax
		}
		targets = append(targets, lockTarget{name: name, path: path.Join("/", base, name), token: tokens[name]})
	}
	return repository.changeLocks(ctx, targets, "", "", time.Time{}, true, breakLock, false, callback)
}

// Ported from libsvn_repos/fs-wrap.c: svn_repos_fs_{lock,unlock}_many.
func (repository *Repository) changeLocks(ctx context.Context, targets []lockTarget, user, comment string, expiration time.Time, unlock, force, checkRevision bool, callback ra.LockCallback) error {
	if repository.user != nil {
		user = *repository.user
		ctx = fsaccess.WithUser(ctx, user)
	}
	if user == "" && (!unlock || (repository.user != nil && !force)) {
		return svn.ErrFSNoUser
	}
	action, flag := "lock", "0"
	if unlock {
		action = "unlock"
	}
	if force {
		flag = "1"
	}
	var callbackErr error
	report := func(name string, lock *svn.Lock, err error) {
		if callbackErr != nil {
			return
		}
		if callback != nil {
			callbackErr = callback(name, lock, err)
		} else {
			callbackErr = err
		}
	}
	ready := targets[:0]
	for _, target := range targets {
		arg := comment
		if unlock {
			arg = target.token
		}
		output, err := repository.RunHook(ctx, "pre-"+action, []string{repository.path, target.path, user, arg, flag}, nil)
		if err != nil {
			report(target.name, nil, err)
			continue
		}
		if !unlock {
			// hooks.c returns buf->data as a C string without trimming whitespace.
			if token, _, _ := strings.Cut(output, "\x00"); token != "" {
				if err := validateLockToken(token); err != nil {
					report(target.name, nil, err)
					continue
				}
				target.token = token
			}
		}
		ready = append(ready, target)
	}
	// FSFS checks the username even for breaks, after pre-unlock hooks.
	if unlock && len(ready) > 0 && repository.user != nil && user == "" {
		if callbackErr != nil {
			return errors.Join(svn.ErrFSNoUser, callbackErr)
		}
		return svn.ErrFSNoUser
	}
	var paths strings.Builder
	for _, target := range ready {
		var lock *svn.Lock
		var err error
		if unlock {
			err = repository.fs.Unlock(ctx, target.path, target.token, force)
		} else {
			if checkRevision {
				err = repository.checkLockTarget(ctx, target)
			}
			if err == nil {
				lock, err = repository.fs.Lock(ctx, target.path, target.token, user, comment, expiration, force)
			}
		}
		if err == nil {
			paths.WriteString(target.path)
			paths.WriteByte('\n')
		}
		report(target.name, lock, err)
	}
	if paths.Len() == 0 {
		return callbackErr
	}
	_, err := repository.RunHook(ctx, "post-"+action, []string{repository.path, user}, []byte(paths.String()))
	if err == nil {
		return callbackErr
	}
	if unlock {
		err = svn.Wrap(svn.ErrReposPostUnlockHookFailed, "Unlock succeeded, but post-unlock hook failed", err)
	} else {
		err = svn.Wrap(svn.ErrReposPostLockHookFailed, "Locking succeeded, but post-lock hook failed", err)
	}
	if callbackErr != nil {
		return errors.Join(err, callbackErr)
	}
	return err
}

func (repository *Repository) checkLockTarget(ctx context.Context, target lockTarget) error {
	root, _, err := repository.Root(ctx, svn.InvalidRevnum)
	if err != nil {
		return err
	}
	kind, err := root.CheckPath(ctx, target.path)
	if err != nil {
		return err
	}
	if kind == svn.NodeNone {
		code := svn.ErrFSNotFound
		if target.revision.IsValid() {
			code = svn.ErrFSOutOfDate
		}
		return svn.NewError(code, fmt.Sprintf("Path '%s' doesn't exist in HEAD revision", target.path))
	}
	if kind != svn.NodeFile {
		return fmt.Errorf("%w: %s", svn.ErrFSNotFile, target.name)
	}
	if target.revision.IsValid() {
		created, err := root.NodeCreatedRevision(ctx, target.path)
		if err != nil {
			return err
		}
		if created > target.revision {
			return svn.NewError(svn.ErrFSOutOfDate, fmt.Sprintf("Lock failed: newer version of '%s' exists", target.path))
		}
	}
	return nil
}
