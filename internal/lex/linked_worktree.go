package lex

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/aiseeq/akit/v2/gitroot"
)

// errNotLinkedWorktree says that a directory is in a main checkout or outside Git.
var errNotLinkedWorktree = errors.New("not in a linked worktree")

// linkedWorktree is a linked worktree and the main checkout of its repository.
type linkedWorktree struct {
	root, gitDir, commonDir, mainRoot string
}

// linkedWorktreeAt finds the linked worktree that holds dir, or returns errNotLinkedWorktree.
func linkedWorktreeAt(dir string) (tree linkedWorktree, err error) {
	out, err := gitOutput(dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		if gitFoundNoRepository(err) {
			return linkedWorktree{}, errNotLinkedWorktree
		}
		return linkedWorktree{}, fmt.Errorf("find the worktree of %s: %w", dir, err)
	}
	paths, err := gitroot.ParseRevParsePaths(out, 3)
	if err != nil {
		return linkedWorktree{}, fmt.Errorf("find the worktree of %s: unexpected git answer %q: %w", dir, out, err)
	}
	tree.root, tree.gitDir, tree.commonDir = filepath.Clean(paths[0]), paths[1], filepath.Clean(paths[2])
	tree.mainRoot, err = gitroot.MainWorktreePath(tree.root, tree.gitDir, tree.commonDir, func(args ...string) (string, error) {
		return gitLine(tree.root, args...)
	})
	if err != nil {
		return linkedWorktree{}, fmt.Errorf("find the main checkout of %s: %w", tree.root, err)
	}
	if filepath.Clean(tree.mainRoot) == tree.root {
		return linkedWorktree{}, errNotLinkedWorktree
	}
	return tree, nil
}

// holds reports whether dir is under this worktree or the main checkout, or in any worktree of the same repository.
func (t linkedWorktree) holds(dir string) (bool, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false, fmt.Errorf("%s: resolve path: %w", dir, err)
	}
	abs = resolvePath(abs)
	for _, root := range []string{t.root, t.mainRoot} {
		if inside, err := pathUnder(abs, resolvePath(root)); err != nil || inside {
			return inside, err
		}
	}
	out, err := gitLine(abs, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if gitFoundNoRepository(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find the repository of %s: %w", dir, err)
	}
	return filepath.Clean(out) == t.commonDir, nil
}

func gitFoundNoRepository(err error) bool {
	exit, ok := errors.AsType[*exec.ExitError](err)
	return ok && exit.ExitCode() == 128 && strings.Contains(strings.ToLower(string(exit.Stderr)), "not a git repository")
}

// branchPoint returns the later of the merge bases with the main checkout and with the upstream of its branch.
// The upstream of the worktree's own branch does not count: after a push it equals HEAD.
func (t linkedWorktree) branchPoint() (string, error) {
	mainHead, err := gitLine(t.mainRoot, "rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("read the main checkout HEAD: %w", err)
	}
	base, err := gitLine(t.root, "merge-base", "HEAD", mainHead)
	if err != nil {
		return "", fmt.Errorf("merge base with the main checkout: %w", err)
	}
	upstream, err := gitLine(t.mainRoot, "for-each-ref", "--format=%(if)%(HEAD)%(then)%(upstream)%(end)", "refs/heads")
	if err != nil {
		return "", fmt.Errorf("read the upstream of the main checkout: %w", err)
	}
	if upstream = strings.TrimSpace(upstream); upstream == "" {
		return base, nil
	}
	if ref, err := gitLine(t.mainRoot, "for-each-ref", "--format=%(objectname)", upstream); err != nil || ref == "" {
		return base, err
	}
	other, err := gitLine(t.root, "merge-base", "HEAD", upstream)
	if err != nil {
		return "", fmt.Errorf("merge base with %s: %w", upstream, err)
	}
	common, err := gitLine(t.root, "merge-base", base, other)
	if err != nil {
		return "", fmt.Errorf("compare the merge bases: %w", err)
	}
	switch common {
	case base:
		return other, nil
	case other:
		return base, nil
	}
	return "", fmt.Errorf("the merge bases with the main checkout (%s) and with %s (%s) have diverged", base, upstream, other)
}

// branchFiles tells which files of a checked tree its branch has changed. With err set to errNotLinkedWorktree there is no
// branch to compare with, and every file counts as changed.
type branchFiles struct {
	codex, tree string
	loaded      bool
	root, point string
	err         error
}

// newBranchFiles compares nothing when there is no tree, or the codex is in a worktree of its repository: the branch then
// changes the fragments itself.
func newBranchFiles(codex, tree string) *branchFiles {
	if tree == "" {
		return &branchFiles{loaded: true, err: errNotLinkedWorktree}
	}
	return &branchFiles{codex: codex, tree: tree}
}

func (b *branchFiles) load() {
	b.loaded = true
	linked, err := linkedWorktreeAt(b.tree)
	if err != nil {
		b.err = err
		return
	}
	sameRepository, err := linked.holds(b.codex)
	if err != nil {
		b.err = err
		return
	}
	if sameRepository {
		b.err = errNotLinkedWorktree
		return
	}
	b.root = linked.root
	b.point, b.err = linked.branchPoint()
}

// unchanged reports whether path is the same as at the branch point, or absent there too, in the last commit of the
// branch, in the index and on disk.
func (b *branchFiles) unchanged(path string) (bool, error) {
	if !b.loaded {
		b.load()
	}
	if errors.Is(b.err, errNotLinkedWorktree) {
		return false, nil
	}
	if b.err != nil {
		return false, b.err
	}
	rel, err := filepath.Rel(b.root, path)
	if err != nil {
		return false, fmt.Errorf("find %s in the worktree: %w", path, err)
	}
	spec := ":(top,literal)" + filepath.ToSlash(rel)
	for _, args := range [][]string{
		{"diff-tree", "-r", "--name-only", b.point, "HEAD", "--", spec},
		{"diff-index", "--cached", "--name-only", b.point, "--", spec},
	} {
		if changed, err := gitOutput(b.root, args...); err != nil || changed != "" {
			return false, err
		}
	}
	entry, err := gitOutput(b.root, "ls-tree", "-z", b.point, "--", spec)
	if err != nil {
		return false, err
	}
	same, err := b.diskMatches(path, rel, strings.Fields(entry))
	if err != nil {
		return false, fmt.Errorf("compare with the branch point: %w", err)
	}
	return same, nil
}

// diskMatches compares path on disk with its ls-tree entry (mode, type, object, name), empty when the commit has no such
// path. A file read through a symlink to a directory does not match: git keeps the directory.
func (b *branchFiles) diskMatches(path, rel string, entry []string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return len(entry) == 0, nil
	}
	if err != nil {
		return false, fmt.Errorf("look at the file: %w", err)
	}
	if len(entry) < 3 || entry[1] != "blob" {
		return false, nil
	}
	if resolvePath(filepath.Dir(path)) != filepath.Join(resolvePath(b.root), filepath.Dir(rel)) {
		return false, nil
	}
	mode := "100644"
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		mode = "120000"
	case !info.Mode().IsRegular():
		return false, nil
	case info.Mode()&0o100 != 0:
		mode = "100755"
	}
	if mode != entry[0] {
		return false, nil
	}
	if mode == "120000" {
		then, err := gitOutput(b.root, "cat-file", "blob", entry[2])
		if err != nil {
			return false, err
		}
		now, err := os.Readlink(path)
		return now == then, err
	}
	// Git converts line ends and runs its filters here as it does for a commit.
	now, err := gitLine(b.root, "hash-object", "--", filepath.ToSlash(rel))
	return now == entry[2], err
}

// sort appends the mismatch of path to warnings when the branch has not changed that file, else to problems.
func (b *branchFiles) sort(path, problem string, warnings, problems []string) ([]string, []string) {
	same, err := b.unchanged(path)
	switch {
	case err != nil:
		return warnings, append(problems, fmt.Sprintf("%s; cannot tell whether this branch changed the file: %v", problem, err))
	case same:
		return append(warnings, fmt.Sprintf("%s: differs from the codex, but this branch has not changed it: the codex has moved on; commit the built file in the main checkout and update the branch", path)), problems
	}
	return warnings, append(problems, problem)
}

func gitOutput(root string, args ...string) (string, error) {
	env, err := GitStatusEnv()
	if err != nil {
		return "", err
	}
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// gitLine is gitOutput without the line break git ends its answer with.
func gitLine(root string, args ...string) (string, error) {
	out, err := gitOutput(root, args...)
	return strings.TrimSuffix(out, "\n"), err
}
