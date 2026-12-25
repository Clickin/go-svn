// Package lz4 encodes and decodes raw LZ4 blocks for svndiff2.
package lz4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
)

var (
	errNegativeOutputSize   = errors.New("negative output size")
	errBlockTooLarge        = errors.New("block size exceeds maximum")
	errLiteralExceedsBounds = errors.New("literal exceeds block bounds")
	errTruncatedMatchOffset = errors.New("truncated match offset")
	errMatchExceedsBounds   = errors.New("match exceeds output bounds")
	errTruncatedExtLength   = errors.New("truncated extended length")
	errLengthOverflow       = errors.New("length overflow")
)

const (
	// maxBlockSize caps the declared uncompressed block size accepted by
	// DecodeBlock (64 MiB; svndiff2 windows are at most delta.MaxWindowSize = 100 KiB).
	maxBlockSize        = 64 << 20
	maxOffset           = 65535
	hashBits            = 16
	lz4HashShift        = 32 - hashBits
	lz4HashMultiplier   = 2654435761
	lz4MinMatch         = 4
	lz4NibbleBits       = 4
	lz4NibbleMask       = 0x0f
	lz4NibbleMax        = 15
	lz4ExtLenMax        = 255
	lz4OffsetBytes      = 2
	lz4InitialOutputCap = 512
)

// matchTables stores 1-based byte positions (0 = empty) in uint32 slots so
// each pooled table is 256 KiB (half of [1<<16]int on 64-bit) and resets via
// SIMD clear(table[:]).
var matchTables = sync.Pool{New: func() any { return new([1 << hashBits]uint32) }} //nolint:gochecknoglobals // reuse the per-block hash table across concurrent encoders

const (
	lastLiterals   = 5
	matchFindLimit = 12
)

// DecodeBlock decodes one raw LZ4 block and requires exactly size output bytes.
func DecodeBlock(source []byte, size int) ([]byte, error) {
	if size < 0 {
		return nil, errNegativeOutputSize
	}
	if size > maxBlockSize {
		return nil, errBlockTooLarge
	}
	output := make([]byte, 0, size)
	position := 0
	for position < len(source) {
		token := source[position]
		position++
		literalLength, err := readLength(source, &position, int(token>>lz4NibbleBits))
		if err != nil {
			return nil, err
		}
		if literalLength > size-len(output) || literalLength > len(source)-position {
			return nil, errLiteralExceedsBounds
		}
		output = append(output, source[position:position+literalLength]...)
		position += literalLength
		if position == len(source) {
			break
		}
		output, err = appendMatch(output, source, &position, token, size)
		if err != nil {
			return nil, err
		}
	}
	if position != len(source) || len(output) != size {
		return nil, fmt.Errorf("decoded %d bytes, want %d", len(output), size)
	}
	return output, nil
}

// appendMatch copies an LZ4 back-reference into output. Non-overlapping matches
// use a single slice append; overlapping matches double-copy in O(log L) steps.
func appendMatch(output, source []byte, position *int, token byte, size int) ([]byte, error) {
	if len(source)-*position < lz4OffsetBytes {
		return nil, errTruncatedMatchOffset
	}
	offset := int(binary.LittleEndian.Uint16(source[*position:]))
	*position += lz4OffsetBytes
	if offset == 0 || offset > len(output) {
		return nil, fmt.Errorf("invalid match offset %d", offset)
	}
	matchLength, err := readLength(source, position, int(token&lz4NibbleMask))
	if err != nil {
		return nil, err
	}
	matchLength += lz4MinMatch
	if matchLength > size-len(output) {
		return nil, errMatchExceedsBounds
	}
	start := len(output) - offset
	if offset >= matchLength {
		return append(output, output[start:start+matchLength]...), nil
	}
	// cap(output) >= size is guaranteed by DecodeBlock and matchLength <= size-len(output)
	// was validated above, so extending output and doubling via copy is in-bounds.
	outStart := len(output)
	output = output[:outStart+matchLength]
	period := copy(output[outStart:], output[start:outStart])
	for copied := period; copied < matchLength; copied *= 2 {
		copy(output[outStart+copied:], output[outStart:outStart+copied])
	}
	return output, nil
}

// EncodeBlock encodes one independent raw LZ4 block using greedy matches.
func EncodeBlock(source []byte) []byte {
	if len(source) == 0 {
		return []byte{0}
	}
	if len(source) < matchFindLimit {
		return appendLastLiterals(nil, source)
	}
	table, ok := matchTables.Get().(*[1 << hashBits]uint32)
	if !ok || table == nil {
		table = new([1 << hashBits]uint32)
	}
	defer matchTables.Put(table)
	clear(table[:])
	output := make([]byte, 0, min(len(source), lz4InitialOutputCap))
	anchor := 0
	position := 0
	for position+matchFindLimit <= len(source) && position < math.MaxUint32 {
		sequence := binary.LittleEndian.Uint32(source[position:])
		hash := int((sequence * lz4HashMultiplier) >> lz4HashShift)
		entry := table[hash]
		table[hash] = uint32(position + 1)
		if entry == 0 {
			position++
			continue
		}
		candidate := int(entry - 1)
		if position-candidate > maxOffset || binary.LittleEndian.Uint32(source[candidate:]) != sequence {
			position++
			continue
		}
		matchLength := lz4MinMatch
		for position+matchLength < len(source)-lastLiterals && source[candidate+matchLength] == source[position+matchLength] {
			matchLength++
		}
		output = appendSequence(output, source[anchor:position], position-candidate, matchLength)
		position += matchLength
		anchor = position
		if position+matchFindLimit <= len(source) && position < math.MaxUint32 {
			previous := position - lz4OffsetBytes
			sequence = binary.LittleEndian.Uint32(source[previous:])
			table[int((sequence*lz4HashMultiplier)>>lz4HashShift)] = uint32(previous + 1)
		}
	}
	return appendLastLiterals(output, source[anchor:])
}

func readLength(source []byte, position *int, length int) (int, error) {
	if length != lz4NibbleMax {
		return length, nil
	}
	for {
		if *position >= len(source) {
			return 0, errTruncatedExtLength
		}
		value := int(source[*position])
		*position++
		if length > int(^uint(0)>>1)-value {
			return 0, errLengthOverflow
		}
		length += value
		if value != lz4ExtLenMax {
			return length, nil
		}
	}
}

func appendSequence(output, literals []byte, offset, matchLength int) []byte {
	literalNibble := min(len(literals), lz4NibbleMax)
	matchNibble := min(matchLength-lz4MinMatch, lz4NibbleMax)
	output = append(output, byte(literalNibble)<<lz4NibbleBits|byte(matchNibble&lz4NibbleMask))
	output = appendExtendedLength(output, len(literals)-lz4NibbleMax)
	output = append(output, literals...)
	output = binary.LittleEndian.AppendUint16(output, uint16(offset&maxOffset))
	return appendExtendedLength(output, matchLength-lz4MinMatch-lz4NibbleMax)
}

func appendLastLiterals(output, literals []byte) []byte {
	token := min(len(literals), lz4NibbleMax)
	output = append(output, byte(token<<lz4NibbleBits))
	output = appendExtendedLength(output, len(literals)-lz4NibbleMax)
	return append(output, literals...)
}

func appendExtendedLength(output []byte, extra int) []byte {
	for ; extra >= 0; extra -= lz4ExtLenMax {
		if extra < lz4ExtLenMax {
			return append(output, byte(extra))
		}
		output = append(output, lz4ExtLenMax)
	}
	return output
}
