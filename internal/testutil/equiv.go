package testutil

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/otuschhoff/go-svn/svn/hashfile"
)

// CanonicalizeDumpStream parses an svnadmin dump stream and produces a
// deterministic, order-insensitive canonical representation of its semantic
// content:
//   - Normalizes volatile svn:date values to "<TIMESTAMP>".
//   - Sorts revision and node property keys lexicographically.
//   - Stably sorts independent node records within each revision by
//     (Node-path, Node-action) while preserving relative order for duplicate
//     paths (such as delete followed by add).
//   - Preserves exact file payloads, checksums, and copyfrom headers so any
//     real data, property, or ancestry divergence is caught immediately.
func CanonicalizeDumpStream(raw []byte) (string, error) {
	br := bufio.NewReader(bytes.NewReader(raw))
	var out strings.Builder
	var curRev string
	var curNodes []canonicalDumpNode
	flushRev := func() {
		if curRev == "" {
			return
		}
		slices.SortStableFunc(curNodes, func(a, b canonicalDumpNode) int {
			if c := cmp.Compare(a.path, b.path); c != 0 {
				return c
			}
			return cmp.Compare(a.action, b.action)
		})
		out.WriteString(curRev)
		for _, n := range curNodes {
			out.WriteString(n.rendered)
		}
		curRev = ""
		curNodes = nil
	}

	for {
		headers, content, err := readCanonicalDumpRecord(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch {
		case headers["SVN-fs-dump-format-version"] != "":
			fmt.Fprintf(&out, "FORMAT %s\n", headers["SVN-fs-dump-format-version"])
		case headers["UUID"] != "":
			fmt.Fprintf(&out, "UUID %s\n", headers["UUID"])
		case headers["Revision-number"] != "":
			flushRev()
			propsText, propErr := canonicalizeDumpProps(content, true)
			if propErr != nil {
				return "", propErr
			}
			curRev = fmt.Sprintf("REV %s\n%s", headers["Revision-number"], propsText)
		case headers["Node-path"] != "":
			rendered, nodeErr := renderCanonicalDumpNode(headers, content)
			if nodeErr != nil {
				return "", nodeErr
			}
			curNodes = append(curNodes, canonicalDumpNode{
				path:     headers["Node-path"],
				action:   headers["Node-action"],
				rendered: rendered,
			})
		}
	}
	flushRev()
	return out.String(), nil
}

type canonicalDumpNode struct {
	path     string
	action   string
	rendered string
}

func readCanonicalDumpRecord(br *bufio.Reader) (map[string]string, []byte, error) {
	headers, err := readDumpHeaders(br)
	if err != nil {
		return nil, nil, err
	}
	rawLen := headers["Content-length"]
	if rawLen == "" {
		return headers, nil, nil
	}
	n, err := strconv.Atoi(rawLen)
	if err != nil || n < 0 {
		return nil, nil, fmt.Errorf("invalid Content-length %q", rawLen)
	}
	content := make([]byte, n)
	if _, err := io.ReadFull(br, content); err != nil {
		return nil, nil, fmt.Errorf("read dump content: %w", err)
	}
	return headers, content, nil
}

func readDumpHeaders(br *bufio.Reader) (map[string]string, error) {
	headers := make(map[string]string)
	for {
		line, err := br.ReadString('\n')
		if err != nil && line == "" {
			if len(headers) == 0 {
				return nil, err
			}
			return headers, nil
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if len(headers) > 0 {
				return headers, nil
			}
			if err != nil {
				return nil, err
			}
			continue
		}
		k, v, ok := strings.Cut(trimmed, ": ")
		if !ok {
			return nil, fmt.Errorf("malformed dump header %q", trimmed)
		}
		headers[k] = v
	}
}

func renderCanonicalDumpNode(headers map[string]string, content []byte) (string, error) {
	propLen, textLen := 0, 0
	if s := headers["Prop-content-length"]; s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n > len(content) {
			return "", fmt.Errorf("invalid Prop-content-length %q", s)
		}
		propLen = n
	}
	if s := headers["Text-content-length"]; s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || propLen+n > len(content) {
			return "", fmt.Errorf("invalid Text-content-length %q", s)
		}
		textLen = n
	}
	var b strings.Builder
	fmt.Fprintf(&b, "NODE path=%q kind=%q action=%q", headers["Node-path"], headers["Node-kind"], headers["Node-action"])
	if headers["Node-copyfrom-rev"] != "" {
		fmt.Fprintf(&b, " copyfrom=%s@%s", headers["Node-copyfrom-path"], headers["Node-copyfrom-rev"])
	}
	if headers["Text-content-md5"] != "" {
		fmt.Fprintf(&b, " md5=%s", strings.ToLower(headers["Text-content-md5"]))
	}
	if headers["Text-content-sha1"] != "" {
		fmt.Fprintf(&b, " sha1=%s", strings.ToLower(headers["Text-content-sha1"]))
	}
	b.WriteByte('\n')
	if propLen > 0 {
		propsText, err := canonicalizeDumpProps(content[:propLen], false)
		if err != nil {
			return "", err
		}
		b.WriteString(propsText)
	}
	if textLen > 0 {
		fmt.Fprintf(&b, "TEXT %d:%x\n", textLen, content[propLen:propLen+textLen])
	}
	return b.String(), nil
}

func canonicalizeDumpProps(raw []byte, normalizeDate bool) (string, error) {
	const propsEnd = "PROPS-END\n"
	if !bytes.HasSuffix(raw, []byte(propsEnd)) {
		return "", errors.New("property block missing PROPS-END")
	}
	trimmed := raw[:len(raw)-len(propsEnd)]
	parsed, err := hashfile.Read(io.MultiReader(bytes.NewReader(trimmed), strings.NewReader("END\n")))
	if err != nil {
		return "", fmt.Errorf("parse dump props: %w", err)
	}
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(parsed)) {
		val := parsed[k]
		if normalizeDate && k == "svn:date" {
			val = []byte("<TIMESTAMP>")
		}
		fmt.Fprintf(&b, "  PROP %q=%q\n", k, val)
	}
	return b.String(), nil
}

// CanonicalizeStatusXML normalizes `svn status -u --xml` output by stripping
// volatile lock tokens/dates and sorting <entry> elements by path so two
// working copies with identical status compare equal regardless of entry order.
func CanonicalizeStatusXML(raw []byte) (string, error) {
	var parsed struct {
		Targets []struct {
			Entries []struct {
				Path     string `xml:"path,attr"`
				WCStatus struct {
					Item     string `xml:"item,attr"`
					Props    string `xml:"props,attr"`
					Revision string `xml:"revision,attr"`
					Lock     *struct {
						Owner string `xml:"owner"`
					} `xml:"lock"`
				} `xml:"wc-status"`
				ReposStatus *struct {
					Item  string `xml:"item,attr"`
					Props string `xml:"props,attr"`
					Lock  *struct {
						Owner string `xml:"owner"`
					} `xml:"lock"`
				} `xml:"repos-status"`
			} `xml:"entry"`
		} `xml:"target"`
	}
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("decode status xml: %w", err)
	}
	var lines []string
	for _, target := range parsed.Targets {
		for _, e := range target.Entries {
			wcLock := ""
			if e.WCStatus.Lock != nil {
				wcLock = e.WCStatus.Lock.Owner
			}
			reposItem, reposProps, reposLock := "", "", ""
			if e.ReposStatus != nil {
				reposItem, reposProps = e.ReposStatus.Item, e.ReposStatus.Props
				if e.ReposStatus.Lock != nil {
					reposLock = e.ReposStatus.Lock.Owner
				}
			}
			lines = append(lines, fmt.Sprintf("%s|wc=%s/%s@%s(lock=%s)|repos=%s/%s(lock=%s)",
				e.Path, e.WCStatus.Item, e.WCStatus.Props, e.WCStatus.Revision, wcLock,
				reposItem, reposProps, reposLock))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n"), nil
}

// DiffLines returns a compact line-by-line diff between want and got, capped
// so large repository dumps produce readable failure diagnostics.
func DiffLines(wantLabel, want, gotLabel, got string) string {
	const maxDiffLines = 60
	wantLines := strings.Split(want, "\n")
	gotLines := strings.Split(got, "\n")
	n := max(len(wantLines), len(gotLines))
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", wantLabel, gotLabel)
	emitted := 0
	for i := range n {
		var wl, gl string
		hasW, hasG := i < len(wantLines), i < len(gotLines)
		if hasW {
			wl = wantLines[i]
		}
		if hasG {
			gl = gotLines[i]
		}
		if hasW && hasG && wl == gl {
			continue
		}
		if emitted >= maxDiffLines {
			fmt.Fprintf(&b, "... (truncated after %d differing lines)\n", maxDiffLines)
			break
		}
		if hasW {
			fmt.Fprintf(&b, "-L%d: %s\n", i+1, wl)
		}
		if hasG {
			fmt.Fprintf(&b, "+L%d: %s\n", i+1, gl)
		}
		emitted++
	}
	return b.String()
}
