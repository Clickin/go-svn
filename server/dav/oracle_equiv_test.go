package dav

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
	"testing"

	"github.com/otuschhoff/go-svn/svn/hashfile"
)

// canonicalizeDumpStream parses an svnadmin dump stream and produces a
// deterministic, order-insensitive canonical representation of its semantic
// content:
//   - Normalizes volatile svn:date values to "<TIMESTAMP>".
//   - Sorts revision and node property keys lexicographically.
//   - Sorts independent node records within each revision by (Node-path,
//     Node-action) while preserving relative order for duplicate paths (such as
//     delete followed by add).
//   - Preserves exact file payloads, checksums, and copyfrom headers so any
//     real data, property, or ancestry divergence is caught immediately.
func canonicalizeDumpStream(raw []byte) (string, error) {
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
	headers := make(map[string]string)
	for {
		line, err := br.ReadString('\n')
		if err != nil && line == "" {
			if len(headers) == 0 {
				return nil, nil, err
			}
			break
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if len(headers) == 0 {
				if err != nil {
					return nil, nil, err
				}
				continue
			}
			break
		}
		k, v, ok := strings.Cut(trimmed, ": ")
		if !ok {
			return nil, nil, fmt.Errorf("malformed dump header %q", trimmed)
		}
		headers[k] = v
	}
	var content []byte
	if rawLen := headers["Content-length"]; rawLen != "" {
		n, err := strconv.Atoi(rawLen)
		if err != nil || n < 0 {
			return nil, nil, fmt.Errorf("invalid Content-length %q", rawLen)
		}
		content = make([]byte, n)
		if _, err := io.ReadFull(br, content); err != nil {
			return nil, nil, fmt.Errorf("read dump content: %w", err)
		}
	}
	return headers, content, nil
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

// canonicalizeStatusXML normalizes `svn status -u --xml` output by stripping
// volatile lock tokens/dates and sorting <entry> elements by path so two
// working copies with identical status compare equal regardless of entry order.
func canonicalizeStatusXML(raw []byte) (string, error) {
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

func TestCanonicalizeDumpStreamOrderInsensitive(t *testing.T) {
	t.Parallel()
	revProps1 := "K 8\nsvn:date\nV 27\n2026-01-01T00:00:00.000001Z\nK 7\nsvn:log\nV 2\nhi\nPROPS-END\n"
	revProps2 := "K 7\nsvn:log\nV 2\nhi\nK 8\nsvn:date\nV 27\n2026-12-26T08:00:00.999999Z\nPROPS-END\n"
	nodeA := "Node-path: a.txt\nNode-kind: file\nNode-action: add\nProp-content-length: 10\nText-content-length: 3\nContent-length: 13\n\nPROPS-END\nabc\n\n"
	nodeB := "Node-path: b.txt\nNode-kind: file\nNode-action: add\nProp-content-length: 10\nText-content-length: 3\nContent-length: 13\n\nPROPS-END\nxyz\n\n"

	dump1 := fmt.Sprintf("SVN-fs-dump-format-version: 2\n\nUUID: u-1\n\nRevision-number: 1\nProp-content-length: %d\nContent-length: %d\n\n%s\n%s%s",
		len(revProps1), len(revProps1), revProps1, nodeA, nodeB)
	dump2 := fmt.Sprintf("SVN-fs-dump-format-version: 2\n\nUUID: u-1\n\nRevision-number: 1\nProp-content-length: %d\nContent-length: %d\n\n%s\n%s%s",
		len(revProps2), len(revProps2), revProps2, nodeB, nodeA)

	c1, err := canonicalizeDumpStream([]byte(dump1))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := canonicalizeDumpStream([]byte(dump2))
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("expected equivalent dumps to match:\nc1:\n%s\nc2:\n%s", c1, c2)
	}

	// Changing a single byte of file content must diverge.
	dumpDiff := strings.Replace(dump2, "xyz", "xyZ", 1)
	cDiff, err := canonicalizeDumpStream([]byte(dumpDiff))
	if err != nil {
		t.Fatal(err)
	}
	if c1 == cDiff {
		t.Fatal("expected content difference to produce different canonical dumps")
	}
}

func TestCanonicalizeStatusXMLOrderInsensitive(t *testing.T) {
	t.Parallel()
	xml1 := `<?xml version="1.0"?><status><target path="wc">
		<entry path="wc/b"><wc-status item="modified" props="none" revision="2"><lock><token>t1</token><owner>alice</owner></lock></wc-status></entry>
		<entry path="wc/a"><wc-status item="added" props="none" revision="-1"/></entry>
	</target></status>`
	xml2 := `<?xml version="1.0"?><status><target path="wc">
		<entry path="wc/a"><wc-status item="added" props="none" revision="-1"/></entry>
		<entry path="wc/b"><wc-status item="modified" props="none" revision="2"><lock><token>different-token</token><owner>alice</owner></lock></wc-status></entry>
	</target></status>`
	c1, err := canonicalizeStatusXML([]byte(xml1))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := canonicalizeStatusXML([]byte(xml2))
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("expected equivalent status XML to match:\n%s\nvs\n%s", c1, c2)
	}
}
