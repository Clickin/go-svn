// Package lz4 encodes and decodes raw LZ4 blocks for svndiff2.
package lz4

import (
	"encoding/binary"
	"errors"
	"fmt"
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
	lz4HashMultiplier   = 2654435761
	lz4MinMatch         = 4
	lz4NibbleMax        = 15
	lz4ExtLenMax        = 255
	lz4InitialOutputCap = 512
)

var matchTables = sync.Pool{New: func() any { return new([1 << hashBits]int) }} //nolint:gochecknoglobals // reuse the large per-block hash table across concurrent encoders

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
		literalLength, err := readLength(source, &position, int(token>>4))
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
// use a single slice append; overlapping matches expand byte-by-byte.
func appendMatch(output, source []byte, position *int, token byte, size int) ([]byte, error) {
	if len(source)-*position < 2 {
		return nil, errTruncatedMatchOffset
	}
	offset := int(binary.LittleEndian.Uint16(source[*position:]))
	*position += 2
	if offset == 0 || offset > len(output) {
		return nil, fmt.Errorf("invalid match offset %d", offset)
	}
	matchLength, err := readLength(source, position, int(token&0x0f))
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
	for index := range matchLength {
		output = append(output, output[start+index])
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
	table, ok := matchTables.Get().(*[1 << hashBits]int)
	if !ok {
		table = new([1 << hashBits]int)
	}
	defer matchTables.Put(table)
	for index := range table {
		table[index] = -1
	}
	output := make([]byte, 0, min(len(source), lz4InitialOutputCap))
	anchor := 0
	position := 0
	for position+matchFindLimit <= len(source) {
		sequence := binary.LittleEndian.Uint32(source[position:])
		hash := int((sequence * lz4HashMultiplier) >> (32 - hashBits))
		candidate := table[hash]
		table[hash] = position
		if candidate < 0 || position-candidate > maxOffset || binary.LittleEndian.Uint32(source[candidate:]) != sequence {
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
		if position+matchFindLimit <= len(source) {
			previous := position - 2
			sequence = binary.LittleEndian.Uint32(source[previous:])
			table[int((sequence*lz4HashMultiplier)>>(32-hashBits))] = previous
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
	output = append(output, byte(literalNibble)<<4|byte(matchNibble&0x0f))
	output = appendExtendedLength(output, len(literals)-lz4NibbleMax)
	output = append(output, literals...)
	output = binary.LittleEndian.AppendUint16(output, uint16(offset&maxOffset))
	return appendExtendedLength(output, matchLength-lz4MinMatch-lz4NibbleMax)
}

func appendLastLiterals(output, literals []byte) []byte {
	token := min(len(literals), lz4NibbleMax)
	output = append(output, byte(token<<4))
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
