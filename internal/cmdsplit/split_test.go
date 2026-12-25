package cmdsplit

import (
	"errors"
	"slices"
	"testing"
)

func TestSplit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"whitespace only", "  \t\r\n  ", nil},
		{"simple words", "ssh -q host", []string{"ssh", "-q", "host"}},
		{"double and single quotes", `ssh -i "key with spaces" 'host alias'`, []string{"ssh", "-i", "key with spaces", "host alias"}},
		{"backslash escapes outside and inside double quotes", `cmd a\ b "c\"d" 'e\f'`, []string{"cmd", "a b", `c"d`, `e\f`}},
		{"empty double-quoted argument preserved", `cmd "" arg`, []string{"cmd", "", "arg"}},
		{"empty single-quoted argument preserved", `cmd '' ''`, []string{"cmd", "", ""}},
		{"adjacent quotes form one token", `a"b"'c'`, []string{"abc"}},
		{"CRLF separators", "cmd\r\narg1\targ2\r", []string{"cmd", "arg1", "arg2"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Split(tc.in)
			if err != nil {
				t.Fatalf("Split(%q) error = %v", tc.in, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Split(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestSplitRejectsUnterminated(t *testing.T) {
	t.Parallel()
	for _, in := range []string{`cmd "unterminated`, `cmd 'unterminated`, `cmd trailing\`} {
		if _, err := Split(in); !errors.Is(err, errUnterminatedQuoteOrEscape) {
			t.Fatalf("Split(%q) error = %v, want errUnterminatedQuoteOrEscape", in, err)
		}
	}
}
