package lex

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

var errFragmentOwner = errors.New("would assign basis")

type plannedOwnerFragment struct {
	id  string
	raw []byte
}

// ownerTextKey drops whole separator lines anywhere in the body. Preserve
// indentation, trailing spaces and line endings on lines that carry text.
// Separators belong to the document, not to a unit: adding or removing one must
// not hide an otherwise exact permutation.
func ownerTextKey(body []byte) string {
	state := splitMarkdown(body, true)
	key := bytes.TrimLeft(bytes.Join(state.units, nil), "\r\n")
	if state.activeFence.Mark != "" {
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
// An edit can hand a block of a fragment to another header of the same file,
// so blocks of parts count too. An equal block elsewhere, such as a heading of
// a record, did not move and is not an owner.
func refuseChangedFragmentOwners(codex string, parts []string, planned []plannedOwnerFragment, catalog *manifestCatalog) error {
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
			return fmt.Errorf("absorb refused before writing: cannot read fragment %s to check owners: %w", id, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		raw, err := readCodexFile(path)
		if err != nil {
			return fmt.Errorf("absorb refused before writing: cannot read fragment %s to check owners: %w", id, err)
		}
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
		if basis != "" && owners[ownerTextKey(body)] != nil && !owners[ownerTextKey(body)][basis] {
			return fmt.Errorf("%s: absorb %w %q to existing text from a different fragment; absorb refused before writing", fragment.id, errFragmentOwner, basis)
		}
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
		raw, err := readCodexFile(path)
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
