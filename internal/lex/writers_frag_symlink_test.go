package lex

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func fragSymlinkHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			hashes[path] = "link:" + target
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		hashes[path] = sha(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hashes
}

func TestRefreshAfterEmptyImport(t *testing.T) {
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
	mustWrite(t, output, nil)
	if err := ImportWithOptions(codex, output, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(codex, "frag")); !os.IsNotExist(err) {
		t.Fatalf("expected missing frag, got %v", err)
	}
	mustWrite(t, output, []byte("hello\n"))
	if err := ImportWithOptions(codex, output, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(codex, "frag", "out.md", "hello-1.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: out.md/hello-1\nцель: \nоснование: \nснять_когда: \n---\nhello\n"
	if string(raw) != want {
		t.Fatalf("fragment: %q", raw)
	}
}

func TestAbsorbWithSymlinkedFragmentDirectory(t *testing.T) {
	for _, tc := range []struct {
		name              string
		collision, nested bool
		want              string
	}{
		{name: "canonical"},
		{name: "malformed record", collision: true, want: "keys out of order"},
		{name: "nested symlink collision", collision: true, nested: true, want: "new fragment path already exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, codex, output := quoteFixture(t, "- Правило первое\n- Правило второе\n")
			frag := filepath.Join(codex, "frag")
			mp := manifestOf(t, codex, "CLAUDE.md")
			target := frag
			if tc.nested {
				target = filepath.Join(frag, manifestKey(mp))
			}
			store := filepath.Join(root, "fragment-store")
			if err := os.Rename(target, store); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(store, target); err != nil {
				t.Fatal(err)
			}
			if tc.collision {
				path := filepath.Join(frag, manifestKey(mp), "fragment-3.md")
				mustWrite(t, path, []byte("---\nid: record\nоснование: тест\nцель: тест\nснять_когда: тест\nзапись: true\n---\nrecord\n"))
			}
			want := "- Правило первое\n- Правило второе\n- Правило третье\n"
			mustWrite(t, output, []byte(want))
			before := fragSymlinkHashes(t, root)
			err := Absorb(codex, output, AbsorbOptions{})
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
				if !reflect.DeepEqual(before, fragSymlinkHashes(t, root)) {
					t.Fatal("files changed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := Build(codex, true); err != nil {
				t.Fatalf("build --check: %v", err)
			}
			m := mustReadManifest(t, mp)
			if len(m.parts) != 3 || m.parts[2] != manifestKey(mp)+"/fragment-3" {
				t.Fatalf("parts = %v", m.parts)
			}
		})
	}
}

func TestAbsorbEditedFragmentThroughSymlinkedFrag(t *testing.T) {
	root, codex, output := quoteFixture(t, "- Правило первое\n- Правило второе\n")
	frag := filepath.Join(codex, "frag")
	store := filepath.Join(root, "store")
	if err := os.Rename(frag, store); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, frag); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, output, []byte("- Правило ПЕРВОЕ\n- Правило второе\n"))
	if err := Absorb(codex, output, AbsorbOptions{}); err != nil {
		t.Fatalf("absorb through frag symlink: %v", err)
	}
}

func TestRefreshFindsOverrideThroughSymlinkedFrag(t *testing.T) {
	codex, rules, _, target, _ := overrideFixture(t)
	root := filepath.Dir(codex)
	frag, store := filepath.Join(codex, "frag"), filepath.Join(root, "store")
	if err := os.Rename(frag, store); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, frag); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(frag, "record.md")
	mustWrite(t, path, []byte("---\nid: record\nоснование: тест\nцель: тест\nснять_когда: тест\nзапись: true\nпереопределяет: "+target+"\n---\nrecord\n"))
	source := []byte("- Новое правило\n- Правило первое\n- Правило второе\n")
	mustWrite(t, rules, source)
	before := fragSymlinkHashes(t, root)
	err := importData(codex, rules, "rules.md", source, true)
	if err == nil || !strings.Contains(err.Error(), "keys out of order") {
		t.Fatalf("error: %v", err)
	}
	if !reflect.DeepEqual(before, fragSymlinkHashes(t, root)) {
		t.Fatal("files changed")
	}
}
