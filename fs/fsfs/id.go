package fsfs

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/svn"
)

// ID identifies a node revision by its lineage, copy and location in FSFS.
type ID struct {
	Node     string
	Copy     string
	Revision svn.Revnum
	Item     int64
}

// ParseID decodes a committed FSFS node-revision ID of the form node.copy.rREV/ITEM.
func ParseID(value string) (ID, error) {
	node, rest, ok := strings.Cut(value, ".")
	if !ok || node == "" {
		return ID{}, invalidField(svn.ErrFSGeneral, "node-revision ID", value)
	}
	copyID, revPart, ok := strings.Cut(rest, ".")
	if !ok || copyID == "" || strings.IndexByte(revPart, '.') >= 0 || !strings.HasPrefix(revPart, "r") {
		return ID{}, invalidField(svn.ErrFSGeneral, "node-revision ID", value)
	}
	revText, itemText, ok := strings.Cut(revPart[1:], "/")
	if !ok || strings.IndexByte(itemText, '/') >= 0 {
		return ID{}, invalidField(svn.ErrFSGeneral, "node-revision location", value)
	}
	revision, err := strconv.ParseInt(revText, 10, 64)
	if err != nil || revision < 0 {
		return ID{}, invalidField(svn.ErrFSGeneral, "node-revision revision", value)
	}
	item, err := strconv.ParseInt(itemText, 10, 64)
	if err != nil || item < 0 {
		return ID{}, invalidField(svn.ErrFSGeneral, "node-revision item", value)
	}
	return ID{Node: node, Copy: copyID, Revision: svn.Revnum(revision), Item: item}, nil
}

func (id ID) String() string {
	return fmt.Sprintf("%s.%s.r%d/%d", id.Node, id.Copy, id.Revision, id.Item)
}
