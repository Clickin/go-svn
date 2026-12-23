package client

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type binaryBlock struct {
	delta bool
	data  []byte
}

var errPatchBinary = errors.New("invalid Git binary patch")

// Bound both decompression and Git delta expansion before allocating output.
const maxPatchBinary = 256 << 20

const (
	// maxCompressedPatchBytes caps base85-decoded compressed payload bytes
	// before zlib inflation (incompressible data grows by at most ~0.1% + framing).
	maxCompressedPatchBytes = maxPatchBinary + maxPatchBinary/10 + 64
	gitDeltaCopyFlag        = 0x80
	gitDeltaDefaultCopySize = 1 << 16
)

func readBinaryBlock(lines []string) (binaryBlock, int, error) {
	var block binaryBlock
	if len(lines) == 0 {
		return block, 0, errPatchBinary
	}
	kind, size, _ := strings.Cut(noEOL(lines[0]), " ")
	n, err := strconv.Atoi(size)
	block.delta = kind == "delta"
	if err != nil || n < 0 || n > maxPatchBinary || (!block.delta && kind != "literal") {
		return block, 0, errPatchBinary
	}
	compressed, consumed, err := decodeBase85Block(lines[1:])
	if err != nil {
		return block, 0, err
	}
	r, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return block, 0, fmt.Errorf("open binary patch zlib stream: %w", err)
	}
	defer func() { _ = r.Close() }()
	block.data, err = io.ReadAll(io.LimitReader(r, int64(n)+1))
	if err != nil || len(block.data) != n {
		return block, 0, errPatchBinary
	}
	return block, 1 + consumed, nil
}

func decodeBase85Block(lines []string) ([]byte, int, error) {
	var compressed []byte
	for i, raw := range lines {
		s := noEOL(raw)
		// svn diff may start the next file immediately after the reverse block.
		if s == "" || strings.HasPrefix(s, "Index: ") || strings.HasPrefix(s, "diff --git ") || strings.HasPrefix(s, "Property changes on: ") {
			return compressed, i, nil
		}
		var err error
		compressed, err = appendBase85Line(compressed, s)
		if err != nil {
			return nil, 0, err
		}
	}
	return compressed, len(lines), nil
}

func appendBase85Line(compressed []byte, s string) ([]byte, error) {
	count := strings.IndexByte(lengths, s[0])
	if count < 1 || len(s) != 1+base85WordChars*((count+base85WordBytes-1)/base85WordBytes) {
		return nil, errPatchBinary
	}
	end := len(compressed) + count
	if end > maxCompressedPatchBytes {
		return nil, errPatchBinary
	}
	for j := 1; j < len(s); j += base85WordChars {
		word, ok := decodeBase85Word(s[j : j+base85WordChars])
		if !ok {
			return nil, errPatchBinary
		}
		compressed = binary.BigEndian.AppendUint32(compressed, word)
	}
	return compressed[:end], nil
}

func decodeBase85Word(chunk string) (uint32, bool) {
	var v uint64
	for k := range base85WordChars {
		digit := strings.IndexByte(alphabet, chunk[k])
		if digit < 0 {
			return 0, false
		}
		v = v*base85Radix + uint64(digit)
	}
	if v > 0xffffffff {
		return 0, false
	}
	return uint32(v), true
}

func (b binaryBlock) apply(src string) (string, error) {
	if !b.delta {
		return string(b.data), nil
	}
	r := bytes.NewReader(b.data)
	base, err := binary.ReadUvarint(r)
	if err != nil || base != uint64(len(src)) {
		return "", errPatchBinary
	}
	size, err := binary.ReadUvarint(r)
	if err != nil || size > maxPatchBinary {
		return "", errPatchBinary
	}
	targetSize := int(size)
	var out strings.Builder
	out.Grow(targetSize)
	for r.Len() > 0 {
		if err := applyGitDeltaOp(r, b.data, src, base, &out); err != nil {
			return "", err
		}
		if out.Len() > targetSize {
			return "", errPatchBinary
		}
	}
	if out.Len() != targetSize {
		return "", errPatchBinary
	}
	return out.String(), nil
}

func applyGitDeltaOp(r *bytes.Reader, deltaData []byte, src string, base uint64, out *strings.Builder) error {
	op, _ := r.ReadByte()
	if op == 0 {
		return errPatchBinary
	}
	if op < gitDeltaCopyFlag {
		if int(op) > r.Len() {
			return errPatchBinary
		}
		i := len(deltaData) - r.Len()
		out.Write(deltaData[i : i+int(op)])
		_, _ = r.Seek(int64(op), io.SeekCurrent)
		return nil
	}
	// Copy has four optional offset bytes followed by three optional length bytes.
	var args [8]byte
	for i := range 7 {
		if op&(1<<i) != 0 {
			var err error
			args[i], err = r.ReadByte()
			if err != nil {
				return errPatchBinary
			}
		}
	}
	off, n := uint64(binary.LittleEndian.Uint32(args[:])), uint64(binary.LittleEndian.Uint32(args[4:]))
	if n == 0 {
		n = gitDeltaDefaultCopySize
	}
	if off > base || n > base-off {
		return errPatchBinary
	}
	out.WriteString(src[off : off+n])
	return nil
}
