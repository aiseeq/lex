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

func TestBasisPathSpecialCases(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	codex := filepath.Join(home, "project", "codex")
	if err := os.MkdirAll(codex, 0755); err != nil {
		t.Fatal(err)
	}
	archiveFile := filepath.Join(home, "project", "docs", "tasks-archive", "old.md")
	mustMkdir(t, filepath.Dir(archiveFile))
	mustWrite(t, archiveFile, []byte("one\ntwo\n"))

	tests := []struct {
		name  string
		basis string
		setup func(t *testing.T)
		want  int
	}{
		{name: "quoted prose path is ignored", basis: `«См. ~/missing.md в описании»`, want: 0},
		{name: "quoted path alone is checked", basis: `«~/missing.md»`, want: 1},
		{name: "backticked path alone is checked", basis: "«`~/missing.md`»", want: 1},
		{name: "nested quoted prose path is ignored", basis: `«внешняя «внутренняя ~/missing.md» цитата»`, want: 0},
		{name: "straight quoted prose path is ignored", basis: `"смотри ~/missing.md здесь"`, want: 0},
		{name: "straight quoted path alone is checked", basis: `"~/missing.md"`, want: 1},
		{name: "guillemet quote ending path is ignored", basis: `«См. ~/missing.md»`, want: 0},
		{name: "straight quote ending path is ignored", basis: `"смотри ~/missing.md".`, want: 0},
		{name: "backtick path at guillemet end is ignored", basis: "«См. `~/missing.md`»", want: 0},
		{name: "absolute path at quote end is ignored", basis: `«смотри /opt/a/missing.md»: дальше`, want: 0},
		{name: "anchor suffix does not count as other word", basis: `«docs/a.md#anchor»`, want: 1},
		{name: "line suffix does not count as other word", basis: `«docs/a.md:L12»`, want: 1},
		{name: "test suffix does not count as other word", basis: `«docs/a.md::TestX»`, want: 1},
		{name: "parenthesized path segment does not count as word", basis: `«~/a(b).md»`, want: 1},
		{name: "two path segments are not quoted prose", basis: `«docs/a.md docs/b.md»`, want: 2},
		{name: "two home paths are not quoted prose", basis: `"~/a.md ~/b.md"`, want: 2},
		{name: "path next to quote is checked", basis: `«описание» ~/missing.md`, want: 1},
		{name: "path before quote is checked", basis: `~/missing.md («описание»)`, want: 1},
		{name: "unclosed quote does not suppress path", basis: `«описание ~/missing.md`, want: 1},
		{name: "invalid straight quote does not suppress rest", basis: `код" описание ~/missing.md`, want: 1},
		{name: "inch quote does not suppress later path", basis: `длина 5" затем ~/missing.md`, want: 1},
		{name: "quoted path does not mark path seen", basis: `«цитата ~/missing.md» ~/missing.md`, want: 1},
		{name: "annotation does not mark path seen", basis: `~/missing.md (файл удалён, найдено 02.12) ~/missing.md`, want: 1},
		{name: "deleted dated path is ignored", basis: `~/missing.md (файл удалён, найдено 03.12)`, want: 0},
		{name: "deleted dated year path is ignored", basis: `~/missing.md" (файл удалён, найдено 03.12.2026: по архиву)`, want: 0},
		{name: "deleted guillemet path is ignored", basis: `~/missing.md» (файл удалён, найдено 03.12)`, want: 0},
		{name: "previous path is ignored", basis: "~/missing.md` (прежний путь)", want: 0},
		{name: "previous path with other text is warned", basis: "~/missing.md (прежний путь из записи)", want: 1},
		{name: "previous path naming the old path is warned", basis: "~/missing.md (прежний путь `~/project/docs/tasks/old.md`)", want: 1},
		{name: "deleted path without date is warned", basis: `~/missing.md (файл удалён)`, want: 1},
		{name: "deleted path annotation must be adjacent", basis: `~/missing.md пояснение (файл удалён, найдено 03.12)`, want: 1},
		{name: "deleted path annotation must close", basis: `~/missing.md (файл удалён, найдено 03.12`, want: 1},
		{name: "deleted path year must be complete", basis: `~/missing.md (файл удалён, найдено 03.12.202)`, want: 1},
		{name: "deleted marker needs its own closing parenthesis", basis: `~/missing.md (файл удалён, найдено 02.12 и потом текст (другая скобка) дальше`, want: 1},
		{name: "previous marker needs its own closing parenthesis", basis: `~/missing.md (прежний путь и (x) дальше`, want: 1},
		{name: "nested parentheses inside marker are balanced", basis: `~/missing.md (файл удалён, найдено 02.12 и (дополнение))`, want: 0},
		{name: "previous marker requires word boundary", basis: `~/missing.md (прежний путьевой лист)`, want: 1},
		{name: "invalid deleted date day", basis: `~/missing.md (файл удалён, найдено 99.12)`, want: 1},
		{name: "invalid deleted date day and month", basis: `~/missing.md (файл удалён, найдено 99.99)`, want: 1},
		{name: "invalid deleted date month", basis: `~/missing.md (файл удалён, найдено 02.99)`, want: 1},
		{name: "deleted year suffix digit is invalid", basis: `~/missing.md (файл удалён, найдено 02.12.20261)`, want: 1},
		{name: "deleted date extra digit is invalid", basis: `~/missing.md (файл удалён, найдено 02.123)`, want: 1},
		{name: "deleted date letter suffix is invalid", basis: `~/missing.md (файл удалён, найдено 02.12abc)`, want: 1},
		{name: "period before annotation is allowed", basis: `~/missing.md. (файл удалён, найдено 02.12)`, want: 0},
		{name: "colon before annotation is allowed", basis: `~/missing.md: (файл удалён, найдено 02.12)`, want: 0},
		{name: "comma before annotation is allowed", basis: `~/missing.md, (файл удалён, найдено 02.12)`, want: 0},
		{name: "semicolon before annotation is allowed", basis: `~/missing.md; (файл удалён, найдено 02.12)`, want: 0},
		{name: "curly quote before annotation is allowed", basis: `~/missing.md“ (файл удалён, найдено 02.12)`, want: 0},
		{name: "curly close quote before annotation is allowed", basis: `~/missing.md” (файл удалён, найдено 02.12)`, want: 0},
		{name: "one space before annotation is allowed", basis: `~/missing.md (файл удалён, найдено 02.12)`, want: 0},
		{name: "unmatched quote before opening parenthesis does not hide path", basis: `"незакрытая ~/missing.md "(скобка)`, want: 1},
		{name: "quotes with spaces inside do not hide later path", basis: `5 " слово ~/missing.md 7 " слово`, want: 1},
		{name: "archive relative path and line", basis: `docs/tasks/old.md:2`, want: 0},
		{name: "archive home path and line", basis: `~/project/docs/tasks/old.md:2`, want: 0},
		{name: "archive absolute path and line", basis: filepath.Join(home, "project", "docs", "tasks", "old.md") + ":2", want: 0},
		{name: "archive line past the end is warned", basis: `docs/tasks/old.md:3`, want: 1},
		{name: "archive inside tasks", basis: `docs/tasks/inner.md:1`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "project", "docs", "tasks", "archive"))
			mustWrite(t, filepath.Join(home, "project", "docs", "tasks", "archive", "inner.md"), []byte("one\n"))
		}, want: 0},
		{name: "archive inside tasks with line past the end is warned", basis: `docs/tasks/inner.md:2`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "project", "docs", "tasks", "archive"))
			mustWrite(t, filepath.Join(home, "project", "docs", "tasks", "archive", "inner.md"), []byte("one\n"))
		}, want: 1},
		{name: "folder other than docs has no archive", basis: `~/other/mydocs/tasks/old.md`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "other", "mydocs", "tasks-archive"))
			mustWrite(t, filepath.Join(home, "other", "mydocs", "tasks-archive", "old.md"), []byte("one\n"))
		}, want: 1},
		{name: "folder other than tasks has no archive", basis: `~/other/docs/notes/old.md`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "other", "docs", "tasks-archive"))
			mustWrite(t, filepath.Join(home, "other", "docs", "tasks-archive", "old.md"), []byte("one\n"))
		}, want: 1},
		{name: "straight quote before a letter does not close", basis: `"~/missing.md слово"дальше`, want: 1},
		{name: "archive missing remains warned", basis: `docs/tasks/absent.md`, want: 1},
		{name: "existing short task is not replaced by archive", basis: `docs/tasks/both.md:2`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "project", "docs", "tasks"))
			mustWrite(t, filepath.Join(home, "project", "docs", "tasks", "both.md"), []byte("one\n"))
			mustWrite(t, filepath.Join(home, "project", "docs", "tasks-archive", "both.md"), []byte("one\ntwo\nthree\n"))
		}, want: 1},
		{name: "tasks directory itself is not archived", basis: `~/r/docs/tasks`, want: 1},
		{name: "tasks trailing slash is not archived", basis: `~/r/docs/tasks/`, want: 1},
		{name: "nested task path is not archived", basis: `docs/tasks/sub/deep.md`, want: 1},
		{name: "archive directory is not a file", basis: `docs/tasks/folder.md`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "project", "docs", "tasks-archive", "folder.md"))
		}, want: 1},
		{name: "last tasks pair is replaced", basis: `~/r/docs/tasks/outer/docs/tasks/old.md`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "r", "docs", "tasks", "outer", "docs", "tasks-archive"))
			mustWrite(t, filepath.Join(home, "r", "docs", "tasks", "outer", "docs", "tasks-archive", "old.md"), []byte("old\n"))
		}, want: 0},
		{name: "archive root file does not produce lookup error", basis: `~/r/docs/tasks/old.md`, setup: func(t *testing.T) {
			mustMkdir(t, filepath.Join(home, "r", "docs"))
			mustWrite(t, filepath.Join(home, "r", "docs", "tasks-archive"), []byte("not a directory\n"))
		}, want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup(t)
			}
			warnings, err := basisPathWarnings(codex, "fragment", []string{tc.basis}, purposeConfig{}, filepath.Join(home, "project"))
			if err != nil {
				t.Fatal(err)
			}
			if len(warnings) != tc.want {
				t.Fatalf("warnings = %v, want %d", warnings, tc.want)
			}
		})
	}
}
