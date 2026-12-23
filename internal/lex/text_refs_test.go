package lex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextRefsKinds(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.md")
	corpus := textCorpus{
		source: []byte("раздел «Нет»\n`missing.md` рядом\n1. Первый\n3. Третий\n"),
	}
	findings := findTextRefs(corpus)
	seen := map[int]bool{}
	for _, f := range findings {
		seen[f.kind] = true
	}
	for _, kind := range []int{2, 3, 4} {
		if !seen[kind] {
			t.Errorf("класс %d не найден: %v", kind, findings)
		}
	}
}

func TestDecisionTextIsOrdinaryText(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "CLAUDE.md")
	if err := importData(codex, output, "CLAUDE.md", []byte("Справка: decisions.md some-entry-name.\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if warnings, err := CheckWithWarnings(codex, CheckOptions{}); err != nil || len(warnings) != 0 {
		t.Fatalf("code without a journal mentioning decisions.md: warnings=%v err=%v", warnings, err)
	}
}

func TestTextRefsForms(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".claude")
	source := filepath.Join(root, "skills", "source", "SKILL.md")
	target := filepath.Join(root, "skills", "target", "SKILL.md")
	forms := []struct {
		name, line string
		corpus     textCorpus
		kind       int
	}{
		{"section above", "См. раздел выше.", textCorpus{source: []byte("## Нужный раздел\nСм. раздел выше.\n")}, 2},
		{"section below", "См. раздел ниже.", textCorpus{source: []byte("См. раздел ниже.\n## Нужный раздел\n")}, 2},
		{"skill section", "(`target`, «Нужный раздел»)", textCorpus{source: []byte("(`target`, «Нужный раздел»)\n"), target: []byte("## Нужный раздел\n")}, 2},
		{"register", "Регистр «клиенты»", textCorpus{source: []byte("Регистр «клиенты»\nКлиенты — люди.\n")}, 2},
		{"step range", "Шаги 1–4 и 6 по плану.", textCorpus{source: []byte("Шаги 1–4 и 6 по плану.\n1. Один\n2. Два\n3. Три\n4. Четыре\n6. Шесть\n")}, 4},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			corpus := form.corpus
			if form.name == "skill section" {
				corpus[source] = []byte(form.line + "\n")
			} else if form.name == "step range" {
				corpus[source] = []byte(form.line + "\n1. Один\n2. Два\n3. Три\n4. Четыре\n5. Пять\n6. Шесть\n")
			}
			findings := findTextRefs(corpus)
			for _, f := range findings {
				if f.kind == form.kind && strings.Contains(f.text, form.line) {
					t.Fatalf("исправная форма дала находку: %v", f)
				}
			}
		})
	}

	broken := textCorpus{
		source: []byte("См. раздел выше.\nСм. раздел ниже.\nСторож северного склада - Лея, ниже.\n(`target`, «Нет такого» )\nРегистр «несуществующие»\nШаги 1–4 и 6 по плану.\n1. Один\n2. Два\n4. Четыре\n"),
		target: []byte("## Другое\n"),
	}
	findings := findTextRefs(broken)
	for _, line := range []string{"раздел выше", "раздел ниже", "Лея, ниже", "Нет такого", "несуществующие", "шага 3", "шага 6"} {
		found := false
		for _, f := range findings {
			if strings.Contains(strings.ToLower(f.missing+" "+f.text), strings.ToLower(line)) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("не найдена битая форма %q: %v", line, findings)
		}
	}
	namedBelow := filepath.Join(root, "skills", "sample", "seed-list.md")
	withFullName := findTextRefs(textCorpus{namedBelow: []byte("Фамилия, ниже\n- Имя Фамилия (учётная запись)\n")})
	if len(withFullName) != 0 {
		t.Errorf("фамилия не сопоставилась с полным именем в пункте ниже: %v", withFullName)
	}
	withoutFullName := findTextRefs(textCorpus{namedBelow: []byte("Фамилия, ниже\n- Другое имя (учётная запись)\n")})
	if len(withoutFullName) != 1 || withoutFullName[0].kind != 2 {
		t.Errorf("отсутствующий пункт ниже не дал warning: %v", withoutFullName)
	}

	registerSource := filepath.Join(root, "skills", "sample", "shelf-terms.md")
	registerTarget := filepath.Join(root, "skills", "sample", "SKILL.md")
	registerFindings := findTextRefs(textCorpus{
		registerSource: []byte("Регистр - «начальство» в `SKILL.md`\n"),
		registerTarget: []byte("# Другой раздел\n"),
	})
	registerFindings = withoutOrphanSkillFindings(registerFindings)
	if len(registerFindings) != 1 || registerFindings[0].kind != 2 {
		t.Errorf("битый регистр в соседнем SKILL.md не найден: %v", registerFindings)
	}
	registerForm := filepath.Join(root, "skills", "sample", "seed-list.md")
	registerSkill := filepath.Join(root, "skills", "sample", "SKILL.md")
	goodRegister := findTextRefs(textCorpus{
		registerForm:  []byte("Регистр из раздела «Температура погреба» для хранения корнеплодов зимой\n"),
		registerSkill: []byte("## Температура погреба\n"),
	})
	if goodRegister = withoutOrphanSkillFindings(goodRegister); len(goodRegister) != 0 {
		t.Errorf("ссылка «Регистр из раздела» с существующим заголовком дала находки: %v", goodRegister)
	}
	badRegister := withoutOrphanSkillFindings(findTextRefs(textCorpus{
		registerForm:  []byte("Регистр из раздела «Нет такого»\n"),
		registerSkill: []byte("## Температура погреба\n"),
	}))
	if len(badRegister) != 1 || badRegister[0].kind != 2 {
		t.Errorf("битая форма «Регистр из раздела» не найдена: %v", badRegister)
	}
	interfaceLines := "Отметки урожая лежат в журнале раздела «Сводка урожая» и в отчёте.\nКнопка на экране раздела «Полив».\nОтвет Telegram-бота раздела «Теплицы».\n"
	documentLines := "См. раздела «Нет такого раздела» в начале.\nТаблица в приложении раздела «Нет приложения».\nНа странице раздела «Нет страницы».\nЖурналист раздела «Нет журналиста» пишет.\nБотаника раздела «Нет ботаники».\n"
	interfacePath := filepath.Join(root, "rules", "greenhouse.md")
	interfaceFindings := findTextRefs(textCorpus{interfacePath: []byte("## Теплица\n" + interfaceLines + documentLines)})
	for _, missing := range []string{"Нет такого раздела", "Нет приложения", "Нет страницы", "Нет журналиста", "Нет ботаники"} {
		found := false
		for _, f := range interfaceFindings {
			found = found || f.kind == 2 && strings.Contains(f.text, missing)
		}
		if !found {
			t.Errorf("ожидаемая находка для «%s» не появилась: %v", missing, interfaceFindings)
		}
	}
	if len(interfaceFindings) != 5 {
		t.Errorf("раздел интерфейса после «журнале», «экране» или «бота» не должен быть ссылкой: %v", interfaceFindings)
	}

}

func TestTextRefsExceptions(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".claude")
	mainSkill := filepath.Join(root, "skills", "sample", "SKILL.md")
	other := filepath.Join(root, "skills", "other", "SKILL.md")
	settings, err := (&corpusReader{}).textRefSettings(filepath.Join("testdata", "text-refs-codex"))
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.TextRefs.Exceptions) != 19 {
		t.Fatalf("в учебном кодексе должно быть 19 исключений, получено %d", len(settings.TextRefs.Exceptions))
	}
	fixtureCorpus := textCorpus{}
	fixtureFindings := make([]textRefFinding, 0, len(settings.TextRefs.Exceptions))
	fixtureLines := map[string][]string{}
	for i, configured := range settings.TextRefs.Exceptions {
		path := filepath.Join(root, filepath.FromSlash(configured.Path))
		fixtureLines[path] = append(fixtureLines[path], configured.Contains)
		fixtureFindings = append(fixtureFindings, textRefFinding{kind: configured.Kind, path: path, text: configured.Contains})
		if configured.Reason == "" {
			t.Errorf("исключение %d без причины", i)
		}
	}
	for path, lines := range fixtureLines {
		fixtureCorpus[path] = []byte(strings.Join(lines, "\n"))
	}
	fixtureFiltered, fixtureUnused := applyTextRefExceptions(fixtureCorpus, fixtureFindings, settings.TextRefs.Exceptions, root)
	if len(fixtureFiltered) != 0 || len(fixtureUnused) != 0 {
		t.Fatalf("исключения учебного кодекса не сработали: остаток %v, мёртвые %v", fixtureFiltered, fixtureUnused)
	}
	exception := settings.TextRefs.Exceptions[2]
	body := []byte(strings.Repeat("\n", 18) + exception.Contains + "\n")
	corpus := textCorpus{mainSkill: body, other: body}
	findings := []textRefFinding{
		{kind: exception.Kind, path: mainSkill, line: 19, text: exception.Contains},
		{kind: exception.Kind, path: other, line: 19, text: exception.Contains},
	}
	filtered, unused := applyTextRefExceptions(corpus, findings, []textRefException{exception}, root)
	mainFinding, otherFinding := false, false
	for _, finding := range filtered {
		if finding.kind == exception.Kind && finding.path == mainSkill {
			mainFinding = true
		}
		if finding.kind == exception.Kind && finding.path == other {
			otherFinding = true
		}
	}
	if mainFinding {
		t.Fatal("исключение не погасило свою находку")
	}
	if !otherFinding {
		t.Fatal("исключение погасило такую же находку в другом файле")
	}
	if len(unused) != 0 {
		t.Fatalf("сработавшее исключение помечено неиспользованным: %v", unused)
	}

	shifted := textCorpus{mainSkill: append([]byte("заголовок перечня\n"), body...), other: body}
	shiftedFindings := []textRefFinding{
		{kind: exception.Kind, path: mainSkill, line: 20, text: exception.Contains},
		{kind: exception.Kind, path: other, line: 19, text: exception.Contains},
	}
	shiftedFiltered, shiftedUnused := applyTextRefExceptions(shifted, shiftedFindings, []textRefException{exception}, root)
	if len(shiftedUnused) != 0 {
		t.Fatalf("исключение не пережило сдвиг строки: %v", shiftedUnused)
	}
	mainFinding = false
	for _, finding := range shiftedFiltered {
		if finding.path == mainSkill && finding.kind == exception.Kind {
			mainFinding = true
		}
	}
	if mainFinding {
		t.Fatal("после сдвига строк исключение перестало гасить свою находку")
	}

	dead := textRefException{Path: "skills/sample/SKILL.md", Kind: 4, Contains: "нет такого фрагмента", Reason: "Проверка мёртвого исключения."}
	_, unused = applyTextRefExceptions(corpus, findings, []textRefException{dead}, root)
	if len(unused) != 1 || !strings.Contains(unused[0], exceptionKey(dead)) {
		t.Fatalf("неиспользованное исключение должно выдать warning с ключом: %v", unused)
	}

	otherKind := []textRefFinding{{kind: exception.Kind%4 + 1, path: mainSkill, line: 19, text: exception.Contains}}
	kept, unused := applyTextRefExceptions(corpus, otherKind, []textRefException{exception}, root)
	if len(kept) != 1 || len(unused) != 1 {
		t.Fatalf("исключение погасило находку другого вида: остаток %v, мёртвые %v", kept, unused)
	}

	twice := textCorpus{mainSkill: append(append([]byte(nil), body...), body...), other: body}
	kept, unused = applyTextRefExceptions(twice, findings[:1], []textRefException{exception}, root)
	if len(kept) != 1 || len(unused) != 1 {
		t.Fatalf("подстрока исключения встречается в файле дважды — исключение не должно гасить: остаток %v, мёртвые %v", kept, unused)
	}
}

func TestCheckOutputsUnderKnowsCodexSkills(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	skill := filepath.Join(root, "skills", "sample-process", "SKILL.md")
	project := filepath.Join(root, "projects", "garden", "CLAUDE.md")
	if err := importData(codex, skill, "skill.md", []byte("# Процесс\n- Правило.\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, project, "garden.md", []byte("# Кладовая\n- Взвесить тележку `cart` по `sample-process`.\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	for _, under := range []string{root, filepath.Dir(project)} {
		warnings, err := CheckWithWarnings(codex, CheckOptions{OutputsUnder: under})
		if err != nil {
			t.Fatalf("outputs under %s: a skill name after «по» was misread as a reference: %v", under, err)
		}
		for _, warning := range warnings {
			if strings.HasSuffix(warning, itemHasNoFieldsWarning) {
				continue
			}
			if strings.Contains(warning, "sample-process") {
				t.Fatalf("outputs under %s: unexpected warning %q", under, warning)
			}
		}
	}
}

func TestCheckOutputsUnderStillReportsAllTextRefConfigErrors(t *testing.T) {
	cases := []struct {
		name, config, want string
	}{
		{"absolute path", `{"text_refs":{"exceptions":[{"path":"/tmp/foreign.md","kind":2,"contains":"marker","reason":"sample"}]}}`, "path must be relative"},
		{"escaping path", `{"text_refs":{"exceptions":[{"path":"../foreign.md","kind":2,"contains":"marker","reason":"sample"}]}}`, "path must be relative"},
		{"kind zero", `{"text_refs":{"exceptions":[{"path":"local.md","kind":0,"contains":"marker","reason":"sample"}]}}`, "needs kind 1–5"},
		{"kind six", `{"text_refs":{"exceptions":[{"path":"local.md","kind":6,"contains":"marker","reason":"sample"}]}}`, "needs kind 1–5"},
		{"empty contains", `{"text_refs":{"exceptions":[{"path":"local.md","kind":2,"contains":"","reason":"sample"}]}}`, "needs kind 1–5"},
		{"duplicate exception", `{"text_refs":{"exceptions":[{"path":"local.md","kind":2,"contains":"marker","reason":"one"},{"path":"local.md","kind":2,"contains":"marker","reason":"two"}]}}`, "duplicate text_refs exception"},
		{"relative external", `{"text_refs":{"external":["local.md"]}}`, "external path must be absolute"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			codex := filepath.Join(root, "codex")
			out := filepath.Join(root, "project", "CLAUDE.md")
			if err := importData(codex, out, "sample.md", []byte("# Sample\n- Plain rule.\n"), false); err != nil {
				t.Fatal(err)
			}
			if err := Build(codex, false); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(codex, "tools.json"), []byte(tc.config))
			warnings, err := CheckWithWarnings(codex, CheckOptions{OutputsUnder: filepath.Dir(out)})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("outputs-under should retain text_refs config error %q: warnings=%v err=%v", tc.want, warnings, err)
			}
		})
	}
}

func TestCheckStagedUsesDiskExternalTextRefSettings(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	tools := filepath.Join(codex, "tools.json")
	mustWrite(t, tools, []byte(`{"text_refs":{"decisions":"removed-journal.md","external":[]}}`))
	if err := git("add", filepath.Base(codex)+"/tools.json"); err != nil {
		t.Fatal(err)
	}
	if err := git("commit", "-q", "-m", "settings"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, tools, []byte(`{"text_refs":{"external":["relative.md"]}}`))
	warnings, err := checkInWithWarnings(t, repo, codex)
	if err == nil || !strings.Contains(err.Error(), "external path must be absolute or start with ~/") {
		t.Fatalf("staged check should keep reading external settings from disk: warnings=%v err=%v", warnings, err)
	}
}

func TestStagedCheckFindsNewBrokenLinkInUnchangedFile(t *testing.T) {
	repo := t.TempDir()
	codex := filepath.Join(repo, "codex")
	for name, body := range map[string]string{
		"water.md":  "# Полив\n\n## Ночь\n\nТекст.\n",
		"source.md": "См. [ночной полив](water.md#ночь).\n\nСм. [туман](water.md#туман).\n",
	} {
		if err := importData(codex, filepath.Join(repo, name), name, []byte(body), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "initial")
	frags, err := filepath.Glob(filepath.Join(codex, "frag", "water.md", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	renamed := 0
	for _, frag := range frags {
		raw, err := os.ReadFile(frag)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "## Ночь\n") {
			mustWrite(t, frag, []byte(strings.Replace(string(raw), "## Ночь\n", "## Утро\n", 1)))
			renamed++
		}
	}
	if renamed != 1 {
		t.Fatalf("renamed the heading in %d fragments, want 1", renamed)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	warnings, err := checkInWithWarnings(t, repo, codex)
	if err != nil {
		t.Fatal(err)
	}
	var links []string
	for _, warning := range warnings {
		if strings.Contains(warning, "kind 2") {
			links = append(links, warning)
		}
	}
	if len(links) != 1 || !strings.Contains(links[0], "source.md:1:") || !strings.Contains(links[0], "ночь") {
		t.Fatalf("staged link warnings = %q, want only the link broken by the staged heading", links)
	}
}

// withoutOrphanSkillFindings drops kind 5 findings for tests whose sample skill files are not about skill coverage.
func withoutOrphanSkillFindings(findings []textRefFinding) []textRefFinding {
	var kept []textRefFinding
	for _, finding := range findings {
		if finding.kind != 5 {
			kept = append(kept, finding)
		}
	}
	return kept
}
