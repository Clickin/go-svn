package client

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/svn"
)

// As in libsvn_diff/parse-diff.c, keep the original diff lines for rejects,
// and separate original/modified views for forward and reverse matching.
type patchHunk struct {
	start, next, leading, trailing, penalty int
	old, new                                []string
	raw                                     string
}

func (h patchHunk) header(prop string) string {
	m := "@@"
	if prop != "" {
		m = "##"
	}
	return fmt.Sprintf("%s -%d,%d +%d,%d %s", m, h.start, len(h.old), h.next, len(h.new), m)
}

type filePatch struct {
	old, new, oldMode, newMode          string
	git, move, copy, undoCopy, add, del bool
	hunks                               map[string][]patchHunk
	binary                              []binaryBlock
}

func patchLines(s string) (lines []string) {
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
	return
}
func noEOL(s string) string { return strings.TrimRight(s, "\r\n") }

var patchHeader = regexp.MustCompile(`^(@@|##) -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? (@@|##)`)

func readPatchHunk(lines []string, m []string, o PatchOptions) (patchHunk, int) {
	var h patchHunk
	nums := [4]int{0, 1, 0, 1}
	for i, s := range m[2:6] {
		if s != "" {
			n, err := strconv.ParseUint(s, 10, 31)
			if err != nil {
				return h, 0
			}
			nums[i] = int(n)
		}
	}
	h.start, h.next = nums[0], nums[2]
	var raw strings.Builder
	var last byte
	changed := false
	i := 0
	for ; i < len(lines); i++ {
		line := lines[i]
		c := line[0]
		body := line[1:]
		if noEOL(line) == line {
			body += "\n"
		}
		if c == '\\' && last != 0 {
			if last != '+' {
				j := len(h.old) - 1
				h.old[j] = noEOL(h.old[j])
			}
			if last != '-' {
				j := len(h.new) - 1
				h.new[j] = noEOL(h.new[j])
			}
			raw.WriteString(line)
			continue
		}
		oldCount, newCount := len(h.old), len(h.new)
		if o.ReverseDiff {
			oldCount, newCount = newCount, oldCount
		}
		if c != ' ' && c != '-' && c != '+' {
			if oldCount >= nums[1] || newCount >= nums[3] || (!o.IgnoreWhitespace && noEOL(line) != "") || strings.HasPrefix(line, "@@") || strings.HasPrefix(line, "##") {
				break
			}
			c = ' '
			body = line
		}
		if (oldCount >= nums[1] && strings.HasPrefix(line, "--")) || (newCount >= nums[3] && strings.HasPrefix(line, "++")) {
			break
		}
		if o.ReverseDiff && c != ' ' {
			if c == '-' {
				c = '+'
			} else {
				c = '-'
			}
			line = string(c) + body
		}
		raw.WriteString(line)
		last = c
		if c == ' ' {
			if changed {
				h.trailing++
			} else {
				h.leading++
			}
		} else {
			changed = true
			h.trailing = 0
		}
		if c != '+' {
			h.old = append(h.old, body)
		}
		if c != '-' {
			h.new = append(h.new, body)
		}
	}
	if o.ReverseDiff {
		h.start, h.next = h.next, h.start
		nums[1], nums[3] = nums[3], nums[1]
	}
	h.penalty = max(nums[1]-len(h.old), len(h.old)-nums[1], nums[3]-len(h.new), len(h.new)-nums[3])
	h.raw = raw.String()
	return h, i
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
	var out []filePatch
	var p *filePatch
	var prop string
	var paired bool
	begin := func(a, b string, git bool) {
		out = append(out, filePatch{old: a, new: b, git: git, hunks: make(map[string][]patchHunk)})
		p = &out[len(out)-1]
		prop = ""
		paired = false
	}
	lines := patchLines(data)
	for i := 0; i < len(lines); i++ {
		line := noEOL(lines[i])
		key, val, _ := strings.Cut(line, " ")
		switch {
		case strings.HasPrefix(line, "Index: "):
			p = nil
		case strings.HasPrefix(line, "diff --git a/"):
			a, b, ok := strings.Cut(line[13:], " b/")
			if ok {
				begin(a, b, true)
			}
		case strings.HasPrefix(line, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ "):
			a, _, _ := strings.Cut(val, "\t")
			i++
			b, _, _ := strings.Cut(noEOL(lines[i][4:]), "\t")
			if p == nil || !p.git || paired {
				begin(a, b, false)
			} else if !p.move && !p.copy {
				p.old = strings.TrimPrefix(a, "a/")
				p.new = strings.TrimPrefix(b, "b/")
			}
			paired = true
		case strings.HasPrefix(line, "Property changes on: "):
			if p == nil || prop != "" {
				name := strings.TrimPrefix(line, "Property changes on: ")
				begin(name, name, false)
			}
			prop = ""
		case p == nil:
			continue
		case key == "Added:" || key == "Modified:" || key == "Deleted:":
			prop = strings.TrimSpace(val)
		case strings.HasPrefix(line, "@@") || strings.HasPrefix(line, "##"):
			m := patchHeader.FindStringSubmatch(line)
			if m == nil || m[1] != m[6] {
				if p.del || p.add || p.move || p.copy {
					return nil, fmt.Errorf("invalid patch hunk header: %s", line)
				}
				continue
			}
			if m[1] == "@@" {
				prop = ""
			} else if prop == "" {
				continue
			}
			// Apache parses pretty-printed mergeinfo separately, not as literal property text.
			if prop == props.Mergeinfo && i+1 < len(lines) && prettyMergeinfo(lines[i+1]) {
				continue
			}
			h, n := readPatchHunk(lines[i+1:], m, o)
			if n > 0 {
				p.hunks[prop] = append(p.hunks[prop], h)
				i += n
			}
		case !p.git:
			continue
		case line == "GIT binary patch":
			if len(p.binary) > 0 || len(p.hunks[""]) > 0 {
				return nil, errPatchBinary
			}
			for range 2 {
				i++
				block, n, err := readBinaryBlock(lines[i:])
				if err != nil {
					return nil, err
				}
				p.binary = append(p.binary, block)
				i += n
				if len(p.binary) == 2 {
					i--
					break
				}
				if i >= len(lines) || noEOL(lines[i]) != "" {
					return nil, fmt.Errorf("missing reverse binary patch")
				}
			}
		case strings.HasPrefix(val, "from ") && (key == "rename" || key == "copy"):
			p.old = val[5:]
			p.move = key == "rename"
			p.copy = key == "copy"
			if at := strings.LastIndexByte(p.old, '@'); p.copy && at >= 0 {
				if _, err := strconv.ParseUint(p.old[at+1:], 10, 64); err == nil {
					p.old = p.old[:at]
				}
			}
		case strings.HasPrefix(val, "to ") && (key == "rename" || key == "copy"):
			p.new = val[3:]
		case strings.HasPrefix(line, "new file mode "):
			p.add = true
			p.newMode = line[14:]
		case strings.HasPrefix(line, "deleted file mode "):
			p.del = true
			p.oldMode = line[18:]
		case strings.HasPrefix(line, "old mode "):
			p.oldMode = line[9:]
		case strings.HasPrefix(line, "new mode "):
			p.newMode = line[9:]
		case key == "index":
			if fields := strings.Fields(val); len(fields) == 2 && p.oldMode == "" {
				p.oldMode = fields[1]
				p.newMode = fields[1]
			}
		}
	}
	for i := range out {
		p := &out[i]
		if len(p.binary) > 0 && len(p.hunks[""]) > 0 {
			return nil, errPatchBinary
		}
		p.add = p.add || p.old == "/dev/null"
		p.del = p.del || p.new == "/dev/null"
		if o.ReverseDiff {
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
		for _, name := range []string{props.Special, props.Executable} {
			oldSet, newSet := symlinkMode(p.oldMode), symlinkMode(p.newMode)
			if name == props.Executable {
				oldSet, newSet = strings.HasSuffix(p.oldMode, "755"), strings.HasSuffix(p.newMode, "755")
			}
			if oldSet == newSet {
				continue
			}
			if hs := p.hunks[name]; len(hs) > 0 {
				if newSet != (hs[0].next != 0) {
					return nil, svn.NewError(svn.ErrInvalidInput, fmt.Sprintf("Invalid patch: specifies contradicting mode changes and %s changes (for '%s')", name, p.target()))
				}
				continue
			}
			h := patchHunk{next: 1, new: []string{"*"}}
			if oldSet {
				h = patchHunk{start: 1, old: []string{"*"}}
			}
			p.hunks[name] = []patchHunk{h}
		}
	}
	return out, nil
}
