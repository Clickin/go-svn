package repos

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/svn"
)

func loadDumpFixture(t *testing.T, repository *Repository, fixture string) {
	t.Helper()
	data := testutil.ReadFile(t, fixture)
	if err := repository.Load(t.Context(), bytes.NewReader(data), LoadOptions{UUID: UUIDForce}); err != nil {
		t.Fatal(err)
	}
}

func dumpCommand(t *testing.T, svnadmin string, args ...string) *exec.Cmd {
	t.Helper()
	cmd, err := testutil.SVNCommand(t.Context(), svnadmin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return cmd
}

func verifyRepository(t *testing.T, svnadmin, path string) {
	t.Helper()
	if output, err := dumpCommand(t, svnadmin, "verify", path).CombinedOutput(); err != nil {
		t.Fatalf("svnadmin verify: %v\n%s", err, output)
	}
}

func TestReadDumpRecord(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader("\r\n\nNode-path: f\r\nContent-length: 2\r\n\r\nok\n"))
	record, err := readDumpRecord(reader)
	if err != nil || record.headers["Node-path"] != "f" || string(record.content) != "ok" {
		t.Fatalf("record = %+v, err = %v", record, err)
	}
	if _, err = readDumpRecord(reader); !errors.Is(err, io.EOF) {
		t.Fatalf("trailing separator: %v", err)
	}
	for input, code := range map[string]svn.Code{
		"Node-path: f":                   svn.ErrIncompleteData,
		"Node-path: f\nNode-path: g\n\n": svn.ErrMalformedFile,
		"Content-length: 2\n\nx":         svn.ErrIncompleteData,
		"Content-length: 268435456\n\nx": svn.ErrIncompleteData,
		"Node-path: " + strings.Repeat("a", maxDumpHeaderLineBytes) + "\n": svn.ErrMalformedFile,
	} {
		if _, err = readDumpRecord(bufio.NewReader(strings.NewReader(input))); !errors.Is(err, code) {
			t.Errorf("%q: got %v, want %v", input, err, code)
		}
	}
	largeBody := strings.Repeat("x", initialDumpRecordAllocCap*2+17)
	largeInput := "Node-path: big\nContent-length: " + strconv.Itoa(len(largeBody)) + "\n\n" + largeBody
	largeRec, err := readDumpRecord(bufio.NewReader(strings.NewReader(largeInput)))
	if err != nil || string(largeRec.content) != largeBody {
		t.Fatalf("large record len=%d err=%v", len(largeRec.content), err)
	}
}

func TestLoadFixturesAllWritableFormats(t *testing.T) {
	svnadmin, err := exec.LookPath("svnadmin")
	if err != nil {
		t.Skip("svnadmin is not installed")
	}
	fixtures, err := filepath.Glob(filepath.Join("..", "testdata", "repos", "*.dump"))
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("dump fixtures: %v, count %d", err, len(fixtures))
	}
	for _, format := range []int{6, 7, 8} {
		for _, fixture := range fixtures {
			t.Run(filepath.Base(fixture)+"-format"+strconv.Itoa(format), func(t *testing.T) {
				repositoryPath := filepath.Join(t.TempDir(), "repository")
				repository, err := Create(t.Context(), repositoryPath, CreateOptions{Format: format})
				if err != nil {
					t.Fatal(err)
				}
				defer testutil.Close(t, repository)
				loadDumpFixture(t, repository, fixture)
				verifyRepository(t, svnadmin, repositoryPath)
			})
		}
	}
}

func TestDumpLoadsWithSVNAdmin(t *testing.T) {
	svnadmin, err := exec.LookPath("svnadmin")
	if err != nil {
		t.Skip("svnadmin is not installed")
	}
	sourcePath := filepath.Join(t.TempDir(), "source")
	source, err := Create(t.Context(), sourcePath, CreateOptions{Format: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, source)
	loadDumpFixture(t, source, filepath.Join("..", "testdata", "repos", "basic.dump"))
	revisionZero, err := source.RevisionProps(t.Context(), 0)
	if err != nil || string(revisionZero["svn:date"]) != "2020-01-01T00:00:00.000000Z\n" {
		t.Fatalf("revision zero properties = %v, error = %v", revisionZero, err)
	}
	var fulltextDump bytes.Buffer
	if dumpErr := source.Dump(t.Context(), &fulltextDump, DumpOptions{}); dumpErr != nil {
		t.Fatal(dumpErr)
	}
	referenceDump, err := dumpCommand(t, svnadmin, "dump", "--quiet", sourcePath).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fulltextDump.Bytes(), referenceDump) {
		t.Fatalf("dump differs from svnadmin output\nGo dump:\n%s\nReference dump:\n%s", fulltextDump.Bytes(), referenceDump)
	}
	var rangeDump bytes.Buffer
	if dumpErr := source.Dump(t.Context(), &rangeDump, DumpOptions{StartRevision: 3, EndRevision: 3}); dumpErr != nil {
		t.Fatal(dumpErr)
	}
	rangeTargetPath := filepath.Join(t.TempDir(), "range-target")
	rangeTarget, err := Create(t.Context(), rangeTargetPath, CreateOptions{Format: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, rangeTarget)
	if err := rangeTarget.Load(t.Context(), bytes.NewReader(rangeDump.Bytes()), LoadOptions{}); err != nil {
		t.Fatalf("load non-incremental range: %v", err)
	}
	verifyRepository(t, svnadmin, rangeTargetPath)
	for _, useDeltas := range []bool{false, true} {
		var dump bytes.Buffer
		if err := source.Dump(t.Context(), &dump, DumpOptions{UseDeltas: useDeltas}); err != nil {
			t.Fatal(err)
		}
		goTargetPath := filepath.Join(t.TempDir(), "go-target")
		goTarget, err := Create(t.Context(), goTargetPath, CreateOptions{Format: 8})
		if err != nil {
			t.Fatal(err)
		}
		defer testutil.Close(t, goTarget)
		if err := goTarget.Load(t.Context(), bytes.NewReader(dump.Bytes()), LoadOptions{UUID: UUIDForce}); err != nil {
			t.Fatalf("Go load (deltas=%t): %v", useDeltas, err)
		}
		verifyRepository(t, svnadmin, goTargetPath)
		targetPath := filepath.Join(t.TempDir(), "target")
		if output, err := dumpCommand(t, svnadmin, "create", targetPath).CombinedOutput(); err != nil {
			t.Fatalf("svnadmin create: %v\n%s", err, output)
		}
		command := dumpCommand(t, svnadmin, "load", "--force-uuid", targetPath)
		command.Stdin = bytes.NewReader(dump.Bytes())
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("svnadmin load (deltas=%t): %v\n%s\ndump:\n%s", useDeltas, err, output, dump.Bytes())
		}
		verifyRepository(t, svnadmin, targetPath)
	}
}

func TestLoadPreservesEmptyProperties(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	target, err := Create(ctx, filepath.Join(t.TempDir(), "empty-props"), CreateOptions{Format: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, target)

	const r0Props = "K 8\nsvn:date\nV 27\n2020-01-01T00:00:00.000000Z\nK 12\ncustom:empty\nV 0\n\nPROPS-END\n"
	const r1Props = "K 7\nsvn:log\nV 4\ntest\nPROPS-END\n"
	const nodeProps = "K 10\nnode:empty\nV 0\n\nPROPS-END\n"
	const nodeText = "hello\n"
	stream := fmt.Sprintf(
		"SVN-fs-dump-format-version: 2\n\n"+
			"Revision-number: 0\nProp-content-length: %d\nContent-length: %d\n\n%s\n"+
			"Revision-number: 1\nProp-content-length: %d\nContent-length: %d\n\n%s\n"+
			"Node-path: f.txt\nNode-kind: file\nNode-action: add\nProp-content-length: %d\nText-content-length: %d\nContent-length: %d\n\n%s%s\n",
		len(r0Props), len(r0Props), r0Props,
		len(r1Props), len(r1Props), r1Props,
		len(nodeProps), len(nodeText), len(nodeProps)+len(nodeText), nodeProps, nodeText,
	)

	if err = target.Load(ctx, strings.NewReader(stream), LoadOptions{}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	revProps, err := target.RevisionProps(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if val, ok := revProps["custom:empty"]; !ok || val == nil || len(val) != 0 {
		t.Fatalf("r0 custom:empty = %v (present=%t), want empty []byte{}", val, ok)
	}
	root, _, err := target.Root(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	gotNodeProps, err := root.NodeProps(ctx, "/f.txt")
	if err != nil {
		t.Fatal(err)
	}
	if val, ok := gotNodeProps["node:empty"]; !ok || val == nil || len(val) != 0 {
		t.Fatalf("f.txt node:empty = %v (present=%t), want empty []byte{}", val, ok)
	}
}
