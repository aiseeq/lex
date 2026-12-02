package lex

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
}

func TestBasisPathWarnings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	tests := []struct {
		name  string
		basis string
		setup func(t *testing.T, codex string)
		want  bool
		ref   string
	}{
		{name: "missing absolute path", basis: filepath.Join(home, "absent.md"), want: true},
		{name: "missing absolute path without extension", basis: filepath.Join(home, "absent"), want: true},
		{name: "missing home path", basis: "~/absent.md", want: true},
		{name: "missing directory", basis: filepath.Join(home, "missing-dir"), want: true},
		{name: "line past end", basis: "~/short.md:3", setup: func(t *testing.T, _ string) { mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\n")) }, want: true},
		{name: "range past end", basis: "~/short.md:2–4", setup: func(t *testing.T, _ string) {
			mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\nthree\n"))
		}, want: true},
		{name: "missing relative path", basis: "records-drafts/r.md", want: true},
		{name: "existing absolute path", basis: filepath.Join(home, "valid.md"), setup: func(t *testing.T, _ string) { mustWrite(t, filepath.Join(home, "valid.md"), []byte("one\n")) }},
		{name: "existing absolute directory", basis: filepath.Join(home, "project"), setup: func(t *testing.T, _ string) { mustMkdir(t, filepath.Join(home, "project")) }},
		{name: "directory with line is invalid", basis: "~/project:1", setup: func(t *testing.T, _ string) { mustMkdir(t, filepath.Join(home, "project")) }, want: true},
		{name: "existing non regular path", basis: filepath.Join(home, "special.pipe"), setup: func(t *testing.T, _ string) {
			if err := syscall.Mkfifo(filepath.Join(home, "special.pipe"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "valid line", basis: "records-drafts/r.md:2", setup: func(t *testing.T, codex string) {
			if err := os.MkdirAll(filepath.Join(codex, "records-drafts"), 0755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(codex, "records-drafts", "r.md"), []byte("one\ntwo\n"))
		}},
		{name: "valid dash range", basis: "~/short.md:2-3", setup: func(t *testing.T, _ string) {
			mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\nthree\n"))
		}},
		{name: "valid en dash range", basis: "~/short.md:2–3", setup: func(t *testing.T, _ string) {
			mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\nthree\n"))
		}},
		{name: "ellipsis suffix", basis: "~/short.md:2…", ref: "~/short.md:2", setup: func(t *testing.T, _ string) { mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\n")) }},
		{name: "quote suffix", basis: "~/short.md:2\"", ref: "~/short.md:2", setup: func(t *testing.T, _ string) { mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\n")) }},
		{name: "backtick after line suffix", basis: "~/short.md:2`", ref: "~/short.md:2", setup: func(t *testing.T, _ string) { mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\n")) }},
		{name: "period after backtick suffix", basis: "~/short.md:2`.", ref: "~/short.md:2", setup: func(t *testing.T, _ string) { mustWrite(t, filepath.Join(home, "short.md"), []byte("one\ntwo\n")) }},
		{name: "existing skill relative path", basis: "dev-process/SKILL.md:2", setup: func(t *testing.T, _ string) {
			mustMkdir(t, filepath.Join(home, ".claude", "skills", "dev-process"))
			mustWrite(t, filepath.Join(home, ".claude", "skills", "dev-process", "SKILL.md"), []byte("one\ntwo\n"))
		}},
		{name: "existing path next to manifest output", basis: "docs/design.md", setup: func(t *testing.T, codex string) {
			mustMkdir(t, filepath.Join(filepath.Dir(codex), "docs"))
			mustWrite(t, filepath.Join(filepath.Dir(codex), "docs", "design.md"), []byte("design\n"))
		}},
		{name: "existing relative path from home", basis: "records-drafts/home.md", setup: func(t *testing.T, _ string) {
			if err := os.MkdirAll(filepath.Join(home, "records-drafts"), 0755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(home, "records-drafts", "home.md"), []byte("one\n"))
		}},
		{name: "existing dot directory path from home", basis: ".claude/settings.json", setup: func(t *testing.T, _ string) {
			if err := os.MkdirAll(filepath.Join(home, ".claude"), 0755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(home, ".claude", "settings.json"), []byte("{}\n"))
		}},
		{name: "text without path", basis: "tl abc123:42 и запись решения"},
		{name: "URL and slash command", basis: "https://example.invalid/artifact/id и /сократить"},
		{name: "time is not a home path", basis: "около ~19:10"},
		{name: "HTTP endpoints are not file paths", basis: "GET /2.0/user → 403; /profile/security не отвечал"},
		{name: "slash inside prose is not an absolute path", basis: "методов/подходов/инструментов"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			codex, _, frag := ruleBasisFixture(t, "Правило о хранении ящиков.\n", "основание: "+tc.basis, "снять_когда: после уборки")
			if tc.setup != nil {
				tc.setup(t, codex)
			}
			warnings, err := CheckWithWarnings(codex, CheckOptions{})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, warning := range warnings {
				ref := tc.ref
				if ref == "" {
					ref = tc.basis
				}
				if strings.Contains(warning, frag+basisPathWarning) && strings.Contains(warning, ref) {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("warning found = %v, want %v; warnings: %v", found, tc.want, warnings)
			}
			wantCount := "битых ссылок в основании: 0"
			if tc.want {
				wantCount = "битых ссылок в основании: 1"
			}
			if summary := RuleWarningSummary(warnings); !strings.Contains(summary, wantCount) {
				t.Errorf("summary %q does not contain %q", summary, wantCount)
			}
		})
	}
}
