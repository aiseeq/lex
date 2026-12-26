package lex

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/aiseeq/akit/v2/edit"
)

// The spec is read as the sub tool reads it, so the same spec gives the same file through either tool.
func TestSubSpecReadsAsSubTool(t *testing.T) {
	const lf, crlf = "- item one\n  second line\n", "- item one\r\n  second line\r\n"
	const block = "<<<<<<< SEARCH\nitem one\n  second line\n=======\nitem 1\n  line two\n>>>>>>> REPLACE\n"
	allCRLF := strings.ReplaceAll(block, "\n", "\r\n")
	for _, c := range []struct{ name, body, spec, want string }{
		{"divider glued to the new text", lf, "<<<<<<< SEARCH\nitem one\n=======item 1\n>>>>>>> REPLACE\n", "- item 1\n  second line\n"},
		{"LF spec, LF file", lf, block, "- item 1\n  line two\n"},
		{"CRLF spec, LF file", lf, allCRLF, "- item 1\n  line two\n"},
		{"CRLF spec, CRLF file", crlf, allCRLF, "- item 1\r\n  line two\r\n"},
		{"CRLF in some lines is text", crlf, strings.Replace(strings.Replace(block, "item one\n", "item one\r\n", 1), "item 1\n", "item 1\r\n", 1), "- item 1\r\n  line two\r\n"},
		{"CRLF in some lines, LF file", lf, strings.Replace(block, "item one\n", "item one\r\n", 1), ""},
		{"FILE OLD NEW form", lf, "FILE @\nOLD\nitem one\nNEW\nitem 1\n", "- item 1\n  second line\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			codex, outs := subFixture(t, false, []subFrag{{"a/one", "goal", c.body}}, map[string][]string{"a.md": {"a/one"}})
			file := outs["a.md"]
			edits, err := edit.ParseSpecFor(strings.NewReader(strings.ReplaceAll(c.spec, "@", file)), file)
			if err != nil {
				t.Fatal(err)
			}
			if c.want == "" {
				var count *SubCountError
				if err := subRefused(t, codex, file, edits...); !errors.As(err, &count) || count.Found != 0 {
					t.Fatalf("refusal = %v, want found 0", err)
				}
				return
			}
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Sub(codex, file, edits); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if want := bytes.Replace(before, []byte(c.body), []byte(c.want), 1); !bytes.Equal(after, want) {
				t.Fatalf("file = %q, want %q", after, want)
			}
			if direct := edits[0].Apply(before); !bytes.Equal(after, direct) {
				t.Fatalf("file = %q, the sub tool gives %q", after, direct)
			}
			if err := Build(codex, true); err != nil {
				t.Fatalf("build --check: %v", err)
			}
		})
	}
}
