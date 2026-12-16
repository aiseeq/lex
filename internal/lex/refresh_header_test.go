package lex

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const refreshExampleQuote = "(пользователь 03.02: «Пример правила»)"

func assertRefreshRefusal(t *testing.T, root, codex, out, reason string) {
	t.Helper()
	before := writerFileHashes(t, root)
	err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true})
	if err == nil || err.Error() != reason || !maps.Equal(before, writerFileHashes(t, root)) {
		t.Fatalf("refresh = %v, want %q without writes", err, reason)
	}
}

func TestRefreshRefusesHeaderLossAfterQuotesToBasis(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Поправка первая "+refreshExampleQuote+".\n")
	id := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	path := overridePath(codex, id)
	raw := strings.Replace(purposeRead(t, path), "цель: \n", "цель: Сохранить порядок\n", 1)
	raw = strings.Replace(raw, "снять_когда: \n", "снять_когда: После проверки\nкод: "+filepath.Join(root, "card.md")+"\nпереопределяет: base.md/general-1\ndraft: true\n", 1)
	mustWrite(t, path, []byte(raw))
	moveRefreshQuotes(t, root, codex)
	if !strings.Contains(purposeRead(t, path), "основание: "+refreshExampleQuote) {
		t.Fatal("missing quote before refresh")
	}
	mustWrite(t, out, []byte("- Поправка уточнена.\n"))
	reason := id + " (" + path + "): refresh would discard a fragment header"
	assertRefreshRefusal(t, root, codex, out, out+": "+reason)
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 || entries[0].Command != "" || entries[0].KeepFragments != "" || entries[0].Refusal != reason {
		t.Fatalf("status = %+v, %v, want only %q", entries, err, reason)
	}
}

func TestRefreshRefusesManualHeaderAfterTargetedBuild(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первый пункт.\n- Второй пункт.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	path := overridePath(codex, m.parts[1])
	mustWrite(t, path, []byte(strings.Replace(purposeRead(t, path), "основание: ", "основание: Ручная правка", 1)))
	m.parts[0], m.parts[1] = m.parts[1], m.parts[0]
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Второй пункт.\n- Первый пункт.\n"))
	if err := BuildWithOptions(codex, BuildOptions{Output: out}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Второй пункт изменён.\n- Первый пункт.\n- Третий пункт.\n"))
	assertRefreshRefusal(t, root, codex, out, path+": fragment body was edited")
}

func assertAbsorbRefusal(t *testing.T, root, codex, out, id string, shared bool) {
	t.Helper()
	before := writerFileHashes(t, root)
	err := Absorb(codex, out, AbsorbOptions{Shared: shared, DraftDir: codex})
	want := id + " (" + overridePath(codex, id) + "): this change would discard non-empty fragment header fields"
	if err == nil || err.Error() != want || !maps.Equal(before, writerFileHashes(t, root)) {
		t.Fatalf("absorb = %v, want %q without writes", err, want)
	}
}

func TestAbsorbPreservesQuotedHeader(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Поправка первая "+refreshExampleQuote+".\n")
	moveRefreshQuotes(t, root, codex)
	path := overridePath(codex, mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0])
	before := purposeRead(t, path)
	mustWrite(t, out, []byte("- Поправка уточнена.\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := purposeRead(t, path); got != strings.Replace(before, "первая", "уточнена", 1) || !strings.Contains(got, refreshExampleQuote) {
		t.Fatalf("unexpected edited fragment: %s", got)
	}
}

func TestAbsorbEditsDraftInPlace(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Поправка первая "+refreshExampleQuote+".\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	id := mustReadManifest(t, mp).parts[0]
	path := overridePath(codex, id)
	raw := strings.Replace(purposeRead(t, path), "цель: \n", "цель: Сохранить порядок\n", 1)
	raw = strings.Replace(raw, "снять_когда: \n", "снять_когда: После проверки\nпереопределяет: base.md/general-1\ndraft: true\n", 1)
	mustWrite(t, path, []byte(raw))
	moveRefreshQuotes(t, root, codex)
	before := purposeRead(t, path)
	if !strings.Contains(before, "основание: "+refreshExampleQuote+"\n") || !strings.Contains(before, "draft: true\n") {
		t.Fatalf("expected a quoted draft: %s", before)
	}
	mustWrite(t, out, []byte("- Поправка уточнена.\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("draft: true\n", "", "первая", "уточнена").Replace(before)
	if parts := mustReadManifest(t, mp).parts; len(parts) != 1 || parts[0] != id || purposeRead(t, path) != want {
		t.Fatalf("expected same fragment without draft: parts=%v, want %s", parts, want)
	}
}

func TestAbsorbRefusesDeletingDraftOnlyHeader(t *testing.T) {
	root, codex, out := quoteFixture(t, "- First\n- Second\n")
	id := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	path := overridePath(codex, id)
	mustWrite(t, path, []byte(strings.Replace(purposeRead(t, path), "снять_когда: \n", "снять_когда: \ndraft: true\n", 1)))
	mustWrite(t, out, []byte("- Second\n"))
	assertAbsorbRefusal(t, root, codex, out, id, false)
}

func TestAbsorbLostCodeLinkDebt(t *testing.T) {
	codex, out, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	mustWrite(t, out, []byte("second rule\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	debt, err := readLostCodeLinks(codex)
	if err != nil || len(debt) != 1 || debt[0].Target != card || debt[0].Fragment != "rules.md/first-rule-1" {
		t.Fatalf("debt = %+v, %v", debt, err)
	}
}

func TestRefreshEditedEmptyHeader(t *testing.T) {
	_, codex, out := quoteFixture(t, "- original\n")
	refreshOverride(t, codex, out, "CLAUDE.md", "- revised\n")
	m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	if len(m.parts) != 1 || m.parts[0] != "CLAUDE.md/revised-1" {
		t.Fatalf("parts = %v", m.parts)
	}
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshReorderThenDeleteWithHeader(t *testing.T) {
	_, codex, out := quoteFixture(t, "- Один\n- Два\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	purposeFragment(t, codex, mp, m, 0, "Причина")
	refreshOverride(t, codex, out, "CLAUDE.md", "- Два\n- Один\n")
	if got := purposeRead(t, overridePath(codex, m.parts[1])); !strings.Contains(got, "цель: Причина\n") || !strings.HasSuffix(got, "- Один\n") {
		t.Fatalf("header did not follow the moved item: %s", got)
	}
	refreshOverride(t, codex, out, "CLAUDE.md", "- Два\n")
	if _, err := os.Stat(overridePath(codex, m.parts[1])); !os.IsNotExist(err) {
		t.Fatalf("removed fragment: %v", err)
	}
	if got := purposeRead(t, overridePath(codex, m.parts[0])); strings.Contains(got, "Причина") {
		t.Fatalf("remaining item inherited removed header: %s", got)
	}
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
}

func moveRefreshQuotes(t *testing.T, root, codex string) {
	t.Helper()
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "report.json")}); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
}

func TestOverrideRefreshTrailingBlankLineAfterQuotes(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Поправка первая "+refreshExampleQuote+".\n")
	moveRefreshQuotes(t, root, codex)
	mp := manifestOf(t, codex, "CLAUDE.md")
	oldID := mustReadManifest(t, mp).parts[0]
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Дополнение.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	id := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
	addOverride(t, codex, id, oldID, true)
	if err := ConfirmOverrides(codex, id); err != nil {
		t.Fatal(err)
	}
	path := overridePath(codex, id)
	confirmed := overrideLinks([]byte(purposeRead(t, path)))[0].hash
	refreshOverride(t, codex, out, "CLAUDE.md", purposeRead(t, out)+"\n")
	newID := mustReadManifest(t, mp).parts[0]
	if raw := purposeRead(t, overridePath(codex, newID)); !strings.Contains(raw, "основание: "+refreshExampleQuote+"\n") || !strings.HasSuffix(raw, "- Поправка первая.\n\n") {
		t.Fatalf("lost quote or blank line: %s", raw)
	}
	links := overrideLinks([]byte(purposeRead(t, path)))
	if oldID == newID || len(links) != 1 || links[0].broken || links[0].target != newID || confirmed == "" || links[0].hash != confirmed {
		t.Fatalf("rename %s -> %s, links = %+v, original confirmation = %q", oldID, newID, links, confirmed)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	got := strings.Join(warnings, "\n")
	if err != nil || strings.Contains(got, "id не найден") || !strings.Contains(got, "переопределяет "+newID+": текст правила изменился") {
		t.Fatalf("check = %s, %v", got, err)
	}
}

func sharedDraftFixture(t *testing.T, extra string, sharedIndex int, foreign bool) (root, codex, out, draftID string) {
	t.Helper()
	root, codex, out = quoteFixture(t, "- Поправка первая "+refreshExampleQuote+".\n- Второй пункт.\n"+extra)
	mp := manifestOf(t, codex, "CLAUDE.md")
	draftID = mustReadManifest(t, mp).parts[0]
	path := overridePath(codex, draftID)
	mustWrite(t, path, []byte(strings.Replace(purposeRead(t, path), "снять_когда: \n", "снять_когда: \ndraft: true\n", 1)))
	moveRefreshQuotes(t, root, codex)
	if raw := purposeRead(t, path); !strings.Contains(raw, "draft: true\n") || !strings.Contains(raw, "основание: "+refreshExampleQuote+"\n") {
		t.Fatalf("expected quoted draft, got %s", raw)
	}

	m := mustReadManifest(t, mp)
	shared := m.parts[sharedIndex]
	body := readFragmentBody(t, codex, shared)
	if foreign {
		id := "other.md/fragment-1"
		raw := replaceHeaderID([]byte(purposeRead(t, overridePath(codex, shared))), id)
		if err := os.MkdirAll(filepath.Dir(overridePath(codex, id)), directoryMode); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, overridePath(codex, id), raw)
		if err := os.Remove(overridePath(codex, shared)); err != nil {
			t.Fatal(err)
		}
		delete(m.fragmentHashes, shared)
		m.parts[sharedIndex], m.fragmentHashes[id] = id, sha(raw)
		if err := writeManifest(mp, m, nil); err != nil {
			t.Fatal(err)
		}
		shared = id
	}
	other := manifest{out: filepath.Join(root, "other.md"), hash: sha(body), builtHash: sha(body),
		parts: []string{shared}, fragmentHashes: map[string]string{shared: m.fragmentHashes[shared]}}
	mustWrite(t, other.out, body)
	if err := writeManifest(filepath.Join(codex, "manifest", "other.md.yaml"), other, nil); err != nil {
		t.Fatal(err)
	}
	return root, codex, out, draftID
}

func TestAbsorbRefusesHeaderLossAfterSharedRefreshAdvice(t *testing.T) {
	for _, tc := range []struct {
		name, reason        string
		foreign, editShared bool
	}{
		{"local", "refresh would change a fragment shared with", false, false},
		{"foreign", "refresh would remove a fragment still used by", true, false},
		{"shared edit", "refresh would edit a shared fragment", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const third = "- Общий пункт.\n"
			root, codex, out, id := sharedDraftFixture(t, third, 2, tc.foreign)
			last, flag := third, ""
			if tc.editShared {
				last, flag = "- Общий пункт изменён.\n", " --shared"
			}
			mustWrite(t, out, []byte("- Второй пункт.\n- Поправка уточнена.\n"+last))
			before := writerFileHashes(t, root)
			err := ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true})
			command := "lex absorb" + flag + " --codex " + ShellQuoteArg(codex) + " " + ShellQuoteArg(out)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), command) || !maps.Equal(before, writerFileHashes(t, root)) {
				t.Fatalf("refresh = %v, want %q with %q and no writes", err, tc.reason, command)
			}
			assertAbsorbRefusal(t, root, codex, out, id, tc.editShared)
		})
	}
}

func TestStatusAbsorbCanDetachSharedDraft(t *testing.T) {
	root, codex, out, id := sharedDraftFixture(t, "", 0, false)
	mp := manifestOf(t, codex, "CLAUDE.md")
	mustWrite(t, out, []byte("- Второй пункт.\n"))
	before := writerFileHashes(t, root)
	entries, err := StatusWithHome(codex, root)
	want := "lex absorb --codex " + ShellQuoteArg(codex) + " " + ShellQuoteArg(out)
	if err != nil || len(entries) != 1 || entries[0].Refusal != "" || entries[0].Command != want {
		t.Fatalf("status = %+v, %v, want %q", entries, err, want)
	}
	if !maps.Equal(before, writerFileHashes(t, root)) {
		t.Fatal("status wrote files")
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	after := writerFileHashes(t, root)
	if before[mp] == after[mp] || strings.Contains(purposeRead(t, mp), id) {
		t.Fatal("absorb did not detach the shared draft")
	}
	delete(before, mp)
	delete(after, mp)
	if !maps.Equal(before, after) {
		t.Fatal("absorb changed files other than the selected manifest")
	}
	assertManifestHealthy(t, codex)
}
