package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDraftAfterDelimiterInBasis(t *testing.T) {
	codex, _, frag, card := ruleCodeFixture(t)
	raw, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("основание: \n"), []byte("основание: ---\n"), 1)
	raw = bytes.Replace(raw, []byte("---\nfirst rule"), []byte("код: "+card+"\n  draft: true\n---\nfirst rule"), 1)
	mustWrite(t, frag, raw)
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || !hasHeaderFindingLine(warnings, frag, "draft: true") {
		t.Fatalf("warnings = %v, err = %v", warnings, err)
	}
	if err := ConfirmCodeLinks(codex, frag); err != nil {
		t.Fatal(err)
	}
	confirmed, err := os.ReadFile(frag)
	if err != nil || !bytes.Contains(confirmed, []byte("основание: ---\n")) || bytes.Count(confirmed, []byte("draft: true")) != 1 || !bytes.Contains(confirmed, []byte("\ndraft: true\n")) {
		t.Fatalf("confirmed = %s, err = %v", confirmed, err)
	}
	body, err := fragmentBody(confirmed)
	if err != nil {
		t.Fatal(err)
	}
	updated := replaceFragmentBody(confirmed, body, []byte("changed\n"))
	want := append(bytes.Replace(rawFragmentHeader(confirmed), []byte("draft: true\n"), nil, 1), []byte("changed\n")...)
	if !bytes.Equal(updated, want) {
		t.Fatalf("absorbed = %q, want %q", updated, want)
	}
}

func TestAbsorbDoesNotRemoveDraftSubstring(t *testing.T) {
	raw := []byte("---\nid: x\nцель: x\nоснование: x\nснять_когда: x\nвид: draft: true\nкод: card\ndraft: true\n---\nbody\n")
	got := replaceFragmentBody(raw, []byte("body\n"), []byte("new\n"))
	want := "вид: draft: true\nкод: card\n---\nnew\n"
	if !strings.Contains(string(got), want) {
		t.Fatalf("absorbed = %s, want %q", got, want)
	}
}

func TestUnknownIndentedKindKeepsRuleWarning(t *testing.T) {
	repo, codex, git := stagedRepo(t)
	output := filepath.Join(repo, "ordinary.md")
	if err := importData(codex, output, "ordinary.md", []byte("Правило.\n")); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	path := fragmentOf(t, codex, "ordinary.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("основание: \n"), []byte("основание: источник\n"), 1)
	header := rawFragmentHeader(raw)
	raw = append(append(bytes.Clone(header[:len(header)-4]), []byte("  вид: прочее\n---\n")...), raw[len(header):]...)
	mustWrite(t, path, raw)
	if err := git("add", "."); err != nil {
		t.Fatal(err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || !hasHeaderFindingLine(warnings, path, "rule has empty цель") {
		t.Fatalf("disk warnings = %v, err = %v", warnings, err)
	}
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := git("add", rel); err != nil {
		t.Fatal(err)
	}
	warnings, err = checkInWithWarnings(t, repo, codex)
	if err != nil || !hasHeaderFindingLine(warnings, path, "rule has empty цель") {
		t.Fatalf("staged warnings = %v, err = %v", warnings, err)
	}
}
