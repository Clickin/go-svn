package svn

import (
	"bytes"
	"strings"
)

// Entry properties synthesized on directory and file metadata reads.
const (
	EntryUUID          = "svn:entry:uuid"
	EntryCommittedRev  = "svn:entry:committed-rev"
	EntryCommittedDate = "svn:entry:committed-date"
	EntryLastAuthor    = "svn:entry:last-author"
)

type Props map[string][]byte

func (props Props) Clone() Props {
	if props == nil {
		return nil
	}
	clone := make(Props, len(props))
	for name, value := range props {
		clone[name] = bytes.Clone(value)
	}
	return clone
}

func IsSVNProp(name string) bool { return strings.HasPrefix(name, "svn:") }

func IsRegularProp(name string) bool {
	return !IsEntryProp(name) && !IsWCProp(name)
}

func IsEntryProp(name string) bool { return strings.HasPrefix(name, "svn:entry:") }

func IsWCProp(name string) bool { return strings.HasPrefix(name, "svn:wc:") }
