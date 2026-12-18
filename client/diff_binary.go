package client

import (
	"context"
	"fmt"
	"io"

	"github.com/otuschhoff/go-svn/internal/zlibcompat"
)

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz!#$%&()*+-;<=>?@^_" + "`" + "{|}~"
const lengths = " ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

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
		var line [67]byte
		for len(compressed) > 0 {
			n := min(52, len(compressed))
			line[0] = lengths[n]
			end := 1
			for i := 0; i < n; i += 4 {
				var v uint32
				for j := range 4 {
					v <<= 8
					if i+j < n {
						v |= uint32(compressed[i+j])
					}
				}
				for j := 4; j >= 0; j-- {
					line[end+j] = alphabet[v%85]
					v /= 85
				}
				end += 5
			}
			line[end] = '\n'
			if _, err := w.Write(line[:end+1]); err != nil {
				return err
			}
			compressed = compressed[n:]
		}
	}
	return nil
}
