package lex

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTruncatedHeaderIsStructuralError(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	path := fragmentOf(t, codex, "a.md")
	raw := "---\nid: test\nцель: \nоснование: источник\nснять_когда: ---\n"
	mustWrite(t, path, []byte(raw))
	check := func(warnings []string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "expected closing ---") {
			t.Fatalf("warnings = %v, err = %v", warnings, err)
		}
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	check(warnings, err)
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := git("add", rel); err != nil {
		t.Fatal(err)
	}
	warnings, err = checkInWithWarnings(t, repo, codex)
	check(warnings, err)
}

func TestBuildForeignNoSymlink(t *testing.T) {
	root := t.TempDir()
	owner := filepath.Join(root, "A")
	out := filepath.Join(root, "source", "OUT.md")
	if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "CLAUDE.md")
	if err := importDataWithLinks(owner, out, "OUT.md", []byte("Body\n"), []outputLink{{path: link, target: "source/OUT.md", targetSet: true}}); err != nil {
		t.Fatal(err)
	}
	if err := setManifestHeader(owner, "OUT.md", true); err != nil {
		t.Fatal(err)
	}
	if err := Build(owner, false); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(root, "B")
	if err := os.CopyFS(foreign, os.DirFS(owner)); err != nil {
		t.Fatal(err)
	}
	manifest, err := readManifest(filepath.Join(foreign, "manifest", "OUT.md.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.links) == 0 {
		t.Fatal("fixture has no output symlink")
	}
	for _, outputLink := range manifest.links {
		if err := os.Remove(outputLink.path); err != nil {
			t.Fatal(err)
		}
	}
	if err := Build(foreign, false); err == nil {
		t.Fatal("expected refusal")
	}
	for _, outputLink := range manifest.links {
		if _, err := os.Lstat(outputLink.path); !os.IsNotExist(err) {
			t.Fatalf("link created: %v", err)
		}
	}
}

func TestCheckRuleFields(t *testing.T) {
	root, codex, _ := quoteFixture(t, "Правило без заполненных полей.\n\nШаг процедуры без заполненных полей.\n")
	fragments, err := filepath.Glob(filepath.Join(codex, "frag", "*", "*.md"))
	if err != nil || len(fragments) != 2 {
		t.Fatalf("fragments = %v, %v", fragments, err)
	}
	for _, path := range fragments {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if strings.Contains(string(raw), "Правило") {
			raw = []byte(strings.Replace(string(raw), "снять_когда: \n---\n", "снять_когда: \nтип: правило\n---\n", 1))
			if err := os.WriteFile(path, raw, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(warnings) != 2 {
		t.Fatalf("rule warnings = %v, err = %v", warnings, err)
	}
	if countWarningsContaining(warnings, fragments[0]+": rule has empty цель")+countWarningsContaining(warnings, fragments[1]+": rule has empty цель") != 1 {
		t.Fatalf("empty цель warning count = %v", warnings)
	}
	if countWarningsContaining(warnings, "rule has empty основание") != 1 || countWarningsContaining(warnings, "снять_когда") != 0 {
		t.Fatalf("only цель and основание should warn for the marked rule: %v", warnings)
	}
	if err := Build(codex, true); err != nil {
		t.Fatalf("build --check: %v", err)
	}
	_ = root
}

func TestRuleBasisEmptyBasis(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Правило.\n", "цель: назначение", "снять_когда: условие")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	assertRuleBasis(t, warnings, err, 1, frag, "основание")
}

func TestRuleBasisEmptyRemoveAllowed(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Правило.\n", "цель: назначение", "основание: источник", "снять_когда: ")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(warnings) != 0 || strings.Contains(RuleWarningSummary(warnings), "снять_когда") {
		t.Fatalf("empty снять_когда warned despite a filled основание: warnings = %v, summary = %q, err = %v", warnings, RuleWarningSummary(warnings), err)
	}
	if strings.Contains(strings.Join(warnings, "\n"), frag) {
		t.Fatalf("unexpected warning for %s: %v", frag, warnings)
	}
}

func TestRuleBasisEmptyPurposeOk(t *testing.T) {
	codex, _, _ := ruleBasisFixture(t, "Правило.\n", "цель: ", "основание: источник", "снять_когда: условие")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || RuleWarningSummary(warnings) != "правил без основания: 0; фрагментов с цитатой пользователя в тексте: 0; правил без цели: 1; пунктов без полей: 0; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0" {
		t.Fatalf("warnings = %v, err = %v", warnings, err)
	}
}

func TestRuleBasisPurposeOnly(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Правило.\n", "цель: назначение")
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, frag, bytes.Replace(raw, []byte("тип: правило\n"), nil, 1))
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || RuleWarningSummary(warnings) != "правил без основания: 1; фрагментов с цитатой пользователя в тексте: 0; правил без цели: 0; пунктов без полей: 0; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0" || len(warnings) != 1 {
		t.Fatalf("warnings = %v, err = %v", warnings, err)
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "основание") || strings.Contains(strings.Join(warnings, "\n"), "снять_когда") {
		t.Fatalf("warnings should name only the empty основание: %v", warnings)
	}
}

func TestRuleBasisPlainFragment(t *testing.T) {
	codex, _, _ := ruleBasisFixture(t, "Обычный текст.\n")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || RuleWarningSummary(warnings) != "правил без основания: 0; фрагментов с цитатой пользователя в тексте: 0; правил без цели: 0; пунктов без полей: 0; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0" {
		t.Fatalf("warnings = %v, err = %v", warnings, err)
	}
}

func TestRuleBasisQuoteInText(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Правило (пользователь 13.02: «цитата»).\n")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	assertRuleBasis(t, warnings, err, 1, frag, "цитата пользователя в тексте")
}

func TestRuleBasisBlindQuoteForms(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"explanation before colon", "Правило (пользователь 07.03 возле схемы водопровода «клапан у цистерны» перед пометкой о давлении: «цитата»).\n"},
		{"other text in parentheses", "Правило (`decisions.md` sample-entry-one; опись мешков у ворот; пользователь 09.03: «цитата»; 11.03 ведомости).\n"},
		{"newline in quote", "Правило (пользователь 13.03: «ящики следует оставить\n   рядом с грузовым лифтом»).\n"},
		{"time and full date", "Правило: пользователь 15.03 08:40 CET: «цитата»; пользователь 2014-03-07: «другая цитата».\n"},
		{"no parentheses", "Шаблон пользователя 17.03: «тюк укладывать на нижний ярус». Разметка (пользователь 19.03 06:25): «проверить мост перед рейсом».\n"},
		{"other words and undated reply", "Правило: выбор пользователя 21.03 для отгрузки; заказ пользователя 23.03: «цитата»; пользователь ей: «Принято».\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			codex, _, frag := ruleBasisFixture(t, tt.body)
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			assertRuleBasis(t, warnings, err, 1, frag, "цитата пользователя в тексте")
		})
	}
}

func TestRuleBasisQuoteFalsePositives(t *testing.T) {
	texts := []string{
		"по слову пользователя",
		"выбор пользователя",
		"(пользователь вправе взять вторую тачку)",
		"составь меню; какой суп выбрать",
		"Сняты пользователем 07.03 («Лопата для грядок», «Лейка с длинным носиком») из списка инвентаря",
		"слово пользователя 07.03 — на бирке у бочки",
		"слово пользователя 09.03 — на обратной стороне схемы теплицы; отметка рядом задаёт сорт, а не размер горшка",
		"если пользователь вешает бирку «ряд с морковью» либо «место у забора»",
		"пользователь называет «сухой склад», «дальний ряд», «рампа»",
		"пользователь повезёт урожай («корзину к воротам», …)",
		"ключ от сарая держит пользователь (на двери висит табличка: «вернусь к ужину»)",
		"на кухне пользователь отвечает за подачу, затем нарезает зелень … «к обеду»",
		"(в журнале смены пользователь пропущен, стоит отметка «общий склад»)",
		"пользователь стоит у весов, мешок выдают ему с биркой «Груз взвешен»",
		"Отмечает пользователь: «саженцы перенести в тень» мелом на доске у входа",
		"ящики привёз пользователь (`sample-entry-one`, «корзина яблок»)",
		"атлас пользователь оставил у хранителя",
		"пользователь пришёл до открытия зала «Северный»",
	}
	for _, body := range texts {
		t.Run(body, func(t *testing.T) {
			codex, _, _ := ruleBasisFixture(t, "Правило: "+body+".\n")
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil || countWarningsContaining(warnings, "цитата пользователя в тексте") != 0 {
				t.Fatalf("warnings = %v, err = %v", warnings, err)
			}
		})
	}
}

func TestRuleBasisKnownLiveQuoteForms(t *testing.T) {
	texts := []string{
		"(пользователь 25.03 о полках разной высоты: на нижней «атласы и карты»; у окна после перестановки висит указатель «путеводители»)",
		"(пользователь 11.02: расцветки обложек — …)",
		"правило решения - пользователь 05.04: «перед уборкой закрыть окно теплицы. Ключ вернуть сторожу»",
	}
	for _, body := range texts {
		t.Run(body, func(t *testing.T) {
			codex, _, frag := ruleBasisFixture(t, "Правило: "+body+".\n")
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			assertRuleBasis(t, warnings, err, 1, frag, "цитата пользователя в тексте")
		})
	}
}

func TestRuleBasisSharedFragment(t *testing.T) {
	codex, output, frag := ruleBasisFixture(t, "Правило.\n", "основание: ", "снять_когда: условие")
	shareFixtureFragment(t, codex, output, "Правило.\n")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	assertRuleBasis(t, warnings, err, 1, frag, "основание")
	if count := countWarningsContaining(warnings, frag+": rule has empty основание"); count != 1 {
		t.Fatalf("empty-basis warning count for shared fragment = %d, warnings = %v", count, warnings)
	}
}

func TestRuleBasisBothEmpty(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Правило.\n", "основание: ", "снять_когда: ")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || RuleWarningSummary(warnings) != "правил без основания: 1; фрагментов с цитатой пользователя в тексте: 0; правил без цели: 1; пунктов без полей: 0; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0" || len(warnings) != 2 {
		t.Fatalf("warnings = %v, summary = %q, err = %v", warnings, RuleWarningSummary(warnings), err)
	}
	if countWarningsContaining(warnings, frag+": rule has empty основание") != 1 ||
		countWarningsContaining(warnings, frag+": rule has empty снять_когда") != 0 {
		t.Fatalf("warnings should contain only the empty основание: %v", warnings)
	}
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

func TestAbsorbRefusesNestedSameSubheadingPermutation(t *testing.T) {
	_, codex, out := quoteFixture(t, "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	var repeated []string
	for _, id := range m.parts {
		if strings.Contains(string(readFragmentBody(t, codex, id)), "- Повтор.\n") {
			repeated = append(repeated, id)
		}
	}
	for i, id := range repeated {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw := strings.Replace(purposeRead(t, path), "основание: \n", "основание: (пользователь 03.02: «"+[]string{"книга", "ручка"}[i]+"»)\n", 1)
		mustWrite(t, path, []byte(raw))
		m.fragmentHashes[id] = sha([]byte(raw))
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n"))
	before := writerFileHashes(t, codex)
	err := Absorb(codex, out, AbsorbOptions{DraftDir: codex})
	if err == nil || !strings.Contains(err.Error(), "absorb refused: full permutation") {
		t.Fatalf("absorb = %v; want ambiguous nested permutation refusal", err)
	}
	if !maps.Equal(before, writerFileHashes(t, codex)) {
		t.Fatal("refused nested absorb changed codex files")
	}
}

func TestRuleCodeDebtRestoredDifferentFragment(t *testing.T) {
	codex, out, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	mustWrite(t, out, []byte("rewritten rule\n\nsecond rule\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	debt, err := CodeDebt(codex)
	if err != nil || len(debt) != 1 || !strings.Contains(debt[0], card) {
		t.Fatalf("lost: debt %v, error %v", debt, err)
	}
	m := mustReadManifest(t, manifestOf(t, codex, "rules.md"))
	newFrag := ""
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if strings.Contains(string(readFragmentBody(t, codex, id)), "rewritten rule") {
			newFrag = path
			break
		}
	}
	if newFrag == "" {
		t.Fatalf("absorb did not create a fragment for the rewritten rule: %v", m.parts)
	}
	linkRule(t, codex, newFrag, card)
	debt, err = CodeDebt(codex)
	if err != nil || len(debt) != 0 {
		t.Fatalf("confirmed on a different fragment: debt %v, error %v", debt, err)
	}
}
