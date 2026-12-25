// Package cmdsplit splits shell-like command strings into argv slices without invoking a shell.
package cmdsplit

import (
	"errors"
	"strings"
)

var errUnterminatedQuoteOrEscape = errors.New("unterminated quote or escape in command")

// Split parses single-quoted, double-quoted, and backslash-escaped tokens.
func Split(command string) ([]string, error) {
	var state splitState
	for _, r := range command {
		state.step(r)
	}
	if state.escaped || state.quote != 0 {
		return nil, errUnterminatedQuoteOrEscape
	}
	state.flush()
	return state.arguments, nil
}

type splitState struct {
	arguments []string
	current   strings.Builder
	quote     rune
	escaped   bool
	inToken   bool
}

func (s *splitState) flush() {
	if s.inToken {
		s.arguments = append(s.arguments, s.current.String())
		s.current.Reset()
		s.inToken = false
	}
}

func (s *splitState) step(r rune) {
	if s.escaped {
		s.current.WriteRune(r)
		s.escaped = false
		s.inToken = true
		return
	}
	if r == '\\' && s.quote != '\'' {
		s.escaped = true
		return
	}
	if s.quote != 0 {
		if r == s.quote {
			s.quote = 0
		} else {
			s.current.WriteRune(r)
		}
		return
	}
	switch r {
	case '\'', '"':
		s.quote = r
		s.inToken = true
	case ' ', '\t', '\n', '\r':
		s.flush()
	default:
		s.current.WriteRune(r)
		s.inToken = true
	}
}
