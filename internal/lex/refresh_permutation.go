package lex

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

var errRefreshPermutation = errors.New("refresh refused: full permutation")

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
		key := string(bytes.TrimRight(unit, "\r\n"))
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
		indexes := positions[string(bytes.TrimRight(unit, "\r\n"))]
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

func refreshPermutationRefusal(out string, headers []preservedFragmentHeader, finalMatched []int, permutation *refreshIndexPermutation) error {
	if permutation == nil || len(permutation.newToOld) != len(finalMatched) {
		return nil
	}
	intendedPosition := make(map[int]int, len(permutation.newToOld))
	for newIndex, oldUnitIndex := range permutation.newToOld {
		intendedPosition[permutation.oldOwners[oldUnitIndex]] = newIndex
	}
	var moved []string
	for newIndex, oldHeaderIndex := range finalMatched {
		if oldHeaderIndex < 0 || oldHeaderIndex >= len(headers) || !headers[oldHeaderIndex].hasValues {
			continue
		}
		intendedIndex, ok := intendedPosition[oldHeaderIndex]
		if !ok || intendedIndex == newIndex {
			continue
		}
		moved = append(moved, fmt.Sprintf("%s: %d → %d", headers[oldHeaderIndex].id, intendedIndex+1, newIndex+1))
	}
	if len(moved) == 0 {
		return nil
	}
	return fmt.Errorf("%s: refresh does not reorder items with filled headers (%s); to avoid losing headers, restore the entire previous source file, including its original separators and final newline: %w", out, strings.Join(moved, ", "), errRefreshPermutation)
}
