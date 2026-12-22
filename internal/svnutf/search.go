// Package svnutf implements Subversion 1.15's Unicode search.
package svnutf

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/otuschhoff/go-svn/internal/apr"
)

//go:generate go run generate.go -src $SVN_SRC

// SearchKey implements libsvn_subr/utf8proc.c:102,149-174,238-249:
// STABLE | DECOMPOSE | CASEFOLD | STRIPMARK, then STABLE | COMPOSE.
func SearchKey(s string) (string, bool) {
	if ascii, ok, handled := asciiSearchKey(s); handled {
		return ascii, ok
	}
	if !utf8.ValidString(s) {
		return "", false
	}
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
		} else {
			i := sort.Search(len(ranges), func(i int) bool { return ranges[i].hi >= r })
			if i < len(ranges) && ranges[i].lo <= r {
				span := ranges[i]
				switch {
				case span.to == 0:
					continue
				case span.to < 0:
					for _, c := range expansions[-span.to-1] {
						out = compose(out, c)
					}
					continue
				default:
					r = span.to + r - span.lo
				}
			}
		}
		out = compose(out, r)
	}
	return string(out), true
}

// asciiSearchKey handles pure-ASCII inputs without []rune expansion or table lookups.
func asciiSearchKey(s string) (string, bool, bool) {
	hasUpper := false
	for i := range len(s) {
		c := s[i]
		if c >= utf8.RuneSelf {
			return "", false, false
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return s, true, true
	}
	buf := make([]byte, len(s))
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	return string(buf), true, true
}

// After STRIPMARK only Hangul can compose (checked by the generator).
// utf8proc/utf8proc.c:407-419,603-629. A precomposed syllable's L,V[,T]
// always recombine unchanged; only a following T can extend an LV.
func compose(out []rune, r rune) []rune {
	if len(out) != 0 {
		i := len(out) - 1
		prev := out[i]
		switch {
		case prev >= 0x1100 && prev < 0x1100+19 && r >= 0x1161 && r < 0x1161+21:
			out[i] = 0xac00 + ((prev-0x1100)*21+r-0x1161)*28
			return out
		case prev >= 0xac00 && prev < 0xac00+11172 && (prev-0xac00)%28 == 0 && r >= 0x11a7 && r < 0x11a7+28:
			out[i] += r - 0x11a7
			return out
		}
	}
	return append(out, r)
}

// Matches implements libsvn_subr/utf8proc.c:252-275. Patterns arrive
// transformed by the client; the server transforms only the basename.
func Matches(patterns []string, name string) bool {
	if patterns == nil {
		return true
	}
	name, ok := SearchKey(name[strings.LastIndexByte(name, '/')+1:])
	if !ok {
		return false
	}
	for _, pattern := range patterns {
		if apr.Match(pattern, name) {
			return true
		}
	}
	return false
}
