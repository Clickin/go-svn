package fsfs

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"

	"github.com/otuschhoff/go-svn/svn"
)

// libsvn_fs_fs/index.c:1561-1585. A new header gives every page a
// new identity, without keeping evicted headers alive through page keys.
type pageKey struct {
	generation *byte
	offset     int64
}

type l2pHeader struct {
	info       os.FileInfo
	generation *byte
	footer     logicalFooter
	first      svn.Revnum
	pageSize   uint64
	revisions  [][]l2pPage
}

type l2pPage struct{ offset, size, entries int64 }

func (filesystem *FS) readIndex(file *revisionFile, path string, info os.FileInfo) error {
	h, ok := filesystem.headers.get(path)
	if !ok || h.info.Size() != info.Size() || !h.info.ModTime().Equal(info.ModTime()) || !os.SameFile(h.info, info) {
		var err error
		h, err = readHeader(file.reader, info.Size(), file.first, file.count)
		if err != nil {
			return err
		}
		h.info = info
		h.generation = new(byte)
		cost := 512 + len(path) + 24*len(h.revisions)
		for _, pages := range h.revisions {
			cost += 24 * cap(pages)
		}
		filesystem.headers.put(path, h, cost)
	}
	file.index = h
	file.pages = &filesystem.pages
	return nil
}

func readHeader(reader io.ReaderAt, size int64, first svn.Revnum, count int64) (*l2pHeader, error) {
	footer, err := readFooter(reader, size)
	if err != nil {
		return nil, err
	}
	length := footer.p2lOffset - footer.l2pOffset
	section := io.NewSectionReader(reader, footer.l2pOffset, length)
	r := bufio.NewReader(section)
	const marker = "L2P-INDEX\n"
	var prefix [len(marker)]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil || string(prefix[:]) != marker {
		return nil, fmt.Errorf("%w: missing L2P index marker", svn.ErrFSCorrupt)
	}
	start, err := binary.ReadUvarint(r)
	if err != nil || start != uint64(first) {
		return nil, fmt.Errorf("%w: invalid L2P first revision", svn.ErrFSCorrupt)
	}
	pageSize, err := binary.ReadUvarint(r)
	if err != nil || !powerOfTwoUnsigned(pageSize) {
		return nil, fmt.Errorf("%w: invalid L2P page size", svn.ErrFSCorrupt)
	}
	revisions, err := binary.ReadUvarint(r)
	if err != nil || revisions != uint64(count) || revisions == 0 || revisions > uint64(length) {
		return nil, fmt.Errorf("%w: invalid L2P revision count", svn.ErrFSCorrupt)
	}
	pages, err := binary.ReadUvarint(r)
	if err != nil || pages < revisions || pages > uint64(length)/2 {
		return nil, fmt.Errorf("%w: invalid L2P page count", svn.ErrFSCorrupt)
	}
	h := &l2pHeader{footer: footer, first: first, pageSize: pageSize}
	var counts []uint64
	for range revisions {
		n, err := binary.ReadUvarint(r)
		if err != nil || n == 0 || n > pages {
			return nil, fmt.Errorf("%w: invalid L2P revision page count", svn.ErrFSCorrupt)
		}
		pages -= n
		counts = append(counts, n)
	}
	if pages != 0 {
		return nil, fmt.Errorf("%w: incomplete L2P page table", svn.ErrFSCorrupt)
	}
	var total int64
	for _, n := range counts {
		group := make([]l2pPage, 0, min(n, 4096))
		for i := range n {
			bytes, err := binary.ReadUvarint(r)
			if err != nil || bytes == 0 || bytes > uint64(length-total) {
				return nil, fmt.Errorf("%w: invalid L2P page size", svn.ErrFSCorrupt)
			}
			entries, err := binary.ReadUvarint(r)
			if err != nil || entries == 0 || entries > pageSize || entries > bytes || i < n-1 && entries != pageSize {
				return nil, fmt.Errorf("%w: invalid L2P page header", svn.ErrFSCorrupt)
			}
			group = append(group, l2pPage{total, int64(bytes), int64(entries)})
			total += int64(bytes)
		}
		h.revisions = append(h.revisions, group)
	}
	pos, err := section.Seek(0, io.SeekCurrent)
	if err != nil || pos-int64(r.Buffered()) != length-total {
		return nil, fmt.Errorf("%w: incomplete L2P index", svn.ErrFSCorrupt)
	}
	for _, group := range h.revisions {
		for i := range group {
			group[i].offset += footer.p2lOffset - total
		}
	}
	return h, nil
}

func (h *l2pHeader) readPage(reader io.ReaderAt, p l2pPage) ([]int64, error) {
	r := bufio.NewReaderSize(io.NewSectionReader(reader, p.offset, p.size), int(min(4096, p.size)))
	offsets := make([]int64, 0, min(4096, p.entries))
	var offset int64
	for range p.entries {
		delta, err := binary.ReadVarint(r)
		if err != nil || delta < -offset || delta > h.footer.l2pOffset-offset {
			return nil, fmt.Errorf("%w: invalid L2P offset", svn.ErrFSCorrupt)
		}
		offset += delta
		offsets = append(offsets, offset-1)
	}
	if _, err := r.ReadByte(); err != io.EOF {
		return nil, fmt.Errorf("%w: L2P page size mismatch", svn.ErrFSCorrupt)
	}
	return offsets, nil
}

func (file *revisionFile) itemOffset(revision svn.Revnum, item int64) (int64, error) {
	h := file.index
	if h == nil {
		return file.start + item, nil
	}
	rev := revision - h.first
	page := uint64(item) / h.pageSize
	if rev >= 0 && int64(rev) < int64(len(h.revisions)) && item >= 0 && page < uint64(len(h.revisions[rev])) {
		p := h.revisions[rev][page]
		key := pageKey{h.generation, p.offset}
		offsets, ok := file.pages.get(key)
		if !ok {
			var err error
			offsets, err = h.readPage(file.reader, p)
			if err != nil {
				return 0, err
			}
			file.pages.put(key, offsets, 192+8*cap(offsets))
		}
		if n := uint64(item) % h.pageSize; n < uint64(len(offsets)) && offsets[n] >= 0 {
			return offsets[n], nil
		}
	}
	return 0, fmt.Errorf("%w: item %d in revision %d", svn.ErrFSNoSuchRevision, item, revision)
}
