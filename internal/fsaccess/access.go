// Package fsaccess carries a session identity to checks under the FS write lock.
package fsaccess

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/otuschhoff/go-svn/svn"
)

type (
	userKey struct{}
	lockKey struct{}
)

// LockTarget carries DAV lock metadata through the repository hooks to FSFS.
type LockTarget struct {
	Revision   svn.Revnum
	DAVComment bool
}

func WithLockTarget(ctx context.Context, t LockTarget) context.Context {
	return context.WithValue(ctx, lockKey{}, t)
}

func GetLockTarget(ctx context.Context) (LockTarget, bool) {
	t, ok := ctx.Value(lockKey{}).(LockTarget)
	return t, ok
}

const (
	uuidByteLen        = 16
	uuidVersionByte    = 6
	uuidVariantByte    = 8
	uuidVersionMask    = 0x0f
	uuidVersion4       = 0x40
	uuidVariantMask    = 0x3f
	uuidVariantRFC4122 = 0x80
)

func NewLockToken() string {
	var value [uuidByteLen]byte
	_, _ = rand.Read(value[:])
	value[uuidVersionByte] = value[uuidVersionByte]&uuidVersionMask | uuidVersion4
	value[uuidVariantByte] = value[uuidVariantByte]&uuidVariantMask | uuidVariantRFC4122
	return fmt.Sprintf("opaquelocktoken:%x-%x-%x-%x-%x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16])
}

func WithUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

func CheckOwner(ctx context.Context, lock *svn.Lock) error {
	return CheckUnlockOwner(ctx, lock, "")
}

func CheckUnlockOwner(ctx context.Context, lock *svn.Lock, unlockUUID string) error {
	if ctx == nil || lock == nil {
		return svn.ErrIncorrectParams
	}
	user, set := ctx.Value(userKey{}).(string)
	if !set { // Legacy callers only supply a token.
		return nil
	}
	if user == "" {
		return svn.ErrFSNoUser
	}
	if user != lock.Owner {
		if unlockUUID != "" {
			return svn.NewError(svn.ErrFSLockOwnerMismatch, fmt.Sprintf("User '%s' is trying to use a lock owned by '%s' in filesystem '%s'", user, lock.Owner, unlockUUID))
		}
		// libsvn_fs_fs/lock.c: verify_lock.
		return svn.NewError(svn.ErrFSLockOwnerMismatch, fmt.Sprintf("User '%s' does not own lock on path '%s' (currently locked by '%s')", user, lock.Path, lock.Owner))
	}
	return nil
}
