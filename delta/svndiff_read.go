package delta

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"

	"github.com/otuschhoff/go-svn/internal/lz4"
	"github.com/otuschhoff/go-svn/svn"
)

const (
	// MaxWindowSize limits each uncompressed source or target view in bytes.
	MaxWindowSize             = 100 * 1024
	maxBytesPerInstruction    = 21
	maxInstructionSectionSize = MaxWindowSize * maxBytesPerInstruction
	// Apache svndiff.c allows SVN__MAX_ENCODED_UINT_LEN bytes for the original length.
	maxEncodedVarintLen    = 10
	svndiffHeaderPrefix    = "SVN"
	svndiffHeaderLen       = 4
	svndiffMaxVersion      = 2
	svndiffReaderBufSize   = 512
	maxInitialDecodedOps   = 1024
	svndiffOpKindShift     = 6
	svndiffInlineLengthMax = 0x3f
)

// emptyZlibStream is an 8-byte valid empty zlib stream used to detach pooled
// readers from window byte slices before returning them to zlibReaderPool.
//
//nolint:gochecknoglobals // immutable zero-payload zlib stream for sync.Pool reset
var emptyZlibStream = []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01}

type pooledZlibReader struct {
	zr io.ReadCloser
	br bytes.Reader
}

//nolint:gochecknoglobals // process-wide sync.Pool reusing zlib decompressors across svndiff1 windows
var zlibReaderPool = sync.Pool{}

// Decoder reads and validates successive windows of an svndiff stream.
type Decoder struct {
	reader           *bufio.Reader
	version          byte
	lastSourceOffset int64
	started          bool
}

func normalizeEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// NewDecoder reads the stream header and accepts svndiff versions 0, 1 and 2.
func NewDecoder(input io.Reader) (*Decoder, error) {
	if input == nil {
		return nil, svn.NewError(svn.ErrIncorrectParams, "nil svndiff input reader")
	}
	reader := bufio.NewReaderSize(input, svndiffReaderBufSize)
	var header [svndiffHeaderLen]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, svn.Wrap(svn.ErrSvndiffInvalidHeader, "", normalizeEOF(err))
	}
	if string(header[:len(svndiffHeaderPrefix)]) != svndiffHeaderPrefix || header[3] > svndiffMaxVersion {
		return nil, svn.NewError(svn.ErrSvndiffInvalidHeader, fmt.Sprintf("%q", header[:]))
	}
	return &Decoder{reader: reader, version: header[3]}, nil
}

// NewSvndiffReader opens an svndiff stream as a WindowReader.
func NewSvndiffReader(input io.Reader) (WindowReader, error) {
	return NewDecoder(input)
}

// Version returns the svndiff version from the stream header.
func (decoder *Decoder) Version() int {
	if decoder == nil {
		return 0
	}
	return int(decoder.version)
}

// NextWindow decodes one window or returns io.EOF at a clean window boundary.
func (decoder *Decoder) NextWindow() (*Window, error) {
	if decoder == nil || decoder.reader == nil {
		return nil, svn.NewError(svn.ErrIncorrectParams, "nil svndiff decoder")
	}
	if _, err := decoder.reader.Peek(1); errors.Is(err, io.EOF) {
		return nil, io.EOF
	} else if err != nil {
		return nil, err
	}
	var header [5]uint64
	for index := range header {
		value, err := readVarint(decoder.reader)
		if err != nil {
			return nil, svn.Wrap(svn.ErrSvndiffUnexpectedEnd, "window header", normalizeEOF(err))
		}
		header[index] = value
	}
	if header[1] > MaxWindowSize || header[2] > MaxWindowSize || header[0] > uint64(math.MaxInt64)-header[1] || header[3] > maxInstructionSectionSize || header[4] > MaxWindowSize+maxEncodedVarintLen {
		return nil, svn.NewError(svn.ErrSvndiffCorruptWindow, "window sizes exceed limits")
	}
	sourceOffset := int64(header[0]) //nolint:gosec // bounded by math.MaxInt64 check above
	if decoder.started && sourceOffset < decoder.lastSourceOffset {
		return nil, svn.NewError(svn.ErrSvndiffBackwardView, fmt.Sprintf("source view moved from %d to %d", decoder.lastSourceOffset, sourceOffset))
	}
	decoder.started = true
	decoder.lastSourceOffset = sourceOffset

	instructions, err := readSection(decoder.reader, int(header[3]), decoder.version, maxInstructionSectionSize) //nolint:gosec // bounded by maxInstructionSectionSize check above
	if err != nil {
		return nil, err
	}
	newData, err := readSection(decoder.reader, int(header[4]), decoder.version, MaxWindowSize) //nolint:gosec // bounded by MaxWindowSize+maxEncodedVarintLen check above
	if err != nil {
		return nil, err
	}
	operations, err := decodeInstructions(instructions, len(newData))
	if err != nil {
		return nil, err
	}
	window := &Window{
		SourceOffset: sourceOffset,
		SourceLength: int(header[1]), //nolint:gosec // bounded by MaxWindowSize check above
		TargetLength: int(header[2]), //nolint:gosec // bounded by MaxWindowSize check above
		Ops:          operations,
		NewData:      newData,
	}
	if err := window.Validate(); err != nil {
		return nil, err
	}
	return window, nil
}

func readSection(reader io.Reader, encodedLength int, version byte, limit int) ([]byte, error) {
	if encodedLength < 0 {
		return nil, svn.NewError(svn.ErrSvndiffCorruptWindow, "negative section length")
	}
	encoded := make([]byte, encodedLength)
	if _, err := io.ReadFull(reader, encoded); err != nil {
		return nil, svn.Wrap(svn.ErrSvndiffUnexpectedEnd, "section", normalizeEOF(err))
	}
	if version == 0 {
		return encoded, nil
	}
	position := 0
	originalLength, err := consumeVarint(encoded, &position)
	if err != nil || limit < 0 || originalLength > uint64(limit) {
		return nil, svn.NewError(svn.ErrSvndiffInvalidCompressedData, "invalid original section size")
	}
	origLen := int(originalLength) //nolint:gosec // bounded by limit check above
	payload := encoded[position:]
	if len(payload) == origLen {
		return payload, nil
	}
	if version == 2 {
		decoded, err := lz4.DecodeBlock(payload, origLen)
		if err != nil {
			return nil, svn.Wrap(svn.ErrSvndiffInvalidCompressedData, "", err)
		}
		return decoded, nil
	}
	return decodeZlibPayload(payload, origLen)
}

func decodeZlibPayload(payload []byte, origLen int) ([]byte, error) {
	entry, err := acquireZlibReader(payload)
	if err != nil {
		return nil, svn.Wrap(svn.ErrSvndiffInvalidCompressedData, "", normalizeEOF(err))
	}
	decoded := make([]byte, origLen)
	_, readErr := io.ReadFull(entry.zr, decoded)
	var extra [1]byte
	extraN, extraErr := entry.zr.Read(extra[:])
	closeErr := entry.zr.Close()
	trailing := entry.br.Len() != 0
	// Detach entry.br from payload before returning entry to sync.Pool so idle
	// pool entries never pin up to 100 KiB compressed window slices.
	entry.br.Reset(emptyZlibStream)
	if readErr == nil && closeErr == nil && !trailing && extraN == 0 && errors.Is(extraErr, io.EOF) {
		zlibReaderPool.Put(entry)
	}

	if readErr != nil {
		return nil, svn.Wrap(svn.ErrSvndiffInvalidCompressedData, "", normalizeEOF(readErr))
	}
	if extraN > 0 || (extraErr != nil && !errors.Is(extraErr, io.EOF)) {
		if extraN > 0 {
			return nil, svn.NewError(svn.ErrSvndiffInvalidCompressedData, fmt.Sprintf("decoded section exceeds %d bytes", origLen))
		}
		return nil, svn.Wrap(svn.ErrSvndiffInvalidCompressedData, "", normalizeEOF(extraErr))
	}
	if closeErr != nil {
		return nil, svn.Wrap(svn.ErrSvndiffInvalidCompressedData, "", normalizeEOF(closeErr))
	}
	if trailing {
		return nil, svn.NewError(svn.ErrSvndiffInvalidCompressedData, "trailing compressed data")
	}
	return decoded, nil
}

func acquireZlibReader(payload []byte) (*pooledZlibReader, error) {
	if pooled, ok := zlibReaderPool.Get().(*pooledZlibReader); ok && pooled != nil {
		if resetter, ok := pooled.zr.(zlib.Resetter); ok {
			pooled.br.Reset(payload)
			if err := resetter.Reset(&pooled.br, nil); err != nil {
				pooled.br.Reset(emptyZlibStream)
				return nil, fmt.Errorf("reset zlib reader: %w", err)
			}
			return pooled, nil
		}
	}
	entry := &pooledZlibReader{}
	entry.br.Reset(payload)
	zr, err := zlib.NewReader(&entry.br)
	if err != nil {
		entry.br.Reset(emptyZlibStream)
		return nil, fmt.Errorf("open zlib reader: %w", err)
	}
	entry.zr = zr
	return entry, nil
}

func decodeInstructions(data []byte, newLength int) ([]Op, error) {
	operations := make([]Op, 0, min(len(data)/2+1, maxInitialDecodedOps))
	position := 0
	newPosition := 0
	for position < len(data) {
		op, err := decodeInstruction(data, &position, newPosition)
		if err != nil {
			return nil, err
		}
		if op.Kind == OpNew {
			newPosition += op.Length
		}
		operations = append(operations, op)
	}
	if newPosition != newLength {
		return nil, invalidOps("instructions consume %d new bytes, section contains %d", newPosition, newLength)
	}
	return operations, nil
}

func decodeInstruction(data []byte, position *int, newPosition int) (Op, error) {
	instruction := data[*position]
	*position++
	kind := OpKind(instruction >> svndiffOpKindShift)
	if kind > OpNew {
		return Op{}, invalidOps("invalid instruction selector")
	}
	length := uint64(instruction & svndiffInlineLengthMax)
	if length == 0 {
		var err error
		length, err = consumeVarint(data, position)
		if err != nil {
			return Op{}, invalidOps("cannot decode instruction length")
		}
	}
	if length == 0 || length > math.MaxInt {
		return Op{}, invalidOps("invalid instruction length")
	}
	op := Op{Kind: kind, Offset: newPosition, Length: int(length)}
	if kind != OpNew {
		offset, err := consumeVarint(data, position)
		if err != nil || offset > math.MaxInt {
			return Op{}, invalidOps("cannot decode instruction offset")
		}
		op.Offset = int(offset)
	}
	return op, nil
}
