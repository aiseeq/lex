package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiseeq/lex/internal/lex"
)

func TestCheckWarnsDraftAfterDelimiterInBasis(t *testing.T) {
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "output.md")
	if err := os.WriteFile(output, []byte("Rule.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(codex, "frag", "*", "*.md"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("fragments = %v, err = %v", paths, err)
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("основание: \n"), []byte("основание: ---\n"), 1)
	raw = bytes.Replace(raw, []byte("снять_когда: \n"), []byte("снять_когда: \ndraft: true\n"), 1)
	if err := os.WriteFile(paths[0], raw, 0644); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := captureStreams(t, func() error { return run([]string{"check", "--codex", codex}) })
	if err != nil || !strings.Contains(stderr, paths[0]+": draft: true") {
		t.Fatalf("stderr = %q, err = %v", stderr, err)
	}
}
