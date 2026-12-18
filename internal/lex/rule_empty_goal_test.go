package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuleFieldWarningsEmptyGoalOnlyForRules(t *testing.T) {
	codex, _, rule := ruleBasisFixture(t, "Правило без цели.\n", "цель: ", "основание: источник", "снять_когда: условие")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if countWarningsContaining(warnings, rule+": rule has empty цель") != 1 {
		t.Fatalf("warnings = %v", warnings)
	}
	if got := RuleWarningSummary(warnings); !strings.Contains(got, "правил без цели: 1") {
		t.Fatalf("summary = %q", got)
	}

	plainCodex, _, plain := ruleBasisFixture(t, "Обычный фрагмент.\n")
	plainWarnings, err := CheckWithWarnings(plainCodex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if countWarningsContaining(plainWarnings, plain+": rule has empty цель") != 0 {
		t.Fatalf("non-rule fragment warned about its цель: %v", plainWarnings)
	}
	goalOnlyCodex, _, goalOnly := ruleBasisFixture(t, "Текст.\n", "цель: назначение")
	raw, err := os.ReadFile(goalOnly)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, goalOnly, bytes.Replace(raw, []byte("тип: правило\n"), nil, 1))
	goalOnlyWarnings, err := CheckWithWarnings(goalOnlyCodex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// цель alone keeps a fragment a rule (check-rule-basis, 12.11): its other fields are reported, its цель is not.
	if countWarningsContaining(goalOnlyWarnings, goalOnly+": rule has empty цель") != 0 ||
		countWarningsContaining(goalOnlyWarnings, goalOnly+": rule has empty основание") != 1 ||
		countWarningsContaining(goalOnlyWarnings, goalOnly+": rule has empty снять_когда") != 0 {
		t.Fatalf("цель-only rule warnings = %v", goalOnlyWarnings)
	}
}

func TestRuleFieldWarningsExcludeKindsHeadingsAndSkillHeaders(t *testing.T) {
	cases := []struct {
		name, body, header string
	}{
		{"kind", "Текст шага.\n", "вид: шаг\n"},
		{"heading", "## Раздел\n\n### Подраздел\n", ""},
		{"skill front matter", "\n---\nname: demo\ndescription: skill\n---\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			codex, output, frag := ruleBasisFixture(t, "обычный текст\n", "цель: ", "основание: источник", "снять_когда: ")
			raw, err := os.ReadFile(frag)
			if err != nil {
				t.Fatal(err)
			}
			closeAt := bytes.LastIndex(raw, []byte("---\n"))
			if tc.header != "" || tc.name == "heading" {
				raw = bytes.Replace(raw, []byte("тип: правило\n"), nil, 1)
				closeAt = bytes.LastIndex(raw, []byte("---\n"))
			}
			raw = append(bytes.Clone(raw[:closeAt]), append([]byte(tc.header+"---\n"+tc.body), []byte{}...)...)
			mustWrite(t, frag, raw)
			mustWrite(t, output, []byte(tc.body))
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"цель", "основание", "снять_когда"} {
				if countWarningsContaining(warnings, frag+": rule has empty "+field) != 0 {
					t.Fatalf("%s warned for %s: %v", tc.name, field, warnings)
				}
			}
			if strings.Contains(RuleWarningSummary(warnings), "правил без цели: 1") {
				t.Fatalf("summary = %s", RuleWarningSummary(warnings))
			}
		})
	}
	if fragmentIsNotRule([]byte("---\nid: x\nцель: \nоснование: след\nснять_когда: \n---\n"), []byte("Jira и коммиты\n")) {
		t.Fatal("plain text without # was treated as a heading")
	}
}

func TestIndentedKindKeepsMainRuleClassification(t *testing.T) {
	codex, _, fragment := ruleBasisFixture(t, "Правило без цели.\n", "цель: ", "основание: источник", "снять_когда: условие")
	raw, err := os.ReadFile(fragment)
	if err != nil {
		t.Fatal(err)
	}
	closeAt := bytes.LastIndex(raw, []byte("---\n"))
	raw = append(bytes.Clone(raw[:closeAt]), append([]byte("  вид: шаг\n"), raw[closeAt:]...)...)
	mustWrite(t, fragment, raw)
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if countWarningsContaining(warnings, fragment+": rule has empty цель") != 1 {
		t.Fatalf("check warnings = %v, want main-compatible empty-goal warning", warnings)
	}
	if got := RuleWarningSummary(warnings); !strings.Contains(got, "правил без цели: 1") {
		t.Fatalf("summary = %q, want exactly one rule without цель", got)
	}

	roleCodex, _ := roleBudgetFixture(t)
	roleFragment := filepath.Join(roleCodex, "frag", "ordinary.md")
	roleRaw, err := os.ReadFile(roleFragment)
	if err != nil {
		t.Fatal(err)
	}
	roleRaw = bytes.Replace(roleRaw, []byte("цель: цель\n"), []byte("цель: \n"), 1)
	roleRaw = bytes.Replace(roleRaw, []byte("тип: правило\n"), []byte("  вид: шаг\n"), 1)
	mustWrite(t, roleFragment, roleRaw)
	mustWrite(t, filepath.Join(roleCodex, "roles.tsv"), []byte("роль\tпредел\tманифесты\nmain-parity\t10\tordinary\n"))
	builds, err := RoleBuilds(roleCodex)
	if err != nil {
		t.Fatal(err)
	}
	if len(builds) != 1 || builds[0].Rules != 1 {
		t.Fatalf("--roles builds = %#v, want one rule as on main", builds)
	}
}

func TestRuleAndKindConflictIsProblem(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Текст.\n", "цель: ", "основание: ", "снять_когда: ")
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	closeAt := bytes.LastIndex(raw, []byte("---\n"))
	raw = append(bytes.Clone(raw[:closeAt]), append([]byte("вид: шаг\n"), raw[closeAt:]...)...)
	mustWrite(t, frag, raw)
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || countWarningsContaining(warnings, "fragment header cannot combine тип: правило and non-empty вид") != 1 {
		t.Fatalf("check warnings = %v, error = %v; want visible warning naming тип and вид", warnings, err)
	}
	if countWarningsContaining(warnings, frag+": rule has empty") != 0 {
		t.Fatalf("conflicting header emitted rule warnings: %v", warnings)
	}
	mustWrite(t, frag, bytes.Replace(raw, []byte("вид: шаг\n"), nil, 1))
	warnings, err = CheckWithWarnings(codex, CheckOptions{})
	if err != nil || countWarningsContaining(warnings, "fragment header cannot combine тип: правило") != 0 {
		t.Fatalf("clean rule header must not warn about a conflict: warnings=%v error=%v", warnings, err)
	}
}

func TestRuleTypeWithHeadingsIsHeaderProblem(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "## Раздел\n", "цель: ", "основание: источник", "снять_когда: условие")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || countWarningsContaining(warnings, "fragment header cannot combine тип: правило and a headings-only body") != 1 {
		t.Fatalf("check warnings = %v, error = %v; want visible headings-only warning", warnings, err)
	}
	if countWarningsContaining(warnings, frag+": rule has empty") != 0 {
		t.Fatalf("invalid header emitted rule warnings: %v", warnings)
	}
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, frag, bytes.Replace(raw, []byte("тип: правило\n"), nil, 1))
	warnings, err = CheckWithWarnings(codex, CheckOptions{})
	if err != nil || countWarningsContaining(warnings, "headings-only body") != 0 {
		t.Fatalf("clean heading fragment must not warn about a rule conflict: warnings=%v error=%v", warnings, err)
	}
}

func TestSkillHeaderWithRuleTextGetsRuleFieldWarnings(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "Текст.\n", "цель: ", "основание: ", "снять_когда: ")
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	closeAt := bytes.Index(raw[4:], []byte("---\n"))
	if closeAt < 0 {
		t.Fatal("fixture header has no closing delimiter")
	}
	headerEnd := 4 + closeAt + len("---\n")
	raw = append(bytes.Clone(raw[:headerEnd]), []byte("---\nname: demo\ndescription: synthetic skill\n---\n- Правило: сохранять копию.\n")...)
	mustWrite(t, frag, raw)
	mustWrite(t, filepath.Join(filepath.Dir(codex), "rules.md"), []byte("---\nname: demo\ndescription: synthetic skill\n---\n- Правило: сохранять копию.\n"))
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"цель", "основание"} {
		if countWarningsContaining(warnings, frag+": rule has empty "+field) != 1 {
			t.Fatalf("missing empty %s warning: %v", field, warnings)
		}
	}
	if countWarningsContaining(warnings, frag+": rule has empty снять_когда") != 0 {
		t.Fatalf("empty снять_когда should not warn: %v", warnings)
	}
}

func TestSkillHeaderWithListItemGetsNoFieldsWarning(t *testing.T) {
	codex, _, frag := ruleBasisFixture(t, "- Правило: сохранять копию.\n")
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	closeAt := bytes.Index(raw[4:], []byte("---\n"))
	if closeAt < 0 {
		t.Fatal("fixture header has no closing delimiter")
	}
	headerEnd := 4 + closeAt + len("---\n")
	body := []byte("---\nname: demo\ndescription: synthetic skill\n---\n- Правило: сохранять копию.\n")
	raw = append(bytes.Clone(raw[:headerEnd]), body...)
	mustWrite(t, frag, raw)
	mustWrite(t, filepath.Join(filepath.Dir(codex), "rules.md"), body)
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if countWarningsContaining(warnings, frag+itemHasNoFieldsWarning) != 1 {
		t.Fatalf("skill list item without fields warning = %v", warnings)
	}
}

func TestDecisionManifestItemsAreExcludedFromUnmarkedCount(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	decisionOutput := filepath.Join(root, "decisions.md")
	otherOutput := filepath.Join(root, "other.md")
	if err := importData(codex, decisionOutput, "decisions.md", []byte("- decision item\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, otherOutput, "other.md", []byte("- instruction item\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{Decisions: decisionOutput})
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(RuleWarningSummary(warnings), "пунктов без полей: 1; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0") == false {
		t.Fatalf("summary = %q, warnings = %v", RuleWarningSummary(warnings), warnings)
	}
	if countWarningsContaining(warnings, itemHasNoFieldsWarning) != 1 {
		t.Fatalf("unmarked warnings = %v", warnings)
	}
	for _, warning := range warnings {
		if strings.Contains(warning, filepath.Join(codex, "frag", "decisions")) && strings.HasSuffix(warning, itemHasNoFieldsWarning) {
			t.Fatalf("decision item printed as unmarked: %v", warnings)
		}
	}
}

func TestRuleTypedListItemIsNotUnmarked(t *testing.T) {
	codex, _, rule := ruleBasisFixture(t, "- Правило пунктом.\n", "цель: ", "основание: ", "снять_когда: ")
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if countWarningsContaining(warnings, rule+": rule has empty цель") != 1 || countWarningsContaining(warnings, rule+itemHasNoFieldsWarning) != 0 {
		t.Fatalf("typed rule list item warnings = %v", warnings)
	}
}

func TestUnmarkedListItemsAndKinds(t *testing.T) {
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "list.md")
	if err := importData(codex, output, "list.md", []byte("- dash item\n1. numbered item\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(manifestOf(t, codex, "list.md"))
	if err != nil {
		t.Fatal(err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if countWarningsContaining(warnings, itemHasNoFieldsWarning) != 2 {
		t.Fatalf("item warnings = %v, parts = %v", warnings, m.parts)
	}
	if got := RuleWarningSummary(warnings); !strings.HasSuffix(got, "пунктов без полей: 2; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0") {
		t.Fatalf("summary = %q", got)
	}
	baseRaw := make(map[string][]byte, len(m.parts))
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		baseRaw[id], err = os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"шаг", "указатель", "справка"} {
		for _, id := range m.parts {
			path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
			raw := bytes.Clone(baseRaw[id])
			raw = bytes.Replace(raw, []byte("снять_когда: \n"), []byte("снять_когда: \nвид: "+kind+"\n"), 1)
			if _, err := fragmentBody(raw); err != nil {
				t.Fatalf("вид %q rejected: %v", kind, err)
			}
			if !bytes.Contains(raw, []byte("вид: "+kind+"\n")) {
				t.Fatalf("вид %q not retained in header", kind)
			}
			if err := os.WriteFile(path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		markedWarnings, err := CheckWithWarnings(codex, CheckOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if countWarningsContaining(markedWarnings, itemHasNoFieldsWarning) != 0 {
			t.Fatalf("вид %q did not exclude marked fragment: %v", kind, markedWarnings)
		}
	}
	for _, rawKind := range []string{"вид: \n", "вид:\n"} {
		raw := bytes.Replace(bytes.Clone(baseRaw[m.parts[0]]), []byte("снять_когда: \n"), []byte("снять_когда: \n"+rawKind), 1)
		body, err := fragmentBody(raw)
		if err != nil {
			t.Fatalf("empty вид %q rejected: %v", rawKind, err)
		}
		if !fragmentHasNoFields(raw, body) {
			t.Fatalf("empty вид %q did not leave fragment unmarked", rawKind)
		}
	}
}

func TestUnmarkedListItemAfterHeading(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantCount int
	}{
		{"list item after heading", "# Заголовок\n\n- Пункт правила\n", 1},
		{"heading only", "# Заголовок\n", 0},
		{"front matter paths list", "---\npaths:\n- \"src/**\"\n---\n", 0},
		{"thematic break is not front matter", "---\n\n- Пункт правила\n\n---\n", 1},
		{"fenced list item", "```yaml\n- пример\n```\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			codex, output := filepath.Join(root, "codex"), filepath.Join(root, "rules.md")
			if err := importData(codex, output, "rules.md", []byte("- Пункт правила\n"), false); err != nil {
				t.Fatal(err)
			}
			m, err := readManifest(manifestOf(t, codex, "rules.md"))
			if err != nil || len(m.parts) != 1 {
				t.Fatalf("manifest = %#v, err = %v", m, err)
			}
			frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
			raw, err := os.ReadFile(frag)
			if err != nil {
				t.Fatal(err)
			}
			body, err := fragmentBody(raw)
			if err != nil {
				t.Fatal(err)
			}
			raw = append(bytes.Clone(raw[:len(raw)-len(body)]), []byte(tc.body)...)
			mustWrite(t, frag, raw)
			mustWrite(t, output, []byte(tc.body))
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := countWarningsContaining(warnings, itemHasNoFieldsWarning); got != tc.wantCount {
				t.Fatalf("item without fields warnings = %v, want count %d", warnings, tc.wantCount)
			}
		})
	}
}

func TestFragmentHeaderFindingsDoNotReject(t *testing.T) {
	codex := filepath.Join(t.TempDir(), "codex")
	orderOutput, kindOutput := filepath.Join(t.TempDir(), "order.md"), filepath.Join(t.TempDir(), "kind.md")
	if err := importData(codex, orderOutput, "order.md", []byte("Текст порядка.\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, kindOutput, "kind.md", []byte("Текст вида.\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	wantOrder, err := os.ReadFile(orderOutput)
	if err != nil {
		t.Fatal(err)
	}
	wantKind, err := os.ReadFile(kindOutput)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		output string
		edit   func([]byte) []byte
	}{
		{orderOutput, func(raw []byte) []byte {
			lines := bytes.SplitAfter(raw, []byte("\n"))
			return bytes.Join(append([][]byte{lines[0], lines[3], lines[1], lines[2]}, lines[4:]...), nil)
		}},
		{kindOutput, func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("снять_когда: \n"), []byte("снять_когда: \nвид: прочее\n"), 1)
		}},
	} {
		m, err := readManifest(manifestOf(t, codex, filepath.Base(tc.output)))
		if err != nil || len(m.parts) != 1 {
			t.Fatalf("manifest for %s = %#v, err = %v", tc.output, m, err)
		}
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, path, tc.edit(raw))
	}

	orderManifest, _ := readManifest(manifestOf(t, codex, "order.md"))
	orderPath := filepath.Join(codex, "frag", filepath.FromSlash(orderManifest.parts[0])+".md")
	orderRaw, _ := os.ReadFile(orderPath)
	orderNormalized, _, ok := normalizeFragment(orderRaw)
	if !ok {
		t.Fatal("check/build normalization did not accept reordered required keys")
	}
	orderBody, err := fragmentBody(orderNormalized)
	if err != nil || string(orderBody) != "Текст порядка.\n" {
		t.Fatalf("reordered header body = %q, err = %v", orderBody, err)
	}
	kindManifest, _ := readManifest(manifestOf(t, codex, "kind.md"))
	kindPath := filepath.Join(codex, "frag", filepath.FromSlash(kindManifest.parts[0])+".md")
	kindRaw, _ := os.ReadFile(kindPath)
	kindNormalized, _, ok := normalizeFragment(kindRaw)
	if !ok {
		t.Fatal("check/build normalization did not accept unknown вид")
	}
	kindBody, err := fragmentBody(kindNormalized)
	if err != nil || string(kindBody) != "Текст вида.\n" {
		t.Fatalf("unknown-kind header body = %q, err = %v", kindBody, err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatalf("Build with header findings: %v", err)
	}
	for output, want := range map[string][]byte{orderOutput: wantOrder, kindOutput: wantKind} {
		got, err := os.ReadFile(output)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("Build output %s = %q, want canonical output %q; err = %v", output, got, want, err)
		}
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || !hasHeaderFindingLine(warnings, orderPath, "out of order") || !hasHeaderFindingLine(warnings, kindPath, "invalid вид") {
		t.Fatalf("warnings = %v, err = %v; want both header findings without error", warnings, err)
	}
}

func TestStalePurposeCheckNormalizesFragmentHeader(t *testing.T) {
	codex := filepath.Join(t.TempDir(), "codex")
	output := filepath.Join(t.TempDir(), "stale.md")
	if err := importData(codex, output, "stale.md", []byte("Текст.\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	manifestPath := manifestOf(t, codex, "stale.md")
	m, err := readManifest(manifestPath)
	if err != nil || len(m.parts) != 1 {
		t.Fatalf("manifest = %#v, err = %v", m, err)
	}
	fragmentPath := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	raw, err := os.ReadFile(fragmentPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(raw, []byte("\n"))
	reordered := bytes.Join(append([][]byte{lines[0], lines[3], lines[1], lines[2]}, lines[4:]...), nil)
	mustWrite(t, fragmentPath, reordered)
	_, _, err = stalePurposeWarnings(codex, manifestPath, m, []byte("stale output\n"), []byte("expected output\n"), false, os.ReadFile)
	if err != nil {
		t.Fatalf("stale-output check rejected tolerated header: %v", err)
	}
}

func TestFragmentBodyStillRejectsOtherMalformedRequiredHeaders(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"duplicate", "---\nid: x\nцель: y\nцель: duplicate\nоснование: z\nснять_когда: q\n---\nbody\n", "invalid fragment header: expected основание:"},
		{"missing key", "---\nid: x\nцель: y\nснять_когда: q\n---\nbody\n", "invalid fragment header: expected основание:"},
		{"truncated after id", "---\nid: x", "invalid fragment header: missing цель:"},
		{"stray line", "---\nid: x\nцель: y\nstray\nоснование: z\nснять_когда: q\n---\nbody\n", "expected основание"},
		{"draft before required keys", "---\nid: x\ndraft: true\nцель: y\nоснование: z\nснять_когда: q\n---\nbody\n", "expected цель"},
		{"kind before required keys", "---\nid: x\nвид: шаг\nцель: y\nоснование: z\nснять_когда: q\n---\nbody\n", "expected цель"},
		{"rule type before required keys", "---\nid: x\nтип: правило\nцель: y\nоснование: z\nснять_когда: q\n---\nbody\n", "expected цель"},
		{"code before required keys", "---\nid: x\nкод: abc\nцель: y\nоснование: z\nснять_когда: q\n---\nbody\n", "expected цель"},
		{"missing space", "---\nid:x\nцель: y\nоснование: z\nснять_когда: q\n---\nbody\n", "expected id:"},
		{"space before colon", "---\nid: x\nцель: y\nоснование: z\nснять_когда: q\nвид : шаг\n---\nbody\n", "closing ---"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codex, _, fragment := ruleBasisFixture(t, "body\n")
			mustWrite(t, fragment, []byte(tc.raw))
			_, err := CheckWithWarnings(codex, CheckOptions{})
			if err == nil || !strings.Contains(err.Error(), tc.want) || ((tc.name == "missing key" || tc.name == "duplicate" || tc.name == "truncated after id") && !strings.HasSuffix(err.Error(), ": "+tc.want)) {
				t.Fatalf("check error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFragmentBodyStillRejectsMissingClosingDelimiter(t *testing.T) {
	raw := []byte("---\nid: x\nцель: \nоснование: \nснять_когда: \nвид: шаг\n- пункт\n")
	codex, _, fragment := ruleBasisFixture(t, "body\n")
	mustWrite(t, fragment, raw)
	if _, err := CheckWithWarnings(codex, CheckOptions{}); err == nil || !strings.Contains(err.Error(), "closing ---") {
		t.Fatalf("check error = %v, want missing closing delimiter", err)
	}
}

func TestFragmentHeaderNormalizesReorderedKeysForReaders(t *testing.T) {
	raw := []byte("---\nid: x\nоснование: ---\nснять_когда: условие\nцель: проверить\nвид: шаг\n---\nbody\n")
	normalized, _, ok := normalizeFragment(raw)
	if !ok {
		t.Fatal("check/build normalizer did not accept reordered keys")
	}
	header := rawFragmentHeader(normalized)
	want := "---\nid: x\nцель: проверить\nоснование: ---\nснять_когда: условие\nвид: шаг\n---\n"
	if string(header) != want {
		t.Fatalf("normalized header = %q, want %q", header, want)
	}
	body, err := fragmentBody(normalized)
	if err != nil || string(body) != "body\n" {
		t.Fatalf("normalized fragment body = %q, err = %v", body, err)
	}
}

func TestAbsorbPreservesFragmentKind(t *testing.T) {
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "steps.md")
	body := []byte("- first step\n- second step\n")
	if err := importData(codex, output, "steps.md", body, false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	parts, err := readManifest(manifestOf(t, codex, "steps.md"))
	if err != nil {
		t.Fatal(err)
	}
	frag := filepath.Join(codex, "frag", filepath.FromSlash(parts.parts[0])+".md")
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("снять_когда: \n"), []byte("снять_когда: \nвид: шаг\n"), 1)
	if err := os.WriteFile(frag, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	built, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(built, []byte("вид:")) {
		t.Fatal("вид leaked into assembled output")
	}
	built = bytes.Replace(built, []byte("first step"), []byte("first step edited"), 1)
	if err := os.WriteFile(output, built, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Absorb(codex, output, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(fragmentHeader(raw), []byte("вид: шаг\n")) {
		t.Fatalf("absorb lost вид: шаг: %s", raw)
	}
}

func TestImportRefreshPreservesFragmentKind(t *testing.T) {
	root, codex, output := quoteFixture(t, "- first step\n")
	m, err := readManifest(manifestOf(t, codex, "CLAUDE.md"))
	if err != nil || len(m.parts) != 1 {
		t.Fatalf("manifest parts = %v, err = %v", m.parts, err)
	}
	frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("снять_когда: \n"), []byte("снять_когда: \nвид: шаг\n"), 1)
	if err := os.WriteFile(frag, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, output, ImportOptions{Home: root, Refresh: true}); err != nil {
		t.Fatalf("import --refresh: %v", err)
	}
	raw, err = os.ReadFile(frag)
	if err != nil || !bytes.Contains(fragmentHeader(raw), []byte("вид: шаг\n")) {
		t.Fatalf("refresh lost вид: шаг: %s, err = %v", raw, err)
	}
}

func decisionAndOtherCodex(t *testing.T, root string) (codex, decisionOutput, otherOutput string) {
	t.Helper()
	codex = filepath.Join(root, "codex")
	decisionOutput = filepath.Join(root, "decisions.md")
	otherOutput = filepath.Join(root, "other.md")
	if err := importData(codex, decisionOutput, "decisions.md", []byte("- decision item\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, otherOutput, "other.md", []byte("- instruction item\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	return codex, decisionOutput, otherOutput
}

func TestBrokenToolsJSONKeepsDiskCheckAndItemCount(t *testing.T) {
	codex, _, otherOutput := decisionAndOtherCodex(t, t.TempDir())
	mustWrite(t, filepath.Join(codex, "tools.json"), []byte(`{"text_refs":{"exceptions":[{"path":"/abs","kind":1,"contains":"x","reason":"y"}]}}`))
	mustWrite(t, otherOutput, []byte("- instruction item, edited by hand\n"))
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err == nil || !strings.Contains(err.Error(), "built output differs") {
		t.Fatalf("check error = %v, want the disk drift of other.md", err)
	}
	if got := RuleWarningSummary(warnings); !strings.HasSuffix(got, "пунктов без полей: 1; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0") {
		t.Fatalf("summary = %q, want the instruction item counted and the journal (default path) left out", got)
	}
}

func TestDecisionJournalNamedThroughSymlinkIsExcluded(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	codex, _, _ := decisionAndOtherCodex(t, real)
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{Decisions: filepath.Join(alias, "decisions.md")})
	if err != nil {
		t.Fatal(err)
	}
	if got := RuleWarningSummary(warnings); !strings.HasSuffix(got, "пунктов без полей: 1; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0") {
		t.Fatalf("summary = %q, warnings = %v", got, warnings)
	}
}

func TestDecisionJournalSettingsDefaultAndOutputsUnder(t *testing.T) {
	t.Run("configured path", func(t *testing.T) {
		codex, _, _ := decisionAndOtherCodex(t, t.TempDir())
		journal := filepath.Join(codex, "journal.md")
		if err := importData(codex, journal, "journal.md", []byte("- configured decision\n"), false); err != nil {
			t.Fatal(err)
		}
		if err := Build(codex, false); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(codex, "tools.json"), []byte(`{"text_refs":{"decisions":"journal.md"}}`))
		warnings, err := CheckWithWarnings(codex, CheckOptions{})
		if err != nil || strings.Contains(strings.Join(warnings, "\n"), filepath.Join(codex, "frag", "journal.md")) {
			t.Fatalf("configured journal check: summary=%q warnings=%v err=%v", RuleWarningSummary(warnings), warnings, err)
		}
	})
	t.Run("default path and outputs-under", func(t *testing.T) {
		codex, _, _ := decisionAndOtherCodex(t, t.TempDir())
		warnings, err := CheckWithWarnings(codex, CheckOptions{})
		if err != nil || !strings.HasSuffix(RuleWarningSummary(warnings), "пунктов без полей: 1; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0") {
			t.Fatalf("default journal check: warnings=%v err=%v", warnings, err)
		}
		warnings, err = CheckWithWarnings(codex, CheckOptions{OutputsUnder: filepath.Dir(codex)})
		if err != nil || !strings.HasSuffix(RuleWarningSummary(warnings), "пунктов без полей: 1; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0") {
			t.Fatalf("outputs-under default journal check: warnings=%v err=%v", warnings, err)
		}
	})
}

func TestStagedDecisionJournalUsesIndexedToolsJSON(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	for _, item := range []struct{ name, body string }{
		{"decisions.md", "- indexed journal item\n"},
		{"journal.md", "- disk journal item\n"},
	} {
		if err := importData(codex, filepath.Join(codex, item.name), item.name, []byte(item.body), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(codex, "tools.json"), []byte(`{"text_refs":{"decisions":"journal.md"}}`))
	if err := git("add", "-A"); err != nil {
		t.Fatal(err)
	}
	if err := git("commit", "-q", "-m", "add synthetic journals"); err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, filepath.Join(codex, "decisions.md"), "decisions.md", []byte("- indexed journal revised\n"), true); err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, filepath.Join(codex, "journal.md"), "journal.md", []byte("- disk journal item one revised\n- disk journal item two\n"), true); err != nil {
		t.Fatal(err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	if err := git("add", "-A"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(codex, "tools.json"), []byte(`{"text_refs":{"decisions":"decisions.md"}}`))
	if err := git("add", filepath.Join("cx", "tools.json")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(codex, "tools.json"), []byte(`{"text_refs":{"decisions":"journal.md"}}`))
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldwd)
	var warnings []string
	warnings, err = CheckWithWarnings(codex, CheckOptions{Staged: true})
	if err != nil {
		t.Fatalf("staged check in %s: warnings=%v err=%v", repo, warnings, err)
	}
	if summary := RuleWarningSummary(warnings); !strings.Contains(summary, "пунктов без полей: 2") {
		t.Fatalf("staged summary = %q, want two items from the journal named in indexed tools.json", summary)
	}
}

func TestStagedCheckOutsideGitReportsOneError(t *testing.T) {
	codex, _, _ := decisionAndOtherCodex(t, t.TempDir())
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Chdir(outside); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldwd)
	_, err = CheckWithWarnings(codex, CheckOptions{Staged: true})
	if err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("staged check outside git returned %q, want one error line", err)
	}
}

func TestSkillHeaderBlankLineListItemWarning(t *testing.T) {
	for _, tc := range []struct {
		name       string
		blankLines string
	}{{"one blank line", "\n"}, {"two blank lines", "\n\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			codex, _, frag := ruleBasisFixture(t, "- Правило: сохранять копию.\n")
			raw, err := os.ReadFile(frag)
			if err != nil {
				t.Fatal(err)
			}
			closeAt := bytes.Index(raw[4:], []byte("---\n"))
			if closeAt < 0 {
				t.Fatal("fixture header has no closing delimiter")
			}
			headerEnd := 4 + closeAt + len("---\n")
			body := []byte("---\nname: demo\ndescription: synthetic skill\n---\n" + tc.blankLines + "- Правило: сохранять копию.\n")
			raw = append(bytes.Clone(raw[:headerEnd]), body...)
			mustWrite(t, frag, raw)
			mustWrite(t, filepath.Join(filepath.Dir(codex), "rules.md"), body)
			if err := Build(codex, true); err != nil {
				t.Fatal(err)
			}
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if countWarningsContaining(warnings, frag+itemHasNoFieldsWarning) != 1 {
				t.Fatalf("skill list item without fields warning = %v", warnings)
			}
		})
	}
}
