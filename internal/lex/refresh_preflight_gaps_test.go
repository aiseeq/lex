package lex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshPreflightGapsAliasPrivateSnapshotAndRetry(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первое правило.\n\n- Второе правило.\n\n- Поправка.\n")
	manifestPath := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, manifestPath)
	if len(m.parts) != 3 {
		t.Fatalf("parts = %v; want three", m.parts)
	}
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	amendManifest := manifestOf(t, codex, "amend.md")
	am := mustReadManifest(t, amendManifest)
	addOverride(t, codex, am.parts[0], m.parts[0], true)
	if err := ConfirmOverrides(codex, am.parts[0]); err != nil {
		t.Fatal(err)
	}
	correction := overridePath(codex, am.parts[0])
	correctionRaw := mustReadBytes(t, correction)
	protected := filepath.Join(codex, "frag", "z.md")
	if err := os.Remove(correction); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, protected, correctionRaw)
	if err := os.Symlink(protected, correction); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(overridePath(codex, m.parts[0]), 0444); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Второе правило.\n\n- Первое правило.\n\n- Поправка.\n"))
	before := writerFileHashes(t, codex)
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err == nil {
		t.Fatal("refresh succeeded through an alias of a protected file")
	}
	if after := writerFileHashes(t, codex); !mapsEqual(before, after) {
		t.Fatalf("refused refresh changed codex: before=%v after=%v", before, after)
	}
	if err := os.Remove(correction); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, correction, correctionRaw)
	if err := os.Chmod(overridePath(codex, m.parts[0]), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatalf("retry refresh: %v", err)
	}
	assertRefreshPreflightCorrection(t, codex, amendManifest, am.parts[0])
}

func TestRefreshPreflightGapsDeleteOrderSnapshotAndRetry(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первое правило.\n\n- Второе правило.\n")
	manifestPath := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, manifestPath)
	oldID := m.parts[0]
	oldPath := overridePath(codex, oldID)
	raw := mustReadBytes(t, oldPath)
	newID := "z/fragment-1"
	newRaw := []byte(strings.Replace(string(raw), "id: "+oldID, "id: "+newID, 1))
	if err := os.Remove(oldPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(overridePath(codex, newID)), 0755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, overridePath(codex, newID), newRaw)
	m.fragmentHashes[newID] = sha(newRaw)
	m.parts[0] = newID
	delete(m.fragmentHashes, oldID)
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(codex, "frag", "z")
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Первое правило изменено.\n\n- Второе правило.\n"))
	before := writerFileHashes(t, codex)
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err == nil {
		t.Fatal("refresh succeeded despite inaccessible fragment directory")
	}
	if after := writerFileHashes(t, codex); !mapsEqual(before, after) {
		t.Fatalf("refused refresh changed codex: before=%v after=%v", before, after)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatalf("retry refresh: %v", err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Check: true}); err != nil {
		t.Fatalf("build --check after retry: %v", err)
	}
}

func TestRefreshPreflightGapsDoubleMDManifestSnapshotAndRetry(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Правило первое. (пользователь 03.02: «Сохранить»).\n")
	moveRefreshQuotes(t, root, codex)
	oldID := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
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
	manifestPath := manifestOf(t, codex, "amend.md")
	m := mustReadManifest(t, manifestPath)
	oldID = m.parts[0]
	newID := oldID + ".md"
	fragmentPath := overridePath(codex, oldID)
	raw := strings.Replace(purposeRead(t, fragmentPath), "id: "+oldID, "id: "+newID, 1)
	if err := os.Remove(fragmentPath); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, overridePath(codex, newID), []byte(raw))
	m.parts[0] = newID
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(overridePath(codex, newID), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(manifestPath, 0444); err != nil {
		t.Fatal(err)
	}
	before := writerFileHashes(t, codex)
	mustWrite(t, out, []byte(purposeRead(t, out)+"\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err == nil {
		t.Fatal("refresh succeeded with read-only incoming correction manifest")
	}
	if after := writerFileHashes(t, codex); !mapsEqual(before, after) {
		t.Fatal("refused refresh changed codex bytes")
	}
	if err := os.Chmod(manifestPath, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatalf("retry refresh: %v", err)
	}
	updated := mustReadManifest(t, manifestPath)
	if len(updated.parts) != 1 || updated.parts[0] != amendID+".md" || updated.fragmentHashes[updated.parts[0]] != sha(mustReadBytes(t, overridePath(codex, updated.parts[0]))) {
		t.Fatalf("corrected fragment manifest mismatch: %+v", updated)
	}
}

func TestRefreshPreflightGapsDoubleMDCorrectionSnapshotAndRetry(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Правило первое. (пользователь 03.02: «Сохранить»).\n")
	moveRefreshQuotes(t, root, codex)
	oldID := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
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
	manifestPath := manifestOf(t, codex, "amend.md")
	m := mustReadManifest(t, manifestPath)
	oldID = m.parts[0]
	newID := oldID + ".md"
	oldPath := overridePath(codex, oldID)
	newPath := overridePath(codex, newID)
	raw := strings.Replace(purposeRead(t, oldPath), "id: "+oldID, "id: "+newID, 1)
	if err := os.Remove(oldPath); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, newPath, []byte(raw))
	m.parts[0] = newID
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(newPath, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(manifestPath, 0444); err != nil {
		t.Fatal(err)
	}
	before := writerFileHashes(t, codex)
	mustWrite(t, out, []byte(purposeRead(t, out)+"\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err == nil {
		t.Fatal("refresh succeeded with read-only correction manifest")
	}
	if got := writerFileHashes(t, codex); !mapsEqual(before, got) {
		t.Fatal("refused refresh changed codex bytes")
	}
	if err := os.Chmod(manifestPath, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatalf("retry refresh: %v", err)
	}
	updated := mustReadManifest(t, manifestOf(t, codex, "amend.md"))
	if len(updated.parts) != 1 || updated.parts[0] != amendID+".md" || updated.fragmentHashes[updated.parts[0]] != sha(mustReadBytes(t, overridePath(codex, updated.parts[0]))) {
		t.Fatalf("corrected fragment manifest mismatch: %+v", updated)
	}
}

func TestRefreshPreflightGapsStatusKeepsAbsorbWithReadOnlyIncomingManifest(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первое правило (пользователь 03.02: «Сохранить»).\n")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	topicManifest := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, topicManifest)
	m.header = true
	if err := writeManifest(topicManifest, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	amendManifest := manifestOf(t, codex, "amend.md")
	amendID := mustReadManifest(t, amendManifest).parts[0]
	addOverride(t, codex, amendID, m.parts[0], true)
	if err := ConfirmOverrides(codex, amendID); err != nil {
		t.Fatal(err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Output: amend}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(amendManifest, 0444); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, append(mustReadBytes(t, out), '\n'))
	entries, err := StatusWithHome(codex, root)
	want := "lex absorb --codex " + ShellQuoteArg(codex) + " " + ShellQuoteArg(out)
	if err != nil || len(entries) != 1 || entries[0].Refusal != "" || entries[0].Command != want {
		t.Fatalf("status = %+v, %v; want absorb %q", entries, err, want)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatalf("absorb with read-only incoming manifest: %v", err)
	}
}

func TestRefreshPreflightGapsStatusShowsForeignOwnerBeforeWritePreflight(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первое правило.\n")
	manifestPath := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, manifestPath)
	m.header = true
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	content := mustReadBytes(t, out)
	content = []byte("<!-- lex: собран из ~/other/manifest/rules.md.yaml. Правь фрагменты в ~/other/frag -->\n" + strings.SplitN(string(content), "\n", 2)[1])
	mustWrite(t, out, content)
	if err := os.Chmod(manifestPath, 0444); err != nil {
		t.Fatal(err)
	}
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 || entries[0].Refusal != "" || entries[0].ForeignCodex == "" || !strings.Contains(entries[0].Command, "lex build --force") {
		t.Fatalf("status = %+v, %v; want foreign owner diagnosis", entries, err)
	}
}

func assertRefreshPreflightCorrection(t *testing.T, codex, manifestPath, correctionID string) {
	t.Helper()
	correction := mustReadBytes(t, overridePath(codex, correctionID))
	links := overrideLinks(correction)
	if len(links) != 1 || links[0].broken {
		t.Fatalf("correction links = %+v; want one valid target", links)
	}
	targetManifest := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	if len(targetManifest.parts) < 2 || links[0].target != targetManifest.parts[1] {
		t.Fatalf("correction target = %q; topic parts = %v", links[0].target, targetManifest.parts)
	}
	m := mustReadManifest(t, manifestPath)
	if m.fragmentHashes[correctionID] != sha(correction) {
		t.Fatalf("correction hash mismatch for %s", correctionID)
	}
}
