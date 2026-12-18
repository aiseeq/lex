package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshRefusesPermutationThatMisassignsFilledHeaders(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
	report := filepath.Join(root, "quotes.json")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: report}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("refresh after moving citations to the header = %v", err)
	}
	updated := []byte("- Пиши.\n\n- Читай.\n")
	if err := os.WriteFile(out, updated, 0644); err != nil {
		t.Fatal(err)
	}
	before := writerFileHashes(t, codex)
	m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "refresh does not reorder items with filled headers") || !strings.Contains(err.Error(), "restore the entire previous source file") || !strings.Contains(err.Error(), "original separators and final newline") || strings.Contains(err.Error(), "absorb") || strings.Contains(err.Error(), "build --force") {
		t.Fatalf("refresh error = %v; want refusal and only the safe recovery advice", err)
	}
	if !strings.HasSuffix(err.Error(), "refresh refused: full permutation") {
		t.Fatalf("refresh refusal suffix = %v", err)
	}
	for _, id := range m.parts {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("refusal %q does not name moved part %q", err, id)
		}
	}
	if !strings.Contains(err.Error(), "1 → 2") || !strings.Contains(err.Error(), "2 → 1") {
		t.Errorf("refusal %q does not name both new positions", err)
	}
	if got := writerFileHashes(t, codex); !mapsEqual(before, got) {
		t.Fatal("refused refresh changed codex files")
	}
}

func TestRefreshPermutationMarkerTextDoesNotDisableRefusal(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n- Пример.\n  Зачем: буквальный текст\n")
	report := filepath.Join(root, "quotes.json")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: report}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Пиши.\n\n- Читай.\n- Пример.\n  Зачем: буквальный текст\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "refresh does not reorder items with filled headers") {
		t.Fatalf("refresh with literal purpose marker = %v, want refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh with literal purpose marker changed codex")
	}
}

func TestStatusRefusesPermutationInsteadOfRecommendingAbsorb(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).")
	report := filepath.Join(root, "quotes.json")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: report}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Пиши.\n\n- Читай."))
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	entry := entries[0]
	if entry.Command != "" || entry.Refusal == "" || !strings.Contains(entry.Refusal, "permutation") || strings.Contains(entry.Command, "absorb") {
		t.Fatalf("status entry = %+v; want permutation refusal and no absorb advice", entry)
	}
}

func TestRefreshPermutationRefusalNamesEveryMovedFilledHeader(t *testing.T) {
	root, codex, out := quoteFixture(t, "- А.\n\n- Б.\n- В.\n\n- Г.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	for i, basis := range []string{"один", "два", "три", "четыре"} {
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		mustWrite(t, path, raw)
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Б.\n\n- А.\n- Г.\n\n- В.\n"))
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil {
		t.Fatal("refresh succeeded; want permutation refusal")
	}
	for _, id := range m.parts {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("refusal %q does not list filled moved header %q", err, id)
		}
	}
}

func TestRefreshMainRefusalsTakePrecedenceOverPermutation(t *testing.T) {
	t.Run("edited fragment body", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[1])+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, path, []byte(strings.Replace(string(raw), "- Пиши.", "- Напиши.", 1)))
		mustWrite(t, out, []byte("- Пиши.\n\n- Читай.\n"))
		err = ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "fragment body was edited") || strings.Contains(err.Error(), "refresh does not reorder") {
			t.Fatalf("refresh = %v; want main's fragment body refusal", err)
		}
	})

	t.Run("whole file CRLF", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, out, []byte("- Пиши.\r\n\r\n- Читай.\r\n"))
		err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "line endings changed to CRLF") || strings.Contains(err.Error(), "refresh does not reorder") {
			t.Fatalf("refresh = %v; want main's CRLF refusal", err)
		}
	})

	t.Run("shared fragment", func(t *testing.T) {
		root := t.TempDir()
		codex := filepath.Join(root, "codex")
		a, b := filepath.Join(root, "rules.md"), filepath.Join(root, "copy.md")
		mustWrite(t, a, []byte("- Shared.\n\n- Alpha.\n"))
		mustWrite(t, b, []byte("- Shared.\n\n"))
		if err := ImportWithOptions(codex, a, ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
		maPath := filepath.Join(codex, "manifest", "rules.md.yaml")
		ma := mustReadManifest(t, maPath)
		shared := ma.parts[0]
		raw, err := os.ReadFile(filepath.Join(codex, "frag", filepath.FromSlash(shared)+".md"))
		if err != nil {
			t.Fatal(err)
		}
		fragPath := filepath.Join(codex, "frag", filepath.FromSlash(shared)+".md")
		raw = []byte(strings.Replace(string(raw), "основание: \n", "основание: общий источник\n", 1))
		mustWrite(t, fragPath, raw)
		ma.fragmentHashes[shared] = sha(raw)
		if err := writeManifest(maPath, ma, ma.links); err != nil {
			t.Fatal(err)
		}
		copyBody := []byte("- Shared.\n\n")
		mustWrite(t, b, copyBody)
		copyManifest := manifest{
			out: b, hash: sha(copyBody), builtHash: sha(copyBody), parts: []string{shared},
			fragmentHashes: map[string]string{shared: sha(raw)},
		}
		if err := writeManifest(filepath.Join(codex, "manifest", "copy.md.yaml"), copyManifest, nil); err != nil {
			t.Fatal(err)
		}
		if err := Build(codex, false); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, a, []byte("- Alpha.\n\n- Shared.\n"))
		err = ImportWithOptions(codex, a, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "refresh would change a fragment shared with") || strings.Contains(err.Error(), "refresh does not reorder") {
			t.Fatalf("refresh = %v; want main's shared fragment refusal", err)
		}
	})
}

func TestRefreshPermutationUsesProtectedFinalUnitsForSharedFragment(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	out := filepath.Join(root, "rules.md")
	initial := []byte("- Общий.\n- Читай.\n\n- Пиши.\n")
	mustWrite(t, out, initial)
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	m := mustReadManifest(t, filepath.Join(codex, "manifest", "rules.md.yaml"))
	shared := m.parts[0]
	copyOut := filepath.Join(root, "copy.md")
	copyBody := []byte("- Общий.\n")
	mustWrite(t, copyOut, copyBody)
	if err := writeManifest(filepath.Join(codex, "manifest", "copy.md.yaml"), manifest{
		out: copyOut, hash: sha(copyBody), builtHash: sha(copyBody), parts: []string{shared}, fragmentHashes: map[string]string{shared: m.fragmentHashes[shared]},
	}, nil); err != nil {
		t.Fatal(err)
	}
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	amendID := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
	addOverride(t, codex, amendID, m.parts[1], true)
	if err := ConfirmOverrides(codex, amendID); err != nil {
		t.Fatal(err)
	}
	for i, basis := range []string{"книга", "ручка"} {
		path := overridePath(codex, m.parts[i])
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		mustWrite(t, path, raw)
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(filepath.Join(codex, "manifest", "rules.md.yaml"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Общий.\n\n- Пиши.\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "refresh does not reorder items with filled headers") {
		t.Fatalf("refresh = %v; want permutation refusal based on final protected units", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
}

func TestRefreshPermutationAfterTwoSharedFragmentRefreshes(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	out := filepath.Join(root, "rules.md")
	mustWrite(t, out, []byte("- Общий.\n- Введение.\n- Читай.\n\n- Пиши.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	mp := filepath.Join(codex, "manifest", "rules.md.yaml")
	m := mustReadManifest(t, mp)
	sharedID := m.parts[0]
	sharedBody := []byte("- Общий.\n")
	copyOut := filepath.Join(root, "copy.md")
	mustWrite(t, copyOut, sharedBody)
	if err := writeManifest(filepath.Join(codex, "manifest", "copy.md.yaml"), manifest{
		out: copyOut, hash: sha(sharedBody), builtHash: sha(sharedBody), parts: []string{sharedID}, fragmentHashes: map[string]string{sharedID: m.fragmentHashes[sharedID]},
	}, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			t.Fatal(err)
		}
		basis := ""
		if bytes.Contains(body, []byte("Читай")) {
			basis = "книга"
		} else if bytes.Contains(body, []byte("Пиши")) {
			basis = "ручка"
		}
		if basis != "" {
			raw = []byte(strings.Replace(string(raw), "основание: \n", "основание: "+basis+"\n", 1))
			mustWrite(t, path, raw)
			m.fragmentHashes[id] = sha(raw)
		}
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	// The first refresh changes an unfilled item and makes protection move a
	// separator into the next unit while preserving the shared fragment.
	mustWrite(t, out, []byte("- Общий.\n\n- Вступление.\n- Читай.\n\n- Пиши.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("first refresh = %v; want successful separator protection", err)
	}
	mustWrite(t, out, []byte("- Общий.\n\n- Вступление.\n- Пиши.\n\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("second refresh = %v; want permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused second refresh changed codex files")
	}
}

func TestRefreshPermutationRunsAfterMalformedIncomingOverridePreflight(t *testing.T) {
	root, codex, out := quoteFixture(t, "- А.\n\n- Б.\n- В.\n- Г.\n")
	mp := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	for i, basis := range []string{"один", "два", "три", "четыре"} {
		path := overridePath(codex, mp.parts[i])
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		mustWrite(t, path, raw)
		mp.fragmentHashes[mp.parts[i]] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "CLAUDE.md"), mp, mp.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	amendID := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
	addOverride(t, codex, amendID, mp.parts[2], true)
	if err := ConfirmOverrides(codex, amendID); err != nil {
		t.Fatal(err)
	}
	amendPath := overridePath(codex, amendID)
	raw, err := os.ReadFile(amendPath)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("цель: причина\nоснование: источник\n"), []byte("основание: источник\nцель: причина\n"), 1)
	mustWrite(t, amendPath, raw)
	mustWrite(t, out, []byte("- Б.\n\n- А.\n- Г.\n- В.\n"))
	before := writerFileHashes(t, codex)
	err = ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "invalid fragment header: keys out of order") || strings.Contains(err.Error(), "refresh does not reorder") {
		t.Fatalf("refresh = %v; want main's malformed override header refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	if !strings.Contains(entries[0].Command, "lex import --refresh") || strings.Contains(entries[0].Command, "absorb") {
		t.Fatalf("status command = %q; want main's refresh advice for the malformed override", entries[0].Command)
	}
}

func TestRefreshPermutationReview3LeadingLFChanges(t *testing.T) {
	t.Run("preserved leading LF still refuses swapped filled headers", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "\nВступление.\n\n- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, out, []byte("\nВступление.\n\n- Пиши.\n\n- Читай.\n"))
		before := writerFileHashes(t, codex)
		err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if !errorsIsRefreshPermutation(err) {
			t.Fatalf("refresh = %v; want permutation refusal", err)
		}
		if !mapsEqual(before, writerFileHashes(t, codex)) {
			t.Fatal("refused refresh changed codex files")
		}
	})
	t.Run("new leading LF with permutation is refused", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "Вступление.\n\n- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, out, []byte("\nВступление.\n\n- Пиши.\n\n- Читай.\n"))
		before := writerFileHashes(t, codex)
		err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if !errorsIsRefreshPermutation(err) {
			t.Fatalf("refresh = %v; want permutation refusal", err)
		}
		if !mapsEqual(before, writerFileHashes(t, codex)) {
			t.Fatal("refused refresh changed codex files")
		}
	})
}

func TestRefreshPermutationAcceptsMultipleUnitsOwnedByOneFilledFragment(t *testing.T) {
	plain := []byte("- Read.\n- Б.\n- В.\n")
	units := split(plain)
	permutation := buildRefreshIndexPermutation(plain, units, []purposeSpan{{id: "rules/fragment-1", start: 0, end: 3}})
	if permutation == nil {
		t.Fatal("same-order units were not recognized as a permutation")
	}
	err := refreshPermutationRefusal("absorb", "rules.md", []preservedFragmentHeader{{id: "rules/fragment-1", hasValues: true}}, []int{0, 0, 0}, permutation)
	if err != nil {
		t.Fatalf("same-owner edit refused: %v", err)
	}
}

func TestRefreshPermutationNormalizesChangedLeadingLF(t *testing.T) {
	root, codex, out := quoteFixture(t, "Вступление.\n\n- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("\nВступление.\n\n- Пиши.\n\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("refresh = %v; want permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
}

func TestRefreshPermutationRecognizesTargetsAfterCleanup(t *testing.T) {
	codex, out, m := ticketFixture(t, "- Intro.\n- Next.\n- Action Читай.\n\n- Action Пиши.\n")
	mustWrite(t, filepath.Join(codex, "purpose.json"), []byte("{\"print\":true}\n"))
	ticketHeader(t, codex, m.parts[0], "цель", "тест")
	ticketHeader(t, codex, m.parts[2], "основание", "книга")
	ticketHeader(t, codex, m.parts[3], "основание", "ручка")
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m.fragmentHashes[id] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Intro.\n\n  Зачем: тест\n- Next.\n- Action Пиши.\n\n- Action Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: filepath.Dir(codex)})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("refresh = %v; want permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
}

func errorsIsRefreshPermutation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "refresh does not reorder items with filled headers")
}

func TestRefreshKeepsMainBehaviorForUnfilledPermutation(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Alpha.\n\n- Beta.\n")
	updated := []byte("- Beta.\n\n- Alpha.\n")
	if err := os.WriteFile(out, updated, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("refresh = %v; want main's successful refresh", err)
	}
}

func TestRefreshKeepsMainBodyMatchesForFilledPermutation(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Alpha.\n- Beta.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	for i, basis := range []string{"книга", "ручка"} {
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		if err := os.WriteFile(path, raw, 0644); err != nil {
			t.Fatal(err)
		}
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("- Beta.\n- Alpha.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("refresh = %v; want main's correct body matches", err)
	}
	m = mustReadManifest(t, mp)
	want := map[string]string{"- Alpha.\n": "книга", "- Beta.\n": "ручка"}
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			t.Fatal(err)
		}
		if basis := headerFieldValue(fragmentHeader(raw), "основание"); basis != want[string(body)] {
			t.Errorf("part %s body %q has basis %q, want %q", id, body, basis, want[string(body)])
		}
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "- Beta.\n- Alpha.\n" {
		t.Fatalf("output after refresh = %q, %v; want requested reorder", got, err)
	}
}

func TestRefreshPrintedPurposeKeepsMainLayoutWhenSeparated(t *testing.T) {
	codex, out, m := ticketFixture(t, "- Один.\n- Два.\n- Три.\n")
	root := filepath.Dir(codex)
	mustWrite(t, filepath.Join(codex, "purpose.json"), []byte("{\"print\":true}\n"))

	for i, field := range []struct{ name, value string }{{"основание", "книга"}, {"цель", "тест"}, {"основание", "ручка"}} {
		ticketHeader(t, codex, m.parts[i], field.name, field.value)
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Ноль.\n- Один.\n- Два.\n\n  Зачем: тест\n- Три.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	m = mustReadManifest(t, manifestOf(t, codex, "rules.md"))
	found := false
	for _, id := range m.parts {
		raw, err := os.ReadFile(filepath.Join(codex, "frag", filepath.FromSlash(id)+".md"))
		if err != nil {
			t.Fatal(err)
		}
		if headerFieldValue(fragmentHeader(raw), "цель") == "тест" {
			found = true
		}
	}
	if !found {
		t.Fatal("refresh lost the printed purpose header")
	}
}

func headerFieldValue(header []byte, field string) string {
	for line := range strings.SplitSeq(string(header), "\n") {
		if value, ok := strings.CutPrefix(line, field+": "); ok {
			return value
		}
	}
	return ""
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}
