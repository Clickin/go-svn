package fsfs

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/svn"
)

const maxRepresentationDepth = 1024

type representationHeader struct {
	plain  bool
	base   *Representation
	data   io.Reader
	close  func() error
	finish func() error
}

func (filesystem *FS) writeRepresentation(ctx context.Context, representation *Representation, writer io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if representation == nil {
		return nil
	}
	header, err := filesystem.readRepresentation(representation)
	if err != nil {
		return err
	}
	return filesystem.expand(ctx, representation, header, writer)
}

func (filesystem *FS) expand(ctx context.Context, rep *Representation, h representationHeader, writer io.Writer) error {
	stream, err := filesystem.openStream(ctx, h)
	if err != nil {
		return err
	}
	defer stream.close()
	stream.verify(rep)
	_, err = io.Copy(writer, stream)
	return err
}

func (filesystem *FS) readRepresentation(representation *Representation) (representationHeader, error) {
	file, err := filesystem.openRevision(representation.Revision)
	if err != nil {
		return representationHeader{}, err
	}
	reader := file.reader
	offset, err := file.itemOffset(representation.Revision, representation.Item)
	if err != nil {
		reader.Close()
		return representationHeader{}, err
	}
	end := file.end
	if file.index != nil {
		end = file.index.footer.l2pOffset
		// Keep small svndiffs encoded; each decoder owns its output windows.
		cache := &filesystem.deltas
		if n := representation.Length; cache.budget > 0 && n >= 0 && n <= 32<<10 && offset >= 0 && offset < end {
			key := pageKey{file.index.generation, offset}
			raw, hit := cache.get(key)
			if !hit {
				raw, err = file.readRange(offset, offset+min(end-offset, n+128))
				if err != nil {
					reader.Close()
					return representationHeader{}, err
				}
			}
			if h, ok := cachedDelta(raw, int(n)); ok {
				reader.Close()
				if !hit && file.blocks == nil {
					cache.put(key, raw, 192+len(raw))
				}
				return h, nil
			}
		}
	}
	return headerAt(reader, offset, end, representation)
}

// Fall back to the streaming parser for unusual headers and diagnostics.
func cachedDelta(raw []byte, n int) (representationHeader, bool) {
	line, rest, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || len(rest) < n || !bytes.HasPrefix(rest[n:], []byte("ENDREP\n")) {
		return representationHeader{}, false
	}
	h, err := parseRepresentationHeader(line)
	if err != nil || h.plain {
		return representationHeader{}, false
	}
	r := bytes.NewReader(rest[:n])
	h.data = r
	h.close = func() error { return nil }
	h.finish = func() error {
		if r.Len() != 0 {
			return fmt.Errorf("%w: representation payload was not fully consumed", svn.ErrFSCorrupt)
		}
		return nil
	}
	return h, true
}

func headerAt(reader *os.File, offset, size int64, representation *Representation) (representationHeader, error) {
	if offset < 0 || offset >= size {
		reader.Close()
		return representationHeader{}, fmt.Errorf("%w: representation offset is outside revision file", svn.ErrFSCorrupt)
	}
	if _, err := reader.Seek(offset, io.SeekStart); err != nil {
		reader.Close()
		return representationHeader{}, err
	}
	buffered := bufio.NewReader(reader)
	line, err := buffered.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		// Preserve the old header limit without paying for 64 KiB per small file.
		if _, err = reader.Seek(offset, io.SeekStart); err == nil {
			buffered = bufio.NewReaderSize(reader, 64*1024)
			line, err = buffered.ReadSlice('\n')
		}
	}
	if err != nil {
		reader.Close()
		return representationHeader{}, fmt.Errorf("%w: representation header is incomplete", svn.ErrFSCorrupt)
	}
	if representation.Length < 0 || offset+int64(len(line)) > size || representation.Length > size-offset-int64(len(line)) {
		reader.Close()
		return representationHeader{}, fmt.Errorf("%w: representation data is truncated", svn.ErrFSCorrupt)
	}
	parsed, err := parseRepresentationHeader(bytes.TrimSuffix(line, []byte("\n")))
	if err != nil {
		reader.Close()
		return representationHeader{}, err
	}
	payload := &io.LimitedReader{R: buffered, N: representation.Length}
	parsed.data = payload
	parsed.close = reader.Close
	parsed.finish = func() error {
		if payload.N != 0 {
			return fmt.Errorf("%w: representation payload was not fully consumed", svn.ErrFSCorrupt)
		}
		trailer := make([]byte, len("ENDREP\n"))
		if _, err := io.ReadFull(buffered, trailer); err != nil || !bytes.Equal(trailer, []byte("ENDREP\n")) {
			return fmt.Errorf("%w: representation trailer is missing", svn.ErrFSCorrupt)
		}
		return nil
	}
	return parsed, nil
}

func parseRepresentationHeader(data []byte) (representationHeader, error) {
	header := representationHeader{}
	fields := strings.Fields(string(data))
	if len(fields) == 1 && fields[0] == "PLAIN" {
		header.plain = true
		return header, nil
	}
	if len(fields) == 1 && fields[0] == "DELTA" {
		return header, nil
	}
	if len(fields) != 4 || fields[0] != "DELTA" {
		return representationHeader{}, fmt.Errorf("%w: invalid representation header %q", svn.ErrFSCorrupt, data)
	}
	revision, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || revision < 0 {
		return representationHeader{}, fmt.Errorf("%w: invalid delta base revision", svn.ErrFSCorrupt)
	}
	item, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || item < 0 {
		return representationHeader{}, fmt.Errorf("%w: invalid delta base item", svn.ErrFSCorrupt)
	}
	length, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || length < 0 {
		return representationHeader{}, fmt.Errorf("%w: invalid delta base length", svn.ErrFSCorrupt)
	}
	header.base = &Representation{Revision: svn.Revnum(revision), Item: item, Length: length, ExpandedSize: -1}
	return header, nil
}

type contextWriter struct {
	ctx    context.Context
	writer io.Writer
}

func (writer *contextWriter) Write(data []byte) (int, error) {
	if err := writer.ctx.Err(); err != nil {
		return 0, err
	}
	return writer.writer.Write(data)
}

type countingWriter struct {
	writer io.Writer
	count  int64
}

func (writer *countingWriter) Write(data []byte) (int, error) {
	written, err := writer.writer.Write(data)
	writer.count += int64(written)
	return written, err
}
