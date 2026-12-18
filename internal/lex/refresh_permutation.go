package lex

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var errRefreshPermutation = errors.New("refresh refused: full permutation")
var errAbsorbPermutation = errors.New("absorb refused: full permutation")

// refreshIndexPermutation records the source-to-clean-unit relationship before
// protectRefreshFragments can move separator bytes between units.
type refreshIndexPermutation struct {
	newToOld  []int
	oldOwners []int
}

func buildRefreshIndexPermutation(oldPlain []byte, newUnits [][]byte, spans []purposeSpan) *refreshIndexPermutation {
	oldUnits := split(oldPlain)
	if len(oldUnits) < 2 || len(oldUnits) != len(newUnits) {
		return nil
	}
	positions := make(map[string][]int, len(oldUnits))
	for i, unit := range oldUnits {
		key := refreshPermutationUnitKey(unit)
		positions[key] = append(positions[key], i)
	}
	for _, indexes := range positions {
		if len(indexes) != 1 {
			return nil
		}
	}
	newToOld := make([]int, len(newUnits))
	used := make([]bool, len(oldUnits))
	for i, unit := range newUnits {
		indexes := positions[refreshPermutationUnitKey(unit)]
		found := -1
		for _, oldIndex := range indexes {
			if !used[oldIndex] {
				found = oldIndex
				break
			}
		}
		if found < 0 {
			return nil
		}
		used[found] = true
		newToOld[i] = found
	}
	owners := make([]int, len(oldUnits))
	line := 0
	for i, unit := range oldUnits {
		owner := -1
		for j, span := range spans {
			if span.start <= line && line < span.end {
				owner = j
				break
			}
		}
		if owner < 0 {
			return nil
		}
		owners[i] = owner
		line += len(absorbLines(unit))
	}
	return &refreshIndexPermutation{newToOld: newToOld, oldOwners: owners}
}

// Leading blank lines belong to the document boundary, not to a unit's
// identity. Ignore them on both sides so adding or removing one does not hide
// an otherwise exact permutation.
func refreshPermutationUnitKey(unit []byte) string {
	return string(bytes.TrimRight(bytes.TrimLeft(unit, "\r\n"), "\r\n"))
}

func refreshPermutationRefusal(operation, out string, headers []preservedFragmentHeader, finalMatched []int, permutation *refreshIndexPermutation) error {
	if permutation == nil || len(permutation.newToOld) != len(finalMatched) {
		return nil
	}
	intendedPositions := make(map[int]map[int]struct{}, len(permutation.newToOld))
	for newIndex, oldUnitIndex := range permutation.newToOld {
		owner := permutation.oldOwners[oldUnitIndex]
		if intendedPositions[owner] == nil {
			intendedPositions[owner] = make(map[int]struct{})
		}
		intendedPositions[owner][newIndex] = struct{}{}
	}
	var moved []string
	for newIndex, oldHeaderIndex := range finalMatched {
		if oldHeaderIndex < 0 || oldHeaderIndex >= len(headers) || !headers[oldHeaderIndex].hasValues {
			continue
		}
		positions, ok := intendedPositions[oldHeaderIndex]
		if !ok {
			continue
		}
		if _, expected := positions[newIndex]; expected {
			continue
		}
		intendedIndex := len(permutation.newToOld)
		for candidate := range positions {
			if candidate < intendedIndex {
				intendedIndex = candidate
			}
		}
		moved = append(moved, fmt.Sprintf("%s: %d → %d", headers[oldHeaderIndex].id, intendedIndex+1, newIndex+1))
	}
	if len(moved) == 0 {
		return nil
	}
	refusal := errRefreshPermutation
	if operation == "absorb" {
		refusal = errAbsorbPermutation
	}
	return fmt.Errorf("%s: %s does not reorder items with filled headers (%s); to avoid losing headers, restore the entire previous source file, including its original separators and final newline: %w", out, operation, strings.Join(moved, ", "), refusal)
}

// checkPermutation compares the actual fragment assignment in an absorb plan
// with the same unique-unit permutation recognized by refresh.
func (plan absorbPlan) checkPermutation(codex string, m manifest) error {
	old, err := readPlainPartLayout(codex, m)
	if err != nil {
		return err
	}
	headers, err := readFragmentHeaders(codex, m.parts)
	if err != nil {
		return err
	}
	overrides := make(map[string][]byte)
	for _, edit := range plan.edits {
		overrides[edit.path] = edit.updated
	}
	for _, group := range plan.fragments {
		for _, frag := range group {
			overrides[frag.path] = frag.raw
		}
	}
	var plain []byte
	var spans []purposeSpan
	for _, id := range plan.manifest.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, ok := overrides[path]
		if !ok {
			raw, err = os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("%s: read fragment for permutation check: %w", path, err)
			}
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return err
		}
		start := len(absorbLines(plain))
		plain = append(plain, body...)
		spans = append(spans, purposeSpan{start: start, end: len(absorbLines(plain)), id: id})
	}
	units := split(plain)
	permutation := buildRefreshIndexPermutation(old.plain, units, old.plainSpans)
	if permutation == nil {
		return nil
	}
	matched := make([]int, len(units))
	line := 0
	for i, unit := range units {
		matched[i] = -1
		for _, span := range spans {
			if span.start <= line && line < span.end {
				matched[i] = slices.Index(m.parts, span.id)
				break
			}
		}
		line += len(absorbLines(unit))
	}
	if err := refreshPermutationRefusal("absorb", m.out, headers, matched, permutation); err != nil {
		return err
	}
	return nil
}

func (plan absorbPlan) mayDiscardDeletedPurpose(codex string, parts []string, oldHeader, newHeader []byte) (bool, error) {
	if len(newHeader) != 0 || len(plan.fragments) != 0 || !onlyHeaderFields(oldHeader, "цель") {
		return false, nil
	}
	return plan.confirmsRuleDeletion(codex, parts)
}

// A surviving fragment gaining units can conceal a merge, even when another
// fragment disappears. Only allow the purpose deletion exception when the
// total unit count falls and no surviving edited fragment grows.
func (plan absorbPlan) confirmsRuleDeletion(codex string, parts []string) (bool, error) {
	oldCount, newCount := 0, 0
	for _, id := range parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			return false, fmt.Errorf("%s: check rule deletion: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return false, fmt.Errorf("%s: check rule deletion: %w", path, err)
		}
		count := len(split(body))
		oldCount += count
		if !slices.Contains(plan.manifest.parts, id) {
			continue
		}
		next := body
		for _, edit := range plan.edits {
			if edit.path == path {
				next, err = fragmentBody(edit.updated)
				if err != nil {
					return false, fmt.Errorf("%s: check edited rule: %w", path, err)
				}
				break
			}
		}
		n := len(split(next))
		if n > count {
			return false, nil
		}
		newCount += n
	}
	return newCount < oldCount, nil
}
