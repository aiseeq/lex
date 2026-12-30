package lex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiseeq/akit/v2/edit"
)

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wantBoth checks that the copy and the main output have the text and that the codex builds it.
func (f *branchFixture) wantBoth(text string) {
	f.t.Helper()
	for _, path := range []string{f.out, f.treeOut} {
		if got := readText(f.t, path); !strings.Contains(got, text) {
			f.t.Errorf("%s = %q, want %q in it", path, got, text)
		}
	}
	if readText(f.t, f.out) != readText(f.t, f.treeOut) {
		f.t.Error("the copy differs from the main output")
	}
	if _, err := CheckWithWarnings(f.codex, CheckOptions{}); err != nil {
		f.t.Errorf("check after the edit: %v", err)
	}
}

// wantRefusal runs act and checks that it fails with every text of names and writes nothing.
func (f *branchFixture) wantRefusal(act func() error, names ...string) {
	f.t.Helper()
	state := func() string {
		return string(treeBytes(f.t, f.codex)) + readText(f.t, f.out) + readText(f.t, f.treeOut)
	}
	before := state()
	err := act()
	if err == nil {
		f.t.Fatal("the edit was accepted")
	}
	for _, name := range names {
		if !strings.Contains(err.Error(), name) {
			f.t.Errorf("refusal does not say %q: %v", name, err)
		}
	}
	if state() != before {
		f.t.Errorf("a refusal wrote files: %v", err)
	}
}

func (f *branchFixture) absorbCopy() error {
	_, err := AbsorbWithPaths(f.codex, f.treeOut, AbsorbOptions{DraftDir: f.codex})
	return err
}

func (f *branchFixture) subCopy(old, text string) error {
	_, err := Sub(f.codex, f.treeOut, []edit.Edit{{Old: old, New: text, Want: 1, Origin: "test"}})
	return err
}

func (f *branchFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func TestAbsorbTakesTheEditOfAWorktreeCopy(t *testing.T) {
	for name, prepare := range map[string]func(f *branchFixture){
		"uncommitted": func(*branchFixture) {},
		"committed":   func(f *branchFixture) { f.git(f.tree, "commit", "-qam", "edit") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newBranchFixture(t, false)
			f.replace(f.treeOut, "- Two pears.\n", "- Two ripe pears.\n- A kiwi.\n")
			prepare(f)
			f.must(f.absorbCopy())
			f.wantBoth("- Two ripe pears.\n- A kiwi.\n")
		})
	}
}

func TestSubEditsAWorktreeCopyAgainAndAgain(t *testing.T) {
	f := newBranchFixture(t, false)
	f.must(f.subCopy("Two pears", "Two ripe pears"))
	f.must(f.subCopy("Two ripe pears", "Two soft pears"))
	f.wantBoth("Two soft pears")
}

func TestAbsorbTakesASecondEditOnlyAfterACommit(t *testing.T) {
	f := newBranchFixture(t, false)
	f.replace(f.treeOut, "Two pears", "Two ripe pears")
	f.must(f.absorbCopy())
	f.replace(f.treeOut, "Two ripe pears", "Two soft pears")
	f.wantRefusal(f.absorbCopy, "commit it and repeat")
	f.replace(f.treeOut, "Two soft pears", "Two ripe pears")
	f.git(f.tree, "commit", "-qam", "edit")
	f.replace(f.treeOut, "Two ripe pears", "Two soft pears")
	f.must(f.absorbCopy())
	f.wantBoth("Two soft pears")
}

// The copy got a line of another session from lex, lost it in a git checkout, and the item next to that line moved.
func TestAbsorbDoesNotTakeARolledBackLineForADeletion(t *testing.T) {
	f := newBranchFixture(t, false)
	f.replace(f.out, "- One apple.\n", "- One apple.\n- A foreign kiwi.\n")
	f.must(Absorb(f.codex, f.out, AbsorbOptions{}))
	f.must(f.absorbCopy())
	f.wantBoth("A foreign kiwi")
	f.git(f.tree, "checkout", "-q", "--", "GUIDE.md")
	f.replace(f.treeOut, "- One apple.\n- Two pears.\n", "- Two pears.\n- One apple.\n")
	f.wantRefusal(f.absorbCopy, f.out)
}

// The branch committed the current build, then its file went back to the branch point.
func TestAbsorbUpdatesACopyPutBackToTheBranchPoint(t *testing.T) {
	f := newBranchFixture(t, false)
	start := f.git(f.tree, "rev-parse", "HEAD")
	f.moveCodex()
	f.must(f.absorbCopy())
	f.git(f.tree, "commit", "-qam", "refresh")
	f.git(f.tree, "checkout", "-q", strings.TrimSpace(start), "--", "GUIDE.md")
	f.wantRefusal(func() error { return f.subCopy("Two pears", "Two ripe pears") }, "lex absorb --codex")
	f.must(f.absorbCopy())
	f.wantBoth("One green apple")
}

func TestWorktreeCopyIsRefusedWhenItsStartIsUnknown(t *testing.T) {
	t.Run("the codex moved", func(t *testing.T) {
		f := newBranchFixture(t, false)
		f.moveCodex()
		f.wantRefusal(func() error { return f.subCopy("Two pears", "Two ripe pears") }, "lex absorb --codex")
		f.replace(f.treeOut, "Two pears", "Two ripe pears")
		f.wantRefusal(f.absorbCopy, f.out, "One green apple")
	})
	t.Run("manual edit in the main checkout", func(t *testing.T) {
		f := newBranchFixture(t, false)
		f.replace(f.out, "One apple", "One green apple")
		f.wantRefusal(func() error { return f.subCopy("Two pears", "Two ripe pears") }, f.out)
		f.replace(f.treeOut, "Two pears", "Two ripe pears")
		f.wantRefusal(f.absorbCopy, f.out)
	})
	t.Run("codex in the repository", func(t *testing.T) {
		f := newBranchFixture(t, true)
		f.replace(f.treeOut, "Two pears", "Two ripe pears")
		f.wantRefusal(f.absorbCopy, "carry the edit into "+f.out)
	})
	t.Run("force", func(t *testing.T) {
		f := newBranchFixture(t, false)
		f.replace(f.treeOut, "Two pears", "Two ripe pears")
		f.wantRefusal(func() error { return Absorb(f.codex, f.treeOut, AbsorbOptions{Force: true}) }, "--force")
	})
	t.Run("absorb itself refuses", func(t *testing.T) {
		f := newBranchFixture(t, false)
		f.replace(f.treeOut, "- One apple.\n- Two pears.\n", "- One of each.\n")
		f.wantRefusal(f.absorbCopy, "boundary conflict", "the edit stays in "+f.treeOut)
	})
	t.Run("not an output", func(t *testing.T) {
		f := newBranchFixture(t, false)
		other := filepath.Join(f.tree, "old.txt")
		f.wantRefusal(func() error { return Absorb(f.codex, other, AbsorbOptions{}) }, other+": no manifest output")
	})
	t.Run("copy that cannot be written", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes read-only files")
		}
		f := newBranchFixture(t, false)
		f.must(os.Chmod(f.treeOut, 0o444))
		f.wantRefusal(func() error { return f.subCopy("Two pears", "Two ripe pears") }, f.treeOut)
	})
}

func TestCheckAdvisesAbsorbOnTheWorktreeCopy(t *testing.T) {
	f := newBranchFixture(t, false)
	f.replace(f.treeOut, "Two pears", "Two ripe pears")
	_, err := f.check()
	if err == nil {
		t.Fatal("an edited copy passed the check")
	}
	command := "lex absorb --codex " + ShellQuoteArg(f.codex) + " " + ShellQuoteArg(f.treeOut) + "`"
	if !strings.Contains(err.Error(), command) || strings.Contains(err.Error(), "carry the edit into") {
		t.Fatalf("advice is not %s: %v", command, err)
	}
	f.must(f.absorbCopy())
	if _, err := f.check(); err != nil {
		t.Fatalf("check after the advice: %v", err)
	}
}
