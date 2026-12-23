package lex

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writerFileHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		hashes[path] = sha(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hashes
}

func TestFirstImportPreflightsOrphan(t *testing.T) {
	root := t.TempDir()
	codex, out := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
	mustWrite(t, out, []byte("body\n"))
	path := overridePath(codex, "out.md/orphan-1")
	if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, []byte("---\nid: out.md/orphan-1\nоснование: тест\nцель: тест\nснять_когда: тест\n---\nold\n"))
	before := writerFileHashes(t, root)
	err := importData(codex, out, "out.md", []byte("body\n"))
	if err == nil || !strings.Contains(err.Error(), "keys out of order") {
		t.Fatalf("error: %v", err)
	}
	if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
		t.Fatal("files changed")
	}
}
