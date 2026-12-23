package lex

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func overridePath(codex, id string) string {
	return filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
}

func ruleBasisFixture(t *testing.T, body string, fields ...string) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "rules.md")
	mustWrite(t, output, []byte(body))
	if err := ImportWithOptions(codex, output, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(manifestOf(t, codex, "rules.md"))
	if err != nil || len(m.parts) != 1 {
		t.Fatalf("manifest = %#v, err = %v", m, err)
	}
	frag := overridePath(codex, m.parts[0])
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) > 0 {
		for _, field := range fields {
			key, value, _ := strings.Cut(field, ":")
			old := []byte(key + ": \n")
			updated := []byte(key + ": " + strings.TrimSpace(value) + "\n")
			raw = bytes.Replace(raw, old, updated, 1)
		}
		closeAt := bytes.LastIndex(raw, []byte("---\n"))
		raw = append(bytes.Clone(raw[:closeAt]), append([]byte("тип: правило\n"), raw[closeAt:]...)...)
	}
	mustWrite(t, frag, raw)
	mustWrite(t, output, []byte(body))
	return codex, output, frag
}

func countWarningsContaining(warnings []string, text string) int {
	count := 0
	for _, warning := range warnings {
		if strings.Contains(warning, text) {
			count++
		}
	}
	return count
}

func assertMixedCRLFRefusal(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("got no refusal; want mixed-line-ending CRLF refusal")
	}
	message := err.Error()
	if index := strings.Index(message, "line endings changed to CRLF"); index >= 0 {
		message = message[index:]
	}
	for _, phrase := range []string{
		"line endings changed to CRLF",
		"the fragments mix LF and CRLF",
		"restore the previous line endings",
		"lex build --force --codex",
	} {
		if !strings.Contains(message, phrase) {
			t.Errorf("refusal text %q does not contain %q", message, phrase)
		}
	}
	if strings.Contains(message, "first delete only") {
		t.Errorf("refusal gives shared paragraph deletion advice: %q", message)
	}
}

func assertMixedCRLFUnchanged(t *testing.T, codexBefore []byte, codex string, aBytes []byte, a string, bBefore []byte, b string, operation string) {
	t.Helper()
	if !bytes.Equal(codexBefore, treeBytes(t, codex)) {
		t.Errorf("%s changed codex", operation)
	}
	if got, err := os.ReadFile(a); err != nil || !bytes.Equal(got, aBytes) {
		t.Errorf("%s changed a.md: got %q, err %v", operation, got, err)
	}
	if got, err := os.ReadFile(b); err != nil || !bytes.Equal(got, bBefore) {
		t.Errorf("%s changed b.md: got %q, err %v", operation, got, err)
	}
}

func adviceOrderingCatalog() *manifestCatalog {
	paths := []string{"manifest-selected", "manifest-z", "manifest-b", "manifest-a"}
	catalog := newManifestCatalog(paths)
	for i, output := range []string{"selected.md", "z.md", "b.md", "a.md"} {
		catalog.items[paths[i]] = manifest{out: output, parts: []string{"z-shared", "a-shared"}}
	}
	return catalog
}

func ownerFixture(t *testing.T, source string, bases ...string) (string, string, manifest) {
	t.Helper()
	codex, out, m := ticketFixture(t, source)
	if len(m.parts) != len(bases) {
		t.Fatalf("parts = %v, want %d", m.parts, len(bases))
	}
	for i, id := range m.parts {
		path := ticketHeader(t, codex, id, "основание", bases[i])
		m.fragmentHashes[id] = sha(mustRead(t, path))
	}
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	return codex, out, m
}

func shareFixtureFragment(t *testing.T, codex, output, body string) {
	t.Helper()
	secondOut := filepath.Join(filepath.Dir(output), "second.md")
	mustWrite(t, secondOut, []byte(body))
	first, err := readManifest(manifestOf(t, codex, filepath.Base(output)))
	if err != nil {
		t.Fatal(err)
	}
	if err := importData(codex, secondOut, "second.md", []byte(body)); err != nil {
		t.Fatal(err)
	}
	second, err := readManifest(manifestOf(t, codex, "second.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(overridePath(codex, second.parts[0])); err != nil {
		t.Fatal(err)
	}
	second.parts = []string{first.parts[0]}
	second.fragmentHashes = map[string]string{}
	if err := writeManifest(manifestOf(t, codex, "second.md"), second, nil); err != nil {
		t.Fatal(err)
	}
}

func oneItemCodex(t *testing.T, root string) (string, string) {
	t.Helper()
	codex := filepath.Join(root, "codex")
	otherOutput := filepath.Join(root, "other.md")
	if err := importData(codex, otherOutput, "other.md", []byte("- instruction item\n")); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	return codex, otherOutput
}

func quoteFixture(t *testing.T, source string) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "CLAUDE.md")
	mustWrite(t, output, []byte(source))
	if err := ImportWithOptions(codex, output, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	return root, codex, output
}

func ownerRecord(basis, body string) string {
	return "---\nid: note\nцель: \nоснование: " + basis + "\nснять_когда: \nзапись: true\n---\n" + body
}

func twoBlockFixture(t *testing.T, bases [2]string) (codex, out string) {
	t.Helper()
	codex, out, m := ownerFixture(t, "- Читай.\n- Беги.\n", bases[0], bases[1])
	path := overridePath(codex, m.parts[0])
	raw := append(mustRead(t, path), "- Пиши.\n"...)
	mustWrite(t, path, raw)
	source := []byte("- Читай.\n- Пиши.\n- Беги.\n")
	mustWrite(t, out, source)
	m.fragmentHashes[m.parts[0]] = sha(raw)
	m.hash, m.builtHash = sha(source), sha(source)
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	return codex, out
}

func checkOwnerOperation(t *testing.T, codex, out, updated string, refuse bool) {
	t.Helper()
	root := filepath.Dir(codex)
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte(updated))
	before := fragSymlinkHashes(t, root)
	err := Absorb(codex, out, AbsorbOptions{})
	if refuse {
		if err == nil || !strings.Contains(err.Error(), "would assign basis") || !maps.Equal(before, fragSymlinkHashes(t, root)) {
			t.Fatalf("absorb = %v, want owner refusal without writes; first fragment now %q", err, mustRead(t, overridePath(codex, "rules.md/fragment-1")))
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	raw := mustRead(t, overridePath(codex, "rules.md/fragment-1"))
	if got := fragmentHeaderValues(raw)["основание"][0]; got != "книга" {
		t.Fatalf("basis after absorb = %q, want книга", got)
	}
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

func assertRuleBasis(t *testing.T, warnings []string, err error, count int, path, field string) {
	t.Helper()
	basis, quote := 0, 0
	switch {
	case strings.Contains(field, "цитата пользователя в тексте"):
		quote = count
	default:
		basis = count
	}
	goal := countWarningsContaining(warnings, path+": rule has empty цель")
	want := fmt.Sprintf("правил без основания: %d; фрагментов с цитатой пользователя в тексте: %d; правил без цели: %d; пунктов без полей: 0; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0", basis, quote, goal)
	if err != nil || RuleWarningSummary(warnings) != want {
		t.Fatalf("warnings = %v, summary = %q, want %q, err = %v", warnings, RuleWarningSummary(warnings), want, err)
	}
	for _, warning := range warnings {
		if strings.Contains(warning, path) && strings.Contains(warning, field) {
			return
		}
	}
	t.Fatalf("no warning for %s containing %q: %v", path, field, warnings)
}

func mustReadBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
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
