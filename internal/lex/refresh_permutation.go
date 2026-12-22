package lex

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var errRefreshPermutation = errors.New("refresh refused: full permutation")
var errFragmentOwner = errors.New("would assign basis")
var errAbsorbPermutation = errors.New("absorb refused: full permutation")

// refreshIndexPermutation records the source-to-clean-unit relationship before
// protectRefreshFragments can move separator bytes between units.
type refreshIndexPermutation struct {
	newToOld  []int
	oldOwners []int
	ambiguous []refreshAmbiguousOrder
}

type refreshAmbiguousOrder struct {
	oldOwners  []int
	newOwners  []int
	newIndexes []int
}

type plannedOwnerFragment struct {
	id  string
	raw []byte
}

// ownerTextKey drops whole separator lines anywhere in the body. Preserve
// indentation, trailing spaces and line endings on lines that carry text.
func ownerTextKey(body []byte) string {
	state := splitMarkdown(body, true)
	key := bytes.TrimLeft(bytes.Join(state.units, nil), "\r\n")
	if state.activeFence != 0 {
		// Blank lines at the end of an unclosed fence are still code.
		return cleanLine(key)
	}
	return string(bytes.TrimRight(key, "\r\n"))
}

func fragmentOwner(raw []byte) (body []byte, basis string, err error) {
	raw, _, _ = normalizeFragment(raw)
	body, err = fragmentBody(raw)
	if err != nil {
		return nil, "", err
	}
	bases := fragmentHeaderValues(raw)["основание"]
	if len(bases) != 1 {
		return nil, "", errors.New("invalid fragment header: expected one основание field")
	}
	return body, bases[0], nil
}

// Repeated text can keep any of its previous bases. Include an empty basis
// in the set so that unowned text is distinguishable from entirely new text.
//
// Refresh splits its own fragments into blocks and can hand a block to another
// of their headers, so blocks of parts count too. An equal block elsewhere,
// such as a heading of a record, did not move and is not an owner.
func refuseChangedFragmentOwners(codex, operation string, parts []string, planned []plannedOwnerFragment, catalog *manifestCatalog) error {
	// Combine manifest IDs (including paths through symlinks) with loose files.
	ids, err := occupiedFragmentIDs(codex, catalog, true)
	if err != nil {
		return err
	}
	owners := make(map[string]map[string]bool)
	addOwner := func(body []byte, basis string) {
		key := ownerTextKey(body)
		if owners[key] == nil {
			owners[key] = make(map[string]bool)
		}
		owners[key][basis] = true
	}
	for id := range ids {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s refused before writing: cannot read fragment %s to check owners: %w", operation, id, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s refused before writing: cannot read fragment %s to check owners: %w", operation, id, err)
		}
		// Loose Markdown files need not be lex fragments.
		if body, basis, err := fragmentOwner(raw); err == nil {
			addOwner(body, basis)
			if !slices.Contains(parts, id) {
				continue
			}
			for _, unit := range split(body) {
				if len(bytes.TrimSpace(unit)) > 0 {
					addOwner(unit, basis)
				}
			}
		}
	}
	for _, fragment := range planned {
		body, basis, err := fragmentOwner(fragment.raw)
		if err != nil {
			return fmt.Errorf("%s: check planned fragment owner: %w", fragment.id, err)
		}
		if basis == "" {
			continue
		}
		if previous := owners[ownerTextKey(body)]; previous != nil && !previous[basis] {
			return fmt.Errorf("%s: %s %w %q to existing text from a different fragment; %s refused before writing", fragment.id, operation, errFragmentOwner, basis, operation)
		}
	}
	return nil
}

func buildRefreshIndexPermutation(oldPlain []byte, newUnits [][]byte, spans []purposeSpan) *refreshIndexPermutation {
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

	permutation := &refreshIndexPermutation{oldOwners: owners}
	permutation.ambiguous = refreshAmbiguousOrders(oldUnits, newUnits, owners)
	if len(oldUnits) < 2 || len(oldUnits) != len(newUnits) {
		if len(permutation.ambiguous) == 0 {
			return nil
		}
		return permutation
	}
	positions := make(map[string][]int, len(oldUnits))
	for i, unit := range oldUnits {
		key := refreshPermutationUnitKey(unit)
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
		indexes := positions[refreshPermutationUnitKey(unit)]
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

// refreshAmbiguousOrders finds repeated body units under distinct heading
// paths. If their path order changes, positional matching cannot tell which
// filled fragment header belongs to which repeated body.
func refreshAmbiguousOrders(oldUnits, newUnits [][]byte, owners []int) []refreshAmbiguousOrder {
	oldPaths := refreshUnitHeadingPaths(oldUnits)
	newPaths := refreshUnitHeadingPaths(newUnits)
	ownerByBodyPath := make(map[string]map[string][]int)
	oldOrderByBody := make(map[string][]int)
	for i, unit := range oldUnits {
		path := oldPaths[i]
		if path == "" {
			continue
		}
		body := refreshPermutationUnitKey(unit)
		leaf := path[strings.LastIndex(path, "\x00")+1:]
		group := leaf + "\x01" + body
		if ownerByBodyPath[group] == nil {
			ownerByBodyPath[group] = make(map[string][]int)
		}
		ownerByBodyPath[group][path] = append(ownerByBodyPath[group][path], owners[i])
		oldOrderByBody[group] = append(oldOrderByBody[group], owners[i])
	}
	var result []refreshAmbiguousOrder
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
			if path == "" || path[strings.LastIndex(path, "\x00")+1:] != group[:strings.Index(group, "\x01")] || refreshPermutationUnitKey(unit) != body {
				continue
			}
			oldPath := refreshOldHeadingPath(path, pathOwners)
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
		result = append(result, refreshAmbiguousOrder{oldOwners: oldOwners, newOwners: newOwners, newIndexes: newIndexes})
	}
	return result
}

func refreshOldHeadingPath(path string, pathOwners map[string][]int) string {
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

func refreshUnitHeadingPaths(units [][]byte) []string {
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

// Leading blank lines belong to the document boundary, not to a unit's
// identity. Ignore them on both sides so adding or removing one does not hide
// an otherwise exact permutation.
func refreshPermutationUnitKey(unit []byte) string {
	return string(bytes.TrimRight(bytes.TrimLeft(unit, "\r\n"), "\r\n"))
}

func refreshPermutationRefusal(operation, out string, headers []preservedFragmentHeader, finalMatched []int, permutation *refreshIndexPermutation) error {
	if permutation == nil {
		return nil
	}
	if err := refreshAmbiguousPermutationRefusal(operation, out, headers, finalMatched, permutation.ambiguous); err != nil {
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
		// An empty header still names the target of incoming links.
		if oldHeaderIndex < 0 || oldHeaderIndex >= len(headers) || !headers[oldHeaderIndex].hasValues && !headers[oldHeaderIndex].hasIncoming {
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
	return refreshPermutationError(operation, out, moved)
}

// permutationLostBases names units that a reorder leaves without the basis of
// their old fragment. Splitting a fragment in the old order stays allowed.
func permutationLostBases(headers []preservedFragmentHeader, finalMatched []int, permutation *refreshIndexPermutation) []string {
	if slices.IsSorted(permutation.newToOld) {
		return nil
	}
	hasBasis := func(owner int) bool {
		return owner >= 0 && owner < len(headers) && strings.Join(fragmentHeaderValues(headers[owner].header)["основание"], "") != ""
	}
	var lost []string
	for newIndex, oldUnitIndex := range permutation.newToOld {
		if owner := permutation.oldOwners[oldUnitIndex]; hasBasis(owner) && !hasBasis(finalMatched[newIndex]) {
			lost = append(lost, fmt.Sprintf("%s: %d → %d", headers[owner].id, oldUnitIndex+1, newIndex+1))
		}
	}
	return lost
}

func refreshAmbiguousPermutationRefusal(operation, out string, headers []preservedFragmentHeader, finalMatched []int, ambiguous []refreshAmbiguousOrder) error {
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
		if !refreshOrderIsAmbiguous(order, headers) {
			continue
		}
		moved := make([]string, 0, len(order.oldOwners))
		for _, owner := range order.oldOwners {
			if owner < len(headers) && (headers[owner].hasValues || headers[owner].hasIncoming) {
				moved = append(moved, headers[owner].id)
			}
		}
		return refreshPermutationError(operation, out, moved)
	}
	return nil
}

func refreshOrderIsAmbiguous(order refreshAmbiguousOrder, headers []preservedFragmentHeader) bool {
	for _, owner := range order.oldOwners {
		if owner < len(headers) && (headers[owner].hasValues || headers[owner].hasIncoming) {
			return true
		}
	}
	return false
}

func refreshPermutationError(operation, out string, moved []string) error {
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
