package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportRefusesMalformedRecordCandidateWithoutChangingFiles(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(map[bool]string{false: "primary", true: "refresh"}[refresh], func(t *testing.T) {
			root := t.TempDir()
			codex, output := filepath.Join(root, "codex"), filepath.Join(root, "out.md")
			if refresh {
				if err := importData(codex, output, "out.md", []byte("old\n"), false); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(codex, "frag", "out.md", "record.md")
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, path, []byte("---\nid: record\nцель: goal\nоснование: why\nснять_когда: when\nзапись: true\n---\nrecord body\n"))
			reorderRequiredHeaderForTest(t, path)
			if refresh {
				mp := filepath.Join(codex, "manifest", "out.md.yaml")
				m, err := readManifest(mp)
				if err != nil {
					t.Fatal(err)
				}
				m.parts = []string{"out.md/record"}
				m.fragmentHashes = map[string]string{"out.md/record": ""}
				if err := writeManifest(mp, m, m.links); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite(t, output, []byte("new\n"))
			before := treeBytes(t, root)
			err := importData(codex, output, "out.md", []byte("new\n"), refresh)
			if err == nil {
				t.Fatal("import accepted malformed record candidate")
			}
			if !bytes.Equal(before, treeBytes(t, root)) {
				t.Fatal("import modified files after refusing malformed record")
			}
		})
	}
}

func TestStagedPurposeCheckNormalizesReorderedFragment(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	path := fragmentOf(t, codex, "a.md")
	reorderRequiredHeaderForTest(t, path)
	purposeSet(t, codex, false)
	if err := git("add", "cx/purpose.json", "cx/frag/a.md"); err != nil {
		t.Fatal(err)
	}
	if err := git("commit", "-q", "-m", "purpose off"); err != nil {
		t.Fatal(err)
	}
	purposeSet(t, codex, true)
	if err := git("add", "cx/purpose.json"); err != nil {
		t.Fatal(err)
	}
	warnings, err := checkInWithWarnings(t, repo, codex)
	if err != nil {
		t.Fatalf("staged purpose-only check rejected the committed reordered header: %v; warnings=%v", err, warnings)
	}
}

func TestCheckNormalizesDiskRecordWarnings(t *testing.T) {
	codex, _, _, card := ruleCodeFixture(t)
	record := filepath.Join(codex, "frag", "orphan", "record.md")
	if err := os.MkdirAll(filepath.Dir(record), 0755); err != nil {
		t.Fatal(err)
	}
	raw := []byte("---\nid: record\nцель: goal\nоснование: basis\nснять_когда: condition\nзапись: true\nкод: " + filepath.Join(filepath.Dir(card), "missing.md") + "\nпереопределяет: missing/target\n---\nrecord body\n")
	mustWrite(t, record, raw)
	canonical, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reorderRequiredHeaderForTest(t, record)
	reordered, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !sameWarningList(withoutHeaderFindings(canonical), withoutHeaderFindings(reordered)) {
		t.Fatalf("disk record warnings changed beyond findings: canonical=%v reordered=%v", canonical, reordered)
	}
	if !hasHeaderFindingLine(reordered, record, "out of order") {
		t.Fatalf("missing path-bound header finding: %v", reordered)
	}
	for _, want := range []string{"target not found", "link unconfirmed", "переопределяет missing/target"} {
		if !strings.Contains(strings.Join(reordered, "\n"), want) {
			t.Fatalf("missing %q: %v", want, reordered)
		}
	}
}

func TestCheckNormalizesConflictingRuleKindAndOverrideTarget(t *testing.T) {
	codex, rules, _, _, amendment := overrideFixture(t)
	base := overridePath(codex, "rules.md/fragment-1")
	raw, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	header := bytes.Replace(fragmentHeader(raw), []byte("вид: шаг\n"), nil, 1)
	header = insertOptionalHeaderForTest(append(header, raw[len(fragmentHeader(raw)):]...), "тип: правило\n")
	raw = append(bytes.Clone(fragmentHeader(header)), []byte("# Head\n")...)
	mustWrite(t, base, raw)
	mustWrite(t, rules, []byte("# Head\n- Правило второе\n"))
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	addOverride(t, codex, amendment, "rules.md/fragment-1", true)
	canonical, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reorderRequiredHeaderForTest(t, base)
	reorderRequiredHeaderForTest(t, overridePath(codex, amendment))
	reordered, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !sameWarningList(withoutHeaderFindings(canonical), withoutHeaderFindings(reordered)) {
		t.Fatalf("check warnings changed beyond findings: canonical=%v reordered=%v", canonical, reordered)
	}
	for _, want := range []string{"cannot combine тип: правило and a headings-only body", "переопределяет rules.md/fragment-1: связь не подтверждена"} {
		if !strings.Contains(strings.Join(reordered, "\n"), want) {
			t.Errorf("missing %q in %v", want, reordered)
		}
	}
	if !hasHeaderFindingLine(reordered, base, "out of order") || !hasHeaderFindingLine(reordered, overridePath(codex, amendment), "out of order") {
		t.Fatalf("missing path-bound findings: %v", reordered)
	}
}

func withoutHeaderFindings(warnings []string) []string {
	var kept []string
	for _, warning := range warnings {
		if strings.Contains(warning, "fragment header keys are out of order") || strings.Contains(warning, "fragment header has invalid вид") {
			continue
		}
		kept = append(kept, warning)
	}
	return kept
}

func insertOptionalHeaderForTest(raw []byte, fields string) []byte {
	header := fragmentHeader(raw)
	if len(header) == 0 {
		return raw
	}
	closing := bytes.LastIndex(header, []byte("---\n"))
	if closing < 0 {
		return raw
	}
	newHeader := append(bytes.Clone(header[:closing]), []byte(fields)...)
	newHeader = append(newHeader, header[closing:]...)
	return append(newHeader, raw[len(header):]...)
}

func sameWarningList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
