package notify

import (
	"github.com/otuschhoff/go-svn/svn"
)

type Action uint16

const (
	ActionSkip Action = iota
	ActionUpdateDelete
	ActionUpdateAdd
	ActionUpdateUpdate
	ActionUpdateCompleted
	ActionStatusCompleted
	ActionCommitModified
	ActionCommitAdded
	ActionCommitDeleted
	ActionCommitReplaced
	ActionCommitPostfixTxdelta
	ActionBlameRevision
	ActionLocked
	ActionUnlocked
	ActionFailedLock
	ActionFailedUnlock
	ActionChangelistSet
	ActionChangelistClear
	ActionMergeBegin
	ActionForeignMergeBegin
	ActionUpdateReplace
	ActionPropertyAdded
	ActionPropertyModified
	ActionPropertyDeleted
	ActionPropertyDeletedNonexistent
	ActionRevisionPropertySet
	ActionRevisionPropertyDeleted
	ActionCommitFinalizing
	ActionCommitCompleted
	ActionMergeRecordBegin
	ActionMergeElide
	ActionTreeConflict
	ActionExternalBegin
	ActionExternalEnd
	ActionExternalRemoved
	ActionRestore
	ActionCommitCopied
	ActionUpdateShadowed
	ActionPatchHunk
	ActionFailedExternal
	ActionResolved
	ActionForeignCopyBegin
	ActionResolvedText
	ActionResolvedTree
	ActionMoveBroken
	ActionURLRedirect
	ActionUpdateBrokenLock
)

type Notify struct {
	Action                      Action
	MergeRange                  *svn.RevisionRange
	ContentState, PropertyState byte
	Path                        string
	Kind                        svn.NodeKind
	Revision                    svn.Revnum
	Error                       error
	PropertyName                string
	Changelist                  string
	HunkHeader                  string
	HunkOffset, HunkFuzz        int
	SkipReason                  string
	MimeType                    string
	Copied                      bool
	Lock                        *svn.Lock
}

type Func func(Notify)
