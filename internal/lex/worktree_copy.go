package lex

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/aiseeq/akit/v2/edit"
)

// errNotWorktreeCopy says that a path is not the copy of a manifest output in a linked worktree.
var errNotWorktreeCopy = errors.New("not a worktree copy of a manifest output")

// worktreeCopy is the copy of a manifest output in a linked worktree. The commands take an edit of it only when the text
// the edit started from is known to be the current build: they then do with the main output what an agent would do by
// hand, and nothing is merged. A copy whose starting text differs from the build is refused: a line it lacks may be
// deleted in the branch or new in the codex, and the texts alone cannot tell.
type worktreeCopy struct {
	codex, path, main string
	tree              linkedWorktree
	text, built       []byte // the copy on disk; the build, which the main output must equal
}

// findWorktreeCopy returns errNotWorktreeCopy when the command must work on file as given.
func findWorktreeCopy(codex, file string) (*worktreeCopy, error) {
	target, err := filepath.Abs(file)
	if err != nil {
		return nil, fmt.Errorf("resolve output path: %w", err)
	}
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return nil, err
	}
	if _, _, err := catalog.findOutputManifest(target); err == nil {
		return nil, errNotWorktreeCopy
	}
	dir := resolvePath(filepath.Dir(target))
	tree, err := linkedWorktreeAt(dir)
	if errors.Is(err, errNotLinkedWorktree) {
		return nil, errNotWorktreeCopy
	}
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(tree.root, filepath.Join(dir, filepath.Base(target)))
	if err != nil {
		return nil, fmt.Errorf("find %s in the worktree: %w", target, err)
	}
	c := &worktreeCopy{codex: codex, path: target, main: filepath.Join(tree.mainRoot, rel), tree: tree}
	selected, m, err := catalog.findOutputManifest(c.main)
	if err != nil {
		return nil, errNotWorktreeCopy
	}
	outside, err := tree.outside(codex)
	if err != nil {
		return nil, err
	}
	if !outside {
		return nil, subRefuse("%s: the codex %s is in this repository, so a worktree copy cannot be edited through it: carry the edit into %s", target, codex, c.main)
	}
	return c, c.load(selected, m)
}

// outside reports whether codex is neither in the worktree nor in the main checkout.
func (t linkedWorktree) outside(codex string) (bool, error) {
	abs, err := filepath.Abs(codex)
	if err != nil {
		return false, fmt.Errorf("%s: resolve codex path: %w", codex, err)
	}
	for _, root := range []string{t.root, t.mainRoot} {
		inside, err := pathUnder(resolvePath(abs), resolvePath(root))
		if err != nil || inside {
			return false, err
		}
	}
	return true, nil
}

// load reads both files and the build, and refuses when the main output holds an edit of its own.
func (c *worktreeCopy) load(selected string, m manifest) error {
	var err error
	if c.text, err = readWritableFile(c.path); err != nil {
		return err
	}
	main, err := readWritableFile(c.main)
	if err != nil {
		return err
	}
	setting, err := readPurposeConfig(c.codex, readCodexFile)
	if err != nil {
		return err
	}
	layout, err := subBuildLayout(c.codex, selected, m, setting.Print && !m.purposeOff, readCodexFile)
	if err != nil {
		return err
	}
	c.built = layout.out
	if !bytes.Equal(main, c.built) {
		line, fileLine, builtLine := firstDiff(main, c.built)
		return subRefuse("%s: %s, the file the codex builds, differs from its build at line %d (file %q, built %q): settle that edit first (lex check names it); nothing is written", c.path, c.main, line, trunc(fileLine), trunc(builtLine))
	}
	return nil
}

// readWritableFile reads a regular file and refuses one that could not be written afterwards.
func readWritableFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("read an output: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, subRefuse("%s: not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("check that an output can be written: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close an output: %w", err)
	}
	return os.ReadFile(path)
}

// sub edits the main output when the copy equals it, and gives the copy the result.
func (c *worktreeCopy) sub(edits []edit.Edit) (SubResult, error) {
	if !bytes.Equal(c.text, c.built) {
		line, copyLine, builtLine := firstDiff(c.text, c.built)
		return SubResult{}, subRefuse("%s: the copy differs from the codex build at line %d (copy %q, built %q): run `%s` first, it carries the edit of the copy or updates a copy without one", c.path, line, trunc(copyLine), trunc(builtLine), c.absorbCommand())
	}
	result, err := subOutput(c.codex, c.main, edits)
	if err != nil {
		return result, err
	}
	return result, c.takeMain()
}

func (c *worktreeCopy) absorbCommand() string {
	return "lex absorb --codex " + ShellQuoteArg(c.codex) + " " + ShellQuoteArg(c.path)
}

// absorb carries the edit of the copy through the main output. The last commit of the branch or its branch point must
// equal the build: every difference between the copy and the build is then an edit made in this worktree.
func (c *worktreeCopy) absorb(options AbsorbOptions) error {
	if options.Force {
		return subRefuse("%s: --force does not work on a worktree copy", c.path)
	}
	if bytes.Equal(c.text, c.built) {
		return nil
	}
	point, err := c.tree.branchPoint()
	if err != nil {
		return fmt.Errorf("find the branch point: %w", err)
	}
	head, err := c.committed("HEAD")
	if err != nil {
		return err
	}
	start, err := c.committed(point)
	if err != nil {
		return err
	}
	switch built := string(c.built); {
	case start == built:
		return c.carry(options)
	case start == string(c.text): // an old text, even when the branch has committed the build since: it says nothing about newer lines
		if err := writeCodexFile(c.codex, c.path, c.built, c.path); err != nil {
			return fmt.Errorf("update the copy: %w", err)
		}
		fmt.Fprintf(os.Stderr, "%s had the text of the branch point, so it is taken as a copy without an edit and updated to the codex build; commit it before the next edit; to undo an earlier edit use lex sub\n", c.path)
		return nil
	case head == built:
		return c.carry(options)
	}
	line, headLine, builtLine := firstDiff([]byte(head), c.built)
	return subRefuse("%s: neither the last commit of this branch nor its branch point has the text the codex builds now, so an edit of the copy cannot be told from newer text of the codex; the last commit differs at line %d (commit %q, built %q); nothing is written. "+
		"If lex has just written this copy, put its text back, commit it and repeat the edit. "+
		"If the codex has moved on, commit %s in the main checkout, update the branch and repeat. "+
		"Or make the edit in %s", c.path, line, trunc(headLine), trunc(builtLine), c.main, c.main)
}

// committed returns the text of the file in a commit, "" when the commit does not have it.
func (c *worktreeCopy) committed(commit string) (string, error) {
	rel, err := filepath.Rel(c.tree.mainRoot, c.main)
	if err != nil {
		return "", fmt.Errorf("find %s in the repository: %w", c.main, err)
	}
	entry, err := gitOutput(c.tree.root, "ls-tree", "-z", commit, "--", ":(top,literal)"+filepath.ToSlash(rel))
	if err != nil {
		return "", err
	}
	fields := strings.Fields(entry)
	if len(fields) < 3 || fields[1] != "blob" {
		return "", nil
	}
	return gitOutput(c.tree.root, "cat-file", "blob", fields[2])
}

// carry puts the text of the copy into the main output and absorbs it there. A refusal puts the main output back.
func (c *worktreeCopy) carry(options AbsorbOptions) error {
	before, err := snapshotCodexFiles(c.codex)
	if err != nil {
		return err
	}
	if err := writeCodexFile(c.codex, c.main, c.text, c.main); err != nil {
		return fmt.Errorf("carry the edit into the main checkout: %w", err)
	}
	options.DraftDir = "" // the copy keeps the text, a draft would only add a file to the codex
	refusal := absorbWithCanonicalCodex(c.codex, c.main, options)
	if refusal == nil {
		return c.takeMain()
	}
	if draft, ok := errors.AsType[*absorbDraftError](refusal); ok {
		draft.draftDirMissing = false
	}
	after, err := snapshotCodexFiles(c.codex)
	if err != nil {
		return errors.Join(refusal, err)
	}
	if !maps.EqualFunc(before, after, bytes.Equal) {
		return fmt.Errorf("%w; the codex is partly written, so the edit stays in %s: run lex check", refusal, c.main)
	}
	if err := writeCodexFile(c.codex, c.main, c.built, c.main); err != nil {
		return errors.Join(refusal, fmt.Errorf("put the main output back: %w", err))
	}
	return fmt.Errorf("%w; nothing is written, the edit stays in %s", refusal, c.path)
}

// takeMain gives the copy the text of the main output and says what is left to do.
func (c *worktreeCopy) takeMain() error {
	built, err := os.ReadFile(c.main)
	if err != nil {
		return fmt.Errorf("read the new build: %w", err)
	}
	if !bytes.Equal(built, c.text) {
		if err := writeCodexFile(c.codex, c.path, built, c.path); err != nil {
			return fmt.Errorf("the codex and %s have the edit, the copy does not: %w", c.main, err)
		}
	}
	fmt.Fprintf(os.Stderr, "the edit is in the codex, where everyone sees it before this branch is merged, in %s and in %s; commit the copy here, and %s in the main checkout before the merge\n", c.main, c.path, c.main)
	return nil
}
