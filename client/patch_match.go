package client

import (
	"cmp"
	"slices"
	"strings"
)

type patchMatch struct {
	patchHunk
	line, fuzz int
	state      byte
}

// Match against the unmodified target; only splice hunks after all offsets
// are known (libsvn_client/patch.c:get_hunk_info, scan_for_match).
func applyHunks(src string, exists bool, hunks []patchHunk, ignore bool) (string, []patchMatch) {
	lines := patchLines(src)
	matcher := &hunkMatcher{src: src, lines: lines, exists: exists, ignore: ignore, matches: make([]patchMatch, 0, len(hunks))}
	for _, h := range hunks {
		matcher.matches = append(matcher.matches, matcher.matchHunk(h))
	}
	slices.SortStableFunc(matcher.matches, func(a, b patchMatch) int {
		if a.state != 'U' || b.state != 'U' {
			return cmp.Compare(b.line, a.line)
		}
		return cmp.Compare(a.line, b.line)
	})
	return spliceHunks(src, lines, matcher.matches), matcher.matches
}

type hunkMatcher struct {
	src         string
	lines       []string
	exists      bool
	ignore      bool
	offset      int
	previousEnd int
	matches     []patchMatch
}

func (hm *hunkMatcher) equal(h patchHunk, line int, want []string, fuzz int) bool {
	if line < 1 || line-1+len(want) > len(hm.lines) {
		return false
	}
	for j, s := range want {
		if (j < fuzz && h.leading > fuzz) || (j >= len(want)-fuzz && h.trailing > fuzz) {
			continue
		}
		a, b := noEOL(s), noEOL(hm.lines[line-1+j])
		if a != b && (!hm.ignore || !slices.Equal(strings.Fields(a), strings.Fields(b))) {
			return false
		}
	}
	return true
}

func (hm *hunkMatcher) fits(h patchHunk, line, fuzz int) bool {
	if !hm.equal(h, line, h.old, fuzz) {
		return false
	}
	for _, prev := range hm.matches {
		if prev.state == 'U' && line < prev.line+len(prev.old) && prev.line < line+len(h.old) {
			return false
		}
	}
	return true
}

func (hm *hunkMatcher) matchHunk(h patchHunk) patchMatch {
	m := patchMatch{patchHunk: h, state: 'C'}
	switch {
	case h.start == 0:
		return hm.matchNewFileHunk(h, m)
	case !hm.exists:
		if h.next == 0 {
			m.state = 'G'
		}
		return m
	default:
		return hm.matchExistingHunk(h, m)
	}
}

func (hm *hunkMatcher) matchNewFileHunk(h patchHunk, m patchMatch) patchMatch {
	if h.penalty != 0 || len(h.old) != 0 {
		return m
	}
	if !hm.exists || hm.src == "" {
		m.line, m.state = 1, 'U'
	} else if len(hm.lines) == len(h.new) && hm.equal(h, 1, h.new, 0) {
		m.state = 'G'
	}
	return m
}

func (hm *hunkMatcher) matchExistingHunk(h patchHunk, m patchMatch) patchMatch {
	for f := h.penalty; f <= 2; f++ {
		fuzz := f - h.penalty
		center := h.start + hm.offset
		if f == 0 && (h.leading == 0 || h.trailing == 0) && len(h.new) > len(h.old) && hm.equal(h, h.next, h.new, 0) {
			m.state = 'G'
			return m
		}
		switch {
		case hm.fits(h, center, fuzz):
			m.line = center
		case f == 0 && len(h.new) > 0 && hm.equal(h, h.next, h.new, 0):
			m.state = 'G'
			return m
		default:
			m.line = hm.scanClosest(h, center, fuzz)
		}
		if m.line != 0 {
			m.state = 'U'
			m.fuzz = f
			hm.offset = m.line - h.start
			hm.previousEnd = m.line + len(h.old)
			return m
		}
	}
	return m
}

func (hm *hunkMatcher) scanClosest(h patchHunk, center, fuzz int) int {
	best := 0
	for i := 1; i <= len(hm.lines)+1; i++ {
		curDist := max(i-center, center-i)
		bestDist := max(best-center, center-best)
		better := best == 0 || curDist < bestDist || best < hm.previousEnd && i >= hm.previousEnd && curDist == bestDist
		if better && hm.fits(h, i, fuzz) {
			best = i
		}
	}
	return best
}

func spliceHunks(src string, lines []string, matches []patchMatch) string {
	var out strings.Builder
	out.Grow(len(src))
	pos := 0
	for _, m := range matches {
		if m.state != 'U' || m.line-1 < pos {
			continue
		}
		f := m.fuzz - m.penalty
		left, right := 0, 0
		if m.leading > f {
			left = f
		}
		if m.trailing > f {
			right = f
		}
		for _, s := range lines[pos : m.line-1+left] {
			out.WriteString(s)
		}
		for _, s := range m.new[left : len(m.new)-right] {
			out.WriteString(s)
		}
		pos = m.line - 1 + len(m.old) - right
	}
	for _, s := range lines[pos:] {
		out.WriteString(s)
	}
	return out.String()
}
