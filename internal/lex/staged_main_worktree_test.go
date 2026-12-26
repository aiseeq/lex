package lex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// separateGitDir moves the repository of main out of it, leaves core.worktree as asked and returns the new git directory.
func separateGitDir(t *testing.T, main string, withWorktree bool, git func(string, ...string) error) string {
	t.Helper()
	gitDir := filepath.Join(filepath.Dir(main), "store.git")
	if err := git(main, "init", "-q", "--separate-git-dir", gitDir); err != nil {
		t.Fatal(err)
	}
	config := []string{"config", "--file", filepath.Join(gitDir, "config")}
	if err := git(main, append(config, "core.worktree", main)...); err != nil {
		t.Fatal(err)
	}
	if !withWorktree {
		if err := git(main, append(config, "--unset", "core.worktree")...); err != nil {
			t.Fatal(err)
		}
	}
	return gitDir
}

func stageManualEdit(t *testing.T, dir string, git func(string, ...string) error) {
	t.Helper()
	path := filepath.Join(dir, "CLAUDE.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(manualInstruction(string(data))), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = git(dir, "add", "CLAUDE.md"); err != nil {
		t.Fatal(err)
	}
}

// Git lists the git directory as the first worktree of a repository kept apart from its checkout; core.worktree names the checkout.
func TestStagedWorktreeOfSeparateGitDirRefusesManualEdit(t *testing.T) {
	main, worktree, codex, _, git := stagedWorktreeRepo(t)
	separateGitDir(t, main, true, git)
	if err := git(main, "worktree", "repair", worktree); err != nil {
		t.Fatal(err)
	}
	if err := checkIn(t, worktree, codex); err != nil {
		t.Fatalf("clean worktree: %v", err)
	}
	stageManualEdit(t, worktree, git)
	err := checkIn(t, worktree, codex)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(worktree, "CLAUDE.md")) {
		t.Fatalf("expected a refusal of the staged manual edit, got %v", err)
	}
}

// Where git knows no main checkout, the check goes on with the git directory in its place.
func TestStagedWorktreeWithoutMainCheckoutStillChecks(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, main, worktree string, git func(string, ...string) error) (tree, mainRoot string){
		"separate git directory without core.worktree": func(t *testing.T, main, worktree string, git func(string, ...string) error) (string, string) {
			gitDir := separateGitDir(t, main, false, git)
			if err := git(main, "worktree", "repair", worktree); err != nil {
				t.Fatal(err)
			}
			return worktree, gitDir
		},
		"bare": func(t *testing.T, main, _ string, git func(string, ...string) error) (string, string) {
			base := filepath.Dir(main)
			bare, tree := filepath.Join(base, "bare.git"), filepath.Join(base, "bare-tree")
			if err := git(base, "clone", "-q", "--bare", main, bare); err != nil {
				t.Fatal(err)
			}
			if err := git(bare, "worktree", "add", "-q", "-b", "bare-worktree", tree); err != nil {
				t.Fatal(err)
			}
			return tree, bare
		},
	} {
		t.Run(name, func(t *testing.T) {
			main, worktree, codex, _, git := stagedWorktreeRepo(t)
			tree, want := prepare(t, main, worktree, git)
			stageManualEdit(t, tree, git)
			if err := checkIn(t, tree, codex); err != nil {
				t.Fatalf("the output is in no known tree, yet the check failed: %v", err)
			}
			t.Chdir(tree)
			staged, err := readStagedPaths()
			if err != nil {
				t.Fatal(err)
			}
			if staged.mainRoot != resolvePath(want) {
				t.Fatalf("main root %s, want %s", staged.mainRoot, resolvePath(want))
			}
		})
	}
}
