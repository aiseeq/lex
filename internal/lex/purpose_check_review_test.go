package lex

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type purposeCheckFixture struct {
	repo, codex, out, manifest string
	m                          manifest
	staged                     bool
	git                        func(...string)
}

func newPurposeCheckFixture(t *testing.T, staged bool, input string, goals ...string) purposeCheckFixture {
	t.Helper()
	repo := t.TempDir()
	codex := filepath.Join(repo, "codex")
	out := filepath.Join(repo, "out.md")
	if err := importData(codex, out, "out.md", []byte(input), false); err != nil {
		t.Fatal(err)
	}
	mp := filepath.Join(codex, "manifest", "out.md.yaml")
	m, err := readManifest(mp)
	if err != nil {
		t.Fatal(err)
	}
	for i, goal := range goals {
		purposeFragment(t, codex, mp, m, i, goal)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	return purposeCheckFixture{repo: repo, codex: codex, out: out, manifest: mp, m: m, staged: staged, git: git}
}

func (f purposeCheckFixture) stageInitial(t *testing.T) {
	t.Helper()
	f.git("init", "-q")
	f.git("add", ".")
	f.git("commit", "-q", "-m", "initial")
}

func (f purposeCheckFixture) stage(t *testing.T, paths ...string) {
	t.Helper()
	args := append([]string{"add", "--"}, paths...)
	f.git(args...)
}

func (f purposeCheckFixture) check(t *testing.T) ([]string, error) {
	t.Helper()
	if !f.staged {
		return CheckWithWarnings(f.codex, CheckOptions{})
	}
	return checkInWithWarnings(t, f.repo, f.codex)
}

func (f purposeCheckFixture) writeOut(t *testing.T, data []byte) {
	t.Helper()
	mustWrite(t, f.out, data)
	if f.staged {
		f.stage(t, f.out)
	}
}

func (f purposeCheckFixture) disable(t *testing.T) {
	t.Helper()
	purposeSet(t, f.codex, false)
	if f.staged {
		f.stage(t, filepath.Join(f.codex, "purpose.json"))
	}
}

func (f purposeCheckFixture) buildPrinted(t *testing.T) {
	t.Helper()
	purposeSet(t, f.codex, true)
	if err := Build(f.codex, false); err != nil {
		t.Fatal(err)
	}
	if f.staged {
		f.stageInitial(t)
	}
	f.disable(t)
}

func TestCheckPurposeDisabledWarningsRequireExactPrintedBuild(t *testing.T) {
	mutations := []struct {
		name      string
		input     string
		goals     []string
		header    bool
		wantError string
		edit      func([]byte) []byte
	}{
		{name: "purpose text above generated header", input: "- item\n", goals: []string{"review goal"}, header: true, wantError: "text above lex header", edit: func(b []byte) []byte { return append([]byte(purposeMarker+"review goal\n"), b...) }},
		{name: "purpose text in code block", input: "```text\nexample\n```\n", goals: []string{"review goal"}, wantError: "built output differs", edit: func(b []byte) []byte {
			return bytes.Replace(b, []byte("```\n"), []byte(purposeMarker+"review goal\n```\n"), 1)
		}},
		{name: "swapped purpose lines", input: "- alpha\n- beta\n", goals: []string{"first goal", "second goal"}, wantError: "built output differs", edit: func(b []byte) []byte {
			return bytes.Replace(b, []byte(purposeMarker+"first goal\n"), []byte("@@FIRST@@"), 1)
		}},
		{name: "duplicated purpose line", input: "- alpha\n", goals: []string{"review goal"}, wantError: "built output differs", edit: func(b []byte) []byte { return append(b, []byte(purposeMarker+"review goal\n")...) }},
	}
	for _, mode := range []string{"check", "staged"} {
		for _, tc := range mutations {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				f := newPurposeCheckFixture(t, mode == "staged", tc.input, tc.goals...)
				if tc.header {
					raw, err := os.ReadFile(f.manifest)
					if err != nil {
						t.Fatal(err)
					}
					mustWrite(t, f.manifest, bytes.Replace(raw, []byte("header: false\n"), []byte("header: true\n"), 1))
					f.m.header = true
				}
				f.buildPrinted(t)
				built, err := os.ReadFile(f.out)
				if err != nil {
					t.Fatal(err)
				}
				changed := tc.edit(built)
				if tc.name == "swapped purpose lines" {
					changed = bytes.Replace(changed, []byte(purposeMarker+"second goal\n"), []byte(purposeMarker+"first goal\n"), 1)
					changed = bytes.Replace(changed, []byte("@@FIRST@@"), []byte(purposeMarker+"second goal\n"), 1)
				}
				f.writeOut(t, changed)
				warnings, err := f.check(t)
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || countWarningsContaining(warnings, "purpose line remains after disabling printing") != 0 {
					t.Fatalf("manual purpose change must remain an error: warnings=%v err=%v", warnings, err)
				}
			})
		}
	}
}

func TestCheckPurposeDisabledAcceptsExactPrintedBuildAndAttributesDuplicateGoals(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode, func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- alpha\n- beta\n", "shared goal", "shared goal")
			f.buildPrinted(t)
			warnings, err := f.check(t)
			if err != nil || countWarningsContaining(warnings, "purpose line remains after disabling printing; run lex build") != 2 || !strings.Contains(strings.Join(warnings, "\n"), f.m.parts[0]+":") || !strings.Contains(strings.Join(warnings, "\n"), f.m.parts[1]+":") {
				t.Fatalf("exact prior build should warn for both owners: warnings=%v err=%v", warnings, err)
			}
		})
	}
}

func TestCheckPurposeManifestOffAcceptsExactPrintedBuild(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode, func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item\n", "manifest goal")
			purposeSet(t, f.codex, true)
			if err := Build(f.codex, false); err != nil {
				t.Fatal(err)
			}
			if f.staged {
				f.stageInitial(t)
			}
			raw, err := os.ReadFile(f.manifest)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, f.manifest, bytes.Replace(raw, []byte("parts:\n"), []byte("purpose: false\nparts:\n"), 1))
			if f.staged {
				f.stage(t, f.manifest)
			}
			warnings, err := f.check(t)
			if err != nil || countWarningsContaining(warnings, "purpose line remains after disabling printing; run lex build") != 1 {
				t.Fatalf("manifest purpose:false should recognize the prior printed build: warnings=%v err=%v", warnings, err)
			}
		})
	}
}

func TestCheckPurposeDisabledAcceptsPrintedBuildWithAlternateHeaderForm(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode, func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item\n", "header goal")
			raw, err := os.ReadFile(f.manifest)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, f.manifest, bytes.Replace(raw, []byte("header: false\n"), []byte("header: true\n"), 1))
			f.m.header = true
			f.buildPrinted(t)
			actual, err := os.ReadFile(f.out)
			if err != nil {
				t.Fatal(err)
			}
			forms := headerLineForms(f.manifest)
			if len(forms) < 2 {
				t.Fatal("expected multiple accepted generated header forms")
			}
			actual = bytes.Replace(actual, forms[0], forms[1], 1)
			f.writeOut(t, actual)
			warnings, err := f.check(t)
			if err != nil || countWarningsContaining(warnings, "purpose line remains after disabling printing; run lex build") != 1 {
				t.Fatalf("alternate generated header should match: warnings=%v err=%v", warnings, err)
			}
		})
	}
}

func TestCheckPurposeHypotheticalPrintedBuildFailureDoesNotMaskOutputMismatch(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode, func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item\n", "failure goal")
			purposeSet(t, f.codex, false)
			frag := filepath.Join(f.codex, "frag", filepath.FromSlash(f.m.parts[0])+".md")
			raw, err := os.ReadFile(frag)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, frag, append(raw, []byte(purposeMarker+"literal body line\n")...))
			if err := Build(f.codex, false); err != nil {
				t.Fatal(err)
			}
			if f.staged {
				f.stageInitial(t)
			}
			actual, err := os.ReadFile(f.out)
			if err != nil {
				t.Fatal(err)
			}
			f.writeOut(t, bytes.Replace(actual, []byte("- item"), []byte("- edited item"), 1))
			warnings, err := f.check(t)
			if err == nil || !strings.Contains(err.Error(), "built output differs") || strings.Contains(err.Error(), "render printed purpose") || countWarningsContaining(warnings, "purpose line remains after disabling printing") != 0 {
				t.Fatalf("unbuildable hypothetical output must retain only the real mismatch: warnings=%v err=%v", warnings, err)
			}
		})
	}
}

func TestCheckPurposeRenderFailureRemainsAnErrorWhenPrintingIsEnabled(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode, func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item\n", "enabled goal")
			purposeSet(t, f.codex, true)
			if err := Build(f.codex, false); err != nil {
				t.Fatal(err)
			}
			if f.staged {
				f.stageInitial(t)
			}
			frag := filepath.Join(f.codex, "frag", filepath.FromSlash(f.m.parts[0])+".md")
			raw, err := os.ReadFile(frag)
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, frag, append(raw, []byte(purposeMarker+"literal body line\n")...))
			if f.staged {
				f.stage(t, frag)
			}
			warnings, err := f.check(t)
			if err == nil || !strings.Contains(err.Error(), "body contains a purpose line") || countWarningsContaining(warnings, "purpose line remains after disabling printing") != 0 {
				t.Fatalf("render failure with printing enabled must remain an error: warnings=%v err=%v", warnings, err)
			}
		})
	}
}

func TestCheckPurposeDisabledLiteralBodyAndNoFinalLF(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode+"/literal", func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item\n"+purposeMarker+"literal goal\n", "literal goal")
			purposeSet(t, f.codex, false)
			if err := Build(f.codex, false); err != nil {
				t.Fatal(err)
			}
			if f.staged {
				f.stageInitial(t)
			}
			warnings, err := f.check(t)
			if err != nil || countWarningsContaining(warnings, "purpose line remains after disabling printing") != 0 {
				t.Fatalf("literal source line is ordinary output: warnings=%v err=%v", warnings, err)
			}
		})
		t.Run(mode+"/no-final-LF", func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item", "review goal")
			f.buildPrinted(t)
			warnings, err := f.check(t)
			if err != nil || countWarningsContaining(warnings, "purpose line remains after disabling printing; run lex build") != 1 {
				t.Fatalf("historical generated output should warn and pass: warnings=%v err=%v", warnings, err)
			}
		})
	}
}

func TestCheckPurposeMismatchDiagnosticsUseRawOutput(t *testing.T) {
	for _, mode := range []string{"check", "staged"} {
		t.Run(mode, func(t *testing.T) {
			f := newPurposeCheckFixture(t, mode == "staged", "- item\n", "review goal")
			purposeSet(t, f.codex, false)
			if err := Build(f.codex, false); err != nil {
				t.Fatal(err)
			}
			if f.staged {
				f.stageInitial(t)
			}
			raw, err := os.ReadFile(filepath.Join(f.codex, "frag", filepath.FromSlash(f.m.parts[0])+".md"))
			if err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(f.codex, "frag", filepath.FromSlash(f.m.parts[0])+".md"), bytes.Replace(raw, []byte("- item"), []byte("- changed item"), 1))
			if f.staged {
				f.stage(t, filepath.Join(f.codex, "frag", filepath.FromSlash(f.m.parts[0])+".md"))
			}
			warnings, err := f.check(t)
			if err == nil || !strings.Contains(err.Error(), "run `lex build --codex") || strings.Contains(err.Error(), "absorb --force") || countWarningsContaining(warnings, "purpose line remains after disabling printing") != 0 {
				t.Fatalf("diagnostics should use original output bytes: warnings=%v err=%v", warnings, err)
			}
		})
	}
}
