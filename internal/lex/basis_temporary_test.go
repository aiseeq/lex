package lex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBasisTemporaryPathWarnings(t *testing.T) {
	codex := t.TempDir()
	temporary := filepath.Join(codex, "drafts")
	if err := os.MkdirAll(temporary, 0755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(temporary, "source.md")
	mustWrite(t, inside, []byte("one\ntwo\n"))
	oldSibling := filepath.Join(codex, "drafts-old", "source.md")
	if err := os.MkdirAll(filepath.Dir(oldSibling), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, oldSibling, []byte("one\n"))
	basis := inside + ":2, " + inside + ":2; " + oldSibling + "; missing.md; «quoted text " + inside + "»"
	warnings, err := basisPathWarnings(codex, "frag/rule.md", []string{basis}, purposeConfig{Temporary: []string{"drafts"}, Permanent: "sources"})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], inside+":2") || !strings.Contains(warnings[0], `"sources"`) {
		t.Fatalf("temporary warnings = %v", warnings)
	}
	missing, err := basisPathWarnings(codex, "frag/rule.md", []string{"missing/source.md"}, purposeConfig{Temporary: []string{"drafts"}})
	if err != nil || len(missing) != 1 {
		t.Fatalf("missing reference warning = %v, err = %v", missing, err)
	}
}

func TestBasisTemporaryPathWarningsFollowSymlinks(t *testing.T) {
	codex := t.TempDir()
	temporary := filepath.Join(codex, "temporary")
	persistent := filepath.Join(codex, "persistent")
	if err := os.MkdirAll(temporary, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(persistent, 0755); err != nil {
		t.Fatal(err)
	}
	temporaryFile := filepath.Join(temporary, "source.md")
	mustWrite(t, temporaryFile, []byte("source\n"))
	persistentFile := filepath.Join(persistent, "source.md")
	mustWrite(t, persistentFile, []byte("source\n"))
	siblingFile := filepath.Join(codex, "temporary-old", "source.md")
	if err := os.MkdirAll(filepath.Dir(siblingFile), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, siblingFile, []byte("source\n"))
	linkedSource := filepath.Join(persistent, "linked.md")
	if err := os.Symlink(temporaryFile, linkedSource); err != nil {
		t.Fatal(err)
	}
	temporaryAlias := filepath.Join(codex, "temporary-alias")
	if err := os.Symlink(temporary, temporaryAlias); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		basis     string
		temporary string
		want      int
	}{
		{name: "persistent symlink to temporary source", basis: linkedSource, temporary: temporary, want: 1},
		{name: "temporary directory symlink", basis: temporaryFile, temporary: temporaryAlias, want: 1},
		{name: "common prefix sibling", basis: siblingFile, temporary: temporary, want: 0},
		{name: "persistent file", basis: persistentFile, temporary: temporary, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			warnings, err := basisPathWarnings(codex, "frag/rule.md", []string{tc.basis}, purposeConfig{Temporary: []string{tc.temporary}})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(warnings); got != tc.want {
				t.Fatalf("warnings = %v, want %d", warnings, tc.want)
			}
		})
	}
}

func TestBasisTemporaryPathWarningIgnoresEmptyDirectory(t *testing.T) {
	codex := t.TempDir()
	file := filepath.Join(codex, "source.md")
	mustWrite(t, file, []byte("source\n"))
	warnings, err := basisPathWarnings(codex, "frag/rule.md", []string{file}, purposeConfig{Temporary: []string{""}})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want no temporary warning", warnings)
	}
}

func TestStagedBasisTemporaryPathWarningUsesIndexedPurpose(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	root := filepath.Join(repo, "temporary")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "source.md"), []byte("source\n"))
	fragment := fragmentOf(t, codex, "a.md")
	raw, err := os.ReadFile(fragment)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "source.md")
	raw = []byte(strings.Replace(string(raw), "основание: \n", "основание: "+path+"\n", 1))
	mustWrite(t, fragment, raw)
	mustWrite(t, filepath.Join(codex, "purpose.json"), []byte(`{"temporary":["`+root+`"],"permanent":"sources"}`))
	if err := git("add", "cx/frag/a.md", "cx/purpose.json"); err != nil {
		t.Fatal(err)
	}
	warnings, err := checkInWithWarnings(t, repo, codex)
	if err != nil {
		t.Fatalf("staged check error = %v; warnings = %v", err, warnings)
	}
	if countWarningsContaining(warnings, basisTemporaryWarning) != 1 || !strings.Contains(strings.Join(warnings, "\n"), "sources") {
		t.Fatalf("staged temporary warning = %v", warnings)
	}
}
