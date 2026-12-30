package lex

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiseeq/akit/v2/edit"
)

func TestMergeRegionsWithoutRecord(t *testing.T) {
	tests := []struct {
		name              string
		base, left, right string
		want              string
		conflict          bool
	}{
		{"adjacent_independent_edits", "a\nb\nc\n", "a\nB\nc\n", "a\nb\nC\n", "a\nB\nC\n", false},
		{"same_edit_twice", "a\nb\n", "a\nB\n", "a\nB\n", "a\nB\n", false},
		{"different_edit_same_line", "a\nb\n", "a\nB\n", "a\nC\n", "", true},
		{"insertions_different_points", "a\nb\n", "a\nx\nb\n", "a\nb\ny\n", "a\nx\nb\ny\n", false},
		{"insertions_same_point", "a\nb\n", "a\nx\nb\n", "a\ny\nb\n", "", true},
		{"insert_on_equal_replacement_boundary", "a\nb\nc\n", "a\nB\nc\n", "a\nx\nb\nc\n", "a\nx\nB\nc\n", false},
		{"insert_on_length_changing_boundary", "a\nb\nc\n", "a\nB\nBB\nc\n", "a\nx\nb\nc\n", "", true},
		{"insert_after_equal_replacement", "a\nb\nc\n", "a\nB\nc\n", "a\nb\nx\nc\n", "a\nB\nx\nc\n", false},
		{"insert_before_line_removed_by_the_other", "a\nb\nc\n", "a\nc\n", "a\nx\nb\nc\n", "", true},
		{"insertions_around_one_replacement", "a\nb\nc\n", "a\nx\nb\ny\nc\n", "a\nB\nc\n", "a\nx\nB\ny\nc\n", false},
		{"trailing_newline_preserved", "a\nb", "A\nb", "a\nB", "A\nB", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mergeRecordedRegions([]byte(tt.base), []byte(tt.left), []byte(tt.right), copyRecord{})
			if (err != nil) != tt.conflict {
				t.Fatalf("error = %v, conflict = %v", err, tt.conflict)
			}
			if !tt.conflict && string(got) != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMergeRecordedRegionsRules(t *testing.T) {
	const base = "base\n"
	tests := []struct {
		name, tree, built string
		record            copyRecord
		want              string
		refuse            bool
	}{
		{"same_copy_and_build", "copy\n", "copy\n", copyRecord{}, "copy\n", false},
		{"without_record_tree_unchanged", base, "build\n", copyRecord{}, "build\n", false},
		{"without_record_build_unchanged", "copy\n", base, copyRecord{}, "copy\n", false},
		{"without_record_overlapping_changes_conflict", "copy\n", "build\n", copyRecord{}, "", true},
		{"record_equal_to_base_uses_simple_merge", "copy\n", base, copyRecord{R: []byte(base), O: []byte(base)}, "copy\n", false},
		{"recorded_copy_unchanged_uses_build", "recorded\n", "build\n", copyRecord{R: []byte("recorded\n"), O: []byte(base)}, "build\n", false},
		{"recorded_text_disappeared_refuses", base, "build\n", copyRecord{R: []byte("recorded\n"), O: []byte(base)}, "", true},
		{"recorded_base_and_build_returned_recorded_edit", "copy\n", "recorded\n", copyRecord{R: []byte("recorded\n"), O: []byte(base)}, "copy\n", false},
		{"recorded_base_diverged_conflict", "copy\n", "build\n", copyRecord{R: []byte("recorded\n"), O: []byte(base)}, "", true},
		{"updated_base_tree_unchanged_uses_build", base, "build\n", copyRecord{R: []byte("recorded\n"), O: []byte("older\n")}, "build\n", false},
		{"updated_base_build_matches_recorded_uses_tree", "copy\n", "recorded\n", copyRecord{R: []byte("recorded\n"), O: []byte("older\n")}, "copy\n", false},
		{"updated_base_build_matches_base_uses_tree", "copy\n", base, copyRecord{R: []byte("recorded\n"), O: []byte("older\n")}, "copy\n", false},
		{"updated_base_divergent_edits_conflict", "copy\n", "build\n", copyRecord{R: []byte("recorded\n"), O: []byte("older\n")}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := mergeRecordedRegions([]byte(base), []byte(tt.tree), []byte(tt.built), tt.record)
			if (err != nil) != tt.refuse {
				t.Fatalf("error = %v, refuse = %v", err, tt.refuse)
			}
			if !tt.refuse && !bytes.Equal(got, []byte(tt.want)) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWorktreeCopyMergeHeaderAndPurposeLines(t *testing.T) {
	base := []byte("# lex generated\n\n- Pears.\n  detail.\n  Зачем: purpose\n")
	tree := []byte("# lex generated\n\n- Ripe pears.\n  detail.\n  Зачем: purpose\n")
	built := []byte("# lex generated\n\n- Pears.\n  detail.\n  Зачем: purpose\n")
	got, err := mergeRecordedRegions(base, tree, built, copyRecord{})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("# lex generated\n\n- Ripe pears.\n  detail.\n  Зачем: purpose\n")
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func codexFiles(t *testing.T, codex string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(codex, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func replaceInFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), old) != 1 {
		t.Fatalf("%s must hold %q once: %q", path, old, data)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func worktreeState(t *testing.T, codex, copyPath string) *worktreeOutput {
	t.Helper()
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		t.Fatal(err)
	}
	state, err := resolveWorktreeCopy(codex, copyPath, catalog)
	if err != nil || state == nil {
		t.Fatalf("resolve %s: state %v, err %v", copyPath, state, err)
	}
	return state
}

// The last write of an absorb fails after the fragments are written: the codex and both outputs go back.
func TestAbsorbWorktreeCopyUndoesWritesWhenTheRecordFails(t *testing.T) {
	_, worktree, codex, output, _ := stagedWorktreeRepo(t)
	copyPath := filepath.Join(worktree, filepath.Base(output))
	replaceInFile(t, copyPath, "Original instruction.", "Edited instruction.")
	state := worktreeState(t, codex, copyPath)
	before := codexFiles(t, codex)
	records := filepath.Dir(state.key)
	if err := os.Chmod(records, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(records, 0o755) })
	if err := absorbWorktreeCopy(codex, copyPath, AbsorbOptions{}, state); err == nil {
		t.Fatal("absorb succeeded without its record")
	}
	if after := codexFiles(t, codex); !maps.Equal(before, after) {
		t.Fatalf("codex changed:\nbefore %q\nafter %q", before, after)
	}
	for path, want := range map[string][]byte{output: state.mainText, copyPath: state.copyText} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s = %q, err %v; want %q", path, got, err, want)
		}
	}
}

// A refusal before the first write restores nothing: the codex may hold newer work of another session by then.
func TestAbsorbWorktreeCopyRefusalKeepsLaterCodexEdits(t *testing.T) {
	_, worktree, codex, output, _ := stagedWorktreeRepo(t)
	copyPath := filepath.Join(worktree, filepath.Base(output))
	replaceInFile(t, copyPath, "Original instruction.", "Edited instruction.")
	state := worktreeState(t, codex, copyPath)
	replaceInFile(t, output, "Original instruction.", "Another instruction.")
	foreign := filepath.Join(codex, "frag", "foreign.md")
	if err := os.WriteFile(foreign, []byte("foreign\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := codexFiles(t, codex)
	err := absorbWorktreeCopy(codex, copyPath, AbsorbOptions{}, state)
	if err == nil || !strings.Contains(err.Error(), "changed during the operation") {
		t.Fatalf("absorb over a changed main output: %v", err)
	}
	if after := codexFiles(t, codex); !maps.Equal(before, after) {
		t.Fatalf("codex changed:\nbefore %q\nafter %q", before, after)
	}
}

// Only sub and absorb take a worktree copy: build with --force would rewrite the main output instead of the named file.
func TestBuildRefusesWorktreeCopy(t *testing.T) {
	_, worktree, codex, output, _ := stagedWorktreeRepo(t)
	replaceInFile(t, output, "Original instruction.", "Manual instruction.")
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		t.Fatal(err)
	}
	if paths, err := selectBuildOutput(catalog, filepath.Join(worktree, filepath.Base(output))); err == nil {
		t.Fatalf("build selected %v for a worktree copy", paths)
	}
}

func TestResolveWorktreeCopyRefusesCodexInTheRepository(t *testing.T) {
	main, worktree, codex, output, _ := stagedWorktreeRepo(t)
	inside := filepath.Join(main, "docs", "codex")
	if err := os.CopyFS(inside, os.DirFS(codex)); err != nil {
		t.Fatal(err)
	}
	catalog, err := listManifestCatalog(inside)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveWorktreeCopy(inside, filepath.Join(worktree, filepath.Base(output)), catalog); err == nil || !strings.Contains(err.Error(), "codex is inside this repository") {
		t.Fatalf("codex inside the repository: %v", err)
	}
}

// Sub counts matches in the copy, not in the newer build.
func TestSubWorktreeCopyCountsMatchesInTheCopy(t *testing.T) {
	_, worktree, codex, output, _ := stagedWorktreeRepo(t)
	copyPath := filepath.Join(worktree, filepath.Base(output))
	if _, err := Sub(codex, output, []edit.Edit{{Old: "Original instruction.", New: "Newer instruction.", Want: 1, Origin: "test"}}); err != nil {
		t.Fatal(err)
	}
	before := codexFiles(t, codex)
	if _, err := Sub(codex, copyPath, []edit.Edit{{Old: "Newer instruction.", New: "Lost instruction.", Want: 1, Origin: "test"}}); err == nil {
		t.Fatal("sub replaced text that the copy does not hold")
	}
	if after := codexFiles(t, codex); !maps.Equal(before, after) {
		t.Fatalf("codex changed:\nbefore %q\nafter %q", before, after)
	}
}

// A sub that changes nothing still leaves the copy equal to the newer build and records it.
func TestSubWorktreeCopyRefreshesStaleCopy(t *testing.T) {
	_, worktree, codex, output, git := stagedWorktreeRepo(t)
	copyPath := filepath.Join(worktree, filepath.Base(output))
	replaceInFile(t, output, "Original instruction.", "Original instruction.\n\nSecond instruction.")
	if err := Absorb(codex, output, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Sub(codex, copyPath, []edit.Edit{{Old: "Original instruction.", New: "Original instruction.", Want: 1, Origin: "test"}}); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("copy = %q, err %v; want %q", got, err, want)
	}
	first := worktreeState(t, codex, copyPath).record
	if !bytes.Equal(first.R, want) || first.Base == "" {
		t.Fatalf("record = %+v, want the text %q and the branch point", first, want)
	}
	// After the branch moves, the next record keeps the file of the new branch point.
	for _, step := range [][]string{{"add", "-A"}, {"commit", "-qm", "main"}, {"branch", "trunk"}} {
		if err := git(filepath.Dir(output), step...); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range [][]string{{"checkout", "-q", "--", "."}, {"merge", "-q", "--ff-only", "trunk"}} {
		if err := git(worktree, step...); err != nil {
			t.Fatal(err)
		}
	}
	replaceInFile(t, copyPath, "Second instruction.", "Third instruction.")
	if err := Absorb(codex, copyPath, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	second := worktreeState(t, codex, copyPath).record
	if second.Base == first.Base || !bytes.Equal(second.O, want) {
		t.Fatalf("record after the branch moved = %+v, want base file %q", second, want)
	}
}
