package lex

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

type round4Part struct{ id, body, basis, goal string }
type round4Case struct {
	name, source, updated string
	bases, goals          map[int]string
	target                int
	refresh, check, build int
	parts                 []round4Part
	link                  string
	broken                bool
}

// Expectations are actual ~/bin/lex 4892bac results from round4-main.jsonl.
var round4Cases = []round4Case{
	{"ticket", "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n", "- Пиши.\n\n- Читай.\n", map[int]string{}, map[int]string{}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Пиши.\n\n", "(пользователь 03.02: «ручка»)", ""}, {"fragment-2", "- Читай.\n", "(пользователь 03.02: «книга»)", ""}}, "fragment-2", false},
	{"r1_sections", "## Чтение\n- Проверь.\n\n## Запись\n- Проверь.\n## Итог\n", "## Запись\n- Проверь.\n## Чтение\n- Проверь.\n\n## Итог\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"fragment-1", "## Запись\n", "", ""}, {"fragment-2", "- Проверь.\n", "(пользователь 03.02: «ручка»)", ""}, {"fragment-3", "## Чтение\n", "", ""}, {"fragment-4", "- Проверь.\n\n", "(пользователь 03.02: «книга»)", ""}, {"fragment-5", "## Итог\n", "", ""}}, "fragment-4", false},
	{"r1_purpose", "- Читай.\n", "- Изучи.\n  Зачем: Чтение\n- Читай.\n", map[int]string{0: "книга"}, map[int]string{0: "Чтение"}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Изучи.\n", "(пользователь 03.02: «книга»)", "Чтение"}, {"fragment-2", "- Читай.\n", "", ""}}, "fragment-1", false},
	{"r1_heading", "## Start\n- Повтор.\n## End\n- Повтор.\n", "# Rules\n## Start\n- Повтор.\n## End\n- Повтор.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, -1, 0, 0, 0, []round4Part{{"rules-1", "# Rules\n", "", ""}, {"start-1", "## Start\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"end-1", "## End\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "", false},
	{"r1_edit", "## Start\n- Повтор.\n## End\n- Повтор.\n", "## Start\n- Повтор.\n## End\n- Новый.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, -1, 0, 0, 0, []round4Part{{"start-1", "## Start\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"end-1", "## End\n", "", ""}, {"fragment-2", "- Новый.\n", "(пользователь 03.02: «ручка»)", ""}}, "", false},
	{"r1_delete", "## Start\n- Повтор.\n## End\n- Повтор.\n", "## Start\n- Повтор.\n## End\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, -1, 0, 0, 0, []round4Part{{"start-1", "## Start\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"end-1", "## End\n", "", ""}}, "", false},
	{"r1_heading_goals", "## Start\n- Повтор.\n## End\n- Повтор.\n", "# Rules\n## Start\n- Повтор.\n  Зачем: Чтение\n## End\n- Повтор.\n  Зачем: Запись\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{1: "Чтение", 3: "Запись"}, -1, 0, 0, 0, []round4Part{{"rules-1", "# Rules\n", "", ""}, {"start-1", "## Start\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", "Чтение"}, {"end-1", "## End\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «ручка»)", "Запись"}}, "", false},
	{"r2_nested_rename", "## A\n### Steps\n- Читай.\n- Повтор.\n## B\n### Plan\n- Пиши.\n- Повтор.\n", "## A\n### Rules\n- Читай.\n- Повтор.\n## B\n### Steps\n- Пиши.\n- Повтор.\n", map[int]string{3: "книга", 7: "ручка"}, map[int]string{}, 3, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"rules-1", "### Rules\n", "", ""}, {"fragment-1", "- Читай.\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"b-1", "## B\n", "", ""}, {"steps-1", "### Steps\n", "", ""}, {"fragment-3", "- Пиши.\n", "", ""}, {"fragment-4", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-2", false},
	{"r2_nested_delete", "## A\n- Повтор.\n\n### Steps\n- Читай.\n- Повтор.\n- Пиши.\n", "## A\n- Читай.\n- Повтор.\n- Пиши.\n", map[int]string{1: "книга", 4: "ручка"}, map[int]string{}, 4, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Читай.\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}, {"fragment-3", "- Пиши.\n", "", ""}}, "fragment-2", false},
	{"r2_nested_insert", "## A\n- Читай.\n- Повтор.\n- Пиши.\n", "## A\n- Повтор.\n\n### Steps\n- Читай.\n- Повтор.\n- Пиши.\n", map[int]string{2: "ручка"}, map[int]string{}, 2, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Повтор.\n\n", "", ""}, {"steps-1", "### Steps\n", "", ""}, {"fragment-2", "- Читай.\n", "", ""}, {"fragment-3", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}, {"fragment-4", "- Пиши.\n", "", ""}}, "fragment-3", false},
	{"r2_goal_neighbor", "- Повтор.\n- Повтор.\n- Повтор.\n- Итог.\n", "- Повтор.\n  Зачем: Чтение\n- Итог.\n- Повтор.\n- Повтор.\n", map[int]string{0: "книга"}, map[int]string{0: "Чтение"}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", "Чтение"}, {"fragment-2", "- Итог.\n", "", ""}, {"fragment-3", "- Повтор.\n", "", ""}, {"fragment-4", "- Повтор.\n", "", ""}}, "fragment-1", false},
	{"r2_section_neighbor", "## A\n- Повтор.\n- Повтор.\n- Повтор.\n- Итог.\n", "## A\n- Повтор.\n- Итог.\n- Повтор.\n- Повтор.\n", map[int]string{1: "книга"}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"fragment-2", "- Итог.\n", "", ""}, {"fragment-3", "- Повтор.\n", "", ""}, {"fragment-4", "- Повтор.\n", "", ""}}, "fragment-1", false},
	{"r2_neighbor", "- Повтор.\n- Повтор.\n- Итог.\n", "- Итог.\n- Повтор.\n- Повтор.\n", map[int]string{0: "книга", 1: "ручка"}, map[int]string{}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Итог.\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"fragment-3", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-2", false},
	{"r2_nested_neighbor", "## A\n### Правила\n- Повтор.\n## B\n### Правила\n- Повтор.\n## Итог\n", "## Итог\n## A\n### Правила\n- Повтор.\n## B\n### Правила\n- Повтор.\n", map[int]string{2: "книга", 5: "ручка"}, map[int]string{}, 2, 0, 0, 0, []round4Part{{"fragment-1", "## Итог\n", "", ""}, {"a-1", "## A\n", "", ""}, {"fragment-2", "### Правила\n", "", ""}, {"fragment-3", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"b-1", "## B\n", "", ""}, {"fragment-4", "### Правила\n", "", ""}, {"fragment-5", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-3", false},
	{"r2_existing_defect", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n", map[int]string{2: "книга", 5: "ручка"}, map[int]string{}, 2, 0, 0, 0, []round4Part{{"b-1", "## B\n", "", ""}, {"same-1", "### Same\n", "", ""}, {"fragment-1", "- Повтор.\n\n", "(пользователь 03.02: «книга»)", ""}, {"a-1", "## A\n", "", ""}, {"same-2", "### Same\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-1", false},
	{"unique_edit", "- Читай.\n", "- Изучи.\n", map[int]string{0: "книга"}, map[int]string{}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Изучи.\n", "(пользователь 03.02: «книга»)", ""}}, "fragment-1", false},
	{"unpaired_1", "- Alpha.\n", "- Beta.\n", map[int]string{0: "книга"}, map[int]string{}, -1, 1, 1, 1, []round4Part{{"alpha-1", "- Alpha.\n", "(пользователь 03.02: «книга»)", ""}}, "", false},
	{"unpaired_2", "- Alpha.\n- Keep.\n", "- Beta.\n- Keep.\n", map[int]string{0: "книга"}, map[int]string{}, -1, 1, 1, 1, []round4Part{{"alpha-1", "- Alpha.\n", "(пользователь 03.02: «книга»)", ""}, {"keep-1", "- Keep.\n", "", ""}}, "", false},
	{"unique_delete", "- Читай.\n- Пиши.\n", "- Читай.\n", map[int]string{0: "книга", 1: "ручка"}, map[int]string{}, -1, 0, 0, 0, []round4Part{{"fragment-1", "- Читай.\n", "(пользователь 03.02: «книга»)", ""}}, "", false},
	{"delete_separator", "- Читай.\n\n- Пиши.\n", "- Читай.\n", map[int]string{0: "книга", 1: "ручка"}, map[int]string{}, -1, 0, 0, 0, []round4Part{{"fragment-1", "- Читай.\n", "", ""}}, "", false},
	{"rename_id", "- Читай (пользователь 01.07: «книга»).\n", "- Читай.\n", map[int]string{}, map[int]string{}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Читай.\n", "(пользователь 01.07: «книга»)", ""}}, "fragment-1", false},
	{"neighbor_heading", "## Start\n- Повтор.\n## End\n- Повтор.\n", "## Begin\n- Повтор.\n## End\n- Повтор.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, -1, 0, 0, 0, []round4Part{{"begin-1", "## Begin\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"end-1", "## End\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "", false},
	{"ambiguous_reorder", "- Повтор.\n\n- Другой.\n\n- Повтор.\n", "- Повтор.\n\n- Повтор.\n\n- Другой.\n", map[int]string{0: "книга", 2: "ручка"}, map[int]string{}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Повтор.\n\n", "(пользователь 03.02: «книга»)", ""}, {"fragment-2", "- Повтор.\n\n", "", ""}, {"fragment-3", "- Другой.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-1", false},
	{"r2_goal_neighbor_no_link", "- Повтор.\n- Повтор.\n- Повтор.\n- Итог.\n", "- Повтор.\n  Зачем: Чтение\n- Итог.\n- Повтор.\n- Повтор.\n", map[int]string{0: "книга"}, map[int]string{0: "Чтение"}, -1, 0, 0, 0, []round4Part{{"fragment-1", "- Повтор.\n", "(пользователь 03.02: «книга»)", "Чтение"}, {"fragment-2", "- Итог.\n", "", ""}, {"fragment-3", "- Повтор.\n", "", ""}, {"fragment-4", "- Повтор.\n", "", ""}}, "", false},
	{"r3_edits_one", "## A\n- Читай.\n\n## B\n- Пиши.\n", "## A\n- Изучи.\n\n## B\n- Читай.\n", map[int]string{1: "книга"}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Изучи.\n\n", "(пользователь 03.02: «книга»)", ""}, {"b-1", "## B\n", "", ""}, {"fragment-2", "- Читай.\n", "", ""}}, "fragment-1", false},
	{"r3_edits_both", "## A\n- Читай.\n\n## B\n- Пиши.\n", "## A\n- Изучи.\n\n## B\n- Читай.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Изучи.\n\n", "(пользователь 03.02: «книга»)", ""}, {"b-1", "## B\n", "", ""}, {"fragment-2", "- Читай.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-1", false},
	{"r3_removed_goal", "## A\n- Повтор.\n\n## B\n- Повтор.\n- Пиши.\n", "## B\n- Повтор.\n- Пиши.\n- Повтор.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{1: "Чтение"}, 1, 0, 0, 0, []round4Part{{"b-1", "## B\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}, {"fragment-2", "- Пиши.\n", "", ""}, {"fragment-3", "- Повтор.\n", "", ""}}, "fragment-1", true},
	{"r3_removed_plain", "## A\n- Повтор.\n\n## B\n- Повтор.\n- Пиши.\n", "## B\n- Повтор.\n- Пиши.\n- Повтор.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"b-1", "## B\n", "", ""}, {"fragment-1", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}, {"fragment-2", "- Пиши.\n", "", ""}, {"fragment-3", "- Повтор.\n", "", ""}}, "fragment-1", true},
	{"r3_duplicate_bodyhash", "- Читай.\n\n- Пиши.\n", "- Пиши.\n\n- Читай.\n  Зачем: Запись\n\n", map[int]string{1: "ручка"}, map[int]string{1: "Запись"}, 1, 1, 1, 1, []round4Part{{"fragment-1", "- Читай.\n\n", "", ""}, {"fragment-2", "- Пиши.\n", "(пользователь 03.02: «ручка»)", "Запись"}}, "fragment-2", false},
	{"r3_three_edits", "## A\n- Повтор.\n## B\n- Повтор.\n## C\n- Пиши.\n", "## A\n- Изучи.\n## B\n- Повтор.\n## C\n- Повтор.\n", map[int]string{1: "книга", 3: "ручка"}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Изучи.\n", "", ""}, {"b-1", "## B\n", "", ""}, {"fragment-2", "- Повтор.\n", "(пользователь 03.02: «книга»)", ""}, {"c-1", "## C\n", "", ""}, {"fragment-3", "- Повтор.\n", "(пользователь 03.02: «ручка»)", ""}}, "fragment-2", false},
	{"r3_quote_before", "## A\n- Читай (пользователь 01.07: «книга»).\n\n## B\n- Пиши.\n", "## A\n- Изучи.\n\n## B\n- Читай.\n", map[int]string{}, map[int]string{}, 1, 1, 1, 1, []round4Part{{"a-1", "## A\n", "", ""}, {"01-07-1", "- Читай.\n\n", "(пользователь 01.07: «книга»)", ""}, {"b-1", "## B\n", "", ""}, {"fragment-1", "- Пиши.\n", "", ""}}, "01-07-1", false},
	{"r3_quote_after", "## A\n- Читай (пользователь 01.07: «книга»).\n\n## B\n- Пиши.\n", "## A\n- Изучи.\n\n## B\n- Читай.\n", map[int]string{}, map[int]string{}, 1, 0, 0, 0, []round4Part{{"a-1", "## A\n", "", ""}, {"fragment-1", "- Изучи.\n\n", "(пользователь 01.07: «книга»)", ""}, {"b-1", "## B\n", "", ""}, {"fragment-2", "- Читай.\n", "", ""}}, "fragment-1", false},
	{"pure_goals", "- Читай.\n\n- Пиши.\n\n- Думай.\n", "- Думай.\n  Зачем: Проверка\n\n- Читай.\n  Зачем: Чтение\n\n- Пиши.\n  Зачем: Запись\n", map[int]string{0: "книга", 1: "ручка", 2: "план"}, map[int]string{0: "Чтение", 1: "Запись", 2: "Проверка"}, 0, 0, 0, 0, []round4Part{{"fragment-1", "- Думай.\n\n", "(пользователь 03.02: «план»)", "Проверка"}, {"fragment-2", "- Читай.\n\n", "(пользователь 03.02: «книга»)", "Чтение"}, {"fragment-3", "- Пиши.\n", "(пользователь 03.02: «ручка»)", "Запись"}}, "fragment-2", false},
}

func TestRound4ReviewAndPermutations(t *testing.T) {
	t.Run("31_main_fixtures", func(t *testing.T) {
		count := 0
		for _, tc := range round4Cases {
			if tc.name == "ticket" || tc.name == "pure_goals" {
				continue
			}
			count++
			t.Run(tc.name, func(t *testing.T) { round4RunCase(t, tc) })
		}
		if count != 31 {
			t.Fatalf("main fixture count = %d, want 31", count)
		}
	})
}

func round4RunCase(t *testing.T, tc round4Case) {
	t.Helper()
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "CLAUDE.md")
	mustWrite(t, output, []byte(tc.source))
	if err := ImportWithOptions(codex, output, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	for i, id := range m.parts {
		basis, goal := tc.bases[i], tc.goals[i]
		if basis == "" && goal == "" {
			continue
		}
		path := overridePath(codex, id)
		raw := purposeRead(t, path)
		if basis != "" {
			raw = strings.Replace(raw, "основание: \n", "основание: (пользователь 03.02: «"+basis+"»)\n", 1)
		}
		if goal != "" {
			raw = strings.Replace(raw, "цель: \n", "цель: "+goal+"\n", 1)
		}
		mustWrite(t, path, []byte(raw))
		m.fragmentHashes[id] = sha([]byte(raw))
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if len(tc.goals) > 0 {
		purposeSet(t, codex, true)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if tc.name == "rename_id" || tc.name == "ticket" || tc.name == "r3_quote_before" || tc.name == "r3_quote_after" {
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if tc.name == "ticket" || tc.name == "r3_quote_after" {
			if err := ImportWithOptions(codex, output, ImportOptions{Home: root, Refresh: true}); err != nil {
				t.Fatal(err)
			}
			m = mustReadManifest(t, mp)
		}
	}
	var amendID, oldHash string
	if tc.target >= 0 {
		amend := filepath.Join(root, "amend.md")
		mustWrite(t, amend, []byte("- Дополнение.\n"))
		if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
		amendID = mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
		addOverride(t, codex, amendID, m.parts[tc.target], true)
		if err := ConfirmOverrides(codex, amendID); err != nil {
			t.Fatal(err)
		}
		if err := BuildWithOptions(codex, BuildOptions{Output: amend}); err != nil {
			t.Fatal(err)
		}
		oldHash = overrideLinks([]byte(purposeRead(t, overridePath(codex, amendID))))[0].hash
	}
	mustWrite(t, output, []byte(tc.updated))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, output, ImportOptions{Home: root, Refresh: true})
	if got := round4Exit(err); got != tc.refresh {
		t.Fatalf("refresh code=%d error=%v; want=%d", got, err, tc.refresh)
	}
	if tc.refresh != 0 && (!strings.Contains(err.Error(), "refresh would discard a fragment header") || !maps.Equal(before, writerFileHashes(t, codex))) {
		t.Fatalf("refusal changed codex or lost diagnostic: %v", err)
	}
	_, err = CheckWithWarnings(codex, CheckOptions{})
	if got := round4Exit(err); got != tc.check {
		t.Errorf("check=%d error=%v; want=%d", got, err, tc.check)
	}
	err = Build(codex, true)
	if got := round4Exit(err); got != tc.build {
		t.Errorf("build check=%d error=%v; want=%d", got, err, tc.build)
	}
	m = mustReadManifest(t, mp)
	if len(m.parts) != len(tc.parts) {
		t.Fatalf("parts=%v; want %d", m.parts, len(tc.parts))
	}
	for i, id := range m.parts {
		raw := purposeRead(t, overridePath(codex, id))
		header := fragmentHeader([]byte(raw))
		body, bodyErr := fragmentBody([]byte(raw))
		got := round4Part{filepath.Base(id), string(body), round4HeaderField(header, "основание"), round4HeaderField(header, "цель")}
		if bodyErr != nil || got != tc.parts[i] {
			t.Errorf("part %d = %+v (%v), want %+v", i, got, bodyErr, tc.parts[i])
		}
	}
	if amendID != "" {
		links := overrideLinks([]byte(purposeRead(t, overridePath(codex, amendID))))
		if len(links) != 1 || links[0].broken != tc.broken || filepath.Base(links[0].target) != tc.link || links[0].hash != oldHash {
			t.Errorf("link=%+v, want target %s broken=%v hash=%s", links, tc.link, tc.broken, oldHash)
		}
	}
}

func round4HeaderField(header []byte, key string) string {
	for line := range strings.SplitSeq(string(header), "\n") {
		if v, ok := strings.CutPrefix(line, key+": "); ok {
			return v
		}
	}
	return ""
}
func round4Exit(err error) int {
	if err != nil {
		return 1
	}
	return 0
}
