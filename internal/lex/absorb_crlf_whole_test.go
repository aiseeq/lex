package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAbsorbRefusesWholeFileCRLF(t *testing.T) {
	codex, out := t.TempDir(), filepath.Join(t.TempDir(), "guide.md")
	if err := importData(codex, out, "guide.md", []byte("# Guide\n\n- first\n\n- second\n")); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte("- first"), []byte("- changed first"), 1)
	crlf := bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))
	mustWrite(t, out, crlf)
	before := treeBytes(t, codex)
	err = Absorb(codex, out, AbsorbOptions{DraftDir: codex})
	if err == nil || !strings.Contains(err.Error(), "CRLF") || !strings.Contains(err.Error(), "LF") {
		t.Fatalf("absorb error = %v; want CRLF refusal advising return to LF", err)
	}
	if !bytes.Equal(before, treeBytes(t, codex)) {
		t.Fatal("refused absorb changed codex")
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, crlf) {
		t.Fatalf("refused absorb changed output: got %q, err %v", got, err)
	}
}
