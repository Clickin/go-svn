package client

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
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
	var compressed []byte
	i := 1
	for ; i < len(lines); i++ {
		s := noEOL(lines[i])
		// svn diff may start the next file immediately after the reverse block.
		if s == "" || strings.HasPrefix(s, "Index: ") || strings.HasPrefix(s, "diff --git ") || strings.HasPrefix(s, "Property changes on: ") {
			break
		}
		count := strings.IndexByte(lengths, s[0])
		if count < 1 || len(s) != 1+base85WordChars*((count+base85WordBytes-1)/base85WordBytes) {
			return block, 0, errPatchBinary
		}
		end := len(compressed) + count
		if end > maxCompressedPatchBytes {
			return block, 0, errPatchBinary
		}
		for j := 1; j < len(s); j += base85WordChars {
			var v uint64
			for k := range base85WordChars {
				digit := strings.IndexByte(alphabet, s[j+k])
				if digit < 0 {
					return block, 0, errPatchBinary
				}
				v = v*base85Radix + uint64(digit)
			}
			if v > 0xffffffff {
				return block, 0, errPatchBinary
			}
			compressed = binary.BigEndian.AppendUint32(compressed, uint32(v))
		}
		compressed = compressed[:end]
	}
	r, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return block, 0, err
	}
	defer func() { _ = r.Close() }()
	block.data, err = io.ReadAll(io.LimitReader(r, int64(n)+1))
	if err != nil || len(block.data) != n {
		return block, 0, errPatchBinary
	}
	return block, i, nil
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
		op, _ := r.ReadByte()
		if op == 0 {
			return "", errPatchBinary
		}
		if op < gitDeltaCopyFlag {
			if int(op) > r.Len() {
				return "", errPatchBinary
			}
			i := len(b.data) - r.Len()
			out.Write(b.data[i : i+int(op)])
			_, _ = r.Seek(int64(op), io.SeekCurrent)
			if out.Len() > targetSize {
				return "", errPatchBinary
			}
			continue
		}
		// Copy has four optional offset bytes followed by three optional length bytes.
		var args [8]byte
		for i := range 7 {
			if op&(1<<i) != 0 {
				args[i], err = r.ReadByte()
				if err != nil {
					return "", errPatchBinary
				}
			}
		}
		off, n := uint64(binary.LittleEndian.Uint32(args[:])), uint64(binary.LittleEndian.Uint32(args[4:]))
		if n == 0 {
			n = gitDeltaDefaultCopySize
		}
		if off+n > base {
			return "", errPatchBinary
		}
		out.WriteString(src[off : off+n])
		if out.Len() > targetSize {
			return "", errPatchBinary
		}
	}
	if out.Len() != targetSize {
		return "", errPatchBinary
	}
	return out.String(), nil
}
