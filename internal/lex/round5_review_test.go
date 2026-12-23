package lex

import (
	"bytes"
	"os"
	"path/filepath"

	"testing"
)

func TestImportRefusesMalformedRecordCandidateWithoutChangingFiles(t *testing.T) {
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
	path := filepath.Join(codex, "frag", "out.md", "record.md")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, []byte("---\nid: record\nцель: goal\nоснование: why\nснять_когда: when\nзапись: true\n---\nrecord body\n"))
	reorderRequiredHeaderForTest(t, path)
	mustWrite(t, output, []byte("new\n"))
	before := treeBytes(t, root)
	err := importData(codex, output, "out.md", []byte("new\n"))
	if err == nil {
		t.Fatal("import accepted malformed record candidate")
	}
	if !bytes.Equal(before, treeBytes(t, root)) {
		t.Fatal("import modified files after refusing malformed record")
	}
}

func TestStagedPurposeCheckNormalizesReorderedFragment(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	path := fragmentOf(t, codex, "a.md")
	reorderRequiredHeaderForTest(t, path)
	purposeSet(t, codex, false)
	if err := git("add", "cx/purpose.json", "cx/frag/a.md"); err != nil {
		t.Fatal(err)
	}
	if err := git("commit", "-q", "-m", "purpose off"); err != nil {
		t.Fatal(err)
	}
	purposeSet(t, codex, true)
	if err := git("add", "cx/purpose.json"); err != nil {
		t.Fatal(err)
	}
	warnings, err := checkInWithWarnings(t, repo, codex)
	if err != nil {
		t.Fatalf("staged purpose-only check rejected the committed reordered header: %v; warnings=%v", err, warnings)
	}
}
