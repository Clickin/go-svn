package fsfs

import (
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestParseChangesSpaces(t *testing.T) {
	t.Parallel()
	for prefix, kind := range map[string]svn.NodeKind{
		"add true false":           svn.NodeUnknown,
		"add-dir false true":       svn.NodeDir,
		"add-file true true false": svn.NodeFile,
		"add-dir false true true":  svn.NodeDir,
	} {
		const name, source = "/ leading /two  spaces ", "/source file  "
		changes, err := parseChanges([]byte("0.0.r3/2 " + prefix + " " + name + "\n2 " + source + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		c := changes[name]
		if c.Path != name || c.NodeKind != kind || c.CopyFromRev != 2 || c.CopyFromPath != source {
			t.Errorf("%s: %+v", prefix, changes)
		}
	}
}
