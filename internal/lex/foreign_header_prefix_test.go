package lex

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestForeignHeaderActionNamesLineBehindPrefixedFrontMatter(t *testing.T) {
	dir := t.TempDir()
	body := "# B\n\n- one\n"
	actual := []byte("\xef\xbb\xbf---\nname: x\n---\n" + string(generatedMarkerForCodex("source", filepath.Join(dir, "codex-a"))) + body)
	m := manifest{out: filepath.Join(dir, "b.md")}
	for _, header := range []bool{false, true} {
		m.header = header
		manifestPath := filepath.Join(dir, "codex-b", "manifest", "b.md.yaml")
		action := (&outputCopy{}).foreignHeaderAction(actual, []byte("---\nname: x\n---\n"+body), m, manifestPath)
		if !strings.Contains(action, "line 4, the foreign header") {
			t.Fatalf("header=%v: action = %q, want line 4", header, action)
		}
	}
}
