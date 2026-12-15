package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func reorderRequiredHeaderForTest(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(raw, []byte("\n"))
	if len(lines) < 6 {
		t.Fatalf("short fragment: %q", raw)
	}
	// id, основание, цель, снять_когда: deliberately out of canonical order.
	reordered := bytes.Join(append([][]byte{lines[0], lines[1], lines[3], lines[2]}, lines[4:]...), nil)
	mustWrite(t, path, reordered)
}

func TestWritersRefuseReorderedFragmentWithoutChangingFiles(t *testing.T) {
	t.Run("absorb", func(t *testing.T) {
		root := t.TempDir()
		codex, output := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
		if err := importData(codex, output, "out.md", []byte("body\n"), false); err != nil {
			t.Fatal(err)
		}
		if err := Build(codex, false); err != nil {
			t.Fatal(err)
		}
		m := mustReadManifest(t, manifestOf(t, codex, "out.md"))
		frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
		reorderRequiredHeaderForTest(t, frag)
		before := writerFileHashes(t, root)
		err := Absorb(codex, output, AbsorbOptions{})
		if err == nil || !strings.Contains(err.Error(), "keys out of order") {
			raw, readErr := os.ReadFile(frag)
			t.Fatalf("absorb accepted reordered fragment: err=%v parts=%v frag=%q readErr=%v", err, m.parts, raw, readErr)
		}
		if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
			t.Fatal("absorb changed files after refusing reordered fragment")
		}
	})

	t.Run("sub", func(t *testing.T) {
		codex, outputs := subFixture(t, false, []subFrag{{"a/one", "target", "body text\n"}}, map[string][]string{"a.md": {"a/one"}})
		root := filepath.Dir(codex)
		frag := filepath.Join(codex, "frag", "a", "one.md")
		reorderRequiredHeaderForTest(t, frag)
		before := writerFileHashes(t, root)
		_, err := Sub(codex, outputs["a.md"], []SubEdit{one("body text", "changed")})
		if err == nil || !strings.Contains(err.Error(), "keys out of order") {
			t.Fatal("sub accepted reordered fragment")
		}
		if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
			t.Fatal("sub changed files after refusing reordered fragment")
		}
	})

	t.Run("import refresh", func(t *testing.T) {
		root := t.TempDir()
		codex, output := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
		if err := importData(codex, output, "out.md", []byte("body\n"), false); err != nil {
			t.Fatal(err)
		}
		if err := Build(codex, false); err != nil {
			t.Fatal(err)
		}
		m := mustReadManifest(t, manifestOf(t, codex, "out.md"))
		frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
		reorderRequiredHeaderForTest(t, frag)
		before := writerFileHashes(t, root)
		err := ImportWithOptions(codex, output, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "keys out of order") {
			raw, readErr := os.ReadFile(frag)
			t.Fatalf("import --refresh accepted reordered fragment: err=%v parts=%v frag=%q readErr=%v", err, m.parts, raw, readErr)
		}
		if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
			t.Fatal("import --refresh changed files after refusing reordered fragment")
		}
	})

	t.Run("override", func(t *testing.T) {
		codex, _, _, _, amendment := overrideFixture(t)
		root := filepath.Dir(codex)
		addOverride(t, codex, amendment, "rules.md/fragment-1", true)
		frag := overridePath(codex, amendment)
		reorderRequiredHeaderForTest(t, frag)
		before := writerFileHashes(t, root)
		err := ConfirmOverrides(codex, amendment)
		if err == nil || !strings.Contains(err.Error(), "keys out of order") {
			t.Fatal("override accepted reordered fragment")
		}
		if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
			t.Fatal("override changed files after refusing reordered fragment")
		}
	})
}
