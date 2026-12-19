package lex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckCodexWriteRejectsFileAndDirectoryAliases(t *testing.T) {
	codex := t.TempDir()
	fragDir := filepath.Join(codex, "frag", "topic")
	if err := os.MkdirAll(fragDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fragment := filepath.Join(fragDir, "record.md")
	if err := os.WriteFile(fragment, []byte("fragment\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hardlink := filepath.Join(codex, "report.json")
	if err := os.Link(fragment, hardlink); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, hardlink); err == nil || !strings.Contains(err.Error(), "alias") {
		t.Fatalf("hard link was not rejected with an alias error: %v", err)
	}

	alias := filepath.Join(codex, "linked-frag")
	if err := os.Symlink(filepath.Join(codex, "frag"), alias); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, filepath.Join(alias, "new.md")); err == nil || !strings.Contains(err.Error(), "protected directory") {
		t.Fatalf("missing file in fragment directory was not rejected: %v", err)
	}
}

func TestCheckCodexWriteRejectsHardlinkToOtherFragmentWhenAllowed(t *testing.T) {
	codex := t.TempDir()
	firstDir := filepath.Join(codex, "frag", "rules.md")
	secondDir := filepath.Join(codex, "frag", "rules2.md")
	if err := os.MkdirAll(firstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(secondDir, 0o755); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(firstDir, "rule.md")
	second := filepath.Join(secondDir, "other.md")
	if err := os.WriteFile(first, []byte("first fragment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("second fragment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(first, second); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, second, first); err == nil || !strings.Contains(err.Error(), "alias") {
		t.Fatalf("hard link to another fragment was allowed: %v", err)
	}
}

func TestCheckCodexWriteAllowsDanglingSymlinkOutsideAndRejectsInside(t *testing.T) {
	codex := t.TempDir()
	fragDir := filepath.Join(codex, "frag", "topic")
	if err := os.MkdirAll(fragDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "report.json"), filepath.Join(codex, "rep.json")); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, filepath.Join(codex, "rep.json")); err != nil {
		t.Fatalf("dangling external report symlink was rejected: %v", err)
	}
	if err := os.Symlink(filepath.Join(fragDir, "report.json"), filepath.Join(codex, "inside.json")); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, filepath.Join(codex, "inside.json")); err == nil {
		t.Fatal("dangling symlink into fragments was allowed")
	}
}

func TestCheckCodexWriteAllowsFragmentWritesAndExternalReports(t *testing.T) {
	codex := t.TempDir()
	fragDir := filepath.Join(codex, "frag", "deep")
	if err := os.MkdirAll(fragDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fragment := filepath.Join(fragDir, "record.md")
	if err := os.WriteFile(fragment, []byte("fragment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, fragment, fragment); err != nil {
		t.Fatalf("intended fragment write was rejected: %v", err)
	}
	if err := checkCodexWrite(codex, filepath.Join(fragDir, "other.md"), fragment); err == nil || !strings.Contains(err.Error(), "protected directory") {
		t.Fatalf("allowed fragment parent also allowed a different missing file: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "external")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	path := outside
	for range 45 {
		path = filepath.Join(path, "nested")
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, filepath.Join(path, "report.json")); err != nil {
		t.Fatalf("deep external report was rejected: %v", err)
	}
}
