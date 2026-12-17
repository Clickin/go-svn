package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/svn/notify"
)

// Like svn_cl__local_style_skip_ancestor, never synthesize ../ paths.
func displayPath(path string) string {
	if path == "" {
		return "."
	}
	if !filepath.IsAbs(path) {
		if strings.Contains(path, "://") {
			return path
		}
		return filepath.Clean(path)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return path
	}
	rel, err := filepath.Rel(cwd, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

func (cmd *command) notify(event notify.Notify) {
	event.Path = displayPath(event.Path)
	switch event.Action {
	case notify.ActionUpdateAdd:
		fmt.Fprintf(cmd.stdout, "A    %s\n", event.Path)
	case notify.ActionUpdateDelete:
		fmt.Fprintf(cmd.stdout, "D    %s\n", event.Path)
	case notify.ActionUpdateUpdate:
		fmt.Fprintf(cmd.stdout, "U    %s\n", event.Path)
	case notify.ActionUpdateReplace:
		fmt.Fprintf(cmd.stdout, "R    %s\n", event.Path)
	case notify.ActionCommitAdded:
		if event.Revision == 0 {
			fmt.Fprintf(cmd.stdout, "A         %s\n", event.Path)
		} else if !event.Revision.IsValid() {
			if props.IsBinaryMIMEType(event.MimeType) {
				fmt.Fprintf(cmd.stdout, "Adding  (bin)  %s\n", event.Path)
			} else {
				fmt.Fprintf(cmd.stdout, "Adding         %s\n", event.Path)
			}
		}
	case notify.ActionCommitDeleted:
		if event.Revision == 0 {
			fmt.Fprintf(cmd.stdout, "D         %s\n", event.Path)
		} else if !event.Revision.IsValid() {
			fmt.Fprintf(cmd.stdout, "Deleting       %s\n", event.Path)
		}
	case notify.ActionCommitModified:
		fmt.Fprintf(cmd.stdout, "Sending        %s\n", event.Path)
	case notify.ActionCommitReplaced:
		fmt.Fprintf(cmd.stdout, "Replacing      %s\n", event.Path)

	case notify.ActionCommitPostfixTxdelta:
		if !event.Revision.IsValid() {
			cmd.commitDeltas++
		}
	case notify.ActionCommitFinalizing:
		// The WC editor streams deltas inline; svn prints them after all nodes.
		if cmd.commitDeltas > 0 {
			fmt.Fprintf(cmd.stdout, "Transmitting file data %sdone\n", strings.Repeat(".", cmd.commitDeltas))
			cmd.commitDeltas = 0
		}
		fmt.Fprintln(cmd.stdout, "Committing transaction...")
	case notify.ActionCommitCompleted:
		fmt.Fprintf(cmd.stdout, "Committed revision %d.\n", event.Revision)
	case notify.ActionPropertyAdded, notify.ActionPropertyModified:
		fmt.Fprintf(cmd.stdout, "property '%s' set on '%s'\n", event.PropertyName, event.Path)
	case notify.ActionPropertyDeletedNonexistent:
		fmt.Fprintf(cmd.stdout, "Attempting to delete nonexistent property '%s' on '%s'\n", event.PropertyName, event.Path)
	case notify.ActionPropertyDeleted:
		fmt.Fprintf(cmd.stdout, "property '%s' deleted from '%s'.\n", event.PropertyName, event.Path)
	case notify.ActionRevisionPropertySet:
		fmt.Fprintf(cmd.stdout, "property '%s' set on repository revision %d\n", event.PropertyName, event.Revision)
	case notify.ActionRevisionPropertyDeleted:
		fmt.Fprintf(cmd.stdout, "property '%s' deleted from repository revision %d\n", event.PropertyName, event.Revision)
	case notify.ActionLocked:
		if event.Lock != nil {
			fmt.Fprintf(cmd.stdout, "'%s' locked by user '%s'.\n", event.Path, event.Lock.Owner)
		} else {
			fmt.Fprintf(cmd.stdout, "'%s' locked by user.\n", event.Path)
		}
	case notify.ActionUnlocked:
		fmt.Fprintf(cmd.stdout, "'%s' unlocked.\n", event.Path)
	case notify.ActionChangelistSet:
		fmt.Fprintf(cmd.stdout, "A [%s]\n", event.Path)
	case notify.ActionChangelistClear:
		fmt.Fprintf(cmd.stdout, "D [%s]\n", event.Path)
	case notify.ActionMergeBegin:
		fmt.Fprintf(cmd.stdout, "--- Merging into '%s':\n", event.Path)
	}
}
