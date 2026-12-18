package lex

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ticketFixture(t *testing.T, input string) (string, string, manifest) {
	t.Helper()
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	out := filepath.Join(root, "rules.md")
	if err := importData(codex, out, "rules.md", []byte(input), false); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	return codex, out, mustReadManifest(t, manifestOf(t, codex, "rules.md"))
}
func ticketHeader(t *testing.T, codex, id, field, value string) string {
	t.Helper()
	path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if field == "draft" {
		raw = bytes.Replace(raw, []byte("\n---\n"), []byte("\n"+value+"\n---\n"), 1)
	} else {
		raw = bytes.Replace(raw, []byte(field+": \n"), []byte(field+": "+value+"\n"), 1)
	}
	mustWrite(t, path, raw)
	return path
}
func TestAbsorbHeaderLossTicketMerge(t *testing.T) {
	codex, out, m := ticketFixture(t, "- first\n- second\n- third\n")
	ticketHeader(t, codex, m.parts[0], "цель", "Preserve first")
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- second\n- first edited\n- third edited\n"))
	before := writerFileHashes(t, codex)
	err := Absorb(codex, out, AbsorbOptions{})
	if !errors.Is(err, errAbsorbHeaderLoss) {
		t.Fatalf("merge refusal = %v", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refusal changed codex")
	}
}
func TestAbsorbHeaderLossTicketDraftMove(t *testing.T) {
	codex, out, m := ticketFixture(t, "- first\n- second\n- third\n")
	path := ticketHeader(t, codex, m.parts[0], "draft", "draft: true")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- first\n- third\n- second\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("unchanged draft changed: %q", after)
	}
}
func TestAbsorbHeaderLossTicketIndentedDraft(t *testing.T) {
	codex, out, m := ticketFixture(t, "original\n")
	path := ticketHeader(t, codex, m.parts[0], "draft", "  draft: true")
	mustWrite(t, out, []byte("edited\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fragmentIsDraft(raw) {
		t.Fatalf("draft remains: %q", raw)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("check: %v %v", warnings, err)
	}
}
func TestAbsorbMultipleUnitsInFilledFragmentCanChangeSeparators(t *testing.T) {
	codex, out, m := ticketFixture(t, "- Read.\n")
	path := ticketHeader(t, codex, m.parts[0], "основание", "книга")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("- Read.\n"), []byte("- Read.\n\n- Б.\n- В.\n"), 1)
	mustWrite(t, path, raw)
	m.fragmentHashes[m.parts[0]] = sha(raw)
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Read.\n- Б.\n- В.\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatalf("absorb same-owner separator edit = %v", err)
	}
}

func TestAbsorbHeaderLossTicketPermutation(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "shared"}[shared], func(t *testing.T) {
			codex, out, m := ticketFixture(t, "- Читай.\n\n- Пиши.")
			ticketHeader(t, codex, m.parts[0], "основание", "книга")
			ticketHeader(t, codex, m.parts[1], "основание", "ручка")
			if err := Build(codex, false); err != nil {
				t.Fatal(err)
			}
			if shared {
				copyOut := filepath.Join(filepath.Dir(out), "copy.md")
				mustWrite(t, copyOut, []byte("- Читай.\n\n"))
				if err := importData(codex, copyOut, "copy.md", []byte("- Читай.\n\n"), false); err != nil {
					t.Fatal(err)
				}
				mp := manifestOf(t, codex, "copy.md")
				cm := mustReadManifest(t, mp)
				cm.parts[0] = m.parts[0]
				if err := writeManifest(mp, cm, cm.links); err != nil {
					t.Fatal(err)
				}
			}
			p := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[1])+".md")
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, p, []byte(strings.Replace(string(raw), "основание: ручка", "основание: карандаш", 1)))
			mustWrite(t, out, []byte("- Пиши.\n\n- Читай."))
			before := writerFileHashes(t, codex)
			err = Absorb(codex, out, AbsorbOptions{Shared: shared})
			if !errors.Is(err, errAbsorbPermutation) || !strings.HasSuffix(err.Error(), "absorb refused: full permutation") {
				t.Fatalf("permutation refusal = %v", err)
			}
			if !mapsEqual(before, writerFileHashes(t, codex)) {
				t.Fatal("refusal changed codex")
			}
		})
	}
}
