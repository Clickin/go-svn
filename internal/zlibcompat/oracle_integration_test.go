//go:build integration

package zlibcompat

import (
	"bytes"
	"compress/zlib"
	"context"
	"io"
	"math/rand"
	"os/exec"
	"testing"
)

func TestPython(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	r := rand.New(rand.NewSource(29))
	for _, n := range []int{0, 1, 2, 3, 17, 257, 1024, 16383, 32768, 65536, 100001, 1 << 20} {
		data := make([]byte, n)
		r.Read(data)
		for _, mask := range []byte{255, 31, 3, 0} {
			for i := range data {
				data[i] &= mask
			}
			cmd := exec.Command(python, "-c", "import sys,zlib;sys.stdout.buffer.write(zlib.compress(sys.stdin.buffer.read()))")
			cmd.Stdin = bytes.NewReader(data)
			want, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			got, err := Compress(context.Background(), data)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				i := 0
				for i < min(len(got), len(want)) && got[i] == want[i] {
					i++
				}
				t.Errorf("size %d mask %d mismatch at %d lengths %d/%d", n, mask, i, len(got), len(want))
			}
			z, err := zlib.NewReader(bytes.NewReader(got))
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := io.ReadAll(z)
			z.Close()
			if err != nil || !bytes.Equal(data, decoded) {
				t.Fatal(n, mask, err)
			}
		}
	}
}
