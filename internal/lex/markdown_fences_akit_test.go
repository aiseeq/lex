package lex

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkdownFenceLengthAndMarkers(t *testing.T) {
	body := "````markdown\n~~~\n```\nHidden section\n~~~\n````\n## Visible section\n"
	lines := codeFreeLines(body)
	if got := strings.Join(lines, "\n"); got != "## Visible section\n" {
		t.Fatalf("codeFreeLines = %q, want only the line after the fence", got)
	}
	if sectionExists(body, "Hidden section", "") {
		t.Fatal("a heading inside the longer fenced block was treated as a section")
	}
}

func TestMarkdownFenceInsideProseDoesNotOpenBlock(t *testing.T) {
	body := "Text with ``` marks\n## Visible section\n"
	if !sectionExists(body, "Visible section", "") {
		t.Fatal("a fence mark inside a prose line hid the following section")
	}
}

func TestMarkdownFenceInNestedListIsRecognized(t *testing.T) {
	body := "- outer\n  - inner\n    ```sh\n    tool run\n    ```\n  - sibling\n# next\n"
	if got, want := strings.Join(codeFreeLines(body), "\n"), "- outer\n  - inner\n  - sibling\n# next\n"; got != want {
		t.Fatalf("codeFreeLines = %q, want %q", got, want)
	}
	if got := codeSections(body); len(got) != 1 || strings.TrimSpace(got[0]) != "tool run" {
		t.Fatalf("codeSections = %q, want the command of the nested block", got)
	}
}

func TestListItemThatOpensBlockIsStillItem(t *testing.T) {
	body := "1. ```sh\n   tool feed <<END\n   body\n   END\n   tool run\n   ```\n2. second\n"
	if got := codeSections(body); len(got) != 2 || strings.TrimSpace(got[1]) != "tool run" {
		t.Fatalf("codeSections = %q, want the two commands of the block without the heredoc body", got)
	}
	if got, want := strings.Join(codeFreeLines(body), "\n"), "1. ```sh\n2. second\n"; got != want {
		t.Fatalf("codeFreeLines = %q, want %q", got, want)
	}
	if !containsListItem([]byte("- ```\n  code\n  ```\n")) {
		t.Fatal("an item that opens a block was not taken for a list item")
	}
	if findings := findTextRefs(textCorpus{filepath.Join(t.TempDir(), "source.md"): []byte(body)}); len(findings) != 0 {
		t.Fatalf("the numbering of the list was reported: %+v", findings)
	}
}

func TestTextReferenceIgnoresSectionOnlyInsideFence(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.md")
	target := filepath.Join(dir, "target.md")
	corpus := textCorpus{
		source: []byte("See (`target.md`, «Hidden section»).\n"),
		target: []byte("````markdown\n```sh\n## Hidden section\n```\n````\n"),
	}
	for _, finding := range findTextRefs(corpus) {
		if finding.kind == 2 && finding.path == source {
			t.Fatalf("reference to a heading only inside a code block warned: %+v", finding)
		}
	}
}

func TestIndentedFenceLikeTextStillChecksReferencesAndCommands(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.md")
	findings := findTextRefs(textCorpus{source: []byte("    ```\n    See [missing](missing.md).\n    ```\n")})
	missing := false
	for _, finding := range findings {
		if strings.Contains(finding.missing, "missing.md") {
			missing = true
		}
	}
	if !missing {
		t.Fatalf("missing file in indented code-like text did not warn: %v", findings)
	}

	tool := loadedTool{loaded: true, config: configuredTool{Name: "graft"}, tasksKnown: true, registry: toolRegistry{
		Commands: []toolCommand{{Path: []string{"commit"}, Flags: []string{"-m"}, ValueFlags: []string{"-m"}}},
	}}
	checker := toolChecker{tools: []loadedTool{tool}, seen: map[string]bool{}}
	warnings, _ := splitToolCheck(&checker, "frag/example.md", []byte("---\nid: example\nцель: test\nоснование: test\nснять_когда: test\n---\n    `graft commit --bad`\n"))
	if !strings.Contains(strings.Join(warnings, "\n"), "--bad") {
		t.Fatalf("unknown command flag in indented text did not warn: %v", warnings)
	}
}
