package lex

import (
	"path/filepath"
	"slices"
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
	if containsListItem([]byte("Text\n  - nested\n")) {
		t.Fatal("an indented item was taken for a top-level one")
	}
	tabbed := "- item\n\n\t```sh\n\ttool feed <<END\n\tbody\n\tEND\n\ttool run\n\t```\n"
	if got := codeSections(tabbed); len(got) != 2 || strings.TrimSpace(got[1]) != "tool run" {
		t.Fatalf("codeSections = %q, want the two commands of the block indented by a tab", got)
	}
	if findings := findTextRefs(textCorpus{filepath.Join(t.TempDir(), "source.md"): []byte(body)}); len(findings) != 0 {
		t.Fatalf("the numbering of the list was reported: %+v", findings)
	}
}

func TestTextReferenceIgnoresSectionOnlyInsideFence(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.md")
	target := filepath.Join(dir, "target.md")
	warned := func(body string) bool {
		corpus := textCorpus{source: []byte("See `target.md`, раздел «Hidden section».\n"), target: []byte(body)}
		return slices.ContainsFunc(findTextRefs(corpus), func(f textRefFinding) bool { return f.kind == 2 && f.path == source })
	}
	if warned("````markdown\n```sh\n## Hidden section\n```\n````\n") {
		t.Fatal("reference to a heading only inside a code block warned")
	}
	if !warned("## Other section\n") {
		t.Fatal("reference to a section that is nowhere did not warn")
	}
}

func TestSplitterFenceIndent(t *testing.T) {
	const nbsp = "\u00a0"
	for _, test := range []struct {
		name, body string
		units      int
	}{
		{"three spaces open and close", "   ```\n# code\n   ```\nText\n", 2},
		{"four spaces do not open", "Text\n    ```\n# Heading\nMore\n", 3},
		{"a tab does not open", "Text\n\t```\n# Heading\nMore\n", 3},
		{"a no-break space does not open", "Text\n" + nbsp + "```\n# Heading\nMore\n", 3},
		{"four spaces do not close", "```\n    ```\n# code\n```\n", 1},
		{"a tab does not close", "```\n\t```\n# code\n```\n", 1},
		{"a shorter fence does not close", "````\n```\n# code\n````\n", 1},
		{"another mark does not close", "```\n~~~\n# code\n```\n", 1},
		{"a fence with words does not close", "```\n```sh\n# code\n```\n", 1},
	} {
		if units := splitMarkdown([]byte(test.body), false).units; len(units) != test.units {
			t.Errorf("%s: %d units, want %d: %q", test.name, len(units), test.units, units)
		}
	}
	for line, want := range map[string]bool{"```sh": true, "   ~~~": true, "    ```": false, "\t```": false, nbsp + "```": false, "```x```": false} {
		if _, got := topFence(line); got != want {
			t.Errorf("topFence(%q) = %v, want %v", line, got, want)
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

func TestBlockInItemDoesNotRestartNumbering(t *testing.T) {
	for body, want := range map[string]int{
		"1. first\n2. ```sh\n   run\n   ```\n1. again\n":          1,
		"1. first\n2. second\n\n```sh\nrun\n```\n\n1. new list\n": 0,
	} {
		if findings := findTextRefs(textCorpus{filepath.Join(t.TempDir(), "source.md"): []byte(body)}); len(findings) != want {
			t.Errorf("%q: %d findings, want %d: %+v", body, len(findings), want, findings)
		}
	}
}
