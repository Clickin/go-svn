package client

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"slices"

	"github.com/otuschhoff/go-svn/internal/zlibcompat"
)

const (
	alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz!#$%&()*+-;<=>?@^_" + "`" + "{|}~"
	lengths  = " ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// libsvn_diff/binary_diff.c:90-223,247-277: Git's alphabet (not ASCII85),
// padded big-endian words and a single length letter per 52-byte line.
func writeBinaryPatch(ctx context.Context, w io.Writer, old, next []byte) error {
	if _, err := io.WriteString(w, "GIT binary patch"); err != nil {
		return err
	}
	for _, data := range [][]byte{next, old} {
		compressed, err := zlibcompat.Compress(ctx, data)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "\nliteral %d\n", len(data)); err != nil {
			return err
		}
		if err := writeBase85Lines(w, compressed); err != nil {
			return err
		}
	}
	return nil
}

const (
	// Git binary patch base85 framing: 52 raw bytes per line -> 1 length byte +
	// 13*5 base85 characters + 1 newline = 67 bytes max.
	base85LineBytes  = 52
	base85WordBytes  = 4
	base85WordChars  = 5
	base85Radix      = 85
	base85MaxLineLen = 1 + (base85LineBytes/base85WordBytes)*base85WordChars + 1
)

func writeBase85Lines(w io.Writer, data []byte) error {
	var line [base85MaxLineLen]byte
	for part := range slices.Chunk(data, base85LineBytes) {
		line[0] = lengths[len(part)]
		end := 1
		for word := range slices.Chunk(part, base85WordBytes) {
			var padded [base85WordBytes]byte
			copy(padded[:], word)
			v := binary.BigEndian.Uint32(padded[:])
			for j := base85WordChars - 1; j >= 0; j-- {
				line[end+j] = alphabet[v%base85Radix]
				v /= base85Radix
			}
			end += base85WordChars
		}
		line[end] = '\n'
		if _, err := w.Write(line[:end+1]); err != nil {
			return err
		}
	}
	return nil
}
