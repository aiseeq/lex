package lex

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type branchFixture struct {
	t                         *testing.T
	codex, main, tree         string
	out, treeOut              string
	manifestPath, fragmentKey string
}

// newBranchFixture makes a project with one built file, committed, and a branch of it in a linked worktree.
func newBranchFixture(t *testing.T, codexInMain bool) *branchFixture {
	t.Helper()
	base := resolvePath(t.TempDir())
	f := &branchFixture{t: t, codex: filepath.Join(base, "codex"), main: filepath.Join(base, "main"), tree: filepath.Join(base, "tree")}
	if codexInMain {
		f.codex = filepath.Join(f.main, "codex")
	}
	f.out, f.treeOut = filepath.Join(f.main, "GUIDE.md"), filepath.Join(f.tree, "GUIDE.md")
	if err := os.MkdirAll(f.main, directoryMode); err != nil {
		t.Fatal(err)
	}
	if err := importData(f.codex, f.out, "GUIDE.md", []byte("# Guide\n\n- One apple.\n- Two pears.\n")); err != nil {
		t.Fatal(err)
	}
	if err := Build(f.codex, false); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(f.codex, "manifest", "*.yaml"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("manifests: %v %v", paths, err)
	}
	f.manifestPath = paths[0]
	mustWrite(t, filepath.Join(f.main, "old.txt"), []byte("old\n"))
	initMissingDiskRepo(t, f.main)
	f.git(f.main, "worktree", "add", "-q", "-b", "side", f.tree)
	return f
}

func (f *branchFixture) git(dir string, args ...string) string {
	f.t.Helper()
	return string(runMissingDiskGit(f.t, dir, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...))
}

func (f *branchFixture) replace(path, old, text string) {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		f.t.Fatalf("%s has no %q", path, old)
	}
	mustWrite(f.t, path, []byte(strings.Replace(string(data), old, text, 1)))
}

// moveCodex changes a rule through the main checkout, as another session would.
func (f *branchFixture) moveCodex() {
	f.t.Helper()
	f.replace(f.out, "One apple", "One green apple")
	if err := Absorb(f.codex, f.out, AbsorbOptions{}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *branchFixture) addLink(target string) {
	f.t.Helper()
	link := "links:\n  - path: " + strconv.Quote(filepath.Join(f.main, "ALIAS.md")) + "\n    target: " + strconv.Quote(target) + "\n"
	f.replace(f.manifestPath, "parts:\n", link+"parts:\n")
}

func (f *branchFixture) check() ([]string, error) {
	return CheckWithWarnings(f.codex, CheckOptions{OutputsUnder: f.main, Tree: f.tree})
}

func (f *branchFixture) wantWarning(path string) {
	f.t.Helper()
	warnings, err := f.check()
	if err != nil {
		f.t.Fatalf("a file the branch has not changed failed the check: %v", err)
	}
	if got := strings.Join(warnings, "\n"); !strings.Contains(got, path+": differs from the codex") {
		f.t.Fatalf("warnings do not name %s: %q", path, got)
	}
}

func (f *branchFixture) wantProblem(path string) {
	f.t.Helper()
	if _, err := f.check(); err == nil || !strings.Contains(err.Error(), path) {
		f.t.Fatalf("check error = %v, want a problem with %s", err, path)
	}
}

func TestCheckTreeWarnsWhenOnlyTheCodexMoved(t *testing.T) {
	for name, act := range map[string]func(f *branchFixture) string{
		"build uncommitted in the main checkout": func(f *branchFixture) string { f.moveCodex(); return f.treeOut },
		"build committed in the main checkout": func(f *branchFixture) string {
			f.moveCodex()
			f.git(f.main, "commit", "-qam", "guide")
			return f.treeOut
		},
		"branch changed another file": func(f *branchFixture) string {
			f.moveCodex()
			mustWrite(f.t, filepath.Join(f.tree, "old.txt"), []byte("new\n"))
			f.git(f.tree, "commit", "-qam", "other")
			return f.treeOut
		},
		"branch taken from an upstream ahead of the main checkout": func(f *branchFixture) string {
			branch := strings.TrimSpace(f.git(f.main, "branch", "--show-current"))
			f.git(f.main, "init", "-q", "--bare", f.main+".git")
			f.git(f.main, "remote", "add", "origin", f.main+".git")
			f.moveCodex()
			f.git(f.main, "commit", "-qam", "guide")
			f.git(f.main, "push", "-qu", "origin", branch)
			f.replace(f.out, "Two pears", "Two ripe pears")
			if err := Absorb(f.codex, f.out, AbsorbOptions{}); err != nil {
				f.t.Fatal(err)
			}
			f.git(f.main, "reset", "-q", "--hard", "HEAD~")
			f.git(f.tree, "reset", "-q", "--hard", "origin/"+branch)
			return f.treeOut
		},
		"new manifest": func(f *branchFixture) string {
			if err := importData(f.codex, filepath.Join(f.main, "NEW.md"), "NEW.md", []byte("# New\n\nText.\n")); err != nil {
				f.t.Fatal(err)
			}
			return filepath.Join(f.tree, "NEW.md")
		},
		"checkout with converted line ends": func(f *branchFixture) string {
			mustWrite(f.t, filepath.Join(f.main, ".gitattributes"), []byte("GUIDE.md text eol=crlf\n"))
			f.git(f.main, "add", ".gitattributes")
			f.git(f.main, "commit", "-qm", "attributes")
			mustRemove(f.t, f.treeOut)
			f.git(f.tree, "reset", "-q", "--hard", f.mainHead())
			f.replace(f.treeOut, "One apple.\r\n", "One apple.\r\n") // the checkout has converted the file
			f.moveCodex()
			return f.treeOut
		},
		"new link": func(f *branchFixture) string { f.addLink("GUIDE.md"); return filepath.Join(f.tree, "ALIAS.md") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newBranchFixture(t, false)
			f.wantWarning(act(f))
		})
	}
}

func TestCheckTreeFailsWhenTheBranchChangedTheFile(t *testing.T) {
	edit := func(f *branchFixture) { f.replace(f.treeOut, "Two pears", "Two plums") }
	for name, act := range map[string]func(f *branchFixture){
		"edited on disk":  edit,
		"edited, staged":  func(f *branchFixture) { edit(f); f.git(f.tree, "add", ".") },
		"edited, commit":  func(f *branchFixture) { edit(f); f.git(f.tree, "commit", "-qam", "edit") },
		"deleted on disk": func(f *branchFixture) { mustRemove(f.t, f.treeOut) },
		"deleted, commit": func(f *branchFixture) { f.git(f.tree, "rm", "-q", "GUIDE.md"); f.git(f.tree, "commit", "-qm", "rm") },
		"edit committed, disk put back": func(f *branchFixture) {
			edit(f)
			f.git(f.tree, "commit", "-qam", "edit")
			f.replace(f.treeOut, "Two plums", "Two pears")
		},
		"edit staged, disk put back": func(f *branchFixture) {
			edit(f)
			f.git(f.tree, "add", ".")
			f.replace(f.treeOut, "Two plums", "Two pears")
		},
		"edit pushed to the upstream of the branch": func(f *branchFixture) {
			edit(f)
			f.git(f.tree, "commit", "-qam", "edit")
			f.git(f.main, "init", "-q", "--bare", f.main+".git")
			f.git(f.main, "remote", "add", "origin", f.main+".git")
			f.git(f.tree, "push", "-qu", "origin", "side")
		},
		"hidden from git status": func(f *branchFixture) {
			f.git(f.tree, "update-index", "--skip-worktree", "GUIDE.md")
			edit(f)
		},
		"made executable": func(f *branchFixture) {
			if err := os.Chmod(f.treeOut, 0o755); err != nil {
				f.t.Fatal(err)
			}
		},
		"replaced by a symlink": func(f *branchFixture) {
			mustRemove(f.t, f.treeOut)
			if err := os.Symlink(f.out+".missing", f.treeOut); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		for _, moved := range []bool{false, true} {
			t.Run(name+"/codex moved "+strconv.FormatBool(moved), func(t *testing.T) {
				f := newBranchFixture(t, false)
				if moved {
					f.moveCodex()
				}
				act(f)
				if !moved && (strings.HasSuffix(name, "disk put back") || name == "made executable") {
					return // the text on disk equals the build
				}
				f.wantProblem(f.treeOut)
			})
		}
	}
}

func TestCheckTreeFailsOnALinkTheBranchChanged(t *testing.T) {
	for name, act := range map[string]func(f *branchFixture, link string){
		"deleted":          func(f *branchFixture, link string) { mustRemove(f.t, link) },
		"replaced by file": func(f *branchFixture, link string) { mustRemove(f.t, link); mustWrite(f.t, link, []byte("text\n")) },
		"points elsewhere": func(f *branchFixture, link string) {
			mustRemove(f.t, link)
			if err := os.Symlink("old.txt", link); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBranchFixture(t, false)
			f.addLink("GUIDE.md")
			if err := os.Symlink("GUIDE.md", filepath.Join(f.main, "ALIAS.md")); err != nil {
				t.Fatal(err)
			}
			f.git(f.main, "add", ".")
			f.git(f.main, "commit", "-qm", "link")
			f.git(f.tree, "merge", "-q", "--ff-only", f.mainHead())
			link := filepath.Join(f.tree, "ALIAS.md")
			act(f, link)
			f.wantProblem(link)
		})
	}
}

func (f *branchFixture) mainHead() string {
	return strings.TrimSpace(f.git(f.main, "rev-parse", "HEAD"))
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestCheckTreeFailsWhereTheBranchCannotBeTold(t *testing.T) {
	t.Run("codex in the branch", func(t *testing.T) {
		f := newBranchFixture(t, true)
		f.moveCodex()
		f.git(f.main, "add", ".")
		f.git(f.main, "commit", "-qm", "rule")
		f.git(f.tree, "checkout", "-q", f.mainHead(), "--", "codex")
		_, err := CheckWithWarnings(filepath.Join(f.tree, "codex"), CheckOptions{OutputsUnder: f.main, Tree: f.tree})
		if err == nil || !strings.Contains(err.Error(), f.treeOut) {
			t.Fatalf("the branch changed a fragment without the build: %v", err)
		}
	})
	t.Run("codex in the main checkout", func(t *testing.T) {
		f := newBranchFixture(t, true)
		f.moveCodex()
		if _, err := f.check(); err == nil || !strings.Contains(err.Error(), f.treeOut) {
			t.Fatalf("the repository holds the fragments, but the stale build passed: %v", err)
		}
	})
	t.Run("codex in a third worktree", func(t *testing.T) {
		f := newBranchFixture(t, true)
		third := filepath.Join(filepath.Dir(f.main), "third")
		f.git(f.main, "worktree", "add", "-q", "-b", "third", third)
		f.moveCodex()
		if err := os.CopyFS(filepath.Join(third, "moved"), os.DirFS(f.codex)); err != nil {
			t.Fatal(err)
		}
		_, err := CheckWithWarnings(filepath.Join(third, "moved"), CheckOptions{OutputsUnder: f.main, Tree: f.tree})
		if err == nil || !strings.Contains(err.Error(), f.treeOut) {
			t.Fatalf("the repository holds the fragments, but the stale build passed: %v", err)
		}
	})
	t.Run("directory replaced by a symlink", func(t *testing.T) {
		f := newBranchFixture(t, false)
		out := filepath.Join(f.main, "dir", "RULES.md")
		if err := importData(f.codex, out, "RULES.md", []byte("# Rules\n\nText.\n")); err != nil {
			t.Fatal(err)
		}
		if err := Build(f.codex, false); err != nil {
			t.Fatal(err)
		}
		f.git(f.main, "add", ".")
		f.git(f.main, "commit", "-qm", "rules")
		f.git(f.tree, "reset", "-q", "--hard", f.mainHead())
		dir := filepath.Join(f.tree, "dir")
		if err := errors.Join(os.Rename(dir, dir+"2"), os.Symlink("dir2", dir)); err != nil {
			t.Fatal(err)
		}
		f.wantProblem(dir + ": refusing to read through symlink")
	})
	t.Run("copy outside Git", func(t *testing.T) {
		f := newBranchFixture(t, false)
		data, err := os.ReadFile(f.out)
		if err != nil {
			t.Fatal(err)
		}
		f.moveCodex()
		copied := resolvePath(t.TempDir())
		mustWrite(t, filepath.Join(copied, "GUIDE.md"), data)
		if _, err := CheckWithWarnings(f.codex, CheckOptions{OutputsUnder: f.main, Tree: copied}); err == nil {
			t.Fatal("a stale copy outside Git passed")
		}
	})
	t.Run("no common commit", func(t *testing.T) {
		f := newBranchFixture(t, false)
		f.git(f.tree, "checkout", "-q", "--orphan", "alone")
		f.git(f.tree, "commit", "-qm", "alone")
		f.moveCodex()
		if _, err := f.check(); err == nil || !strings.Contains(err.Error(), "cannot tell whether this branch changed the file") {
			t.Fatalf("check without a branch point: %v", err)
		}
	})
	t.Run("main checkout without --tree", func(t *testing.T) {
		f := newBranchFixture(t, false)
		f.replace(f.out, "Two pears", "Two plums")
		if _, err := CheckWithWarnings(f.codex, CheckOptions{OutputsUnder: f.main}); err == nil {
			t.Fatal("a manual edit in the main checkout passed")
		}
	})
}

// An answer with an empty path is refused where it is read, not passed on as an empty git directory.
func TestLinkedWorktreeRefusesEmptyPathFromGit(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nprintf '/w\\n\\n/m/.git\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := linkedWorktreeAt(t.TempDir()); err == nil || !strings.Contains(err.Error(), "path 2 is empty") {
		t.Fatalf("linkedWorktreeAt with an empty path in git's answer: %v", err)
	}
}
