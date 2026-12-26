package ralocal

import (
	"cmp"
	"slices"
	"strings"
	"testing"
)

// canonicalizeReportTrace normalizes a flat delta.Editor callback trace so
// order-independent aspects of SVN's delta.Editor contract compare equal
// across platforms and APR hash seeds (for example Ubuntu svnserve 1.14 vs
// macOS svnserve 1.15 vs Go's sorted iteration):
//   - Within each directory frame (root/add-dir/open-dir .. close-dir):
//     1. delete calls are sorted lexicographically and emitted before child
//     entries (preserving delete-before-add on replaced paths).
//     2. Sibling child subtrees (add-dir, open-dir, add-file, open-file,
//     absent-dir, absent-file) are recursively canonicalized and sorted by
//     their target path and opening call.
//     3. dir-prop calls are sorted lexicographically by property key.
//   - Within each file frame (add-file/open-file .. close-file):
//     file-prop calls are sorted lexicographically while apply/contents/close-file
//     order is preserved verbatim.
//
// Any malformed or truncated trace (e.g. an error mid-edit) falls back cleanly
// without panicking, preserving all remaining lines verbatim.
func canonicalizeReportTrace(calls []string) []string {
	out := make([]string, 0, len(calls))
	for i := 0; i < len(calls); {
		if isDirOpenCall(calls[i]) {
			block, next := canonicalizeDirFrame(calls, i)
			out = append(out, block...)
			i = next
			continue
		}
		out = append(out, calls[i])
		i++
	}
	return out
}

func isDirOpenCall(line string) bool {
	return strings.HasPrefix(line, "root ") ||
		strings.HasPrefix(line, "add-dir ") ||
		strings.HasPrefix(line, "open-dir ")
}

func isFileOpenCall(line string) bool {
	return strings.HasPrefix(line, "add-file ") ||
		strings.HasPrefix(line, "open-file ")
}

type traceChild struct {
	key   string
	lines []string
}

func canonicalizeDirFrame(calls []string, start int) ([]string, int) {
	openLine := calls[start]
	i := start + 1
	var deletes, dirProps, trailing []string
	var children []traceChild
	closed := false
	var closeLine string

	for i < len(calls) {
		line := calls[i]
		switch {
		case strings.HasPrefix(line, "close-dir "):
			closeLine = line
			closed = true
			i++
		case strings.HasPrefix(line, "delete "):
			deletes = append(deletes, line)
			i++
		case strings.HasPrefix(line, "dir-prop "):
			dirProps = append(dirProps, line)
			i++
		case isDirOpenCall(line):
			sub, next := canonicalizeDirFrame(calls, i)
			children = append(children, traceChild{key: tracePathKey(line), lines: sub})
			i = next
		case isFileOpenCall(line):
			sub, next := canonicalizeFileFrame(calls, i)
			children = append(children, traceChild{key: tracePathKey(line), lines: sub})
			i = next
		case strings.HasPrefix(line, "absent-dir ") || strings.HasPrefix(line, "absent-file "):
			children = append(children, traceChild{key: tracePathKey(line), lines: []string{line}})
			i++
		default:
			trailing = append(trailing, line)
			i++
		}
		if closed {
			break
		}
	}

	slices.Sort(deletes)
	slices.Sort(dirProps)
	slices.SortStableFunc(children, func(a, b traceChild) int {
		if c := cmp.Compare(a.key, b.key); c != 0 {
			return c
		}
		return cmp.Compare(a.lines[0], b.lines[0])
	})

	out := make([]string, 0, i-start)
	out = append(out, openLine)
	out = append(out, deletes...)
	for _, ch := range children {
		out = append(out, ch.lines...)
	}
	out = append(out, dirProps...)
	out = append(out, trailing...)
	if closed {
		out = append(out, closeLine)
	}
	return out, i
}

func canonicalizeFileFrame(calls []string, start int) ([]string, int) {
	openLine := calls[start]
	i := start + 1
	var fileProps, body []string
	closed := false
	var closeLine string

	for i < len(calls) {
		line := calls[i]
		switch {
		case strings.HasPrefix(line, "close-file "):
			closeLine = line
			closed = true
			i++
		case strings.HasPrefix(line, "file-prop "):
			fileProps = append(fileProps, line)
			i++
		default:
			body = append(body, line)
			i++
		}
		if closed {
			break
		}
	}

	slices.Sort(fileProps)
	out := make([]string, 0, i-start)
	out = append(out, openLine)
	out = append(out, body...)
	out = append(out, fileProps...)
	if closed {
		out = append(out, closeLine)
	}
	return out, i
}

// tracePathKey extracts the quoted path argument from a trace line such as
// `add-file "trunk/a" <nil>` so sibling entries sort by path.
func tracePathKey(line string) string {
	_, rest, ok := strings.Cut(line, `"`)
	if !ok {
		return line
	}
	p, _, ok := strings.Cut(rest, `"`)
	if !ok {
		return line
	}
	return p
}

func TestCanonicalizeReportTraceOrderInsensitive(t *testing.T) {
	t.Parallel()

	// Two traces representing the exact same delta.Editor update where Ubuntu
	// svnserve 1.14 (APR hash order) emitted deletes, sibling dirs/files,
	// dir-props, and file-props in a different order than Go's sorted order.
	goOrder := []string{
		"target 3",
		"root 1",
		`delete "a" -1`,
		`delete "b" -1`,
		`open-dir "branch" 1`,
		`add-file "branch/f" <nil>`,
		`apply "branch/f" <nil>`,
		`contents "branch/f" deadbeef "hello"`,
		`file-prop "branch/f" "svn:entry:committed-rev" "2" nil=false`,
		`file-prop "branch/f" "test:p" "v" nil=false`,
		`close-file "branch/f" deadbeef`,
		`dir-prop "branch" "svn:entry:committed-rev" "2" nil=false`,
		`dir-prop "branch" "test:dir" "x" nil=false`,
		`close-dir "branch"`,
		`open-dir "trunk" 1`,
		`absent-file "trunk/secret"`,
		`close-dir "trunk"`,
		`dir-prop "" "svn:entry:committed-rev" "3" nil=false`,
		`close-dir ""`,
		"close-edit",
	}

	aprHashOrder := []string{
		"target 3",
		"root 1",
		`dir-prop "" "svn:entry:committed-rev" "3" nil=false`,
		`delete "b" -1`,
		`open-dir "trunk" 1`,
		`absent-file "trunk/secret"`,
		`close-dir "trunk"`,
		`delete "a" -1`,
		`open-dir "branch" 1`,
		`dir-prop "branch" "test:dir" "x" nil=false`,
		`add-file "branch/f" <nil>`,
		`file-prop "branch/f" "test:p" "v" nil=false`,
		`apply "branch/f" <nil>`,
		`contents "branch/f" deadbeef "hello"`,
		`file-prop "branch/f" "svn:entry:committed-rev" "2" nil=false`,
		`close-file "branch/f" deadbeef`,
		`dir-prop "branch" "svn:entry:committed-rev" "2" nil=false`,
		`close-dir "branch"`,
		`close-dir ""`,
		"close-edit",
	}

	cGo := canonicalizeReportTrace(goOrder)
	cAPR := canonicalizeReportTrace(aprHashOrder)
	if !slices.Equal(cGo, cAPR) {
		t.Fatalf("expected equivalent traces to match:\nGo:  %q\nAPR: %q", cGo, cAPR)
	}

	// Changing a property value or file content must still diverge.
	divergent := slices.Clone(aprHashOrder)
	for idx, line := range divergent {
		if strings.Contains(line, `"test:p" "v"`) {
			divergent[idx] = strings.Replace(line, `"v"`, `"V"`, 1)
		}
	}
	if slices.Equal(cGo, canonicalizeReportTrace(divergent)) {
		t.Fatal("expected property value difference to produce different canonical traces")
	}
}

func TestCanonicalizeReportTraceTruncatedOnError(t *testing.T) {
	t.Parallel()
	// Mid-edit error without close-dir/close-edit must not panic and must
	// preserve the error entry.
	truncated := []string{
		"target 2",
		"root 1",
		`open-dir "trunk" 1`,
		"error 175013",
	}
	got := canonicalizeReportTrace(truncated)
	if !slices.Equal(got, truncated) {
		t.Fatalf("truncated trace changed:\ngot:  %q\nwant: %q", got, truncated)
	}
}
