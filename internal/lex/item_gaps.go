package lex

import (
	"bytes"
	"slices"
)

// Blank lines between items are kept at the end of the fragment above them, sometimes at the start of the one below,
// but they belong to the place: an item taken out or put in must not take them along. A gap is the number of line breaks
// between the texts of two items, 1 when there is no blank line. Only the fragment above a gap is changed.

const blankLineGap = 2

// textEnd returns where the text of an item ends: before the line break of its last line that is not blank.
func textEnd(body []byte) int {
	end := len(bytes.TrimRight(body, " \t\r\n"))
	lineBreak := bytes.IndexByte(body[end:], '\n')
	if lineBreak < 0 {
		return len(body)
	}
	return end + len(bytes.TrimSuffix(body[end:end+lineBreak], []byte("\r")))
}

// blankEnds returns the numbers of line breaks before the text of an item and after it.
func blankEnds(body []byte) (head, tail int) {
	start := len(body) - len(bytes.TrimLeft(body, " \t\r\n"))
	if start < len(body) {
		head = bytes.Count(body[:start], []byte("\n"))
	}
	return head, bytes.Count(body[textEnd(body):], []byte("\n"))
}

func (e *itemEdit) blankEnds(at int) (head, tail int, err error) {
	_, body, err := e.fragment(e.parts[at])
	if err != nil {
		return 0, 0, err
	}
	head, tail = blankEnds(body)
	return head, tail, nil
}

// gap returns the gap below the item, 0 for no item above or below it.
func (e *itemEdit) gap(at int) (int, error) {
	if at < 0 || at+1 >= len(e.parts) {
		return 0, nil
	}
	_, tail, err := e.blankEnds(at)
	if err != nil {
		return 0, err
	}
	head, _, err := e.blankEnds(at + 1)
	return tail + head, err
}

func (e *itemEdit) setGap(at, gap int) error {
	head, _, err := e.blankEnds(at + 1)
	if err != nil {
		return err
	}
	return e.setTail(at, max(1, gap-head))
}

// lineBreak returns the line break of an item, or of the file for an item without one.
func (e *itemEdit) lineBreak(body []byte) []byte {
	if !bytes.Contains(body, []byte("\n")) {
		body = e.layout.out
	}
	if bytes.Contains(body, []byte("\r\n")) {
		return []byte("\r\n")
	}
	return []byte("\n")
}

func (e *itemEdit) setTail(at, breaks int) error {
	id := e.parts[at]
	raw, body, err := e.fragment(id)
	if err != nil {
		return err
	}
	if _, tail := blankEnds(body); tail == breaks {
		return nil
	}
	header := raw[:len(raw)-len(body)]
	e.raws[fragmentPath(e.codex, id)] = slices.Concat(header, body[:textEnd(body)], bytes.Repeat(e.lineBreak(body), breaks))
	return nil
}

// itemKind is what an item is for the gaps around it.
type itemKind int

const (
	kindOther itemKind = iota
	kindList
	kindHeading
)

func (e *itemEdit) kind(at int) (itemKind, error) {
	if at < 0 || at >= len(e.parts) {
		return kindOther, nil
	}
	_, body, err := e.fragment(e.parts[at])
	body = bytes.TrimSpace(body)
	switch {
	case itemRE.Match(body):
		return kindList, err
	case heading(string(body)):
		return kindHeading, err
	}
	return kindOther, err
}

// refuseFrontMatter refuses to touch the front matter of the file, which must stay at its top.
func (e *itemEdit) refuseFrontMatter(at int) error {
	_, body, err := e.fragment(e.parts[at])
	if err != nil {
		return err
	}
	if frontMatterLength(bytes.SplitAfter(body, []byte("\n"))) > 0 {
		return subRefuse("%s: the front matter stays at the top of the file", e.file)
	}
	return nil
}

// remove takes an item out; the wider of the gaps around it stays.
func (e *itemEdit) remove(at int) error {
	if err := e.refuseFrontMatter(at); err != nil {
		return err
	}
	above, err := e.gap(at - 1)
	if err != nil {
		return err
	}
	below, err := e.gap(at)
	if err != nil {
		return err
	}
	_, tail, err := e.blankEnds(at)
	if err != nil {
		return err
	}
	e.parts = slices.Delete(e.parts, at, at+1)
	switch at {
	case 0:
		return nil
	case len(e.parts):
		return e.setTail(at-1, tail) // the end of the file
	}
	return e.setGap(at-1, max(above, below))
}

// insert puts an item in. A list item next to another one takes its place, so the gap on the other side stays; a heading
// keeps the gap below it, list items stand without a blank line, and everything else gets one.
func (e *itemEdit) insert(at int, id string) error {
	if at == 0 {
		if err := e.refuseFrontMatter(0); err != nil {
			return err
		}
	}
	was, err := e.gap(at - 1)
	if err != nil {
		return err
	}
	last, tail := at == len(e.parts), 0
	if last {
		if _, tail, err = e.blankEnds(at - 1); err != nil {
			return err
		}
	}
	e.parts = slices.Insert(e.parts, at, id)
	var kinds [3]itemKind // of the item above, this one and the one below
	for i := range kinds {
		if kinds[i], err = e.kind(at - 1 + i); err != nil {
			return err
		}
	}
	above, own, below := kinds[0], kinds[1], kinds[2]
	joinsAbove, joinsBelow := above == kindList && own == kindList, own == kindList && below == kindList
	gap := func(keep, list bool) int {
		switch {
		case keep && was > 0:
			return was
		case list:
			return 1
		}
		return max(blankLineGap, was)
	}
	if at > 0 {
		if err := e.setGap(at-1, gap(above == kindHeading || joinsBelow, joinsAbove)); err != nil {
			return err
		}
	}
	if last {
		return e.setTail(at, tail)
	}
	return e.setGap(at, gap(joinsAbove, joinsBelow))
}
