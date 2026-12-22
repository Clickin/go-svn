package fsfs

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/svn"
)

func svnCommand(t testing.TB, tool string, args ...string) *exec.Cmd {
	t.Helper()
	cmd, err := testutil.SVNCommand(t.Context(), tool, args...)
	if err != nil {
		t.Fatal(err)
	}
	return cmd
}

func abortTestTxn(t testing.TB, txn fs.Txn) {
	t.Helper()
	if err := txn.Abort(t.Context()); err != nil {
		t.Errorf("abort transaction %s: %v", txn.Name(), err)
	}
}

func TestTransactionLifecycleWithSVNAdmin(t *testing.T) {
	t.Parallel()
	svnadmin, err := exec.LookPath("svnadmin")
	if err != nil {
		t.Skip("svnadmin is not installed")
	}
	repositoryPath := filepath.Join(t.TempDir(), "repository")
	if output, combinedOutputErr := svnCommand(t, svnadmin, "create", repositoryPath).CombinedOutput(); combinedOutputErr != nil {
		t.Fatalf("svnadmin create: %v\n%s", combinedOutputErr, output)
	}
	filesystem, err := Open(t.Context(), repositoryPath)
	if err != nil {
		t.Fatal(err)
	}
	transactionValue, err := filesystem.BeginTxn(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	transaction := transactionValue.(*Transaction)
	output, err := svnCommand(t, svnadmin, "lstxns", repositoryPath).CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != transaction.Name() {
		t.Fatalf("svnadmin lstxns: %v, output %q", err, output)
	}
	if changePropertyErr := transaction.ChangeProperty(t.Context(), "svn:log", []byte("transaction lifecycle")); changePropertyErr != nil {
		t.Fatal(changePropertyErr)
	}
	properties, err := transaction.Properties(t.Context())
	if err != nil || string(properties["svn:log"]) != "transaction lifecycle" || len(properties["svn:date"]) == 0 {
		t.Fatalf("properties = %v, error = %v", properties, err)
	}
	if abortErr := transaction.Abort(t.Context()); abortErr != nil {
		t.Fatal(abortErr)
	}
	output, err = svnCommand(t, svnadmin, "lstxns", repositoryPath).CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "" {
		t.Fatalf("svnadmin lstxns after abort: %v, output %q", err, output)
	}
	for _, name := range []string{transaction.directory(), transaction.protorevPath(), transaction.protorevPath() + "-lock"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("transaction artifact remains: %s", name)
		}
	}
}

func TestLiveTransactionWithSVNLook(t *testing.T) {
	t.Parallel()
	svnlook, err := exec.LookPath("svnlook")
	if err != nil {
		t.Skip("svnlook is not installed")
	}
	for _, format := range []int{6, 8} {
		t.Run(strconv.Itoa(format), func(t *testing.T) {
			repositoryPath := filepath.Join(t.TempDir(), "repository")
			filesystem, err := Create(t.Context(), repositoryPath, CreateOptions{Format: format})
			if err != nil {
				t.Fatal(err)
			}
			transactionValue, err := filesystem.BeginTxn(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			transaction := transactionValue.(*Transaction)
			defer abortTestTxn(t, transaction)
			rootValue, err := transaction.Root(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			root := rootValue.(*TxnRoot)
			if err := root.MakeDir(t.Context(), "/project"); err != nil {
				t.Fatal(err)
			}
			if err := root.MakeFile(t.Context(), "/project/readme"); err != nil {
				t.Fatal(err)
			}
			content := []byte("live transaction\n")
			if err := root.ApplyText(t.Context(), "/project/readme", bytes.NewReader(content)); err != nil {
				t.Fatal(err)
			}
			if output, err := svnCommand(t, svnlook, "tree", "-t", transaction.Name(), repositoryPath).CombinedOutput(); err != nil || !strings.Contains(string(output), "readme") {
				t.Fatalf("svnlook tree: %v\n%s", err, output)
			}
			if output, err := svnCommand(t, svnlook, "cat", "-t", transaction.Name(), repositoryPath, "project/readme").CombinedOutput(); err != nil || !bytes.Equal(output, content) {
				t.Fatalf("svnlook cat: %v, content %q", err, output)
			}
		})
	}
}

func TestConcurrentTransactionMergeAndConflict(t *testing.T) {
	t.Parallel()
	repositoryPath := filepath.Join(t.TempDir(), "repository")
	filesystem, err := Create(t.Context(), repositoryPath, CreateOptions{Format: 8})
	if err != nil {
		t.Fatal(err)
	}
	beginWithFile := func(name string, base svn.Revnum) *Transaction {
		transactionValue, beginTxnErr := filesystem.BeginTxn(t.Context(), base)
		if beginTxnErr != nil {
			t.Fatal(beginTxnErr)
		}
		transaction := transactionValue.(*Transaction)
		rootValue, beginTxnErr := transaction.Root(t.Context())
		if beginTxnErr != nil {
			t.Fatal(beginTxnErr)
		}
		if makeFileErr := rootValue.MakeFile(t.Context(), name); makeFileErr != nil {
			t.Fatal(makeFileErr)
		}
		return transaction
	}
	left := beginWithFile("/left", 0)
	right := beginWithFile("/right", 0)
	if _, commitErr := left.Commit(t.Context(), nil, false); commitErr != nil {
		t.Fatal(commitErr)
	}
	if revision, commitErr := right.Commit(t.Context(), nil, false); commitErr != nil || revision != 2 {
		t.Fatalf("merged commit = r%d, error = %v", revision, commitErr)
	}
	root, err := filesystem.RevisionRoot(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/left", "/right"} {
		if kind, checkPathErr := root.CheckPath(t.Context(), name); checkPathErr != nil || kind != svn.NodeFile {
			t.Fatalf("%s kind = %s, error = %v", name, kind, checkPathErr)
		}
	}
	first := beginWithFile("/same", 2)
	second := beginWithFile("/same", 2)
	if _, commitErr := first.Commit(t.Context(), nil, false); commitErr != nil {
		t.Fatal(commitErr)
	}
	if _, commitErr := second.Commit(t.Context(), nil, false); !errors.Is(commitErr, svn.ErrFSConflict) {
		t.Fatalf("overlapping commit error = %v", commitErr)
	}
	if abortErr := second.Abort(t.Context()); abortErr != nil {
		t.Fatal(abortErr)
	}
	seed := beginWithFile("/orthogonal", 3)
	seedRoot, _ := seed.Root(t.Context())
	if applyTextErr := seedRoot.ApplyText(t.Context(), "/orthogonal", bytes.NewBufferString("base\n")); applyTextErr != nil {
		t.Fatal(applyTextErr)
	}
	if _, commitErr := seed.Commit(t.Context(), nil, false); commitErr != nil {
		t.Fatal(commitErr)
	}
	textTxnValue, _ := filesystem.BeginTxn(t.Context(), 4)
	propTxnValue, _ := filesystem.BeginTxn(t.Context(), 4)
	textTxn, propTxn := textTxnValue.(*Transaction), propTxnValue.(*Transaction)
	textRoot, _ := textTxn.Root(t.Context())
	propRoot, _ := propTxn.Root(t.Context())
	if applyTextErr := textRoot.ApplyText(t.Context(), "/orthogonal", bytes.NewBufferString("changed\n")); applyTextErr != nil {
		t.Fatal(applyTextErr)
	}
	if changeNodePropErr := propRoot.ChangeNodeProp(t.Context(), "/orthogonal", "custom", []byte("value")); changeNodePropErr != nil {
		t.Fatal(changeNodePropErr)
	}
	if _, commitErr := propTxn.Commit(t.Context(), nil, false); commitErr != nil {
		t.Fatal(commitErr)
	}
	if _, commitErr := textTxn.Commit(t.Context(), nil, false); commitErr != nil {
		t.Fatalf("orthogonal commit: %v", commitErr)
	}
	mergedRoot, err := filesystem.RevisionRoot(t.Context(), 6)
	if err != nil {
		t.Fatal(err)
	}
	properties, err := mergedRoot.NodeProps(t.Context(), "/orthogonal")
	if err != nil || string(properties["custom"]) != "value" {
		t.Fatalf("merged properties = %v, error = %v", properties, err)
	}
	var content bytes.Buffer
	if err := mergedRoot.FileContents(t.Context(), "/orthogonal", &content); err != nil || content.String() != "changed\n" {
		t.Fatalf("merged content = %q, error = %v", content.String(), err)
	}
}

func TestCommitLogicalRevisionWithSVNAdmin(t *testing.T) {
	t.Parallel()
	svnadmin, err := exec.LookPath("svnadmin")
	if err != nil {
		t.Skip("svnadmin is not installed")
	}
	repositoryPath := filepath.Join(t.TempDir(), "repository")
	if output, combinedOutputErr := svnCommand(t, svnadmin, "create", repositoryPath).CombinedOutput(); combinedOutputErr != nil {
		t.Fatalf("svnadmin create: %v\n%s", combinedOutputErr, output)
	}
	filesystem, err := Open(t.Context(), repositoryPath)
	if err != nil {
		t.Fatal(err)
	}
	transactionValue, err := filesystem.BeginTxn(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	transaction := transactionValue.(*Transaction)
	if changePropertyErr := transaction.ChangeProperty(t.Context(), "svn:log", []byte("go-svn logical commit")); changePropertyErr != nil {
		t.Fatal(changePropertyErr)
	}
	rootValue, err := transaction.Root(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	root := rootValue.(*TxnRoot)
	if makeDirErr := root.MakeDir(t.Context(), "/project"); makeDirErr != nil {
		t.Fatal(makeDirErr)
	}
	if makeFileErr := root.MakeFile(t.Context(), "/project/hello.txt"); makeFileErr != nil {
		t.Fatal(makeFileErr)
	}
	content := []byte("hello from go-svn\n")
	if applyTextErr := root.ApplyText(t.Context(), "/project/hello.txt", bytes.NewReader(content)); applyTextErr != nil {
		t.Fatal(applyTextErr)
	}
	if changeNodePropErr := root.ChangeNodeProp(t.Context(), "/project/hello.txt", "custom:property", []byte("value")); changeNodePropErr != nil {
		t.Fatal(changeNodePropErr)
	}
	revision, err := transaction.Commit(t.Context(), nil, false)
	if err != nil || revision != 1 {
		t.Fatalf("commit revision = %d, error = %v", revision, err)
	}
	revisionRoot, err := filesystem.RevisionRoot(t.Context(), revision)
	if err != nil {
		t.Fatal(err)
	}
	var actual bytes.Buffer
	if fileContentsErr := revisionRoot.FileContents(t.Context(), "/project/hello.txt", &actual); fileContentsErr != nil || !bytes.Equal(actual.Bytes(), content) {
		t.Fatalf("content = %q, error = %v", actual.Bytes(), fileContentsErr)
	}
	properties, err := revisionRoot.NodeProps(t.Context(), "/project/hello.txt")
	if err != nil || string(properties["custom:property"]) != "value" {
		t.Fatalf("properties = %v, error = %v", properties, err)
	}
	secondValue, err := filesystem.BeginTxn(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	second := secondValue.(*Transaction)
	secondRootValue, err := second.Root(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	secondRoot := secondRootValue.(*TxnRoot)
	if copyErr := secondRoot.Copy(t.Context(), 1, "/project/hello.txt", "/project/copied.txt"); copyErr != nil {
		t.Fatal(copyErr)
	}
	if deleteErr := secondRoot.Delete(t.Context(), "/project/hello.txt"); deleteErr != nil {
		t.Fatal(deleteErr)
	}
	if makeFileErr := secondRoot.MakeFile(t.Context(), "/project/hello.txt"); makeFileErr != nil {
		t.Fatal(makeFileErr)
	}
	windows, err := secondRoot.ApplyTextDelta(t.Context(), "/project/hello.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	replacement := []byte("replacement\n")
	if windowErr := windows.Window(&delta.Window{TargetLength: len(replacement), Ops: []delta.Op{{Kind: delta.OpNew, Length: len(replacement)}}, NewData: replacement}); windowErr != nil {
		t.Fatal(windowErr)
	}
	if closeErr := windows.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if revision, err = second.Commit(t.Context(), nil, false); err != nil || revision != 2 {
		t.Fatalf("second commit revision = %d, error = %v", revision, err)
	}
	secondRevisionRoot, err := filesystem.RevisionRoot(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	actual.Reset()
	if err := secondRevisionRoot.FileContents(t.Context(), "/project/copied.txt", &actual); err != nil || !bytes.Equal(actual.Bytes(), content) {
		t.Fatalf("copied content = %q, error = %v", actual.Bytes(), err)
	}
	actual.Reset()
	if err := secondRevisionRoot.FileContents(t.Context(), "/project/hello.txt", &actual); err != nil || !bytes.Equal(actual.Bytes(), replacement) {
		t.Fatalf("replacement content = %q, error = %v", actual.Bytes(), err)
	}
	if output, err := svnCommand(t, svnadmin, "verify", repositoryPath).CombinedOutput(); err != nil {
		indexOutput, _ := svnCommand(t, "svnfsfs", "dump-index", repositoryPath, "-r", "1").CombinedOutput()
		treeOutput, _ := svnCommand(t, "svnlook", "tree", repositoryPath, "-r", "1").CombinedOutput()
		revisionData, _ := os.ReadFile(filesystem.unpackedRevisionPath(1))
		footer, _ := parseLogicalFooter(revisionData)
		t.Fatalf("svnadmin verify: %v\n%s\nsvnfsfs dump-index:\n%s\nsvnlook tree:\n%s\nrevision data:\n%s\nindexes: %x", err, output, indexOutput, treeOutput, revisionData[:footer.l2pOffset], revisionData[footer.l2pOffset:])
	}
}

func TestCommitPhysicalRevisionWithSVNAdmin(t *testing.T) {
	t.Parallel()
	svnadmin, err := exec.LookPath("svnadmin")
	if err != nil {
		t.Skip("svnadmin is not installed")
	}
	repositoryPath := filepath.Join(t.TempDir(), "repository")
	if output, combinedOutputErr := svnCommand(t, svnadmin, "create", "--compatible-version", "1.8", repositoryPath).CombinedOutput(); combinedOutputErr != nil {
		t.Fatalf("svnadmin create: %v\n%s", combinedOutputErr, output)
	}
	filesystem, err := Open(t.Context(), repositoryPath)
	if err != nil {
		t.Fatal(err)
	}
	transactionValue, err := filesystem.BeginTxn(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	transaction := transactionValue.(*Transaction)
	rootValue, err := transaction.Root(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	root := rootValue.(*TxnRoot)
	if makeFileErr := root.MakeFile(t.Context(), "/physical.txt"); makeFileErr != nil {
		t.Fatal(makeFileErr)
	}
	content := []byte("physical addressing\n")
	if applyTextErr := root.ApplyText(t.Context(), "/physical.txt", bytes.NewReader(content)); applyTextErr != nil {
		t.Fatal(applyTextErr)
	}
	if revision, commitErr := transaction.Commit(t.Context(), nil, false); commitErr != nil || revision != 1 {
		t.Fatalf("commit revision = %d, error = %v", revision, commitErr)
	}
	revisionRoot, err := filesystem.RevisionRoot(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var actual bytes.Buffer
	if err := revisionRoot.FileContents(t.Context(), "/physical.txt", &actual); err != nil || !bytes.Equal(actual.Bytes(), content) {
		t.Fatalf("content = %q, error = %v", actual.Bytes(), err)
	}
	if output, err := svnCommand(t, svnadmin, "verify", repositoryPath).CombinedOutput(); err != nil {
		revisionData, _ := os.ReadFile(filesystem.unpackedRevisionPath(1))
		t.Fatalf("svnadmin verify: %v\n%s\nrevision data:\n%s", err, output, revisionData)
	}
}
