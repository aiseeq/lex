package lex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshPartialWritePreflightsIncomingFragmentAndManifest(t *testing.T) {
	for _, target := range []string{"fragment", "manifest"} {
		t.Run(target, func(t *testing.T) {
			root, codex, out := quoteFixture(t, "- Поправка первая (пользователь 03.02: «Пример правила»).\n")
			moveRefreshQuotes(t, root, codex)
			oldID := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
			amend := filepath.Join(root, "amend.md")
			mustWrite(t, amend, []byte("- Уточнение.\n"))
			if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
				t.Fatal(err)
			}
			amendID := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
			addOverride(t, codex, amendID, oldID, true)
			if err := ConfirmOverrides(codex, amendID); err != nil {
				t.Fatal(err)
			}
			if err := BuildWithOptions(codex, BuildOptions{Output: amend}); err != nil {
				t.Fatal(err)
			}
			permissionPath := overridePath(codex, amendID)
			if target == "manifest" {
				permissionPath = manifestOf(t, codex, "amend.md")
			}
			if err := os.Chmod(permissionPath, 0444); err != nil {
				t.Fatal(err)
			}
			before := writerFileHashes(t, codex)
			mustWrite(t, out, []byte(purposeRead(t, out)+"\n"))
			if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err == nil {
				t.Fatal("refresh succeeded with a read-only incoming correction")
			}
			if got := writerFileHashes(t, codex); !mapsEqual(before, got) {
				t.Fatal("refused refresh changed codex bytes")
			}
			if err := os.Chmod(permissionPath, 0644); err != nil {
				t.Fatal(err)
			}
			if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err != nil {
				t.Fatalf("refresh after permission restore = %v", err)
			}
			newID := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
			if newID == oldID || overrideLinks([]byte(purposeRead(t, overridePath(codex, amendID))))[0].target != newID {
				t.Fatalf("incoming correction was not updated: %s -> %s", oldID, newID)
			}
		})
	}
}

func TestRefreshPartialWritePreflightsDoubleMDManifest(t *testing.T) {
	codex, _, _, _, amendID := overrideFixture(t)
	manifest := manifestOf(t, codex, "amend.md")
	m := mustReadManifest(t, manifest)
	id := amendID + ".md"
	m.parts[0] = id
	if err := writeManifest(manifest, m, m.links); err != nil {
		t.Fatal(err)
	}
	path := overridePath(codex, id)
	raw := []byte("---\nid: " + id + "\nцель: причина\nоснование: тест\nснять_когда: условие\nпереопределяет: rules.md/fragment-1\n---\n- Уточнение.\n")
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(manifest, 0444); err != nil {
		t.Fatal(err)
	}
	if err := preflightCodeConfirmation(codex, path, id+".md", []byte(strings.Replace(string(raw), "Уточнение", "Правка", 1))); err == nil {
		t.Fatal("preflight missed the manifest for a fragment ending in .md")
	}
}

func TestRefreshPartialWriteAllowsUnchangedReadOnlyFragment(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Общий пункт.\n- Второй пункт.\n")
	manifestPath := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, manifestPath)
	sharedID := m.parts[0]
	fragment := overridePath(codex, sharedID)
	sharedOutput := filepath.Join(root, "shared.md")
	sharedSource := []byte("- Общий пункт.\n")
	mustWrite(t, sharedOutput, sharedSource)
	sharedManifest := manifest{out: sharedOutput, hash: sha(sharedSource), builtHash: sha(sharedSource), parts: []string{sharedID}, fragmentHashes: map[string]string{sharedID: sha(mustReadBytes(t, fragment))}}
	if err := writeManifest(filepath.Join(codex, "manifest", codexKey("shared.md")+".yaml"), sharedManifest, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(fragment, 0444); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Общий пункт.\n- Второй пункт уточнён.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatalf("refresh rejected unchanged read-only fragment: %v", err)
	}
	info, err := os.Stat(fragment)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0444 {
		t.Fatalf("shared fragment mode = %v; want 0444", info.Mode().Perm())
	}
}

func mustReadBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRefreshPartialWriteStatusAvoidsRefusedRefresh(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	manifest := manifestOf(t, codex, "CLAUDE.md")
	if err := os.Chmod(manifest, 0444); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Пиши.\n\n- Читай.\n"))
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Command, "lex absorb --codex ") {
		t.Fatalf("status = %+v, %v; want absorb, which keeps this reorder, not refresh", entries, err)
	}
}
