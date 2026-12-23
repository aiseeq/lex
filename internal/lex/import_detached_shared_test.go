package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestImportKeepsOccupiedSharedFragment(t *testing.T) {
	root, codex, a, b, c, sharedID := detachedSharedFixture(t)
	sharedPath := filepath.Join(codex, "frag", filepath.FromSlash(sharedID)+".md")
	sharedBefore := mustRead(t, sharedPath)
	bBefore, cBefore := mustRead(t, b), mustRead(t, c)
	manifestPath := filepath.Join(codex, "manifest", codexKey("docs/a.md")+".yaml")
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	want := []byte("# a\n\nShared, para!\n")
	mustWrite(t, a, want)
	if err := ImportWithOptions(codex, a, ImportOptions{Home: root}); err != nil {
		t.Fatalf("import: %v", err)
	}
	if got := mustRead(t, sharedPath); !bytes.Equal(got, sharedBefore) {
		t.Fatal("import changed the occupied shared fragment")
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, a); !bytes.Equal(got, want) {
		t.Fatalf("build changed a.md: got %q, want %q", got, want)
	}
	if got := mustRead(t, b); !bytes.Equal(got, bBefore) {
		t.Fatal("b.md changed during import")
	}
	if got := mustRead(t, c); !bytes.Equal(got, cBefore) {
		t.Fatal("c.md changed during import")
	}
	if _, err := CheckWithWarnings(codex, CheckOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestImportReusesOwnOrphanFragment(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	a := filepath.Join(root, "docs", "a.md")
	if err := os.MkdirAll(filepath.Dir(a), directoryMode); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, a, []byte("# a\n\nx\n"))
	if err := ImportWithOptions(codex, a, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(codex, "manifest", codexKey("docs/a.md")+".yaml")
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	want := []byte("# a\n\nx\n")
	mustWrite(t, a, want)
	if err := ImportWithOptions(codex, a, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.parts, codexKey("docs/a.md")+"/x-1") {
		t.Fatalf("own orphan ID was not reused; parts = %v", m.parts)
	}
	assembled, err := manifestBody(codex, m)
	if err != nil || !bytes.Equal(assembled, want) {
		t.Fatalf("imported fragments = %q, err = %v; want %q", assembled, err, want)
	}
	if _, err := CheckWithWarnings(codex, CheckOptions{}); err != nil {
		t.Fatal(err)
	}
}
