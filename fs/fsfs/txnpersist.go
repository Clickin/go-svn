package fsfs

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	fsapi "github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/hashfile"
)

// transaction.c: svn_fs_fs__put_node_revision, set_entry and write_change_entry.
// Only the first mutation of a child changes its ID in the parent.
func (root *TxnRoot) persist(ctx context.Context, ancestors []*txnNode, node *txnNode, kind fsapi.ChangeKind, text, props bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := root.transaction
	name := node.createdPath
	copyPath, rev := "", svn.InvalidRevnum
	if kind == fsapi.ChangeAdd {
		copyPath, rev = node.copyFromPath, node.copyFromRev
	}
	nextCopy := t.nextCopy
	nodes := ancestors
	if kind != fsapi.ChangeDelete {
		nodes = append(nodes, node)
	}
	if err := t.assignCopyIDs(ctx, nodes); err != nil {
		return err
	}
	changed := node
	root.recordChange(name, kind, node.kind, text, props, copyPath, rev)
	update := !node.dirty || kind != fsapi.ChangeModify
	if kind != fsapi.ChangeDelete {
		node.dirty = true
		if err := t.putNode(node, props); err != nil {
			return err
		}
	}
	for i := len(ancestors) - 1; i >= 0 && update; i-- {
		parent := ancestors[i]
		update = !parent.dirty
		parent.dirty = true
		if !parent.childrenWritten {
			if err := t.putNode(parent, false); err != nil {
				return err
			}
		} else {
			key := path.Base(node.createdPath)
			record := fmt.Sprintf("D %d\n%s\n", len(key), key)
			if kind != fsapi.ChangeDelete || i != len(ancestors)-1 {
				value := node.kind.String() + " " + t.txnNodeID(node)
				record = fmt.Sprintf("K %d\n%s\nV %d\n%s\n", len(key), key, len(value), value)
			}
			if err := appendFile(t.nodePath(parent)+".children", []byte(record)); err != nil {
				return err
			}
		}
		node = parent
	}
	if kind == fsapi.ChangeAdd || text || nextCopy != t.nextCopy {
		if err := os.WriteFile(t.path("next-ids"), []byte(strconv.FormatInt(t.nextNode, 36)+" "+strconv.FormatInt(t.nextCopy, 36)+"\n\x00"), 0o666); err != nil { //nolint:gosec // repository-internal txn file respecting umask
			return err
		}
	}
	var data bytes.Buffer
	// tree.c:2601 uses the deleted node's own ID so prior edits fold.
	id := changed.baseNode.ID.String()
	if changed.dirty {
		id = t.txnNodeID(changed)
	}
	t.rememberLegacyID(name, id)
	t.writeChange(&data, id, fsapi.PathChange{Path: name, Kind: kind, NodeKind: changed.kind, TextModified: text, PropsModified: props, CopyFromPath: copyPath, CopyFromRev: rev})
	if err := appendFile(t.path("changes"), data.Bytes()); err != nil {
		return err
	}
	t.changeSize += int64(data.Len())
	return nil
}

func (t *Transaction) putNode(node *txnNode, props bool) error {
	file := t.nodePath(node)
	if node.kind == svn.NodeDir && node.childrenReady && !node.childrenWritten {
		values := make(svn.Props, len(node.children))
		for name, child := range node.children {
			id := child.baseNode.ID.String()
			if child.dirty {
				id = t.txnNodeID(child)
			}
			values[name] = []byte(child.kind.String() + " " + id)
		}
		if err := writeTxnHash(file+".children", values); err != nil {
			return err
		}
		node.childrenWritten = true
	}
	properties := node.baseNode.Properties
	if node.propsModified {
		if props {
			if err := writeTxnHash(file+".props", node.properties); err != nil {
				return err
			}
		}
		properties = &Representation{Revision: -1}
	}
	text := node.baseNode.Text
	if node.text != nil {
		text = node.text
	}
	if err := os.WriteFile(file, t.nodeRecord(node, text, properties), 0o666); err != nil { //nolint:gosec // repository-internal txn node record respecting umask
		return fmt.Errorf("write txn node record: %w", err)
	}
	return nil
}

func appendFile(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o666) //nolint:gosec // repository-internal txn append respecting umask
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (transaction *Transaction) txnNodeID(node *txnNode) string {
	nodeID, copyID := node.baseNode.ID.Node, node.copyID()
	if node.newNode {
		nodeID = node.temporaryID
	}
	return fmt.Sprintf("%s.%s.t%s", nodeID, copyID, transaction.name)
}

func (transaction *Transaction) nodePath(node *txnNode) string {
	parts := strings.Split(transaction.txnNodeID(node), ".")
	return transaction.path("node." + parts[0] + "." + parts[1])
}

func (transaction *Transaction) nodeRecord(node *txnNode, text, properties *Representation) []byte {
	var record bytes.Buffer
	fmt.Fprintf(&record, "id: %s\ntype: %s\n", transaction.txnNodeID(node), node.kind.String())
	if !node.newNode {
		fmt.Fprintf(&record, "pred: %s\ncount: %d\n", node.baseNode.ID.String(), node.baseNode.Count+1)
	} else {
		fmt.Fprintln(&record, "count: 0")
	}
	if node.kind == svn.NodeDir && node.childrenReady {
		fmt.Fprintln(&record, "text: -1")
	} else if text != nil {
		fmt.Fprintf(&record, "text: %s\n", formatRepresentation(text))
	}
	if (node.propsModified || node.newNode) && properties != nil {
		fmt.Fprintln(&record, "props: -1")
	} else if properties != nil {
		fmt.Fprintf(&record, "props: %s\n", formatRepresentation(properties))
	}
	fmt.Fprintf(&record, "cpath: %s\n", node.createdPath)
	node.writeCopyHeaders(&record, svn.InvalidRevnum)
	node.writeMergeinfoHeaders(&record)
	fmt.Fprintln(&record)
	return record.Bytes()
}

func (node *txnNode) writeMergeinfoHeaders(record *bytes.Buffer) {
	if node.base == nil || node.base.filesystem.format.Number < 3 {
		return
	}
	if node.baseNode.HasMergeinfoCount {
		fmt.Fprintf(record, "minfo-cnt: %d\n", node.baseNode.MergeinfoCount)
	}
	if node.baseNode.MergeinfoHere {
		fmt.Fprintln(record, "minfo-here: true")
	}
}

func (t *Transaction) appendIndexes(e p2lEntry) error {
	var l2p, p2l bytes.Buffer
	binary.Write(&l2p, binary.LittleEndian, [2]int64{e.offset + 1, e.item})
	binary.Write(&p2l, binary.LittleEndian, [2]int64{e.offset, e.size})
	// index.c:1836-1872 writes six uint64s, including revision + 1.
	binary.Write(&p2l, binary.LittleEndian, [3]uint64{e.kind, uint64(e.checksum), 0})
	binary.Write(&p2l, binary.LittleEndian, e.item)
	if err := appendFile(t.path("index.l2p"), l2p.Bytes()); err != nil {
		return err
	}
	if err := appendFile(t.path("index.p2l"), p2l.Bytes()); err != nil {
		return err
	}
	if err := os.WriteFile(t.path("itemidx"), []byte(strconv.FormatInt(e.item+1, 10)), 0o666); err != nil { //nolint:gosec // repository-internal txn itemidx respecting umask
		return fmt.Errorf("write txn itemidx: %w", err)
	}
	return nil
}

func writeTxnHash(name string, values svn.Props) error {
	var data bytes.Buffer
	if err := hashfile.Write(&data, values); err != nil {
		return err
	}
	// transaction.c:1214: txn state needs atomic replacement, not durability.
	return replaceFileAtomic(name, data.Bytes(), 0o666, false)
}
