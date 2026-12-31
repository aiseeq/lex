package lex

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// itemFixture has a list and a paragraph in main.md; the second item is also in other.md.
func itemFixture(t *testing.T) (codex, main, other string) {
	t.Helper()
	codex, paths := subFixture(t, false, []subFrag{
		{"g/top-1", "g", "# Garden\n\n"},
		{"g/fig-1", "g", "- Water the fig.\n"},
		{"g/plum-1", "g", "- Prune the plum.\n"},
		{"g/pear-1", "g", "- Pick the pear.\n\n\n"},
		{"g/end-1", "g", "Close the gate.\n"},
	}, map[string][]string{
		"main.md":  {"g/top-1", "g/fig-1", "g/plum-1", "g/pear-1", "g/end-1"},
		"other.md": {"g/plum-1"},
	})
	return codex, paths["main.md"], paths["other.md"]
}

func builtText(t *testing.T, file string) string {
	t.Helper()
	_, text, _ := strings.Cut(readText(t, file), "\n")
	return text
}

func wantItems(t *testing.T, codex, file, want string) {
	t.Helper()
	if got := builtText(t, file); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	if _, err := CheckWithWarnings(codex, CheckOptions{}); err != nil {
		t.Errorf("check: %v", err)
	}
}

func TestItemKeepsTheBlankLinesOfTheFile(t *testing.T) {
	const top, fig, plum, pear, end = "# Garden\n\n", "- Water the fig.\n", "- Prune the plum.\n", "- Pick the pear.\n\n\n", "Close the gate.\n"
	for name, c := range map[string]struct {
		change ItemChange
		want   string
	}{
		"add in the list":        {ItemChange{Action: ItemAdd, Text: "\n- New.\n\n", Anchor: "fig."}, top + fig + "- New.\n" + plum + pear + end},
		"add after the list":     {ItemChange{Action: ItemAdd, Text: "New.", Anchor: "the pear"}, top + fig + plum + pear + "New.\n\n\n" + end},
		"add under a heading":    {ItemChange{Action: ItemAdd, Text: "- New.", Anchor: "Garden"}, top + "- New.\n" + fig + plum + pear + end},
		"add at the end":         {ItemChange{Action: ItemAdd, Text: "New.", Anchor: "g/end-1"}, top + fig + plum + pear + "Close the gate.\n\nNew.\n"},
		"delete the last in gap": {ItemChange{Action: ItemDelete, Item: "the gate"}, top + fig + plum + "- Pick the pear.\n"},
		"move out of the list":   {ItemChange{Action: ItemMove, Item: "the fig", Anchor: "the gate"}, top + plum + pear + "Close the gate.\n\n- Water the fig.\n"},
		"move to its own place":  {ItemChange{Action: ItemMove, Item: "the fig", Anchor: "the plum", Before: true}, top + fig + plum + pear + end},
	} {
		t.Run(name, func(t *testing.T) {
			codex, main, other := itemFixture(t)
			before := readText(t, other)
			if _, err := Item(codex, main, c.change); err != nil {
				t.Fatal(err)
			}
			wantItems(t, codex, main, c.want)
			if readText(t, other) != before {
				t.Error("the other file changed")
			}
		})
	}
}

// A file that has its lists right under the text above them keeps that style.
func TestItemAddOnTopOfATightList(t *testing.T) {
	for _, top := range []string{"# Garden\n", "In the garden:\n"} {
		codex, paths := subFixture(t, false, []subFrag{{"g/top-1", "g", top}, {"g/fig-1", "g", "- Water the fig.\n"}},
			map[string][]string{"main.md": {"g/top-1", "g/fig-1"}})
		if _, err := Item(codex, paths["main.md"], ItemChange{Action: ItemAdd, Text: "- New.", Anchor: "g/top-1"}); err != nil {
			t.Fatal(err)
		}
		wantItems(t, codex, paths["main.md"], top+"- New.\n- Water the fig.\n")
	}
}

func TestItemDeleteKeepsAFragmentOfAnotherFile(t *testing.T) {
	codex, main, other := itemFixture(t)
	if _, err := Item(codex, main, ItemChange{Action: ItemDelete, Item: "g/plum-1"}); err != nil {
		t.Fatal(err)
	}
	fragText(t, codex, "g/plum-1")
	wantItems(t, codex, other, "- Prune the plum.\n")
	if _, err := Item(codex, main, ItemChange{Action: ItemDelete, Item: "g/fig-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fragmentPath(codex, "g/fig-1")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the fragment of a deleted item stays: %v", err)
	}
	wantItems(t, codex, main, "# Garden\n\n- Pick the pear.\n\n\nClose the gate.\n")
}

func TestItemRefusesAndWritesNothing(t *testing.T) {
	field := func(name, value string) []ItemField { return []ItemField{{name, value}} }
	for name, c := range map[string]struct {
		change ItemChange
		want   string
	}{
		"unknown item":          {ItemChange{Action: ItemDelete, Item: "the kiwi"}, "no item has"},
		"text of several items": {ItemChange{Action: ItemDelete, Item: "- P"}, "2 times (lines [5 6])"},
		"text across items":     {ItemChange{Action: ItemDelete, Item: "fig.\n- Prune"}, "spans 2 items"},
		"header line":           {ItemChange{Action: ItemDelete, Item: "lex: "}, "lex header line"},
		"two new items":         {ItemChange{Action: ItemAdd, Text: "- a\n- b", Anchor: "fig"}, "is 2 items"},
		"nested new item":       {ItemChange{Action: ItemAdd, Text: "  - a", Anchor: "fig"}, "starts with a space"},
		"empty new item":        {ItemChange{Action: ItemAdd, Text: " \n", Anchor: "fig"}, "is empty"},
		"shared item above":     {ItemChange{Action: ItemAdd, Text: "New.", Anchor: "plum"}, "other.md"},
		"next to itself":        {ItemChange{Action: ItemMove, Item: "fig", Anchor: "g/fig-1"}, "next to itself"},
		"field of two lines":    {ItemChange{Action: ItemSet, Item: "fig", Fields: field("цель", "a\nb")}, "one line"},
		"field of a line break": {ItemChange{Action: ItemSet, Item: "fig", Fields: field("цель", "\n")}, "one line"},
		"unknown kind":          {ItemChange{Action: ItemSet, Item: "fig", Fields: field("вид", "other")}, "вид is one of"},
	} {
		t.Run(name, func(t *testing.T) {
			codex, main, _ := itemFixture(t)
			root := filepath.Dir(codex)
			before := string(treeBytes(t, root))
			_, err := Item(codex, main, c.change)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
			if string(treeBytes(t, root)) != before {
				t.Error("a refusal wrote files")
			}
		})
	}
}

func TestItemSetChangesOnlyTheNamedFields(t *testing.T) {
	codex, main, other := itemFixture(t)
	set := func(fields ...ItemField) string {
		t.Helper()
		if _, err := Item(codex, main, ItemChange{Action: ItemSet, Item: "g/plum-1", Fields: fields}); err != nil {
			t.Fatal(err)
		}
		return fragText(t, codex, "g/plum-1")
	}
	const start = "---\nid: g/plum-1\nцель: "
	if got := set(ItemField{"цель", "more fruit"}, ItemField{"вид", "шаг"}); got != start+"more fruit\nоснование: тест\nснять_когда: тест\nвид: шаг\n---\n- Prune the plum.\n" {
		t.Errorf("fragment = %q", got)
	}
	if got := set(ItemField{"цель", ""}, ItemField{"вид", ""}); got != start+"\nоснование: тест\nснять_когда: тест\n---\n- Prune the plum.\n" {
		t.Errorf("fragment after clearing = %q", got)
	}
	wantItems(t, codex, other, "- Prune the plum.\n")
}

// Every write and deletion of an edit fails in turn, before it and halfway; each time all the files are as they were.
func TestItemPutsEverythingBackAfterAFailedWrite(t *testing.T) {
	disk := subDisk
	t.Cleanup(func() { subDisk = disk })
	broken := errors.New("disk is full")
	for name, change := range map[string]ItemChange{
		"add":    {Action: ItemAdd, Text: "New.", Anchor: "the pear"},
		"delete": {Action: ItemDelete, Item: "Close the gate."},
		"move":   {Action: ItemMove, Item: "g/end-1", Anchor: "Garden"},
	} {
		for _, halfway := range []bool{false, true} {
			for failAt := 1; ; failAt++ {
				subDisk = disk
				codex, main, _ := itemFixture(t)
				root := filepath.Dir(codex)
				code := filepath.Join(root, "code.go")
				mustWrite(t, code, []byte("package code\n"))
				end := fragmentPath(codex, "g/end-1")
				linked := strings.Replace(readText(t, end), "снять_когда: тест\n", "снять_когда: тест\nкод: "+code+"\n", 1)
				mustWrite(t, end, []byte(linked))
				if err := BuildWithOptions(codex, BuildOptions{Force: true}); err != nil {
					t.Fatal(err)
				}
				before := string(treeBytes(t, root))
				calls := 0
				subDisk.write = func(path string, data []byte, mode os.FileMode) error {
					if calls++; calls != failAt {
						return disk.write(path, data, mode)
					}
					if halfway {
						mustWrite(t, path, data[:len(data)/2])
					}
					return broken
				}
				subDisk.remove = func(path string) error {
					if calls++; calls != failAt {
						return disk.remove(path)
					}
					if halfway {
						if err := disk.remove(path); err != nil {
							return err
						}
					}
					return broken
				}
				_, err := Item(codex, main, change)
				if calls < failAt {
					if err != nil || failAt < 4 {
						t.Errorf("%s: %d writes, err = %v", name, calls, err)
					}
					break
				}
				if !errors.Is(err, broken) {
					t.Errorf("%s, write %d: err = %v", name, failAt, err)
				}
				if string(treeBytes(t, root)) != before {
					t.Errorf("%s, write %d, halfway %v: files stay changed", name, failAt, halfway)
				}
			}
		}
	}
}

func TestItemOnAWorktreeCopy(t *testing.T) {
	f := newBranchFixture(t, false)
	add := func(text string) error {
		_, err := Item(f.codex, f.treeOut, ItemChange{Action: ItemAdd, Text: text, Anchor: "One apple."})
		return err
	}
	f.must(add("- Added in the branch."))
	f.wantBoth("- One apple.\n- Added in the branch.\n- Two pears.\n")
	mustWrite(t, f.treeOut, []byte(readText(t, f.treeOut)+"\nBy hand.\n"))
	f.wantRefusal(func() error { return add("- Again.") }, "lex absorb")
}

func TestItemPutsEverythingBackWhenTheWorktreeCopyFails(t *testing.T) {
	f := newBranchFixture(t, false)
	disk := subDisk
	t.Cleanup(func() { subDisk = disk })
	subDisk.write = func(path string, data []byte, mode os.FileMode) error {
		if path == f.treeOut {
			return errors.New("disk is full")
		}
		return disk.write(path, data, mode)
	}
	f.wantRefusal(func() error {
		_, err := Item(f.codex, f.treeOut, ItemChange{Action: ItemDelete, Item: "One apple."})
		return err
	}, "disk is full")
}

func TestItemRestoresTheModeOfADeletedFragment(t *testing.T) {
	codex, main, _ := itemFixture(t)
	path := fragmentPath(codex, "g/fig-1")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	disk := subDisk
	t.Cleanup(func() { subDisk = disk })
	subDisk.remove = func(path string) error { return errors.Join(disk.remove(path), errors.New("broken")) }
	if _, err := Item(codex, main, ItemChange{Action: ItemDelete, Item: "g/fig-1"}); err == nil {
		t.Fatal("no error")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Errorf("the fragment came back as %v, %v", info, err)
	}
}

func TestItemAddKeepsLineBreaksAndSpaces(t *testing.T) {
	for name, c := range map[string]struct{ last, text, want string }{
		"spaces":              {"- Water the fig.\n", "\n- New.  \n\n", "# Garden\n- Water the fig.\n- New.  \n"},
		"CRLF":                {"- Water the fig.\r\n", "- New.\n  - Nested.", "# Garden\r\n- Water the fig.\r\n- New.\r\n  - Nested.\r\n"},
		"CRLF, no line break": {"- Water the fig.", "- New.", "# Garden\r\n- Water the fig.\r\n- New."},
	} {
		t.Run(name, func(t *testing.T) {
			top, _, _ := strings.Cut(c.want, "- ")
			codex, paths := subFixture(t, false, []subFrag{{"g/top-1", "g", top}, {"g/fig-1", "g", c.last}},
				map[string][]string{"main.md": {"g/top-1", "g/fig-1"}})
			if _, err := Item(codex, paths["main.md"], ItemChange{Action: ItemAdd, Text: c.text, Anchor: "g/fig-1"}); err != nil {
				t.Fatal(err)
			}
			wantItems(t, codex, paths["main.md"], c.want)
		})
	}
}

func TestTextEndKeepsSpacesOfTheLastLine(t *testing.T) {
	for body, want := range map[string]string{"a  \n\n": "a  ", "a\r\n\r\n": "a", "a": "a", "a\n \n": "a", "a\n  b \n": "a\n  b "} {
		if got := body[:textEnd([]byte(body))]; got != want {
			t.Errorf("textEnd(%q) = %q, want %q", body, got, want)
		}
	}
	if head, tail := blankEnds([]byte("\n \nb\n\n")); !slices.Equal([]int{head, tail}, []int{2, 2}) {
		t.Errorf("blankEnds = %d, %d", head, tail)
	}
}
