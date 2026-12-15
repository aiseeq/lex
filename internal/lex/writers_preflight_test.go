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

func TestRefreshPreflightsIndirectRecord(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		t.Run(map[bool]string{false: "canonical", true: "reordered"}[malformed], func(t *testing.T) {
			codex, rules, _, target, _ := overrideFixture(t)
			record := overridePath(codex, "record")
			mustWrite(t, record, []byte("---\nid: record\nцель: причина\nоснование: тест\nснять_когда: условие\nзапись: true\nпереопределяет: "+target+"\n---\nrecord\n"))
			if malformed {
				reorderRequiredHeaderForTest(t, record)
			}
			source := "- Новое правило\n- Правило первое\n- Правило второе\n"
			mustWrite(t, rules, []byte(source))
			before := writerFileHashes(t, filepath.Dir(codex))
			err := importData(codex, rules, "rules.md", []byte(source), true)
			if malformed {
				if err == nil || !strings.Contains(err.Error(), "keys out of order") {
					t.Fatalf("error: %v", err)
				}
				if !reflect.DeepEqual(before, writerFileHashes(t, filepath.Dir(codex))) {
					t.Fatal("files changed")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(record)
				if err != nil || !strings.Contains(string(raw), "переопределяет: rules.md/fragment-2") {
					t.Fatalf("record: %s, %v", raw, err)
				}
			}
		})
	}
}

func TestQuotesPreflightAllManifests(t *testing.T) {
	for _, malformed := range []bool{false, true} {
		t.Run(map[bool]string{false: "canonical", true: "reordered"}[malformed], func(t *testing.T) {
			root := t.TempDir()
			codex := filepath.Join(root, "codex")
			var paths []string
			for _, name := range []string{"a.md", "b.md"} {
				out := filepath.Join(root, name)
				body := []byte("Правило (пользователь 03.02: «пример»).\n")
				mustWrite(t, out, body)
				if err := importData(codex, out, name, body, false); err != nil {
					t.Fatal(err)
				}
				m := mustReadManifest(t, manifestOf(t, codex, name))
				paths = append(paths, overridePath(codex, m.parts[0]))
			}
			if malformed {
				reorderRequiredHeaderForTest(t, paths[1])
			}
			before := writerFileHashes(t, root)
			err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "report.json")})
			if malformed {
				if err == nil || !strings.Contains(err.Error(), "keys out of order") {
					t.Fatalf("error: %v", err)
				}
				if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
					t.Fatal("files changed")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				for _, path := range paths {
					raw, err := os.ReadFile(path)
					if err != nil || !strings.Contains(string(raw), "основание: (пользователь") {
						t.Fatalf("fragment: %s, %v", raw, err)
					}
				}
			}
		})
	}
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
	err := importData(codex, out, "out.md", []byte("body\n"), false)
	if err == nil || !strings.Contains(err.Error(), "keys out of order") {
		t.Fatalf("error: %v", err)
	}
	if !reflect.DeepEqual(before, writerFileHashes(t, root)) {
		t.Fatal("files changed")
	}
}

func TestRefreshPreflightsInvalidKindInIndirectRecord(t *testing.T) {
	codex, rules, _, target, _ := overrideFixture(t)
	record := overridePath(codex, "record")
	mustWrite(t, record, []byte("---\nid: record\nцель: причина\nоснование: тест\nснять_когда: условие\nзапись: true\nпереопределяет: "+target+"\nвид: ---\n---\nrecord\n"))
	source := "- Новое правило\n- Правило первое\n- Правило второе\n"
	mustWrite(t, rules, []byte(source))
	before := writerFileHashes(t, filepath.Dir(codex))
	err := importData(codex, rules, "rules.md", []byte(source), true)
	if err == nil || !strings.Contains(err.Error(), "invalid вид") {
		t.Fatalf("error: %v", err)
	}
	if !reflect.DeepEqual(before, writerFileHashes(t, filepath.Dir(codex))) {
		t.Fatal("files changed")
	}
}
