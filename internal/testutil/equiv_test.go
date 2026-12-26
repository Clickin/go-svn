package testutil

import (
	"fmt"
	"strings"
	"testing"
)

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

	c1, err := CanonicalizeDumpStream([]byte(dump1))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := CanonicalizeDumpStream([]byte(dump2))
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("expected equivalent dumps to match:\n%s", DiffLines("c1", c1, "c2", c2))
	}

	dumpDiff := strings.Replace(dump2, "xyz", "xyZ", 1)
	cDiff, err := CanonicalizeDumpStream([]byte(dumpDiff))
	if err != nil {
		t.Fatal(err)
	}
	if c1 == cDiff {
		t.Fatal("expected content difference to produce different canonical dumps")
	}
	diff := DiffLines("want", c1, "got", cDiff)
	if !strings.Contains(diff, "-L") || !strings.Contains(diff, "+L") {
		t.Fatalf("expected unified diff output, got:\n%s", diff)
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
	c1, err := CanonicalizeStatusXML([]byte(xml1))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := CanonicalizeStatusXML([]byte(xml2))
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 {
		t.Fatalf("expected equivalent status XML to match:\n%s", DiffLines("c1", c1, "c2", c2))
	}
}
