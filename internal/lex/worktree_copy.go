package lex

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aiseeq/akit/v2/gitroot"
)

// copyRecord keeps what lex last wrote into a worktree copy (R) and the file at the branch point of that moment (O).
type copyRecord struct {
	R    []byte `json:"r"`
	O    []byte `json:"o"`
	Base string `json:"base,omitempty"`
}

type worktreeOutput struct {
	main, copyPath, key string
	baseCommit          string
	record              copyRecord
	base, built         []byte
	mainText, copyText  []byte
	// text stands for the main output while a command works: the build, or for absorb the merge of the copy into it.
	text []byte
}

// errNotLinkedWorktree says that a path is no worktree copy: a manifest output itself, a main checkout or no Git at all.
var errNotLinkedWorktree = errors.New("path is not in a linked worktree")

// openOutput resolves the codex and, when file is a worktree copy of a manifest output, the state of that copy.
func openOutput(codex, file string) (string, *worktreeOutput, error) {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return "", nil, err
	}
	target, err := filepath.Abs(file)
	if err != nil {
		return "", nil, fmt.Errorf("resolve output path: %w", err)
	}
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return "", nil, err
	}
	state, err := resolveWorktreeCopy(codex, target, catalog)
	if errors.Is(err, errNotLinkedWorktree) {
		return codex, nil, nil
	}
	return codex, state, err
}

// resolveWorktreeCopy reports the state of target when it is the copy of a manifest output in a linked worktree.
// It returns errNotLinkedWorktree when the command must work on the path as given.
func resolveWorktreeCopy(codex, target string, catalog *manifestCatalog) (*worktreeOutput, error) {
	if _, _, err := catalog.findOutputManifest(target); err == nil {
		return nil, errNotLinkedWorktree
	}
	tree, err := linkedWorktreePath(target)
	if err != nil {
		return nil, err
	}
	selected, m, err := catalog.findOutputManifest(tree.mainPath)
	if err != nil {
		return nil, fmt.Errorf("%s is in a linked worktree: %w", target, err)
	}
	if insideTree(codex, tree.mainRoot) || insideTree(codex, tree.root) {
		return nil, subRefuse("%s: codex is inside this repository; a worktree copy cannot be edited through it: carry the edit into %s", codex, tree.mainPath)
	}
	w, err := prepareWorktreeOutput(codex, target, selected, m, tree)
	if err != nil {
		return nil, err
	}
	return w, w.preflight()
}

func prepareWorktreeOutput(codex, target, selected string, m manifest, tree linkedWorktree) (*worktreeOutput, error) {
	baseCommit, err := tree.branchPoint()
	if err != nil {
		return nil, fmt.Errorf("find the branch point for %s: %w", target, err)
	}
	base, err := gitOutput(tree.root, "show", baseCommit+":"+filepath.ToSlash(tree.rel))
	if err != nil {
		return nil, fmt.Errorf("read %s at the branch point: %w", target, err)
	}
	h := sha256.Sum256([]byte(codex + "\x00" + target))
	key := filepath.Join(tree.gitDir, "lex-worktree-copy", hex.EncodeToString(h[:])+".json")
	var record copyRecord
	raw, err := os.ReadFile(key)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, fmt.Errorf("read worktree copy record %s: %w", key, err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read worktree copy record: %w", err)
	}
	built, err := manifestBodyWithRead(codex, m, readCodexFile)
	if err != nil {
		return nil, fmt.Errorf("build %s: %w", tree.mainPath, err)
	}
	if m.header {
		built = generatedHeader(selected, built)
	}
	mainText, err := os.ReadFile(tree.mainPath)
	if err != nil {
		return nil, fmt.Errorf("read main output: %w", err)
	}
	if !bytes.Equal(mainText, built) && (m.builtHash == "" || sha(mainText) != m.builtHash) {
		return nil, subRefuse("%s: the main output has a manual edit; carry it into the fragments first", tree.mainPath)
	}
	copyText, err := os.ReadFile(target)
	if err != nil {
		return nil, fmt.Errorf("read worktree copy: %w", err)
	}
	return &worktreeOutput{main: tree.mainPath, copyPath: target, key: key, base: []byte(base), baseCommit: baseCommit, record: record, built: built, text: built, mainText: mainText, copyText: copyText}, nil
}

func (w *worktreeOutput) recheck() error {
	main, err := os.ReadFile(w.main)
	if err != nil {
		return fmt.Errorf("recheck main output %s: %w", w.main, err)
	}
	if !bytes.Equal(main, w.mainText) {
		return fmt.Errorf("main output %s changed during the operation", w.main)
	}
	tree, err := os.ReadFile(w.copyPath)
	if err != nil {
		return fmt.Errorf("recheck worktree copy %s: %w", w.copyPath, err)
	}
	if !bytes.Equal(tree, w.copyText) {
		return fmt.Errorf("worktree copy %s changed during the operation", w.copyPath)
	}
	return nil
}

// writes lists the worktree copy and its record as one transaction for subCommit.
func (w *worktreeOutput) writes(result []byte) ([]subWriteItem, error) {
	record := copyRecord{R: bytes.Clone(result), O: bytes.Clone(w.base), Base: w.baseCommit}
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("encode worktree copy record: %w", err)
	}
	old, err := os.ReadFile(w.key)
	existed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read worktree copy record %s: %w", w.key, err)
	}
	return []subWriteItem{
		{path: w.copyPath, data: bytes.Clone(result), old: bytes.Clone(w.copyText), existed: true, external: true},
		{path: w.key, data: raw, old: old, existed: existed, external: true},
	}, nil
}

// source returns the text a command works on and the manifest output it belongs to: the file itself, or for a
// worktree copy its text field and the main output.
func (w *worktreeOutput) source(target string, actual []byte) (text []byte, output string) {
	if w == nil {
		return actual, target
	}
	return bytes.Clone(w.text), w.main
}

func (w *worktreeOutput) reportWritten() {
	fmt.Fprintf(os.Stderr, "worktree copy updated; commit %s in the main checkout before merging this branch; fragment changes are already visible to everyone\n", w.main)
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, directoryMode); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".lex-write-*")
	if err != nil {
		return fmt.Errorf("create temporary file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set mode for %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// snapshotWorktreeAbsorb is taken right before the first write: the codex is shared, and restoring an older snapshot
// would undo the work of another session.
func snapshotWorktreeAbsorb(codex string, w *worktreeOutput) (map[string][]byte, error) {
	snapshot := map[string][]byte{}
	err := filepath.WalkDir(codex, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("read codex path %s: %w", path, walkErr)
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read codex file %s: %w", path, err)
		}
		snapshot[path] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, path := range []string{w.main, w.copyPath, w.key} {
		data, err := os.ReadFile(path)
		if err == nil {
			snapshot[path] = data
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("snapshot %s: %w", path, err)
		}
	}
	return snapshot, nil
}

func restoreWorktreeAbsorb(codex string, w *worktreeOutput, before map[string][]byte) error {
	after, err := snapshotWorktreeAbsorb(codex, w)
	if err != nil {
		return err
	}
	paths := map[string]bool{}
	for path := range before {
		paths[path] = true
	}
	for path := range after {
		paths[path] = true
	}
	items := make([]subWriteItem, 0, len(paths))
	for path := range paths {
		old, existed := after[path]
		want, shouldExist := before[path]
		if existed == shouldExist && (!existed || bytes.Equal(old, want)) {
			continue
		}
		items = append(items, subWriteItem{
			path: path, data: bytes.Clone(want), old: bytes.Clone(old),
			existed: existed, external: true, remove: !shouldExist,
		})
	}
	slices.SortFunc(items, func(a, b subWriteItem) int { return strings.Compare(a.path, b.path) })
	return subCommit(codex, items, "", nil)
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

func insideTree(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// pending merges the worktree copy with the build; the result equals the build when the copy has no edit of its own.
func (w *worktreeOutput) pending() ([]byte, error) {
	merged, err := mergeRecordedRegions(w.base, w.copyText, w.built, w.record)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", w.copyPath, err)
	}
	return merged, nil
}

// mergeRecordedRegions merges the edits of tree and built since base. With a record it also tells an edit lex wrote
// into the copy from one made there by hand.
func mergeRecordedRegions(base, tree, built []byte, record copyRecord) ([]byte, error) {
	b := splitTextLines(base)
	sides := [][]byte{tree, built}
	if len(record.R) != 0 {
		sides = append(sides, record.R, record.O)
	}
	out := b
	regions := editRegions(b, sides)
	for i := len(regions) - 1; i >= 0; i-- {
		region := regions[i]
		texts := make([][]string, len(sides))
		for side := range sides {
			texts[side] = region.text(b, side)
		}
		lines := fmt.Sprintf("lines %d-%d", region.start+1, max(region.end, region.start+1))
		result, err := mergeRegion(b[region.start:region.end], texts, lines)
		if err != nil {
			return nil, err
		}
		out = slices.Concat(out[:region.start], result, out[region.end:])
	}
	return []byte(strings.Join(out, "")), nil
}

// mergeRegion picks the text of one region; texts holds the copy, the build and, with a record, what lex last wrote
// into the copy and the file at the branch point of that moment.
func mergeRegion(base []string, texts [][]string, lines string) ([]string, error) {
	tree, built := texts[0], texts[1]
	conflict := fmt.Errorf("conflicting edits at %s: %q and %q", lines, strings.Join(tree, ""), strings.Join(built, ""))
	if slices.Equal(tree, built) {
		return built, nil
	}
	if len(texts) == 2 || slices.Equal(texts[2], base) {
		switch {
		case slices.Equal(tree, base):
			return built, nil
		case slices.Equal(built, base):
			return tree, nil
		}
		return nil, conflict
	}
	recorded, oldBase := texts[2], texts[3]
	if slices.Equal(tree, recorded) {
		return built, nil
	}
	branchMoved := !slices.Equal(base, oldBase)
	switch {
	case slices.Equal(tree, base) && branchMoved:
		return built, nil
	case slices.Equal(tree, base):
		return nil, fmt.Errorf("text recorded by lex disappeared in %s; restore the lines from the main output, or run lex sub on this copy to cancel an edit", lines)
	case slices.Equal(built, recorded) || branchMoved && slices.Equal(built, base):
		return tree, nil
	}
	return nil, conflict
}

// editRegion is a range of base lines with the edits each side made there.
type editRegion struct {
	start, end int
	// resized says an edit in the region changed the number of lines, so a line inserted at its border has no certain place.
	resized bool
	edits   map[int][]textHunk
}

func (r editRegion) overlaps(other editRegion) bool {
	if r.start == r.end && other.start == other.end {
		return r.start == other.start
	}
	if r.start == r.end {
		inside := r.start > other.start && r.start < other.end
		return inside || other.resized && (r.start == other.start || r.start == other.end)
	}
	if other.start == other.end {
		return other.overlaps(r)
	}
	return r.start < other.end && other.start < r.end
}

func (r editRegion) join(other editRegion) editRegion {
	joined := editRegion{start: min(r.start, other.start), end: max(r.end, other.end), resized: r.resized || other.resized, edits: map[int][]textHunk{}}
	for _, part := range []editRegion{r, other} {
		for side, hunks := range part.edits {
			joined.edits[side] = append(joined.edits[side], hunks...)
		}
	}
	return joined
}

// text returns the lines of the region as side has them.
func (r editRegion) text(base []string, side int) []string {
	var out []string
	at := r.start
	for _, hunk := range r.edits[side] {
		out = slices.Concat(out, base[at:hunk.start], hunk.replacement)
		at = hunk.end
	}
	return slices.Concat(out, base[at:r.end])
}

// editRegions joins the edits of all sides that overlap; edits that only touch stay apart.
func editRegions(base []string, sides [][]byte) []editRegion {
	var all []editRegion
	for side, text := range sides {
		for _, hunk := range lineHunks(base, splitTextLines(text)) {
			all = append(all, editRegion{start: hunk.start, end: hunk.end, resized: len(hunk.replacement) != hunk.end-hunk.start, edits: map[int][]textHunk{side: {hunk}}})
		}
	}
	slices.SortStableFunc(all, func(a, b editRegion) int {
		return cmp.Or(a.start-b.start, a.end-b.end)
	})
	var regions []editRegion
	for _, next := range all {
		for len(regions) > 0 && regions[len(regions)-1].overlaps(next) {
			next = regions[len(regions)-1].join(next)
			regions = regions[:len(regions)-1]
		}
		regions = append(regions, next)
	}
	return regions
}

func (w *worktreeOutput) preflight() error {
	for _, path := range []string{w.main, w.copyPath} {
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("check output %s: %w", path, err)
		}
		if info.Mode().Perm()&0o222 == 0 {
			return fmt.Errorf("check output %s: file is read-only", path)
		}
	}
	dir := filepath.Dir(w.key)
	if err := os.MkdirAll(dir, directoryMode); err != nil {
		return fmt.Errorf("create worktree copy record directory: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("stat worktree copy record directory: %w", err)
	}
	if info.Mode().Perm()&0o222 == 0 {
		return fmt.Errorf("check worktree copy record destination: %s is read-only", dir)
	}
	tmp, err := os.CreateTemp(dir, ".lex-copy-preflight-*")
	if err != nil {
		return fmt.Errorf("check worktree copy record destination: %w", err)
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("close worktree copy preflight: %w", err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("remove worktree copy preflight: %w", err)
	}
	return nil
}

type textHunk struct {
	start, end  int
	replacement []string
}

func splitTextLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	parts := strings.SplitAfter(string(data), "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// lineHunks lists the edits that turn base into changed; an edit that keeps the number of lines is split into its lines.
func lineHunks(base, changed []string) []textHunk {
	var edits []textHunk
	for _, hunk := range changedLineHunks(byteLines(base), byteLines(changed)) {
		replacement := changed[hunk.newStart:hunk.newEnd]
		if len(replacement) != hunk.oldEnd-hunk.oldStart {
			edits = append(edits, textHunk{start: hunk.oldStart, end: hunk.oldEnd, replacement: replacement})
			continue
		}
		for i := range replacement {
			at := hunk.oldStart + i
			edits = append(edits, textHunk{start: at, end: at + 1, replacement: replacement[i : i+1]})
		}
	}
	return edits
}

func byteLines(lines []string) [][]byte {
	out := make([][]byte, len(lines))
	for i, line := range lines {
		out[i] = []byte(line)
	}
	return out
}

// linkedWorktree is a path in a linked worktree and its place in the main checkout.
type linkedWorktree struct {
	root, gitDir, mainRoot, rel, mainPath string
}

// linkedWorktreePath finds the linked worktree that holds target, or returns errNotLinkedWorktree.
func linkedWorktreePath(target string) (tree linkedWorktree, err error) {
	if err := noSymlinkPath(target); err != nil {
		return linkedWorktree{}, err
	}
	dir := filepath.Dir(target)
	out, err := gitLine(dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 128 && strings.Contains(strings.ToLower(string(exit.Stderr)), "not a git repository") {
			return linkedWorktree{}, errNotLinkedWorktree
		}
		return linkedWorktree{}, fmt.Errorf("find worktree for %s: %w", target, err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		return linkedWorktree{}, fmt.Errorf("find worktree for %s: unexpected git answer %q", target, out)
	}
	tree.root, tree.gitDir = filepath.Clean(lines[0]), lines[1]
	tree.mainRoot, err = gitroot.MainWorktreePath(tree.root, tree.gitDir, filepath.Clean(lines[2]), func(args ...string) (string, error) {
		return gitLine(tree.root, args...)
	})
	if err != nil {
		return linkedWorktree{}, fmt.Errorf("find the main checkout of %s: %w", tree.root, err)
	}
	if filepath.Clean(tree.mainRoot) == tree.root {
		return linkedWorktree{}, errNotLinkedWorktree
	}
	tree.rel, err = filepath.Rel(tree.root, target)
	if err != nil {
		return linkedWorktree{}, fmt.Errorf("map %s into the main checkout: %w", target, err)
	}
	tree.mainPath = filepath.Join(tree.mainRoot, tree.rel)
	return tree, nil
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

// noSymlinkPath refuses a path with a symlink in it: its place in the worktree would not tell its place in the main checkout.
func noSymlinkPath(path string) error {
	for cur := path; cur != filepath.Dir(cur); cur = filepath.Dir(cur) {
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("check %s for symlinks: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: refusing worktree output through symlink %s", path, cur)
		}
	}
	return nil
}
