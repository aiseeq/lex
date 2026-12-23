package lex

import (
	"bytes"
	"errors"
	"fmt"
	"maps"

	"path/filepath"
	"slices"
	"strings"
)

var errAbsorbPermutation = errors.New("absorb refused: full permutation")

// absorbIndexPermutation records the source-to-clean-unit relationship before
// absorb planning can move separator bytes between units.
type absorbIndexPermutation struct {
	newToOld  []int
	oldOwners []int
	ambiguous []absorbAmbiguousOrder
}

type absorbAmbiguousOrder struct {
	oldOwners  []int
	newOwners  []int
	newIndexes []int
}

func buildAbsorbIndexPermutation(oldPlain []byte, newUnits [][]byte, spans []purposeSpan) *absorbIndexPermutation {
	oldUnits := split(oldPlain)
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

	permutation := &absorbIndexPermutation{oldOwners: owners}
	permutation.ambiguous = absorbAmbiguousOrders(oldUnits, newUnits, owners)
	if len(oldUnits) < 2 || len(oldUnits) != len(newUnits) {
		if len(permutation.ambiguous) == 0 {
			return nil
		}
		return permutation
	}
	positions := make(map[string][]int, len(oldUnits))
	for i, unit := range oldUnits {
		key := ownerTextKey(unit)
		positions[key] = append(positions[key], i)
	}
	for _, indexes := range positions {
		if len(indexes) != 1 {
			if len(permutation.ambiguous) == 0 {
				return nil
			}
			return permutation
		}
	}
	newToOld := make([]int, len(newUnits))
	used := make([]bool, len(oldUnits))
	for i, unit := range newUnits {
		indexes := positions[ownerTextKey(unit)]
		found := -1
		for _, oldIndex := range indexes {
			if !used[oldIndex] {
				found = oldIndex
				break
			}
		}
		if found < 0 {
			if len(permutation.ambiguous) == 0 {
				return nil
			}
			return permutation
		}
		used[found] = true
		newToOld[i] = found
	}
	permutation.newToOld = newToOld
	return permutation
}

// absorbAmbiguousOrders finds repeated body units under distinct heading
// paths. If their path order changes, positional matching cannot tell which
// filled fragment header belongs to which repeated body.
func absorbAmbiguousOrders(oldUnits, newUnits [][]byte, owners []int) []absorbAmbiguousOrder {
	oldPaths := absorbUnitHeadingPaths(oldUnits)
	newPaths := absorbUnitHeadingPaths(newUnits)
	ownerByBodyPath := make(map[string]map[string][]int)
	oldOrderByBody := make(map[string][]int)
	for i, unit := range oldUnits {
		path := oldPaths[i]
		if path == "" {
			continue
		}
		body := ownerTextKey(unit)
		leaf := path[strings.LastIndex(path, "\x00")+1:]
		group := leaf + "\x01" + body
		if ownerByBodyPath[group] == nil {
			ownerByBodyPath[group] = make(map[string][]int)
		}
		ownerByBodyPath[group][path] = append(ownerByBodyPath[group][path], owners[i])
		oldOrderByBody[group] = append(oldOrderByBody[group], owners[i])
	}
	var result []absorbAmbiguousOrder
	groups := slices.Sorted(maps.Keys(ownerByBodyPath))
	for _, group := range groups {
		pathOwners := ownerByBodyPath[group]
		if len(pathOwners) < 2 {
			continue
		}
		body := group[strings.Index(group, "\x01")+1:]
		newOwners := make([]int, 0, len(oldOrderByBody[group]))
		newIndexes := make([]int, 0, len(oldOrderByBody[group]))
		pathPositions := make(map[string]int, len(pathOwners))
		for i, unit := range newUnits {
			path := newPaths[i]
			if path == "" || path[strings.LastIndex(path, "\x00")+1:] != group[:strings.Index(group, "\x01")] || ownerTextKey(unit) != body {
				continue
			}
			oldPath := absorbOldHeadingPath(path, pathOwners)
			ownersForPath, ok := pathOwners[oldPath]
			if !ok {
				newOwners = nil
				break
			}
			position := pathPositions[oldPath]
			if position >= len(ownersForPath) {
				newOwners = nil
				break
			}
			newOwners = append(newOwners, ownersForPath[position])
			newIndexes = append(newIndexes, i)
			pathPositions[oldPath] = position + 1
		}
		oldOwners := oldOrderByBody[group]
		if len(newOwners) != len(oldOwners) || slices.Equal(newOwners, oldOwners) {
			continue
		}
		result = append(result, absorbAmbiguousOrder{oldOwners: oldOwners, newOwners: newOwners, newIndexes: newIndexes})
	}
	return result
}

func absorbOldHeadingPath(path string, pathOwners map[string][]int) string {
	if _, ok := pathOwners[path]; ok {
		return path
	}
	best := ""
	for candidate := range pathOwners {
		if len(candidate) > len(best) && strings.HasSuffix(path, "\x00"+candidate) {
			best = candidate
		}
	}
	if best != "" {
		return best
	}
	return path
}

func absorbUnitHeadingPaths(units [][]byte) []string {
	paths := make([]string, len(units))
	type headingPathEntry struct {
		level int
		text  string
	}
	var stack []headingPathEntry
	for i, unit := range units {
		text := strings.TrimSpace(string(bytes.TrimRight(unit, "\r\n")))
		if heading(text) {
			level := len(text) - len(strings.TrimLeft(text, "#"))
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, headingPathEntry{level: level, text: text})
			continue
		}
		if len(stack) > 0 {
			parts := make([]string, len(stack))
			for j, entry := range stack {
				parts[j] = entry.text
			}
			paths[i] = strings.Join(parts, "\x00")
		}
	}
	return paths
}

func absorbPermutationRefusal(out string, headers []preservedFragmentHeader, finalMatched []int, permutation *absorbIndexPermutation) error {
	if permutation == nil {
		return nil
	}
	if err := absorbAmbiguousPermutationRefusal(out, headers, finalMatched, permutation.ambiguous); err != nil {
		return err
	}
	if len(permutation.newToOld) != len(finalMatched) {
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
		moved = permutationLostBases(headers, finalMatched, permutation)
	}
	if len(moved) == 0 {
		return nil
	}
	return absorbPermutationError(out, moved)
}

// permutationLostBases names units that a reorder leaves without their old
// fragment's basis. Splitting a fragment in the old order stays allowed.
func permutationLostBases(headers []preservedFragmentHeader, finalMatched []int, permutation *absorbIndexPermutation) []string {
	if slices.IsSorted(permutation.newToOld) {
		return nil
	}
	hasBasis := func(owner int) bool {
		return owner >= 0 && owner < len(headers) && strings.Join(fragmentHeaderValues(headers[owner].header)["основание"], "") != ""
	}
	var lost []string
	for newIndex, oldUnitIndex := range permutation.newToOld {
		owner := permutation.oldOwners[oldUnitIndex]
		if hasBasis(owner) && !hasBasis(finalMatched[newIndex]) {
			lost = append(lost, fmt.Sprintf("%s: %d → %d", headers[owner].id, oldUnitIndex+1, newIndex+1))
		}
	}
	return lost
}

func absorbAmbiguousPermutationRefusal(out string, headers []preservedFragmentHeader, finalMatched []int, ambiguous []absorbAmbiguousOrder) error {
	for _, order := range ambiguous {
		matchesExpectedOwners := len(order.newIndexes) == len(order.newOwners)
		for i, index := range order.newIndexes {
			if index >= len(finalMatched) || finalMatched[index] != order.newOwners[i] {
				matchesExpectedOwners = false
				break
			}
		}
		if matchesExpectedOwners {
			continue
		}
		if !absorbOrderIsAmbiguous(order, headers) {
			continue
		}
		moved := make([]string, 0, len(order.oldOwners))
		for _, owner := range order.oldOwners {
			if owner < len(headers) && headers[owner].hasValues {
				moved = append(moved, headers[owner].id)
			}
		}
		return absorbPermutationError(out, moved)
	}
	return nil
}

func absorbOrderIsAmbiguous(order absorbAmbiguousOrder, headers []preservedFragmentHeader) bool {
	for _, owner := range order.oldOwners {
		if owner < len(headers) && headers[owner].hasValues {
			return true
		}
	}
	return false
}

func absorbPermutationError(out string, moved []string) error {
	return fmt.Errorf("%s: absorb does not reorder items with filled headers (%s); to avoid losing headers, restore the entire previous source file, including its original separators and final newline: %w", out, strings.Join(moved, ", "), errAbsorbPermutation)
}

// checkPermutation compares the actual fragment assignment in an absorb plan
// with the same unique-unit permutation in the source file.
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
			raw, err = readCodexFile(path)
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
	permutation := buildAbsorbIndexPermutation(old.plain, units, old.plainSpans)
	return absorbPermutationRefusal(m.out, headers, matched, permutation)
}
