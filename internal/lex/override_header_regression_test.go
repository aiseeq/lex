package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOverrideIndentedDraftKeepsWholeHeader(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(map[bool]string{false: "confirm", true: "refresh"}[refresh], func(t *testing.T) {
			codex, rules, _, target, amendment := overrideFixture(t)
			addOverride(t, codex, amendment, target, true)
			path := overridePath(codex, amendment)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			raw = bytes.Replace(raw, []byte("основание: источник\n"), []byte("основание: ---\n"), 1)
			raw = bytes.Replace(raw, []byte("---\n- Поправка"), []byte("  draft: true\n---\n- Поправка"), 1)
			mustWrite(t, path, raw)
			if err := ConfirmOverrides(codex, amendment); err != nil {
				t.Fatal(err)
			}
			if refresh {
				refreshOverride(t, codex, rules, "rules.md", "- Новое правило\n- Правило первое\n- Правило второе\n")
				target = "rules.md/fragment-2"
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			targetRaw, err := os.ReadFile(overridePath(codex, target))
			if err != nil {
				t.Fatal(err)
			}
			body, err := fragmentBody(targetRaw)
			if err != nil {
				t.Fatal(err)
			}
			want := "---\nid: " + amendment + "\nцель: причина\nоснование: ---\nснять_когда: условие\nпереопределяет: " + target + "\nпереопределяет_sha256: " + sha(body) + "\n  draft: true\n---\n"
			if string(rawFragmentHeader(got)) != want {
				t.Fatalf("header = %q, want %q", rawFragmentHeader(got), want)
			}
			if _, err := fragmentBody(got); err != nil {
				t.Fatalf("written fragment: %v", err)
			}
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil || !hasHeaderFindingLine(warnings, path, "draft: true") {
				t.Fatalf("check warnings = %v, err = %v", warnings, err)
			}
		})
	}
}

func TestTruncatedHeaderDoesNotInventOverrideLink(t *testing.T) {
	codex, _, _, target, amendment := overrideFixture(t)
	path := overridePath(codex, amendment)
	raw := "---\nid: " + amendment + "\nцель: причина\nоснование: источник\nснять_когда: условие\nобычный текст\nпереопределяет: " + target + "\n"
	mustWrite(t, path, []byte(raw))
	entries, err := CountOverrides(codex)
	if err != nil || len(entries) != 0 {
		t.Fatalf("override count = %v, err = %v", entries, err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err == nil || strings.Contains(strings.Join(warnings, "\n"), "переопределяет "+target) {
		t.Fatalf("warnings = %v, err = %v", warnings, err)
	}
}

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

func TestIndentedDraftWritersPreserveLinksAndQuote(t *testing.T) {
	for _, command := range []string{"override-confirm", "code-confirm", "absorb"} {
		t.Run(command, func(t *testing.T) {
			codex, _, output, target, amendment := overrideFixture(t)
			path := overridePath(codex, amendment)
			card := filepath.Join(filepath.Dir(codex), "card.md")
			mustWrite(t, card, []byte("Механизм.\n"))
			addOverride(t, codex, amendment, target, true)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			quote := "(пользователь 03.02: «Пример правила»)"
			raw = bytes.Replace(raw, []byte("основание: источник\n"), []byte("основание: ---\n"), 1)
			raw = bytes.Replace(raw, []byte("переопределяет: "+target+"\n"), []byte("код: "+card+"\nпереопределяет: "+target+"\n"), 1)
			raw = bytes.Replace(raw, []byte("---\n- Поправка первая\n"), []byte("  draft: true\n---\n- Поправка первая "+quote+"\n"), 1)
			mustWrite(t, path, raw)
			if err := Build(codex, false); err != nil {
				t.Fatal(err)
			}
			switch command {
			case "override-confirm":
				err = ConfirmOverrides(codex, amendment)
			case "code-confirm":
				err = ConfirmCodeLinks(codex, amendment)
			case "absorb":
				built, readErr := os.ReadFile(output)
				if readErr != nil {
					t.Fatal(readErr)
				}
				mustWrite(t, output, bytes.Replace(built, []byte("Поправка первая"), []byte("Поправка уточнена"), 1))
				err = Absorb(codex, output, AbsorbOptions{})
			}
			if err != nil {
				t.Fatalf("%s: %v", command, err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body, err := fragmentBody(got)
			if err != nil {
				t.Fatalf("fragment = %s, err = %v", got, err)
			}
			header := rawFragmentHeader(got)
			if !bytes.Contains(header, []byte("основание: ---\n")) || !bytes.Contains(header, []byte("код: "+card+"\n")) || !bytes.Contains(header, []byte("переопределяет: "+target+"\n")) || bytes.Count(body, []byte(quote)) != 1 {
				t.Fatalf("fragment lost a field or quote: %s", got)
			}
			if command == "absorb" && !bytes.Contains(body, []byte("Поправка уточнена")) {
				t.Fatalf("absorb did not move edit: %s", got)
			}
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			wantDraft := command != "absorb"
			wantDraftCount := 0
			if wantDraft {
				wantDraftCount = 1
			}
			if count := bytes.Count(header, []byte("draft: true\n")); count != wantDraftCount {
				t.Fatalf("draft count = %d, want %d: %s", count, wantDraftCount, got)
			}
			if fragmentIsDraft(got) != wantDraft || bytes.HasSuffix(header, []byte("draft: true\n---\n")) != wantDraft {
				t.Fatalf("draft = %v, want %v: %s", fragmentIsDraft(got), wantDraft, got)
			}
			if err != nil || hasHeaderFindingLine(warnings, path, "draft: true") != wantDraft {
				t.Fatalf("check warnings = %v, err = %v", warnings, err)
			}
		})
	}
}

func TestRefreshRefusesAffectedTruncatedOverrideBeforeWriting(t *testing.T) {
	codex, rules, _, target, amendment := overrideFixture(t)
	path := overridePath(codex, amendment)
	broken := "---\nid: " + amendment + "\nцель: причина\nоснование: источник\nснять_когда: условие\nпереопределяет: " + target + "\nвид: ---\n"
	mustWrite(t, path, []byte(broken))
	source := "- Новое правило\n- Правило первое\n- Правило второе\n"
	mustWrite(t, rules, []byte(source))
	before := writerFileHashes(t, filepath.Dir(codex))
	err := importData(codex, rules, "rules.md", []byte(source), true)
	if err == nil || !strings.Contains(err.Error(), path+": invalid fragment header:") {
		t.Fatalf("refresh error = %v", err)
	}
	if after := writerFileHashes(t, filepath.Dir(codex)); !reflect.DeepEqual(before, after) {
		t.Fatalf("refresh changed files: before %v, after %v", before, after)
	}
}
