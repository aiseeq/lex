package lex

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func ruleCodeFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	codex, out := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
	body := []byte("first rule\n\nsecond rule\n")
	if err := importData(codex, out, "rules.md", body); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, body)
	m, err := readManifest(filepath.Join(codex, "manifest", "rules.md.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	card := filepath.Join(root, "card.md")
	mustWrite(t, card, []byte("mechanism\n"))
	return codex, out, frag, card
}

func linkRule(t *testing.T, codex, frag, target string) {
	t.Helper()
	b, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte("снять_когда: \n"), []byte("снять_когда: \nкод: "+target+"\n"), 1)
	mustWrite(t, frag, b)
	if err := ConfirmCodeLinks(codex, frag); err != nil {
		t.Fatal(err)
	}
}

func TestRuleCodeSilent(t *testing.T) {
	codex, _, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	w, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(w) != 0 {
		t.Fatalf("warnings %v, error %v", w, err)
	}
}

func TestCodeConfirmMissingFragmentReportsPath(t *testing.T) {
	codex, _, _, _ := ruleCodeFixture(t)
	fragment := filepath.Join(codex, "frag", "missing.md")
	err := ConfirmCodeLinks(codex, fragment)
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("code-confirm error = %v, want missing fragment path", err)
	}
}

func TestCodeConfirmAcceptsRelativeFragmentPath(t *testing.T) {
	codex, _, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	rel, err := filepath.Rel(filepath.Join(codex, "frag"), frag)
	if err != nil {
		t.Fatal(err)
	}
	if err := ConfirmCodeLinks(codex, rel); err != nil {
		t.Fatalf("code-confirm relative path: %v", err)
	}
}

func TestCodeConfirmRejectsFragmentOutsideCodex(t *testing.T) {
	codex, _, _, _ := ruleCodeFixture(t)
	outside := filepath.Join(t.TempDir(), "fragment.md")
	err := ConfirmCodeLinks(codex, outside)
	if err == nil || !strings.Contains(err.Error(), "fragment must be inside codex/frag") || !strings.Contains(err.Error(), outside) {
		t.Fatalf("code-confirm error = %v; want path refusal", err)
	}
}

func TestSaveLostCodeLinksWithoutLinksDoesNothing(t *testing.T) {
	codex := t.TempDir()
	old := preservedFragmentHeader{id: "rules.md/fragment-1", header: []byte("---\nid: rules.md/fragment-1\nцель: \nоснование: \nснять_когда: \n---\n")}
	if err := saveLostCodeLinks(codex, old); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lostCodePath(codex)); !os.IsNotExist(err) {
		t.Fatalf("lost code links file exists, stat error = %v", err)
	}
}

func TestHeaderFindingsIncludeDiskAndStagedOrphans(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	fragment := func(name, marker string) string {
		path := filepath.Join(codex, "frag", name+".md")
		mustWrite(t, path, []byte("---\nid: "+name+"\nоснование: ---\nцель: проверить сборку\nснять_когда: условие\nвид: прочее\n"+marker+"---\nbody\n"))
		return path
	}
	record := fragment("record", "запись: true\n")
	orphan := fragment("orphan", "")
	for _, path := range []string{record, orphan} {
		warnings, err := CheckWithWarnings(codex, CheckOptions{})
		if err != nil || !hasHeaderFindingLine(warnings, path, "out of order") || !hasHeaderFindingLine(warnings, path, "invalid вид") {
			t.Fatalf("disk warnings for %s = %v, err = %v", path, warnings, err)
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := git("add", rel); err != nil {
			t.Fatal(err)
		}
	}
	warnings, err := checkInWithWarnings(t, repo, codex)
	if err != nil {
		t.Fatalf("staged check rejected header findings: %v", err)
	}
	for _, path := range []string{record, orphan} {
		if !hasHeaderFindingLine(warnings, path, "out of order") || !hasHeaderFindingLine(warnings, path, "invalid вид") {
			t.Fatalf("staged warnings for %s = %v, err = %v", path, warnings, err)
		}
	}
}

func hasHeaderFindingLine(warnings []string, path, finding string) bool {
	for _, warning := range warnings {
		if strings.Contains(warning, path) && strings.Contains(warning, finding) {
			return true
		}
	}
	return false
}

func TestIndentedRecordMarkerKeepsPreviousClassification(t *testing.T) {
	codex := filepath.Join(t.TempDir(), "codex")
	out := filepath.Join(t.TempDir(), "out.md")
	if err := importData(codex, out, "out.md", []byte("body\n")); err != nil {
		t.Fatal(err)
	}
	m := mustReadManifest(t, manifestOf(t, codex, "out.md"))
	path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("---\nbody"), []byte("  запись: true\n---\nbody"), 1)
	mustWrite(t, path, raw)
	if fragmentIsRecord(raw) {
		t.Fatal("indented запись marker became a record")
	}
	if err := Build(codex, false); err != nil {
		t.Fatalf("Build rejected an indented запись field: %v", err)
	}
	if _, err := CheckWithWarnings(codex, CheckOptions{}); err != nil {
		t.Fatalf("Check rejected an indented запись field: %v", err)
	}
}

func TestCodeConfirmRefusesReorderedFragmentWithoutChanges(t *testing.T) {
	codex, _, frag, card := ruleCodeFixture(t)
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("---\nfirst rule"), []byte("вид: draft: true\nкод: "+card+"\ndraft: true\n---\nfirst rule"), 1)
	lines := bytes.SplitAfter(raw, []byte("\n"))
	// Move основание ahead of цель so code confirmation exercises normalized input.
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("цель:")) && i+1 < len(lines) {
			lines[i], lines[i+1] = lines[i+1], lines[i]
			break
		}
	}
	raw = bytes.Join(lines, nil)
	mustWrite(t, frag, raw)
	before := writerFileHashes(t, filepath.Dir(codex))
	err = ConfirmCodeLinks(codex, frag)
	if err == nil || !strings.Contains(err.Error(), "keys out of order") {
		t.Fatal("code-confirm accepted a reordered fragment")
	}
	if after := writerFileHashes(t, filepath.Dir(codex)); !reflect.DeepEqual(before, after) {
		t.Fatal("code-confirm changed files after refusing reordered fragment")
	}
}

func TestRuleCodeTargetChanged(t *testing.T) {
	for _, kind := range []string{"card", "test"} {
		for _, removal := range []bool{false, true} {
			t.Run(kind+string(rune('0'+btoi(removal))), func(t *testing.T) {
				codex, _, frag, target := ruleCodeFixture(t)
				file := target
				if kind == "test" {
					repo := t.TempDir()
					file = filepath.Join(repo, "rule_test.go")
					mustWrite(t, file, []byte("package sample\nfunc TestRule(t *testing.T) {}\nfunc TestNeighbor(t *testing.T) {}\n"))
					target = repo + ":.:TestRule"
				}
				original, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				linkRule(t, codex, frag, target)
				if removal {
					if err := os.Remove(file); err != nil {
						t.Fatal(err)
					}
				} else {
					changed := append(bytes.Clone(original), []byte("// change\n")...)
					if kind == "test" {
						changed = bytes.Replace(original, []byte("TestRule(t *testing.T) {}"), []byte("TestRule(t *testing.T) { t.Log(1) }"), 1)
					}
					mustWrite(t, file, changed)
				}
				w, err := CheckWithWarnings(codex, CheckOptions{})
				reason := "target changed"
				if removal {
					reason = "target not found"
				}
				if err != nil || len(w) != 1 || !strings.Contains(w[0], frag) || !strings.Contains(w[0], target) || !strings.Contains(w[0], reason) {
					t.Fatalf("warnings %v, error %v", w, err)
				}
				if removal {
					mustWrite(t, file, original)
				}
				if err := ConfirmCodeLinks(codex, frag); err != nil {
					t.Fatal(err)
				}
				w, err = CheckWithWarnings(codex, CheckOptions{})
				if err != nil || len(w) != 0 {
					t.Fatalf("warnings %v, error %v", w, err)
				}
			})
		}
	}
	t.Run("stamp only", func(t *testing.T) {
		codex, _, frag, card := ruleCodeFixture(t)
		mustWrite(t, card, []byte("card\n<!-- stamp: v5 file@1 -->\ncontents\n"))
		linkRule(t, codex, frag, card)
		mustWrite(t, card, []byte("card\n<!-- stamp: v5 file@2 -->\ncontents\n"))
		w, err := CheckWithWarnings(codex, CheckOptions{})
		if err != nil || len(w) != 0 {
			t.Fatalf("stamp changed: warnings %v, error %v", w, err)
		}
	})
	// Only the status of a generated mechanism card is bookkeeping: elsewhere, and for a card whose
	// source is gone, the same line is content.
	const mechanisms = ".claude/improve/mechanisms/card.md"
	for _, c := range []struct {
		name, path, before, after string
		changed                   bool
	}{
		{"status to stale", mechanisms, "Статус: актуальна - a", "Статус: УСТАРЕЛА - b", false},
		{"status to fresh", mechanisms, "Статус: УСТАРЕЛА - b", "Статус: актуальна - a", false},
		{"stamp and status", mechanisms, "<!-- stamp: v5 file@1 -->\nСтатус: актуальна - a", "<!-- stamp: v5 file@2 -->\nСтатус: УСТАРЕЛА - b", false},
		{"status above the manual part", mechanisms, "Статус: актуальна - a\n## Важно знать\nnote", "Статус: УСТАРЕЛА - b\n## Важно знать\nnote", false},
		{"status in the manual part", mechanisms, "## Важно знать\nСтатус: актуальна - a", "## Важно знать\nСтатус: УСТАРЕЛА - b", true},
		{"another line in the manual part", mechanisms, "## Важно знать\nnote", "## Важно знать\nedited note", true},
		{"line that only starts like a status", mechanisms, "Статус: актуальная сводка A", "Статус: актуальная сводка B", true},
		{"indented manual heading", mechanisms, "    ## Важно знать\nСтатус: актуальна - a", "    ## Важно знать\nСтатус: УСТАРЕЛА - b", false},
		{"status to gone", mechanisms, "Статус: актуальна - a", "Статус: ПРОПАЛ - c", true},
		{"status and another line", mechanisms, "Статус: актуальна - a\nЧто: x", "Статус: УСТАРЕЛА - b\nЧто: y", true},
		{"status inside a line", mechanisms, "Что: Статус: актуальна - a", "Что: Статус: УСТАРЕЛА - b", true},
		{"status of another file", "docs/card.md", "Статус: актуальна - a", "Статус: УСТАРЕЛА - b", true},
		{"status in a nested folder", ".claude/improve/mechanisms/old/card.md", "Статус: актуальна - a", "Статус: УСТАРЕЛА - b", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			codex, _, frag, _ := ruleCodeFixture(t)
			card := filepath.Join(t.TempDir(), filepath.FromSlash(c.path))
			if err := os.MkdirAll(filepath.Dir(card), 0o755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, card, []byte("# card\n"+c.before+"\ncontents\n"))
			linkRule(t, codex, frag, card)
			mustWrite(t, card, []byte("# card\n"+c.after+"\ncontents\n"))
			debt, err := CodeDebt(codex)
			if err != nil {
				t.Fatal(err)
			}
			if changed := len(debt) == 1 && strings.Contains(debt[0], "target changed"); changed != c.changed || len(debt) != btoi(c.changed) {
				t.Fatalf("debt %v, want changed %v", debt, c.changed)
			}
		})
	}
	t.Run("neighbor test only", func(t *testing.T) {
		codex, _, frag, _ := ruleCodeFixture(t)
		repo := t.TempDir()
		file := filepath.Join(repo, "rule_test.go")
		original := []byte("package sample\nfunc TestRule(t *testing.T) {}\nfunc TestNeighbor(t *testing.T) {}\n")
		mustWrite(t, file, original)
		linkRule(t, codex, frag, repo+":.:TestRule")
		mustWrite(t, file, bytes.Replace(original, []byte("TestNeighbor(t *testing.T) {}"), []byte("TestNeighbor(t *testing.T) { t.Log(1) }"), 1))
		w, err := CheckWithWarnings(codex, CheckOptions{})
		if err != nil || len(w) != 0 {
			t.Fatalf("neighbor changed: warnings %v, error %v", w, err)
		}
	})
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestRuleCodeTextChanged(t *testing.T) {
	codex, out, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	b, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, frag, bytes.Replace(b, []byte("first rule"), []byte("edited rule"), 1))
	mustWrite(t, out, []byte("edited rule\n\nsecond rule\n"))
	w, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(w) != 1 || !strings.Contains(w[0], card) || !strings.Contains(w[0], "rule text changed") {
		t.Fatalf("warnings %v, error %v", w, err)
	}
	if err := ConfirmCodeLinks(codex, frag); err != nil {
		t.Fatal(err)
	}
	w, err = CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(w) != 0 {
		t.Fatalf("warnings %v, error %v", w, err)
	}
}

func TestRuleCodeUnconfirmed(t *testing.T) {
	codex, _, frag, card := ruleCodeFixture(t)
	b, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, frag, bytes.Replace(b, []byte("снять_когда: \n"), []byte("снять_когда: \nкод: "+card+"\n"), 1))
	w, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(w) != 1 || !strings.Contains(w[0], frag) || !strings.Contains(w[0], card) || !strings.Contains(w[0], "link unconfirmed") {
		t.Fatalf("warnings %v, error %v", w, err)
	}
}

func TestRuleRecord(t *testing.T) {
	codex, out, _, card := ruleCodeFixture(t)
	record := filepath.Join(codex, "frag", "rules.md", "record.md")
	raw := []byte("---\nid: rules.md/record\nцель: intent\nоснование: reason\nснять_когда: \nтип: правило\nзапись: true\nкод: " + card + "\n---\nsecret record\n")
	mustWrite(t, record, raw)
	if err := ConfirmCodeLinks(codex, record); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckWithWarnings(codex, CheckOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("secret record")) {
		t.Fatal("record built")
	}
	mustWrite(t, out, []byte("first rule\n\nsecond rule\n\nthird rule\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(codex)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", b, err)
		}
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	if _, err := CheckWithWarnings(codex, CheckOptions{Staged: true}); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, record, bytes.Replace(b, []byte("запись: true\n"), nil, 1))
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || countWarningsContaining(warnings, "fragment is not in any manifest") == 0 {
		t.Fatalf("unmarked orphan must warn and pass, warnings=%v error=%v", warnings, err)
	}
}

func TestRuleRecordNotFromRemoval(t *testing.T) {
	codex, out, _, _ := ruleCodeFixture(t)
	mustWrite(t, out, []byte("first rule\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(codex, "frag", "rules.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		b, err := os.ReadFile(filepath.Join(codex, "frag", "rules.md", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if fragmentIsRecord(b) {
			t.Fatal("absorb created record")
		}
	}
}

func TestRuleCodeDebt(t *testing.T) {
	codex, _, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	debt, err := CodeDebt(codex)
	if err != nil || len(debt) != 0 {
		t.Fatalf("debt %v %v", debt, err)
	}
	mustWrite(t, card, []byte("changed\n"))
	debt, err = CodeDebt(codex)
	if err != nil || len(debt) != 1 || !strings.Contains(debt[0], frag) || !strings.Contains(debt[0], card) {
		t.Fatalf("debt %v %v", debt, err)
	}
}

func TestRuleCodeTargetMissingTestAndPackage(t *testing.T) {
	for _, missing := range []string{"test", "package"} {
		t.Run(missing, func(t *testing.T) {
			codex, _, frag, _ := ruleCodeFixture(t)
			repo := t.TempDir()
			dir := filepath.Join(repo, "pkg")
			if err := os.MkdirAll(dir, directoryMode); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "rule_test.go")
			mustWrite(t, file, []byte("package pkg\nfunc TestRule(t *testing.T) {}\nfunc TestOther(t *testing.T) {}\n"))
			target := repo + ":pkg:TestRule"
			linkRule(t, codex, frag, target)
			if missing == "test" {
				mustWrite(t, file, []byte("package pkg\nfunc TestOther(t *testing.T) {}\n"))
			} else if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "target not found") || !strings.Contains(warnings[0], target) || !strings.Contains(warnings[0], frag) {
				t.Fatalf("warnings %v, error %v", warnings, err)
			}
		})
	}
}
