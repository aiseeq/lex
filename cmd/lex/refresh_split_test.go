package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A hand-merged fragment that refresh splits in the old order is not a reorder.
func TestRefreshSplitsMergedFragmentInOldOrder(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	codex, out := filepath.Join(root, "codex"), filepath.Join(root, "rules.md")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hash := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	const header = "---\nid: rules.md/%s\nцель: \nоснование: %s\nснять_когда: \n---\n"
	merged := fmt.Sprintf(header, "read-1", "книга") + "- Read.\n- Б.\n"
	last := fmt.Sprintf(header, "fragment-1", "") + "- В."
	const built = "- Read.\n- Б.\n- В."
	write(filepath.Join(codex, "frag", "rules.md", "read-1.md"), merged)
	write(filepath.Join(codex, "frag", "rules.md", "fragment-1.md"), last)
	write(filepath.Join(codex, "manifest", "rules.md.yaml"), fmt.Sprintf("out: %q\nsource_sha256: %s\nbuilt_sha256: %s\nheader: false\nparts:\n  - \"rules.md/read-1\"\n  - \"rules.md/fragment-1\"\nfragment_sha256:\n  \"rules.md/read-1\": %s\n  \"rules.md/fragment-1\": %s\n", out, hash(built), hash(built), hash(merged), hash(last)))
	write(out, built+"\n")
	for _, args := range [][]string{{"import", "--refresh", "--codex", codex, out}, {"build", "--codex", codex, "--check"}} {
		if text, err := captureRun(t, args...); err != nil {
			t.Fatalf("lex %q: %v\n%s", args, err, text)
		}
	}
	parts, err := filepath.Glob(filepath.Join(codex, "frag", "rules.md", "*.md"))
	if err != nil || len(parts) != 3 {
		t.Fatalf("fragments = %q, %v; want one per item", parts, err)
	}
}
