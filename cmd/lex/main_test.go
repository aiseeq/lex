package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/aiseeq/lex/internal/lex"
)

func runWriteAliasCommand(args []string) error {
	binary := os.Getenv("LEX_TEST_BINARY")
	if binary == "" {
		return run(args)
	}
	cmd := exec.Command(binary, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(string(output)), err)
	}
	return nil
}

func captureRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdout")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = f
	err = run(args)
	os.Stdout = old
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(data), err
}

func dispatchCommandNames(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "dispatch" {
			return true
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			clause, ok := node.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expression := range clause.List {
				if literal, ok := expression.(*ast.BasicLit); ok {
					name := strings.Trim(literal.Value, "\"")
					if name != "" {
						names = append(names, name)
					}
				}
			}
			return true
		})
		return false
	})
	return names
}

func TestGuideCommandTableMatchesDispatch(t *testing.T) {
	dispatch := make(map[string]bool)
	for _, name := range dispatchCommandNames(t) {
		dispatch[name] = true
	}
	table := make(map[string]bool)
	for _, command := range commandHelpTable {
		if table[command.name] {
			t.Errorf("command %q appears more than once in the help table", command.name)
		}
		table[command.name] = true
	}
	for name := range dispatch {
		if !table[name] {
			t.Errorf("dispatch command %q has no help table row", name)
		}
	}
	for name := range table {
		if !dispatch[name] {
			t.Errorf("help table command %q has no dispatch case", name)
		}
	}
}

func TestCommandHelpFlags(t *testing.T) {
	for _, command := range commandHelpTable {
		for _, flag := range []string{"-h", "--help"} {
			t.Run(command.name+"/"+flag, func(t *testing.T) {
				got, err := captureRun(t, command.name, flag)
				if err != nil {
					t.Fatalf("help returned %v", err)
				}
				want := "usage: lex " + command.name + " " + command.flags + "\n" + command.description + "\n"
				if got != want {
					t.Errorf("help = %q, want %q", got, want)
				}
			})
		}
	}

	cases := [][]string{
		{"status", "--codex", "missing", "-h"},
		{"status", "-h", "--codex", "missing"},
		{"build", "--check", "--help"},
		{"import", "--codex", "missing", "missing.md", "--help"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, "/"), func(t *testing.T) {
			help, known := findCommand(args[0])
			if !known {
				t.Fatalf("unknown command %q", args[0])
			}
			got, err := captureRun(t, args...)
			if err != nil {
				t.Fatalf("help returned %v", err)
			}
			want := "usage: lex " + help.name + " " + help.flags + "\n" + help.description + "\n"
			if got != want {
				t.Errorf("help = %q, want %q", got, want)
			}
		})
	}
}

func TestStatusLineForms(t *testing.T) {
	plain := lex.StatusEntry{Manifest: "m.yaml", Output: "out.md", Command: "lex absorb --codex c out.md"}
	if got := statusLine(&plain); got != "m.yaml: out.md; run lex absorb --codex c out.md" {
		t.Errorf("plain line = %q", got)
	}
	both := plain
	both.KeepFragments = "lex build --force --codex c out.md"
	got := statusLine(&both)
	for _, want := range []string{
		"m.yaml: out.md; the file and its fragments both changed since the last build",
		"run lex absorb --codex c out.md to keep the file's text and drop the fragment text edits that are not in the file",
		"or lex build --force --codex c out.md to keep the fragments and drop the file's edits",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("conflict line %q lacks %q", got, want)
		}
	}
	problem := lex.StatusEntry{Manifest: "m.yaml", Output: "out.md", Problem: "frag/a.md: no such file"}
	if got := statusLine(&problem); got != "m.yaml: out.md; cannot build from the fragments: frag/a.md: no such file" {
		t.Errorf("fragment problem line = %q", got)
	}
	fileProblem := problem
	fileProblem.ProblemFile = true
	if got := statusLine(&fileProblem); got != "m.yaml: out.md; cannot read the file: frag/a.md: no such file" {
		t.Errorf("file problem line = %q", got)
	}
	refusal := lex.StatusEntry{Manifest: "m.yaml", Output: "out.md", Refusal: "text above lex header; move the text below the header"}
	if got := statusLine(&refusal); got != "m.yaml: out.md; text above lex header; move the text below the header" {
		t.Errorf("refusal line = %q", got)
	}
}

func TestStatusDescriptionAndError(t *testing.T) {
	buildFlags := ""
	for _, command := range commandHelpTable {
		if command.name == "build" {
			buildFlags = command.flags
		}
	}
	if !strings.Contains(buildFlags, "[FILE]") {
		t.Errorf("build help flags = %q, want optional [FILE]", buildFlags)
	}
	for _, text := range []string{
		"Если файл и фрагменты разошлись, status называет обе команды: lex absorb --force сохраняет текст файла и теряет правки текста фрагментов, которых нет в файле; lex build --force сохраняет фрагменты и теряет правки файла.",
		"Если absorb отказывает из-за правок фрагментов после сборки, запусти lex absorb --force --codex <кодекс> <файл>, чтобы сохранить файл, либо lex build --force --codex <кодекс> <файл>, чтобы сохранить фрагменты.",
		"lex status --codex <кодекс> показывает файл, который отличается от последней сборки или записанного источника.",
		"Если манифест содержит built_sha256, status сверяет с ним файл и текущую сборку; без built_sha256 сверяет файл с source_sha256, убирая шапку lex при header: true.",
		"Правку только во фрагментах status не показывает: её находит lex check.",
		"Код выхода: 0 — список пуст, 1 — в списке есть файлы или status не смог прочесть кодекс (тогда ошибка в stderr), 2 — ошибка вызова.",
		"Если собранного файла нет или у изменённого файла не читается фрагмент, status называет причину и продолжает список",
		"При header: false status предлагает lex import --refresh, если refresh перенесёт правку во фрагменты и пройдёт проверки; иначе — lex absorb",
		"Если изменился только файл, при header: true подходит lex absorb",
	} {
		if !strings.Contains(guideText, text) {
			t.Errorf("guide lacks status guidance %q", text)
		}
	}

	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "source.md")
	if err := os.WriteFile(output, []byte("source\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := captureRun(t, "status", "--codex", codex)
	if err == nil || err.Error() != "files differ from the codex" {
		t.Fatalf("status error = %v, want files differ from the codex", err)
	}
	_, err = captureRun(t, "status", "--codex", filepath.Join(root, "no-codex"))
	if err == nil || err.Error() == "files differ from the codex" || exitCode(err) != 1 {
		t.Fatalf("status of a missing codex: error %v, code %d; want its own error with code 1", err, exitCode(err))
	}
	_, err = captureRun(t, "status", "--codex", codex, "--check")
	if err == nil || exitCode(err) != 2 {
		t.Fatalf("status with --check: error %v, code %d; want usage error with code 2", err, exitCode(err))
	}
}

func TestStatusMissingOutputLineNamesPathOnce(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "source.md")
	if err := os.WriteFile(output, []byte("source\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(output); err != nil {
		t.Fatal(err)
	}
	got, err := captureRun(t, "status", "--codex", codex)
	if err == nil {
		t.Fatal("status of a missing output returned no error")
	}
	if !strings.Contains(got, "cannot read the file: ") || strings.Count(got, output) != 1 {
		t.Fatalf("status output %q: want the missing file %q named once", got, output)
	}
}

func TestLegacyStatusConflictLineDoesNotClaimBothChanged(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "document.md")
	source := "# Start\n\n- alpha old\n\n## Interlude\n\n- beta old\n"
	if err := os.WriteFile(output, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	manifests, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil || len(manifests) != 1 {
		t.Fatalf("manifests = %v, %v", manifests, err)
	}
	manifestData, err := os.ReadFile(manifests[0])
	if err != nil {
		t.Fatal(err)
	}
	var oldManifest []string
	for line := range strings.SplitSeq(string(manifestData), "\n") {
		if !strings.HasPrefix(line, "built_sha256: ") {
			oldManifest = append(oldManifest, line)
		}
	}
	if err := os.WriteFile(manifests[0], []byte(strings.Join(oldManifest, "\n")), 0644); err != nil {
		t.Fatal(err)
	}
	var editedFragment string
	err = filepath.Walk(filepath.Join(codex, "frag"), func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(data), "beta old") {
			editedFragment = path
			return os.WriteFile(path, bytes.Replace(data, []byte("beta old"), []byte("beta in fragment"), 1), 0644)
		}
		return nil
	})
	if err != nil || editedFragment == "" {
		t.Fatalf("edit beta fragment %q: %v", editedFragment, err)
	}
	built, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, bytes.Replace(built, []byte("alpha old"), []byte("alpha in file"), 1), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := captureRun(t, "status", "--codex", codex)
	if err == nil {
		t.Fatal("status returned no error for changed file")
	}
	for _, text := range []string{
		"fragments differ from the manifest",
		"lex absorb --force --codex",
		"lex build --force --codex",
	} {
		if !strings.Contains(got, text) {
			t.Errorf("status output %q lacks %q", got, text)
		}
	}
	if strings.Contains(got, "both changed since the last build") {
		t.Errorf("legacy status asserted changes since build: %q", got)
	}
}

func TestGuideHelpCommands(t *testing.T) {
	for _, alias := range []string{"-h", "--help", "help"} {
		got, err := captureRun(t, alias)
		if err != nil {
			t.Fatalf("%s returned %v", alias, err)
		}
		for _, command := range dispatchCommandNames(t) {
			if !strings.Contains(got, "  "+command+" ") {
				t.Errorf("%s lacks dispatch command %q", alias, command)
			}
		}
		if !strings.HasSuffix(got, "подробно: lex guide\n") {
			t.Errorf("%s lacks final guide hint: %q", alias, got)
		}
	}
}

func TestGuideHelpNoArgs(t *testing.T) {
	got, err := captureRun(t)
	if err == nil || exitCode(err) != 2 {
		t.Fatalf("no arguments error = %v, want exit code 2", err)
	}
	var stderr bytes.Buffer
	writeError(&stderr, err)
	if !strings.Contains(stderr.String(), "подробно: lex guide") || !strings.Contains(stderr.String(), "Команды:") {
		t.Fatalf("stderr lacks help: %q", stderr.String())
	}
	if got != "" {
		t.Fatalf("no-arguments help went to stdout: %q", got)
	}
	_, err = captureRun(t, "unknown-command")
	if err == nil || exitCode(err) != 2 {
		t.Fatalf("unknown command error = %v, want exit code 2", err)
	}
	stderr.Reset()
	writeError(&stderr, err)
	if !strings.Contains(stderr.String(), "подробно: lex guide") {
		t.Fatalf("unknown-command stderr lacks help: %q", stderr.String())
	}
}

func TestGuideSections(t *testing.T) {
	got, err := captureRun(t, "guide")
	if err != nil {
		t.Fatalf("guide returned %v", err)
	}
	for _, section := range []string{"## Кодекс", "## Правка собранного файла", "## Поля шапки фрагмента", "## Не твой файл", "## Коммит"} {
		if !strings.Contains(got, section) {
			t.Errorf("guide lacks section %q", section)
		}
	}
}

func TestGuideFlagsExist(t *testing.T) {
	flags := regexp.MustCompile(`--[a-z][a-z-]*`).FindAllString(helpText()+guideText, -1)
	if len(flags) == 0 {
		t.Fatal("help and guide contain no flags to validate")
	}
	seen := map[string]bool{}
	for _, flag := range flags {
		if seen[flag] {
			continue
		}
		seen[flag] = true
		if flag == "--version" {
			continue // A command of its own: TestVersionCommand runs it.
		}
		if flag == "--codex" {
			if _, err := parseArguments([]string{"build", flag, "codex"}); err != nil {
				t.Errorf("documented flag %s is rejected by argument parser: %v", flag, err)
			}
			continue
		}
		command := "build"
		args := []string{command, "--codex", "codex", flag}
		switch flag {
		case "--roles":
			args = []string{"check", "--codex", "codex", flag}
		case "--drop":
			args = []string{"code-debt", "--codex", "codex", flag, "target"}
		case "--decisions", "--outputs-under", "--tree", "--report":
			args = append(args, "path")
		}
		if _, err := parseArguments(args); err != nil {
			t.Errorf("documented flag %s is rejected by argument parser: %v", flag, err)
		}
	}
}

func TestRuleCodeDebtDrop(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "rule.md")
	if err := os.WriteFile(output, []byte("rule\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	debtPath := filepath.Join(codex, "code-link-debt.json")
	debt := `[{"fragment":"one","target":"target-a"},{"fragment":"two","target":"target-a"},{"fragment":"three","target":"target-b"}]`
	if err := os.WriteFile(debtPath, []byte(debt), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"code-debt", "--codex", codex, "--drop", "target-a"}); err != nil {
		t.Fatal(err)
	}
	entries, err := lex.CodeDebt(codex)
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0], "target-b") {
		t.Fatalf("remaining debt %v, error %v", entries, err)
	}
	if err := run([]string{"code-debt", "--codex", codex, "--drop", "target-a"}); err == nil || exitCode(err) == 0 {
		t.Fatalf("dropping unknown target succeeded: %v", err)
	}
}

func TestBuildSingleOutputIgnoresManualEditElsewhere(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	selected := filepath.Join(root, "project", "selected.md")
	other := filepath.Join(root, "project", "other.md")
	for path, body := range map[string]string{selected: "selected source\n", other: "other source\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		if err := lex.ImportWithOptions(codex, path, lex.ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("manual edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"build", "--codex", codex, selected}); err != nil {
		t.Fatalf("build selected output: %v", err)
	}
	if got, err := os.ReadFile(selected); err != nil || string(got) != "selected source\n" {
		t.Fatalf("selected output = %q, %v", got, err)
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "manual edit\n" {
		t.Fatalf("other output changed: %q, %v", got, err)
	}
}

func TestBuildForceRequiresFileAndPreservesOutputs(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "project", "output.md")
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("source\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("manual edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"build", "--codex", codex, "--force"},
		{"build", "--codex", codex, "--check", "--force"},
	} {
		err := run(args)
		if err == nil || exitCode(err) == 0 || err.Error() != "назови файл: lex build --force <файл>" {
			t.Fatalf("run(%q) error = %v, want required-file error", args, err)
		}
		if got, readErr := os.ReadFile(output); readErr != nil || string(got) != "manual edit\n" {
			t.Fatalf("refused build changed output: %q, %v", got, readErr)
		}
	}
}

func TestBuildForceOverwritesManualEditForFile(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "project", "output.md")
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("source\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("manual edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"build", "--codex", codex, "--force", output}); err != nil {
		t.Fatalf("forced build: %v", err)
	}
	if got, err := os.ReadFile(output); err != nil || string(got) != "source\n" {
		t.Fatalf("forced output = %q, %v; want rebuilt source", got, err)
	}
}

func TestBuildSingleOutputRefusesForeignCodexWithoutForce(t *testing.T) {
	root := t.TempDir()
	owner := filepath.Join(root, "owner")
	foreign := filepath.Join(root, "foreign")
	output := filepath.Join(root, "project", "shared.md")
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("shared instructions\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(owner, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	manifests, err := filepath.Glob(filepath.Join(owner, "manifest", "*.yaml"))
	if err != nil || len(manifests) != 1 {
		t.Fatalf("list owner manifests: %v, %v", manifests, err)
	}
	manifest, err := os.ReadFile(manifests[0])
	if err != nil {
		t.Fatal(err)
	}
	manifest = []byte(strings.Replace(string(manifest), "header: false\n", "header: true\n", 1))
	if err := os.WriteFile(manifests[0], manifest, 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(owner, false); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(foreign, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(foreign, os.DirFS(owner)); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	err = run([]string{"build", "--codex", foreign, output})
	if err == nil || exitCode(err) == 0 {
		t.Fatalf("build of foreign output succeeded without --force: %v", err)
	}
	got, err := os.ReadFile(output)
	if err != nil || string(got) != string(original) {
		t.Fatalf("refused build changed output: %q, %v", got, err)
	}
	if err := run([]string{"build", "--codex", foreign, "--force", output}); err != nil {
		t.Fatalf("forced build of foreign output: %v", err)
	}
	got, err = os.ReadFile(output)
	if err != nil || string(got) == string(original) || !strings.Contains(string(got), foreign+string(filepath.Separator)+"manifest") {
		t.Fatalf("forced build did not replace owner marker: %q, %v", got, err)
	}
}

func TestBuildSkipsManualEditAndBuildsOtherOutputs(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	manual := filepath.Join(root, "project", "manual.md")
	updated := filepath.Join(root, "project", "updated.md")
	for path, body := range map[string]string{manual: "manual source\n", updated: "old source\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		if err := lex.ImportWithOptions(codex, path, lex.ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manual, []byte("hand edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Выход без ручной правки удалён: общая сборка должна его восстановить, даже если выход с ручной правкой идёт раньше.
	if err := os.Remove(updated); err != nil {
		t.Fatal(err)
	}
	err := run([]string{"build", "--codex", codex})
	if err == nil || exitCode(err) == 0 || !strings.Contains(err.Error(), manual) {
		t.Fatalf("build error = %v, want named manual output and nonzero exit", err)
	}
	if got, readErr := os.ReadFile(updated); readErr != nil || string(got) != "old source\n" {
		t.Fatalf("unmodified output was not rebuilt: %q, %v", got, readErr)
	}
	if got, readErr := os.ReadFile(manual); readErr != nil || string(got) != "hand edit\n" {
		t.Fatalf("manual output was overwritten: %q, %v", got, readErr)
	}
}

func TestBuildNamesChangedProjectRepositoryOutput(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project repo")
	output := filepath.Join(project, "nested dir", "instructions.md")
	codex := filepath.Join(root, "codex")
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("Original rule.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", project}, args...)...)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, data)
		}
	}
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "test@example.invalid")
	gitRun("config", "user.name", "Test")
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "--", "nested dir/instructions.md")
	gitRun("commit", "-qm", "initial")
	fragments, err := filepath.Glob(filepath.Join(codex, "frag", "*", "*.md"))
	if err != nil || len(fragments) == 0 {
		t.Fatalf("find fragments: %v, %v", fragments, err)
	}
	content, err := os.ReadFile(fragments[0])
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte("Original rule."), []byte("Updated rule."), 1)
	if err := os.WriteFile(fragments[0], content, 0644); err != nil {
		t.Fatal(err)
	}
	stdout, err := captureRun(t, "build", "--codex", codex)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	want := "project repository " + project + ": not committed: " + shellWord("nested dir/instructions.md") + "\n"
	if !strings.Contains(stdout, want) {
		t.Fatalf("build stdout = %q, want line %q", stdout, want)
	}
}

func TestCheckCommandPassesOutputsUnder(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	projectDir := filepath.Join(root, "project")
	otherDir := filepath.Join(root, "other")
	project := filepath.Join(projectDir, "CLAUDE.md")
	other := filepath.Join(otherDir, "CLAUDE.md")
	for _, file := range []string{project, other} {
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("body\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := lex.ImportWithOptions(codex, file, lex.ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("manual edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkCommand(cliOptions{codex: codex, outputsUnder: projectDir}); err != nil {
		t.Fatalf("check command included foreign output: %v", err)
	}
}

func captureStreams(t *testing.T, action func() error) (stdout, stderr string, err error) {
	t.Helper()
	dir := t.TempDir()
	outFile, createErr := os.Create(filepath.Join(dir, "stdout"))
	if createErr != nil {
		t.Fatal(createErr)
	}
	errFile, createErr := os.Create(filepath.Join(dir, "stderr"))
	if createErr != nil {
		t.Fatal(createErr)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	err = action()
	os.Stdout, os.Stderr = oldOut, oldErr
	for _, f := range []*os.File{outFile, errFile} {
		if closeErr := f.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
	}
	outData, readErr := os.ReadFile(outFile.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	errData, readErr := os.ReadFile(errFile.Name())
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(outData), string(errData), err
}

func TestCheckPrintsRuleSummaryOnceAfterWarnings(t *testing.T) {
	root := t.TempDir()
	codex, output := filepath.Join(root, "codex"), filepath.Join(root, "rules.md")
	body := "Правило о хранении ящиков.\n\nПравило о поливе теплицы.\n\nПравило о маркировке грядок.\n"
	if err := os.WriteFile(output, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{
		"ящиков":  "снять_когда: после разгрузки",
		"теплицы": "основание: журнал полива",
		"грядок":  "основание: схема посадок",
	}
	frags, err := filepath.Glob(filepath.Join(codex, "frag", "*", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	filled := 0
	for _, frag := range frags {
		raw, err := os.ReadFile(frag)
		if err != nil {
			t.Fatal(err)
		}
		for word, field := range fields {
			if !bytes.Contains(raw, []byte(word)) {
				continue
			}
			key, _, _ := strings.Cut(field, ":")
			changed := bytes.Replace(raw, []byte(key+": \n"), []byte(field+"\n"), 1)
			if bytes.Equal(changed, raw) {
				t.Fatalf("fragment %s has no empty %s field", frag, key)
			}
			if err := os.WriteFile(frag, changed, 0644); err != nil {
				t.Fatal(err)
			}
			filled++
		}
	}
	if filled != len(fields) {
		t.Fatalf("filled %d fragments of %d, want %d", filled, len(frags), len(fields))
	}
	summary := "правил без основания: 1; фрагментов с цитатой пользователя в тексте: 0; правил без цели: 3; пунктов без полей: 0; цель пересказывает пункт: 0; ссылок по положению: 0; битых ссылок в основании: 0; постоянных правил: 0, из них без причины: 0, с общей причиной: 0; «не снимается, пока»: 0; пустых фрагментов: 0; пустых разделителей: 0"
	assertStreams := func(t *testing.T, stdout, stderr string) {
		t.Helper()
		if stdout != "" {
			t.Fatalf("check wrote to stdout: %q", stdout)
		}
		if !strings.HasSuffix(stderr, summary+"\n") {
			t.Fatalf("stderr = %q, want it to end with the line %q and a newline", stderr, summary)
		}
		lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
		if len(lines) != 5 || lines[4] != summary {
			t.Fatalf("stderr = %q, want four warnings and then the line %q", stderr, summary)
		}
		for _, line := range lines[:4] {
			if !strings.HasPrefix(line, "warning: ") {
				t.Fatalf("stderr line %q is not a warning; stderr = %q", line, stderr)
			}
		}
		if got := strings.Count(stderr, "правил без основания"); got != 1 {
			t.Fatalf("the closing line is printed %d times, want once; stderr = %q", got, stderr)
		}
	}
	t.Run("clean check", func(t *testing.T) {
		stdout, stderr, err := captureStreams(t, func() error { return run([]string{"check", "--codex", codex}) })
		if err != nil {
			t.Fatalf("check failed: %v\n%s", err, stderr)
		}
		assertStreams(t, stdout, stderr)
	})
	t.Run("check under a tree", func(t *testing.T) {
		tree := filepath.Join(root, "tree")
		if err := os.MkdirAll(tree, 0755); err != nil {
			t.Fatal(err)
		}
		built, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tree, filepath.Base(output)), built, 0644); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, err := captureStreams(t, func() error {
			return run([]string{"check", "--codex", codex, "--outputs-under", root, "--tree", tree})
		})
		if err != nil {
			t.Fatalf("check under a tree failed: %v\n%s", err, stderr)
		}
		assertStreams(t, stdout, stderr)
	})
	t.Run("refs-only check", func(t *testing.T) {
		_, stderr, _ := captureStreams(t, func() error { return run([]string{"check", "--refs-only", "--codex", codex}) })
		if strings.Contains(stderr, "правил без основания") {
			t.Fatalf("refs-only check printed the rule summary: %q", stderr)
		}
	})
	t.Run("failing check", func(t *testing.T) {
		if err := os.WriteFile(output, []byte(body+"manual edit\n"), 0644); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, err := captureStreams(t, func() error { return run([]string{"check", "--codex", codex}) })
		if err == nil || exitCode(err) != 1 {
			t.Fatalf("check of an edited output: err = %v, want exit code 1", err)
		}
		assertStreams(t, stdout, stderr)
	})
}

func TestCheckTreeCLI(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	main := filepath.Join(root, "project")
	output := filepath.Join(main, "CLAUDE.md")
	if err := os.MkdirAll(main, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("body\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root, "tree-file")
	if err := os.WriteFile(tree, nil, 0644); err != nil {
		t.Fatal(err)
	}
	args := []string{"check", "--codex", codex, "--outputs-under", main, "--tree", tree}
	opts, err := parseArguments(args)
	if err != nil || opts.tree != tree {
		t.Fatalf("parse --tree: opts=%+v err=%v", opts, err)
	}
	if err := checkCommand(opts); err == nil || !strings.Contains(err.Error(), "tree path is not a directory") {
		t.Fatalf("check command did not pass --tree through: %v", err)
	}
	for _, args := range [][]string{
		{"check", "--codex", codex, "--outputs-under", main, "--tree"},
		{"check", "--codex", codex, "--outputs-under", main, "--tree", ""},
	} {
		if _, err := parseArguments(args); err == nil {
			t.Fatalf("invalid --tree value was accepted: %q", args)
		}
	}
}

func TestExitCodeDistinguishesUsageAndOperationalErrors(t *testing.T) {
	if got := exitCode(run([]string{"check", "--codex", "codex", "--nope"})); got != 2 {
		t.Fatalf("usage error exit code = %d, want 2", got)
	}
	if got := exitCode(run([]string{"check", "--codex", filepath.Join(t.TempDir(), "missing")})); got != 1 {
		t.Fatalf("operational error exit code = %d, want 1", got)
	}
}

func TestCheckOutputsUnderCLIAndStagedConflict(t *testing.T) {
	opts, err := parseArguments([]string{"check", "--codex", "codex", "--outputs-under", "project/"})
	if err != nil || opts.outputsUnder != "project/" {
		t.Fatalf("parse outputs-under: opts=%+v err=%v", opts, err)
	}
	for _, args := range [][]string{
		{"check", "--codex", "codex", "--outputs-under"},
		{"check", "--codex", "codex", "--outputs-under", ""},
	} {
		if _, err := parseArguments(args); err == nil {
			t.Fatalf("invalid outputs-under value was accepted: %q", args)
		}
	}
	err = checkCommand(cliOptions{codex: "codex", staged: true, outputsUnder: "project"})
	if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected staged conflict usage error, got %v", err)
	}
}

func TestCheckRolesCLIReportAndFlagConflicts(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	codex := filepath.Join(root, "codex")
	output := filepath.Join(root, "git", "alpha", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("instruction\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	roles := "роль\tпредел\tманифесты\nмастер\t256\tgit-alpha-CLAUDE.md\n"
	if err := os.WriteFile(filepath.Join(codex, "roles.tsv"), []byte(roles), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := captureRun(t, "check", "--codex", codex, "--roles")
	if err != nil {
		t.Fatalf("check --roles returned %v", err)
	}
	if want := "роль\tпроект\tправил\tпредел\nмастер\t\t0\t256\n"; got != want {
		t.Fatalf("check --roles output = %q, want %q", got, want)
	}
	for _, args := range [][]string{
		{"check", "--codex", codex, "--roles", "--unmarked"},
		{"check", "--codex", codex, "--roles", "--decisions", "journal.json"},
	} {
		err := run(args)
		if err == nil || exitCode(err) != 2 || !strings.Contains(err.Error(), "cannot be combined") {
			t.Errorf("check roles conflict %v returned %v", args, err)
		}
	}
}

func TestAbsorbForceCLIAndHelp(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	codex := filepath.Join(root, "codex")
	out := filepath.Join(root, "project", "built.md")
	if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("alpha\nbeta\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, out, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	var fragment string
	err := filepath.WalkDir(filepath.Join(codex, "frag"), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			fragment = path
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fragmentBytes, err := os.ReadFile(fragment)
	if err != nil {
		t.Fatal(err)
	}
	separator := []byte("\n---\n")
	separatorAt := bytes.Index(fragmentBytes, separator)
	if separatorAt < 0 {
		t.Fatalf("fixture fragment lacks body separator: %q", fragmentBytes)
	}
	bodyAt := separatorAt + len(separator)
	body := bytes.Replace(fragmentBytes[bodyAt:], []byte("alpha"), []byte("fragment edit"), 1)
	if bytes.Equal(body, fragmentBytes[bodyAt:]) {
		t.Fatalf("fixture fragment body lacks editable text: %q", fragmentBytes)
	}
	if err := os.WriteFile(fragment, append(append([]byte(nil), fragmentBytes[:bodyAt]...), body...), 0644); err != nil {
		t.Fatal(err)
	}
	fileBytes, _ := os.ReadFile(out)
	if err := os.WriteFile(out, bytes.Replace(fileBytes, []byte("beta"), []byte("file edit"), 1), 0644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := captureStreams(t, func() error {
		err := run([]string{"absorb", "--codex", codex, out})
		if err != nil {
			writeError(os.Stderr, err)
		}
		return err
	})
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "lex absorb --force --codex") || !strings.Contains(stderr, "lex absorb --force --codex") {
		t.Fatalf("absorb without force: stdout=%q stderr=%q err=%v", stdout, stderr, err)
	}
	stdout, stderr, err = captureStreams(t, func() error {
		err := run([]string{"absorb", "--force", "--codex", codex, out})
		if err != nil {
			writeError(os.Stderr, err)
		}
		return err
	})
	if err != nil {
		t.Fatalf("absorb --force: stdout=%q stderr=%q err=%v", stdout, stderr, err)
	}
	fragmentBytes, _ = os.ReadFile(fragment)
	if !bytes.Contains(fragmentBytes, []byte("file edit")) {
		t.Fatalf("forced absorb did not transfer file text: %q", fragmentBytes)
	}
	absorbFlags := ""
	for _, command := range commandHelpTable {
		if command.name == "absorb" {
			absorbFlags = command.flags
		}
	}
	if !strings.Contains(absorbFlags, "[--force]") {
		t.Fatalf("absorb help flags = %q", absorbFlags)
	}
}

func TestAbsorbPrintsChangedCodexPathsAndConfigCommand(t *testing.T) {
	for _, test := range []struct {
		name       string
		configRepo bool
		changed    bool
		outside    bool
	}{
		{name: "with config repository", configRepo: true, changed: true},
		{name: "codex outside the config directory", configRepo: true, changed: true, outside: true},
		{name: "without config repository", changed: true},
		{name: "without changes", configRepo: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			if test.configRepo {
				if err := os.Mkdir(filepath.Join(root, ".claude-config.git"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			codex := filepath.Join(root, ".claude", "codex")
			if test.outside {
				codex = filepath.Join(root, ".cache", "codex")
			}
			output := filepath.Join(root, "project", "instructions.md")
			if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(output, []byte("first point\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: root}); err != nil {
				t.Fatal(err)
			}
			if err := lex.Build(codex, false); err != nil {
				t.Fatal(err)
			}
			if test.changed {
				file, err := os.OpenFile(output, os.O_APPEND|os.O_WRONLY, 0644)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.WriteString("new point\n"); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			}
			got := captureStdout(t, func() error {
				return run([]string{"absorb", "--codex", codex, output})
			})
			var newFragment string
			err := filepath.WalkDir(filepath.Join(codex, "frag"), func(path string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if entry.IsDir() {
					return nil
				}
				body, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if strings.Contains(string(body), "new point") {
					newFragment = path
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if test.changed {
				if newFragment == "" || !strings.Contains(got, newFragment+"\n") {
					t.Fatalf("absorb output %q does not contain new fragment path %q", got, newFragment)
				}
			} else if got != "" {
				t.Fatalf("absorb without changes printed %q", got)
			}
			manifest := filepath.Join(codex, "manifest", "project-instructions.md.yaml")
			command := "git --git-dir=" + filepath.Join(root, ".claude-config.git") + " --work-tree=" + root + " add -- " + newFragment + " " + manifest + "\n"
			if test.configRepo && test.changed && !test.outside && !strings.Contains(got, command) {
				t.Fatalf("absorb output %q does not contain command %q", got, command)
			}
			if (!test.configRepo || !test.changed || test.outside) && strings.Contains(got, "git --git-dir=") {
				t.Fatalf("absorb unexpectedly printed config command: %q", got)
			}
		})
	}
}

func captureStdout(t *testing.T, action func() error) string {
	t.Helper()
	old := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	runErr := action()
	_ = writer.Close()
	os.Stdout = old
	output, readErr := io.ReadAll(reader)
	_ = reader.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	return string(output)
}

func TestReadCommandsRejectInvalidCodex(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	file := filepath.Join(root, "file")
	empty := filepath.Join(root, "empty")
	manifestFile := filepath.Join(root, "manifest-file")
	output := filepath.Join(root, "output.md")
	for _, path := range []string{file, output} {
		if err := os.WriteFile(path, []byte("body\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(empty, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(manifestFile, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manifestFile, "manifest"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	commands := [][]string{
		{"check"},
		{"check", "--outputs-under", root},
		{"check", "--staged"},
		{"build"},
		{"build", "--check"},
		{"build", "--check", "--no-header"},
		{"status"},
		{"absorb", output},
	}
	for _, codex := range []string{missing, file, empty, manifestFile} {
		for _, command := range commands {
			args := append([]string{command[0], "--codex", codex}, command[1:]...)
			err := run(args)
			if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), codex) {
				t.Errorf("%v: error = %v, want operational error containing %q", args, err, codex)
			}
		}
	}
	importErr := run([]string{"import", "--codex", file, output})
	if importErr == nil || exitCode(importErr) != 1 || !strings.Contains(importErr.Error(), file) {
		t.Errorf("import into file: error = %v, want operational error containing %q", importErr, file)
	}
}

func TestGuideSaysRefsOnlyPrintsNoRuleSummary(t *testing.T) {
	if want := "с --refs-only правила не проверяются и этой строки нет."; !strings.Contains(guideText, want) {
		t.Fatalf("guide lacks %q", want)
	}
	for _, want := range []string{"ссылках по положению", "ссылок по положению: L"} {
		if !strings.Contains(guideText, want) {
			t.Fatalf("guide lacks positional reference guidance %q", want)
		}
	}
	checkHelp, ok := findCommand("check")
	if !ok || !strings.Contains(checkHelp.description, "ссылках по положению") {
		t.Fatalf("check help = %q, want positional reference warning", checkHelp.description)
	}
}

func TestQuotesReportRejectsAliasedMissingTargetsBeforeWriting(t *testing.T) {
	for _, apply := range []bool{false, true} {
		for _, dangling := range []bool{false, true} {
			name := fmt.Sprintf("apply=%t/dangling=%t", apply, dangling)
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				codex := filepath.Join(root, "codex")
				source := filepath.Join(root, "rules.md")
				if err := os.WriteFile(source, []byte("- Правило (пользователь 03.02: «пример»).\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
					t.Fatal(err)
				}
				report := filepath.Join(root, "rep.json")
				if dangling {
					if err := os.Symlink(filepath.Join(codex, "frag", "rules.md", "gone.md"), report); err != nil {
						t.Fatal(err)
					}
				} else {
					link := filepath.Join(root, "L")
					if err := os.Symlink(filepath.Join(codex, "frag", "rules.md"), link); err != nil {
						t.Fatal(err)
					}
					report = link + string(filepath.Separator) + ".." + string(filepath.Separator) + "q.md"
				}
				before := writeAliasTree(t, root)
				args := []string{"quotes-to-basis", "--codex", codex, "--report", report}
				if apply {
					args = append(args, "--apply")
				}
				if err := runWriteAliasCommand(args); err == nil {
					t.Fatal("command unexpectedly succeeded")
				}
				if after := writeAliasTree(t, root); !reflect.DeepEqual(before, after) {
					t.Fatal("codex or output files changed on refusal")
				}
			})
		}
	}
}

func TestQuotesReportAllowsDanglingExternalSymlink(t *testing.T) {
	for _, tc := range []struct {
		name     string
		apply    bool
		absolute bool
	}{
		{name: "absolute report", absolute: true},
		{name: "relative report"},
		{name: "absolute apply", apply: true, absolute: true},
		{name: "relative apply", apply: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			codex := filepath.Join(root, "codex")
			source := filepath.Join(root, "rules.md")
			if err := os.WriteFile(source, []byte("- Правило (пользователь 03.02: «пример»).\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
				t.Fatal(err)
			}
			external := filepath.Join(root, "ext")
			if err := os.MkdirAll(external, 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, "rep.json")
			to := filepath.Join(external, "report.json")
			if !tc.absolute {
				to = filepath.Join("ext", "report.json")
			}
			if err := os.Symlink(to, link); err != nil {
				t.Fatal(err)
			}
			args := []string{"quotes-to-basis", "--codex", codex, "--report", link}
			if tc.apply {
				args = append(args, "--apply")
			}
			if err := runWriteAliasCommand(args); err != nil {
				t.Fatalf("external dangling report symlink refused: %v", err)
			}
			if _, err := os.Stat(filepath.Join(external, "report.json")); err != nil {
				t.Fatalf("report was not written through external symlink: %v", err)
			}
		})
	}
}

func TestQuotesReportRejectsDanglingFragmentSymlink(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	source := filepath.Join(root, "rules.md")
	if err := os.WriteFile(source, []byte("- Rule (пользователь 03.02: «пример»).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "rep.json")
	destination := filepath.Join(codex, "frag", "rules.md", "missing.json")
	if err := os.Symlink(destination, link); err != nil {
		t.Fatal(err)
	}
	before := writeAliasTree(t, root)
	if err := runWriteAliasCommand([]string{"quotes-to-basis", "--codex", codex, "--report", link}); err == nil {
		t.Fatal("report through dangling fragment symlink unexpectedly succeeded")
	}
	if after := writeAliasTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("codex or output files changed on refusal")
	}
}

func TestBuildRejectsMissingOutputAliasedThroughDotDot(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	source := filepath.Join(root, "rules.md")
	if err := os.WriteFile(source, []byte("- Rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "L")
	if err := os.Symlink(filepath.Join(codex, "frag", "rules.md"), link); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(codex, "manifest", "rules.md.yaml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	data = regexp.MustCompile("(?m)^out: .*\\n").ReplaceAll(data, []byte("out: \""+link+string(filepath.Separator)+".."+string(filepath.Separator)+"new.md\"\n"))
	if err := os.WriteFile(manifest, data, 0o644); err != nil {
		t.Fatal(err)
	}
	before := writeAliasTree(t, root)

	if err := runWriteAliasCommand([]string{"build", "--codex", codex}); err == nil {
		t.Fatal("build unexpectedly succeeded")
	}
	if after := writeAliasTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("codex or output files changed on refusal")
	}
}

func TestWriteCommandsRejectExistingFragmentAliases(t *testing.T) {
	for _, probe := range []struct {
		name  string
		setup func(*testing.T, string, string, string) []string
	}{
		{name: "quotes direct", setup: func(t *testing.T, root, codex, fragment string) []string {
			return []string{"quotes-to-basis", "--codex", codex, "--report", fragment}
		}},
		{name: "quotes hard link", setup: func(t *testing.T, root, codex, fragment string) []string {
			link := filepath.Join(root, "rep.json")
			if err := os.Link(fragment, link); err != nil {
				t.Fatal(err)
			}
			return []string{"quotes-to-basis", "--codex", codex, "--report", link}
		}},
		{name: "quotes symlink", setup: func(t *testing.T, root, codex, fragment string) []string {
			link := filepath.Join(root, "rep.json")
			if err := os.Symlink(fragment, link); err != nil {
				t.Fatal(err)
			}
			return []string{"quotes-to-basis", "--codex", codex, "--report", link}
		}},
		{name: "quotes symlink dot dot", setup: func(t *testing.T, root, codex, fragment string) []string {
			if err := os.Symlink(filepath.Join(codex, "frag", "rules.md"), filepath.Join(root, "foo")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("foo/../rules.md/title-1.md", filepath.Join(root, "rep.json")); err != nil {
				t.Fatal(err)
			}
			return []string{"quotes-to-basis", "--codex", codex, "--report", filepath.Join(root, "rep.json")}
		}},
		{name: "quotes apply symlink", setup: func(t *testing.T, root, codex, fragment string) []string {
			link := filepath.Join(root, "rep.json")
			if err := os.Symlink(fragment, link); err != nil {
				t.Fatal(err)
			}
			return []string{"quotes-to-basis", "--codex", codex, "--apply", "--report", link}
		}},
		{name: "build output", setup: func(t *testing.T, root, codex, fragment string) []string {
			manifest := filepath.Join(codex, "manifest", "rules.md.yaml")
			data, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			data = regexp.MustCompile("(?m)^out: .*\n").ReplaceAll(data, []byte("out: \""+fragment+"\"\n"))
			if err := os.WriteFile(manifest, data, 0o644); err != nil {
				t.Fatal(err)
			}
			return []string{"build", "--codex", codex, "--force", fragment}
		}},
		{name: "build created link output", setup: func(t *testing.T, root, codex, fragment string) []string {
			manifest := filepath.Join(codex, "manifest", "rules.md.yaml")
			data, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, "d")
			entry := []byte("links:\n  - path: \"" + link + "\"\n    target: \"" + filepath.Join(codex, "frag", "rules.md") + "\"\n")
			data = regexp.MustCompile("(?m)^out: .*\n").ReplaceAll(data, []byte("out: \""+filepath.Join(link, "title-1.md")+"\"\n"))
			data = bytes.Replace(data, []byte("parts:\n"), append(entry, []byte("parts:\n")...), 1)
			if err := os.WriteFile(manifest, data, 0o644); err != nil {
				t.Fatal(err)
			}
			return []string{"build", "--codex", codex, "--force", filepath.Join(link, "title-1.md")}
		}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			root := t.TempDir()
			codex := filepath.Join(root, "codex")
			source := filepath.Join(root, "rules.md")
			if err := os.WriteFile(source, []byte("# Title\n\n- rule one\n- rule two (пользователь 03.02: «пример»)\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
				t.Fatal(err)
			}
			fragment := filepath.Join(codex, "frag", "rules.md", "title-1.md")
			args := probe.setup(t, root, codex, fragment)
			before := writeAliasTree(t, root)
			err := runWriteAliasCommand(args)
			after := writeAliasTree(t, root)
			if err == nil {
				if reflect.DeepEqual(before, after) {
					t.Fatal("command unexpectedly succeeded without changing files")
				}
				t.Fatal("command unexpectedly succeeded and changed codex/output files")
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("codex or output files changed on refusal: %v", err)
			}

		})
	}
}

func TestBuildRefusalRemovesCreatedLinkDirectories(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	source := filepath.Join(root, "rules.md")
	if err := os.WriteFile(source, []byte("- Rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(codex, "manifest", "rules.md.yaml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "nested", "d")
	output := filepath.Join(link, "new.md")
	links := "links:\n  - path: \"" + link + "\"\n    target: \"" + filepath.Join(codex, "frag") + "\"\n"
	data = regexp.MustCompile("(?m)^out: .*\\n").ReplaceAll(data, []byte("out: \""+output+"\"\n"))
	data = bytes.Replace(data, []byte("header: false\n"), []byte("header: false\n"+links), 1)
	if err := os.WriteFile(manifest, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runWriteAliasCommand([]string{"build", "--codex", codex, output}); err == nil {
		t.Fatal("build unexpectedly succeeded")
	}
	if _, err := os.Lstat(filepath.Dir(link)); !os.IsNotExist(err) {
		t.Fatalf("build left generated parent directory behind: %v", err)
	}
}

func TestSubRejectsMissingOutputAliasedThroughDotDot(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	source := filepath.Join(root, "rules.md")
	if err := os.WriteFile(source, []byte("# Title\n\n- rule one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "L")
	if err := os.Symlink(filepath.Join(codex, "frag", "rules.md"), link); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(codex, "manifest", "other.yaml")
	manifestData := "out: \"" + link + string(filepath.Separator) + ".." + string(filepath.Separator) + "new.md\"\nsource_sha256: x\nbuilt_sha256: x\nheader: false\nparts:\n  - \"rules.md/title-1\"\nfragment_sha256:\n  \"rules.md/title-1\": x\n"
	if err := os.WriteFile(manifest, []byte(manifestData), 0o644); err != nil {
		t.Fatal(err)
	}
	before := writeAliasTree(t, root)
	if err := runWriteAliasCommand([]string{"sub", "--codex", codex, "# Title", "# Title2", filepath.Join(root, "rules.md")}); err == nil {
		t.Fatal("sub unexpectedly succeeded")
	}
	if after := writeAliasTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("codex or output files changed on refusal")
	}
}

func TestAbsorbRejectsHardlinkBetweenFragments(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	rules := filepath.Join(root, "rules.md")
	rules2 := filepath.Join(root, "rules2.md")
	if err := os.WriteFile(rules, []byte("# Rules\n\n- rule one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rules2, []byte("# Other\n\n- other one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{rules, rules2} {
		if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
	}
	firstDir := filepath.Join(codex, "frag", "rules.md")
	secondDir := filepath.Join(codex, "frag", "rules2.md")
	firstEntries, err := os.ReadDir(firstDir)
	if err != nil {
		t.Fatal(err)
	}
	secondEntries, err := os.ReadDir(secondDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(firstEntries) < 2 || len(secondEntries) < 2 {
		t.Fatalf("unexpected fragment entries: %v / %v", firstEntries, secondEntries)
	}
	first := filepath.Join(firstDir, firstEntries[0].Name())
	second := filepath.Join(secondDir, secondEntries[0].Name())
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(first, second); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rules, []byte("# Rules\n\n- rule one changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := writeAliasTree(t, root)
	if err := runWriteAliasCommand([]string{"absorb", "--codex", codex, rules}); err == nil {
		t.Fatal("absorb unexpectedly wrote through a hardlink to another fragment")
	}
	if after := writeAliasTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("codex or output files changed on refusal")
	}
}

func TestAbsorbEditedFragmentThroughSymlinkedFragCLI(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	source := filepath.Join(root, "rules.md")
	if err := os.WriteFile(source, []byte("# Rules\n\n- rule one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := lex.ImportWithOptions(codex, source, lex.ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	frag := filepath.Join(codex, "frag")
	store := filepath.Join(root, "store")
	if err := os.Rename(frag, store); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, frag); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("# Rules\n\n- rule one changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runWriteAliasCommand([]string{"absorb", "--codex", codex, source}); err != nil {
		t.Fatalf("absorb through frag -> store refused: %v", err)
	}
	found := false
	err := filepath.WalkDir(store, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if bytes.Contains(data, []byte("rule one changed")) {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("edited fragment was not written through store")
	}
}

func writeAliasTree(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
