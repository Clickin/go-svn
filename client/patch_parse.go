package client

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/svn"
)

const (
	// maxPatchStreamBytes bounds raw patch streams before splitting lines.
	maxPatchStreamBytes    = maxPatchBinary
	fileHunkMarker         = "@@"
	propHunkMarker         = "##"
	gitDiffHeaderPrefix    = "diff --git a/"
	unifiedOldHeaderPrefix = "--- "
	unifiedNewHeaderPrefix = "+++ "
	propChangesPrefix      = "Property changes on: "
)

var errPatchTooLarge = errors.New("patch stream exceeds maximum size")

// As in libsvn_diff/parse-diff.c, keep the original diff lines for rejects,
// and separate original/modified views for forward and reverse matching.
type patchHunk struct {
	start, next, leading, trailing, penalty int
	old, new                                []string
	raw                                     string
}

func (h patchHunk) header(prop string) string {
	m := fileHunkMarker
	if prop != "" {
		m = propHunkMarker
	}
	return fmt.Sprintf("%s -%d,%d +%d,%d %s", m, h.start, len(h.old), h.next, len(h.new), m)
}

type filePatch struct {
	old, new, oldMode, newMode          string
	git, move, copy, undoCopy, add, del bool
	hunks                               map[string][]patchHunk
	binary                              []binaryBlock
}

func patchLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := make([]string, 0, strings.Count(s, "\n")+1)
	for len(s) > 0 {
		i := strings.IndexAny(s, "\r\n")
		if i < 0 {
			return append(lines, s)
		}
		i++
		if s[i-1] == '\r' && i < len(s) && s[i] == '\n' {
			i++
		}
		lines = append(lines, s[:i])
		s = s[i:]
	}
	return lines
}

func patchLinesReader(r io.Reader) ([]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxPatchStreamBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read patch stream: %w", err)
	}
	if len(data) > maxPatchStreamBytes {
		return nil, errPatchTooLarge
	}
	return patchLines(string(data)), nil
}
func noEOL(s string) string { return strings.TrimRight(s, "\r\n") }

var patchHeader = regexp.MustCompile(`^(` + fileHunkMarker + `|` + propHunkMarker + `) -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? (` + fileHunkMarker + `|` + propHunkMarker + `)`)

func readPatchHunk(lines []string, m []string, o PatchOptions) (patchHunk, int) {
	nums, ok := parseHunkHeaderNums(m)
	if !ok {
		return patchHunk{}, 0
	}
	state := &hunkParser{h: patchHunk{start: nums[0], next: nums[2]}, nums: nums, opts: o}
	consumed := state.consume(lines)
	if o.ReverseDiff {
		state.h.start, state.h.next = state.h.next, state.h.start
		nums[1], nums[3] = nums[3], nums[1]
	}
	state.h.penalty = max(nums[1]-len(state.h.old), len(state.h.old)-nums[1], nums[3]-len(state.h.new), len(state.h.new)-nums[3])
	state.h.raw = state.raw.String()
	return state.h, consumed
}

func parseHunkHeaderNums(m []string) ([4]int, bool) {
	nums := [4]int{0, 1, 0, 1}
	for i, s := range m[2:6] {
		if s == "" {
			continue
		}
		n, err := strconv.ParseUint(s, 10, 31)
		if err != nil {
			return nums, false
		}
		nums[i] = int(n)
	}
	return nums, true
}

type hunkParser struct {
	h       patchHunk
	nums    [4]int
	opts    PatchOptions
	raw     strings.Builder
	last    byte
	changed bool
}

func (hp *hunkParser) consume(lines []string) int {
	for i, line := range lines {
		if !hp.consumeLine(line) {
			return i
		}
	}
	return len(lines)
}

func (hp *hunkParser) consumeLine(line string) bool {
	if len(line) == 0 {
		return false
	}
	c := line[0]
	body := line[1:]
	if noEOL(line) == line {
		body += "\n"
	}
	if c == '\\' && hp.last != 0 {
		hp.stripTrailingEOL()
		hp.raw.WriteString(line)
		return true
	}
	c, body, ok := hp.classifyLine(c, body, line)
	if !ok {
		return false
	}
	if hp.opts.ReverseDiff && c != ' ' {
		if c == '-' {
			c = '+'
		} else {
			c = '-'
		}
		line = string(c) + body
	}
	hp.recordLine(c, body, line)
	return true
}

func (hp *hunkParser) stripTrailingEOL() {
	if hp.last != '+' && len(hp.h.old) > 0 {
		j := len(hp.h.old) - 1
		hp.h.old[j] = noEOL(hp.h.old[j])
	}
	if hp.last != '-' && len(hp.h.new) > 0 {
		j := len(hp.h.new) - 1
		hp.h.new[j] = noEOL(hp.h.new[j])
	}
}

func (hp *hunkParser) classifyLine(c byte, body, line string) (byte, string, bool) {
	oldCount, newCount := len(hp.h.old), len(hp.h.new)
	if hp.opts.ReverseDiff {
		oldCount, newCount = newCount, oldCount
	}
	if c != ' ' && c != '-' && c != '+' {
		if oldCount >= hp.nums[1] || newCount >= hp.nums[3] || (!hp.opts.IgnoreWhitespace && noEOL(line) != "") || strings.HasPrefix(line, fileHunkMarker) || strings.HasPrefix(line, propHunkMarker) {
			return 0, "", false
		}
		c = ' '
		body = line
	}
	if (oldCount >= hp.nums[1] && strings.HasPrefix(line, "--")) || (newCount >= hp.nums[3] && strings.HasPrefix(line, "++")) {
		return 0, "", false
	}
	return c, body, true
}

func (hp *hunkParser) recordLine(c byte, body, line string) {
	hp.raw.WriteString(line)
	hp.last = c
	if c == ' ' {
		if hp.changed {
			hp.h.trailing++
		} else {
			hp.h.leading++
		}
	} else {
		hp.changed = true
		hp.h.trailing = 0
	}
	if c != '+' {
		hp.h.old = append(hp.h.old, body)
	}
	if c != '-' {
		hp.h.new = append(hp.h.new, body)
	}
}

// parse_pretty_mergeinfo_line: the localized verb is not part of the
// merge source. Only literal ## property diffs can be installed by patch.c.
func prettyMergeinfo(line string) bool {
	slash, colon := strings.IndexByte(line, '/'), strings.LastIndex(line, ":r")
	if slash < 1 || colon < slash || line[0] != ' ' {
		return false
	}
	revs := strings.Fields(line[colon+2:])
	if len(revs) == 0 {
		return false
	}
	_, err := mergeinfo.Parse(line[slash:colon+1] + revs[0])
	return err == nil
}

func symlinkMode(mode string) bool {
	return len(mode) == 6 && strings.HasPrefix(mode, "120")
}

func parsePatch(data string, o PatchOptions) ([]filePatch, error) {
	return parsePatchLines(patchLines(data), o)
}

func parsePatchReader(r io.Reader, o PatchOptions) ([]filePatch, error) {
	lines, err := patchLinesReader(r)
	if err != nil {
		return nil, err
	}
	return parsePatchLines(lines, o)
}

type patchParser struct {
	lines  []string
	opts   PatchOptions
	out    []filePatch
	cur    *filePatch
	prop   string
	paired bool
}

func (pp *patchParser) begin(a, b string, git bool) {
	pp.out = append(pp.out, filePatch{old: a, new: b, git: git, hunks: make(map[string][]patchHunk)})
	pp.cur = &pp.out[len(pp.out)-1]
	pp.prop = ""
	pp.paired = false
}

func parsePatchLines(lines []string, o PatchOptions) ([]filePatch, error) {
	pp := patchParser{lines: lines, opts: o}
	for i := 0; i < len(lines); i++ {
		nextIdx, err := pp.parseLine(i)
		if err != nil {
			return nil, err
		}
		i = nextIdx
	}
	for i := range pp.out {
		if err := finalizeFilePatch(&pp.out[i], o); err != nil {
			return nil, err
		}
	}
	return pp.out, nil
}

func (pp *patchParser) parseLine(i int) (int, error) {
	line := noEOL(pp.lines[i])
	key, val, _ := strings.Cut(line, " ")
	if gitPaths, ok := strings.CutPrefix(line, gitDiffHeaderPrefix); ok {
		if a, b, hasSep := strings.Cut(gitPaths, " b/"); hasSep {
			pp.begin(a, b, true)
		}
		return i, nil
	}
	if name, ok := strings.CutPrefix(line, propChangesPrefix); ok {
		if pp.cur == nil || pp.prop != "" {
			pp.begin(name, name, false)
		}
		pp.prop = ""
		return i, nil
	}
	switch {
	case strings.HasPrefix(line, "Index: "):
		pp.cur = nil
		return i, nil
	case strings.HasPrefix(line, unifiedOldHeaderPrefix) && i+1 < len(pp.lines) && strings.HasPrefix(pp.lines[i+1], unifiedNewHeaderPrefix):
		pp.openUnifiedHeader(val, pp.lines[i+1])
		return i + 1, nil
	case pp.cur == nil:
		return i, nil
	case key == "Added:" || key == "Modified:" || key == "Deleted:":
		pp.prop = strings.TrimSpace(val)
		return i, nil
	case strings.HasPrefix(line, fileHunkMarker) || strings.HasPrefix(line, propHunkMarker):
		return pp.parseHunkAt(i, line)
	case !pp.cur.git:
		return i, nil
	default:
		return pp.parseGitLine(i, line, key, val)
	}
}

func (pp *patchParser) openUnifiedHeader(oldVal, nextLine string) {
	a, _, _ := strings.Cut(oldVal, "\t")
	b, _, _ := strings.Cut(strings.TrimPrefix(noEOL(nextLine), unifiedNewHeaderPrefix), "\t")
	if pp.cur == nil || !pp.cur.git || pp.paired {
		pp.begin(a, b, false)
	} else if !pp.cur.move && !pp.cur.copy {
		pp.cur.old = strings.TrimPrefix(a, "a/")
		pp.cur.new = strings.TrimPrefix(b, "b/")
	}
	pp.paired = true
}

func (pp *patchParser) parseHunkAt(i int, line string) (int, error) {
	m := patchHeader.FindStringSubmatch(line)
	if m == nil || m[1] != m[6] {
		if pp.cur.del || pp.cur.add || pp.cur.move || pp.cur.copy {
			return i, fmt.Errorf("invalid patch hunk header: %s", line)
		}
		return i, nil
	}
	if m[1] == fileHunkMarker {
		pp.prop = ""
	} else if pp.prop == "" {
		return i, nil
	}
	// Apache parses pretty-printed mergeinfo separately, not as literal property text.
	if pp.prop == props.Mergeinfo && i+1 < len(pp.lines) && prettyMergeinfo(pp.lines[i+1]) {
		return i, nil
	}
	h, n := readPatchHunk(pp.lines[i+1:], m, pp.opts)
	if n > 0 {
		pp.cur.hunks[pp.prop] = append(pp.cur.hunks[pp.prop], h)
		i += n
	}
	return i, nil
}

func (pp *patchParser) parseGitLine(i int, line, key, val string) (int, error) {
	if line == "GIT binary patch" {
		return pp.parseGitBinary(i)
	}
	if key == "rename" || key == "copy" {
		if src, ok := strings.CutPrefix(val, "from "); ok {
			pp.cur.old = trimCopyRev(src, key == "copy")
			pp.cur.move = key == "rename"
			pp.cur.copy = key == "copy"
		} else if dst, ok := strings.CutPrefix(val, "to "); ok {
			pp.cur.new = dst
		}
		return i, nil
	}
	if mode, ok := strings.CutPrefix(line, "new file mode "); ok {
		pp.cur.add, pp.cur.newMode = true, mode
		return i, nil
	}
	if mode, ok := strings.CutPrefix(line, "deleted file mode "); ok {
		pp.cur.del, pp.cur.oldMode = true, mode
		return i, nil
	}
	if mode, ok := strings.CutPrefix(line, "old mode "); ok {
		pp.cur.oldMode = mode
		return i, nil
	}
	if mode, ok := strings.CutPrefix(line, "new mode "); ok {
		pp.cur.newMode = mode
		return i, nil
	}
	if key == "index" && pp.cur.oldMode == "" {
		if fields := strings.Fields(val); len(fields) == 2 {
			pp.cur.oldMode, pp.cur.newMode = fields[1], fields[1]
		}
	}
	return i, nil
}

func trimCopyRev(raw string, isCopy bool) string {
	if !isCopy {
		return raw
	}
	if at := strings.LastIndexByte(raw, '@'); at >= 0 {
		if _, err := strconv.ParseUint(raw[at+1:], 10, 64); err == nil {
			return raw[:at]
		}
	}
	return raw
}

func (pp *patchParser) parseGitBinary(i int) (int, error) {
	if len(pp.cur.binary) > 0 || len(pp.cur.hunks[""]) > 0 {
		return i, errPatchBinary
	}
	for range 2 {
		i++
		block, n, err := readBinaryBlock(pp.lines[i:])
		if err != nil {
			return i, err
		}
		pp.cur.binary = append(pp.cur.binary, block)
		i += n
		if len(pp.cur.binary) == 2 {
			return i - 1, nil
		}
		if i >= len(pp.lines) || noEOL(pp.lines[i]) != "" {
			return i, errors.New("missing reverse binary patch")
		}
	}
	return i, nil
}

func finalizeFilePatch(p *filePatch, o PatchOptions) error {
	if len(p.binary) > 0 && len(p.hunks[""]) > 0 {
		return errPatchBinary
	}
	p.add = p.add || p.old == "/dev/null"
	p.del = p.del || p.new == "/dev/null"
	if o.ReverseDiff {
		applyReverseFilePatch(p)
	}
	for _, name := range []string{props.Special, props.Executable} {
		if err := synthesizeModeHunk(p, name); err != nil {
			return err
		}
	}
	return nil
}

func applyReverseFilePatch(p *filePatch) {
	p.old, p.new = p.new, p.old
	p.oldMode, p.newMode = p.newMode, p.oldMode
	p.add, p.del = p.del, p.add
	if len(p.binary) == 2 {
		p.binary[0], p.binary[1] = p.binary[1], p.binary[0]
	}
	if p.copy {
		p.undoCopy = true
		p.copy = false
		p.del = true
		p.new = "/dev/null"
	}
}

func synthesizeModeHunk(p *filePatch, name string) error {
	oldSet, newSet := symlinkMode(p.oldMode), symlinkMode(p.newMode)
	if name == props.Executable {
		oldSet, newSet = strings.HasSuffix(p.oldMode, "755"), strings.HasSuffix(p.newMode, "755")
	}
	if oldSet == newSet {
		return nil
	}
	if hs := p.hunks[name]; len(hs) > 0 {
		if newSet != (hs[0].next != 0) {
			return svn.NewError(svn.ErrInvalidInput, fmt.Sprintf("Invalid patch: specifies contradicting mode changes and %s changes (for '%s')", name, p.target()))
		}
		return nil
	}
	h := patchHunk{next: 1, new: []string{"*"}}
	if oldSet {
		h = patchHunk{start: 1, old: []string{"*"}}
	}
	p.hunks[name] = []patchHunk{h}
	return nil
}
