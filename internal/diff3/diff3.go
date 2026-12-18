package diff3

import (
	"bytes"
	"slices"

	"github.com/otuschhoff/go-svn/internal/diff"
	"github.com/otuschhoff/go-svn/props"
)

type Result struct {
	Contents   []byte
	Conflicted bool
}

type hunk struct {
	start, end int
	lines      []string
}

// TranslateEOL keeps the three inputs and conflict markers in the same style.
func TranslateEOL(style string, texts ...*[]byte) error {
	if style == "" {
		return nil
	}
	for _, data := range texts {
		var buf bytes.Buffer
		if err := props.Translate(bytes.NewReader(*data), &buf, style, nil, false, true); err != nil {
			return err
		}
		*data = buf.Bytes()
	}
	return nil
}

func Merge(base, mine, theirs []byte, oldLabel, newLabel string) Result {
	return MergeWithOptions(base, mine, theirs, ".mine", oldLabel, newLabel, diff.Options{})
}

func MergeWithOptions(base, mine, theirs []byte, mineLabel, oldLabel, newLabel string, options diff.Options) Result {
	return MergeWithFavor(base, mine, theirs, mineLabel, oldLabel, newLabel, options, Markers)
}

type Favor int

const (
	Markers Favor = iota
	Mine
	Theirs
)

// Select conflicting hunks before rendering markers: a side may lack a final newline.
func MergeWithFavor(base, mine, theirs []byte, mineLabel, oldLabel, newLabel string, options diff.Options, favor Favor) Result {
	baseLines := diff.Lines(base)
	var local []string
	if options.IgnoreSpaceChange || options.IgnoreAllSpace || options.IgnoreEOL {
		local = diff.Lines(mine)
	}
	mineHunks := differences(base, mine, options, baseLines, local)
	theirHunks := differences(base, theirs, options, nil, nil)
	var output bytes.Buffer
	position, mineIndex, theirIndex := 0, 0, 0
	conflicted := false
	for mineIndex < len(mineHunks) || theirIndex < len(theirHunks) {
		next := len(baseLines)
		if mineIndex < len(mineHunks) && mineHunks[mineIndex].start < next {
			next = mineHunks[mineIndex].start
		}
		if theirIndex < len(theirHunks) && theirHunks[theirIndex].start < next {
			next = theirHunks[theirIndex].start
		}
		writeLines(&output, baseLines[position:next])
		end := next
		mineEnd, theirEnd := mineIndex, theirIndex
		for {
			changed := false
			for mineEnd < len(mineHunks) && touches(mineHunks[mineEnd], next, end) {
				if mineHunks[mineEnd].end > end {
					end = mineHunks[mineEnd].end
				}
				mineEnd++
				changed = true
			}
			for theirEnd < len(theirHunks) && touches(theirHunks[theirEnd], next, end) {
				if theirHunks[theirEnd].end > end {
					end = theirHunks[theirEnd].end
				}
				theirEnd++
				changed = true
			}
			if !changed {
				break
			}
		}
		mineChanged := mineEnd > mineIndex
		theirsChanged := theirEnd > theirIndex
		mineResult := apply(baseLines, next, end, mineHunks[mineIndex:mineEnd])
		theirResult := apply(baseLines, next, end, theirHunks[theirIndex:theirEnd])
		switch {
		case !mineChanged:
			writeLines(&output, theirResult)
		case !theirsChanged || slices.Equal(mineResult, theirResult):
			writeLines(&output, mineResult)
		case favor == Mine:
			conflicted = true
			writeLines(&output, mineResult)
		case favor == Theirs:
			conflicted = true
			writeLines(&output, theirResult)
		default:
			conflicted = true
			output.WriteString("<<<<<<< " + mineLabel + "\n")
			writeLines(&output, mineResult)
			output.WriteString("||||||| ")
			output.WriteString(oldLabel)
			output.WriteByte('\n')
			writeLines(&output, baseLines[next:end])
			output.WriteString("=======\n")
			writeLines(&output, theirResult)
			output.WriteString(">>>>>>> ")
			output.WriteString(newLabel)
			output.WriteByte('\n')
		}
		position, mineIndex, theirIndex = end, mineEnd, theirEnd
	}
	writeLines(&output, baseLines[position:])
	return Result{Contents: output.Bytes(), Conflicted: conflicted}
}

func touches(change hunk, start, end int) bool {
	if start == end {
		return change.start == start
	}
	if change.start == change.end {
		return change.start >= start && change.start <= end
	}
	return change.start < end && change.end > start
}

func apply(base []string, start, end int, changes []hunk) []string {
	var result []string
	position := start
	for _, change := range changes {
		result = append(result, base[position:change.start]...)
		result = append(result, change.lines...)
		position = change.end
	}
	return append(result, base[position:end]...)
}

func differences(base, target []byte, options diff.Options, baseLines, local []string) []hunk {
	var hunks []hunk
	pos := 0
	i := 0
	for _, op := range diff.Operations(base, target, options) {
		if op.Kind == diff.Equal {
			// Preserve the working spelling of lines equal under -x.
			if local != nil {
				baseLines[pos] = local[i]
			}
			i++
			pos++
			continue
		}
		if len(hunks) == 0 || hunks[len(hunks)-1].end != pos {
			hunks = append(hunks, hunk{start: pos, end: pos})
		}
		h := &hunks[len(hunks)-1]
		if op.Kind == diff.Delete {
			pos++
			h.end = pos
		} else {
			h.lines = append(h.lines, op.Line)
			i++
		}
	}
	return hunks
}

func writeLines(output *bytes.Buffer, lines []string) {
	for _, line := range lines {
		output.WriteString(line)
	}
}
