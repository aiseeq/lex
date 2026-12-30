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

// An item is one fragment of a manifest: a list item with the lines nested in it, a paragraph or a heading.

type ItemAction string

const (
	ItemAdd    ItemAction = "add"
	ItemDelete ItemAction = "del"
	ItemMove   ItemAction = "move"
	ItemSet    ItemAction = "set"
)

// ItemField is a header field of a fragment and its new value.
type ItemField struct{ Name, Value string }

// ItemChange is one edit of the items of a built file. Item and Anchor are fragment ids or texts found once in the file.
type ItemChange struct {
	Action ItemAction
	Item   string // the item to delete, move or set
	Text   string // the item to add
	Anchor string // the place for add and move: after this item, or before it
	Before bool
	Fields []ItemField
}

type ItemResult struct {
	SubResult
	ID       string   // the item added or set
	Warnings []string // what lex check says about its fields
	Empty    []string // its fields цель and основание without a value, when it is a rule
}

// Item changes the items of a built file: the fragments, the manifest and the file together, or nothing.
func Item(codex, file string, change ItemChange) (ItemResult, error) {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return ItemResult{}, err
	}
	worktree, err := findWorktreeCopy(codex, file)
	if errors.Is(err, errNotWorktreeCopy) {
		return itemOutput(codex, file, change)
	}
	if err != nil {
		return ItemResult{}, err
	}
	var result ItemResult
	err = worktree.edit(func(main string) (err error) {
		result, err = itemOutput(codex, main, change)
		return err
	})
	return result, err
}

// itemEdit is the edited list of the items of an open output.
type itemEdit struct {
	*openOutput
	parts []string
	extra []subWriteItem
}

func itemOutput(codex, file string, change ItemChange) (ItemResult, error) {
	open, err := openManifestOutput(codex, file)
	if err != nil {
		return ItemResult{}, err
	}
	e := &itemEdit{openOutput: open, parts: slices.Clone(open.m.parts)}
	var id string
	switch change.Action {
	case ItemAdd:
		id, err = e.add(change)
	case ItemDelete:
		err = e.del(change.Item)
	case ItemMove:
		err = e.move(change)
	case ItemSet:
		id, err = e.set(change)
	default:
		err = fmt.Errorf("unknown item action %q", change.Action)
	}
	if err != nil {
		return ItemResult{}, err
	}
	if err := e.checkShared(id); err != nil {
		return ItemResult{}, err
	}
	edited := subChange{extra: e.extra}
	m := e.m
	m.parts = e.parts
	layout, err := e.build(m)
	if err != nil {
		return ItemResult{}, subRefuse("%s: the edited items do not build: %v", file, err)
	}
	edited.want = layout.out
	if !slices.Equal(e.parts, e.m.parts) {
		edited.parts = e.parts
	}
	result := ItemResult{ID: id}
	if result.SubResult, err = e.write(edited); err != nil || id == "" {
		return result, err
	}
	return result, e.describe(&result)
}

// describe adds the warnings of lex check about the fields of a rule.
func (e *itemEdit) describe(result *ItemResult) error {
	raw, body, err := e.fragment(result.ID)
	if err != nil || fragmentIsNotRule(raw, body) {
		return err
	}
	values := fragmentHeaderValues(raw)
	result.Warnings = ruleOnlyWarnings(fragmentPath(e.codex, result.ID), body, values)
	for _, field := range []string{"цель", "основание"} {
		if !nonemptyHeaderValue(values, field) {
			result.Empty = append(result.Empty, field)
		}
	}
	return nil
}

func (e *itemEdit) add(change ItemChange) (string, error) {
	at, err := e.place(change)
	if err != nil {
		return "", err
	}
	text := []byte(change.Text)
	head, _ := blankEnds(text)
	for range head {
		_, text, _ = bytes.Cut(text, []byte("\n"))
	}
	text = bytes.TrimRight(text, " \t\r\n")
	switch {
	case len(text) == 0:
		return "", subRefuse("the text of the new item is empty")
	case text[0] == ' ' || text[0] == '\t':
		return "", subRefuse("the new item starts with a space, so it would be a part of the item above it")
	}
	lines := bytes.SplitAfter(append(text, '\n'), []byte("\n"))
	if frontMatterLength(lines) > 0 {
		return "", subRefuse("the new item is front matter; lex item does not add it")
	}
	planned, err := planInsertedFragments(e.codex, e.selected, e.m.parts, map[int][]lineHunk{0: {{newEnd: len(lines)}}}, lines, e.catalog)
	if err != nil {
		return "", err
	}
	if n := len(planned[0]); n != 1 {
		return "", subRefuse("the text of the new item is %d items by the import split; add them one by one", n)
	}
	item := planned[0][0]
	raw, err := withFields(item.raw, change.Fields)
	if err != nil {
		return "", err
	}
	e.raws[item.path] = raw
	return item.id, e.insert(at, item.id)
}

func (e *itemEdit) del(text string) error {
	at, err := e.find(text)
	if err != nil {
		return err
	}
	if len(e.parts) == 1 {
		return subRefuse("%s: this is the only item of the file", e.file)
	}
	id := e.parts[at]
	if err := e.remove(at); err != nil {
		return err
	}
	users, err := e.otherOutputs(id)
	if err != nil || len(users) > 0 {
		return err
	}
	path := fragmentPath(e.codex, id)
	raw, err := e.read(path)
	if err != nil {
		return err
	}
	lost, err := addLostCodeLinks(e.codex, preservedFragmentHeader{id: id, header: fragmentHeader(raw)})
	if err != nil {
		return err
	}
	if lost != nil {
		data, err := encodeLostCodeLinks(lost)
		if err != nil {
			return err
		}
		debt := lostCodePath(e.codex)
		old, err := readCodexFile(debt)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read lost code links: %w", err)
		}
		e.extra = append(e.extra, subWriteItem{path: debt, data: data, old: old, existed: err == nil})
	}
	e.extra = append(e.extra, subWriteItem{path: path, old: raw, existed: true, allowed: true, remove: true})
	return nil
}

func (e *itemEdit) move(change ItemChange) error {
	from, err := e.find(change.Item)
	if err != nil {
		return err
	}
	to, err := e.place(change)
	if err != nil {
		return err
	}
	if anchor, err := e.find(change.Anchor); err != nil || anchor == from {
		return errors.Join(err, subRefuse("%s: the item cannot move next to itself", e.file))
	}
	if to == from || to == from+1 {
		return nil // it is there already
	}
	id := e.parts[from]
	if err := e.remove(from); err != nil {
		return err
	}
	if to > from {
		to--
	}
	return e.insert(to, id)
}

func (e *itemEdit) set(change ItemChange) (string, error) {
	at, err := e.find(change.Item)
	if err != nil {
		return "", err
	}
	path := fragmentPath(e.codex, e.parts[at])
	raw, err := e.read(path)
	if err != nil {
		return "", err
	}
	if raw, err = withFields(raw, change.Fields); err != nil {
		return "", err
	}
	e.raws[path] = raw
	return e.parts[at], nil
}

// place returns the index a new item gets next to the anchor.
func (e *itemEdit) place(change ItemChange) (int, error) {
	at, err := e.find(change.Anchor)
	if err != nil || change.Before {
		return at, err
	}
	return at + 1, nil
}

// find returns the index of the item with this id, or of the only item that holds this text.
func (e *itemEdit) find(item string) (int, error) {
	id := item
	if !slices.Contains(e.m.parts, item) {
		path, err := e.fragmentWithText([]byte(item))
		if err != nil {
			return 0, err
		}
		id = e.m.parts[slices.IndexFunc(e.m.parts, func(id string) bool { return fragmentPath(e.codex, id) == path })]
	}
	at := slices.Index(e.m.parts, id)
	if slices.Contains(e.m.parts[at+1:], id) {
		return 0, subRefuse("%s: item %s stands in the file more than once", e.file, id)
	}
	return at, nil
}

func (e *itemEdit) fragmentWithText(text []byte) (string, error) {
	out := e.layout.out
	at := bytes.Index(out, text)
	if at < 0 || len(text) == 0 {
		return "", subRefuse("%s: no item has the id or the text %q", e.file, trunc(string(text)))
	}
	var starts []int
	for next := at; next >= 0; {
		starts = append(starts, next)
		more := bytes.Index(out[next+1:], text)
		if more < 0 {
			break
		}
		next += 1 + more
	}
	if len(starts) > 1 {
		return "", subRefuse("%s: the text %q is in the file %d times (lines %v): give more of the item, or its fragment id", e.file, trunc(string(text)), len(starts), subLines(out, starts))
	}
	var paths []string
	owner := ""
	for _, seg := range e.layout.segs {
		if seg.path != "" {
			owner = seg.path
		}
		if seg.start >= at+len(text) || seg.end <= at {
			continue
		}
		if seg.label == headerLineLabel {
			return "", subRefuse("%s: %q is in the lex header line, which no item holds", e.file, trunc(string(text)))
		}
		if !slices.Contains(paths, owner) {
			paths = append(paths, owner)
		}
	}
	if len(paths) != 1 {
		return "", subRefuse("%s: the text %q spans %d items: %s", e.file, trunc(string(text)), len(paths), strings.Join(paths, ", "))
	}
	return paths[0], nil
}

func fragmentPath(codex, id string) string {
	return filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
}

func (e *itemEdit) fragment(id string) (raw, body []byte, err error) {
	path := fragmentPath(e.codex, id)
	if raw, err = e.read(path); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if body, err = fragmentBody(raw); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return raw, body, nil
}

// checkShared refuses when a fragment that other files use changes only because the item next to it did.
func (e *itemEdit) checkShared(edited string) error {
	for _, id := range e.m.parts {
		path := fragmentPath(e.codex, id)
		if id == edited || bytes.Equal(e.orig[path], e.raws[path]) {
			continue
		}
		users, err := e.otherOutputs(id)
		if err != nil {
			return err
		}
		if len(users) > 0 {
			return subRefuse("%s: the blank lines after item %s would change, and it is also in %s; nothing is written", e.file, id, strings.Join(users, ", "))
		}
	}
	return nil
}

func (e *itemEdit) otherOutputs(id string) ([]string, error) {
	users, err := e.catalog.manifestsUsing(id)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(users), func(out string) bool { return out == e.m.out }), nil
}
