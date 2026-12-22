package delta

import (
	"bytes"
	"errors"
	"testing"

	"github.com/otuschhoff/go-svn/svn"
)

func TestApplyWindow(t *testing.T) {
	window := Window{
		SourceLength: 6,
		TargetLength: 16,
		Ops: []Op{
			{Kind: OpSource, Offset: 0, Length: 4},
			{Kind: OpSource, Offset: 4, Length: 2},
			{Kind: OpNew, Offset: 0, Length: 4},
			{Kind: OpTarget, Offset: 6, Length: 6},
		},
		NewData: []byte("wxyz"),
	}
	got, err := ApplyWindow([]byte("abcdef"), window)
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("abcdefwxyzwxyzwx"); !bytes.Equal(got, want) {
		t.Fatalf("ApplyWindow() = %q, want %q", got, want)
	}
}

func TestApplyWindowOverlappingTargetCopy(t *testing.T) {
	window := Window{
		TargetLength: 12,
		Ops: []Op{
			{Kind: OpNew, Offset: 0, Length: 5},
			{Kind: OpTarget, Offset: 0, Length: 7},
		},
		NewData: []byte("world"),
	}
	got, err := ApplyWindow(nil, window)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "worldworldwo" {
		t.Fatalf("ApplyWindow() = %q", got)
	}
}

func TestApplyWindowRejectsInvalidOperations(t *testing.T) {
	tests := []Window{
		{SourceLength: 1, TargetLength: 2, Ops: []Op{{Kind: OpSource, Length: 2}}},
		{TargetLength: 1, Ops: []Op{{Kind: OpTarget, Length: 1}}},
		{TargetLength: 2, Ops: []Op{{Kind: OpNew, Length: 1}}, NewData: []byte("a")},
		{TargetLength: 1, Ops: []Op{{Kind: 99, Length: 1}}},
	}
	for _, window := range tests {
		if _, err := ApplyWindow(make([]byte, window.SourceLength), window); !errors.Is(err, svn.ErrSvndiffInvalidOps) {
			t.Errorf("ApplyWindow(%+v) error = %v", window, err)
		}
	}
}

func TestApplyStreamsWindowsAndChecksMD5(t *testing.T) {
	source := bytes.NewReader([]byte("0123456789"))
	windows := Windows(
		Window{SourceOffset: 2, SourceLength: 3, TargetLength: 3, Ops: []Op{{Kind: OpSource, Length: 3}}},
		Window{TargetLength: 3, Ops: []Op{{Kind: OpNew, Length: 3}}, NewData: []byte("abc")},
	)
	var target bytes.Buffer
	expected := svn.Sum(svn.ChecksumMD5, []byte("234abc"))
	actual, err := Apply(source, &target, windows, &expected)
	if err != nil {
		t.Fatal(err)
	}
	if target.String() != "234abc" || !actual.Equal(expected) {
		t.Fatalf("Apply() wrote %q with checksum %s", target.String(), actual.Hex())
	}
}

func TestApplyRejectsInvalidWindowLengthsWithoutPanic(t *testing.T) {
	tests := []struct {
		name   string
		window Window
		code   svn.Code
	}{
		{"negative source length", Window{SourceLength: -1}, svn.ErrSvndiffInvalidOps},
		{"negative target length", Window{TargetLength: -1}, svn.ErrSvndiffInvalidOps},
		{"oversized source length", Window{SourceLength: MaxWindowSize + 1}, svn.ErrSvndiffCorruptWindow},
		{"oversized target length", Window{TargetLength: MaxWindowSize + 1}, svn.ErrSvndiffCorruptWindow},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := Apply(bytes.NewReader(nil), &out, Windows(tc.window), nil)
			if !errors.Is(err, tc.code) {
				t.Fatalf("Apply(%+v) error = %v, want %v", tc.window, err, tc.code)
			}
		})
	}
	if _, err := Apply(nil, nil, nil, nil); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("Apply(nil windows) error = %v, want ErrIncorrectParams", err)
	}
	expected := svn.Sum(svn.ChecksumMD5, []byte("abc"))
	actual, err := Apply(nil, nil, Windows(Window{TargetLength: 3, Ops: []Op{{Kind: OpNew, Length: 3}}, NewData: []byte("abc")}), &expected)
	if err != nil || !actual.Equal(expected) {
		t.Fatalf("Apply(nil target) = (%s, %v), want %s", actual.Hex(), err, expected.Hex())
	}
}
