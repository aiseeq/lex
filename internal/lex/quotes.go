package lex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

type QuotesToBasisOptions struct {
	Apply        bool
	Report       string
	OutputsUnder string
	Tree         string
}

type quoteSkip struct {
	Fragment string `json:"fragment"`
	Text     string `json:"text"`
}

type quoteOutput struct {
	Output      string `json:"output"`
	BytesBefore int    `json:"bytes_before"`
	BytesAfter  int    `json:"bytes_after"`
	Reason      string `json:"reason,omitempty"`
}

type quotesReport struct {
	FragmentsMoved int           `json:"fragments_moved"`
	Outputs        []quoteOutput `json:"outputs"`
	Untouched      []quoteSkip   `json:"untouched_parentheses"`
}

var exactUserQuote = regexp.MustCompile(`^пользователь [0-9]{2}\.[0-9]{2}(?:: «.*»)?$`)

// datedUserReference is matched unanchored: a time after the date («пользователь 03.02 10:15»)
// and forms like «правило решения — пользователь 03.02» are found by the first branch already.
var datedUserReference = regexp.MustCompile(`(?:пользователь (?:[0-9]{2}\.[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2})|(?:слова|уточнение|ответ|реплика|решение|срок|шаблон|выбор|заказ) пользователя\s*\(?\s*(?:[0-9]{2}\.[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2}))`)
var userMention = regexp.MustCompile(`(?:пользователь|пользователя|пользователю|пользователи|пользователей|пользователям|пользователях|пользователями)(?:[^а-яё]|$)`)
var userReferenceDate = regexp.MustCompile(`[0-9]{2}\.[0-9]{2}|[0-9]{4}-[0-9]{2}-[0-9]{2}`)
var openingQuote = regexp.MustCompile(`«`)
var undatedColleagueQuote = regexp.MustCompile(`пользователь\s+(?:ей|ему)\s*:\s*«`)
var unquotedWordPointer = regexp.MustCompile(`слово пользователя`)

type quoteMove struct {
	fragmentPath string
	fragmentID   string
	updated      []byte
}

type manualOutputError struct {
	output string
}

func (e manualOutputError) Error() string {
	return fmt.Sprintf("%s: output differs from manifest built_sha256; skipping transfer", e.output)
}

func QuotesToBasis(codex string, options QuotesToBasisOptions) error {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return fmt.Errorf("resolve codex: %w", err)
	}
	selected, tree, err := selectQuoteManifests(codex, options)
	if err != nil {
		return err
	}
	if err := validateQuoteApply(codex, selected, tree, options.Apply); err != nil {
		return err
	}
	var guard *codexWriteGuard
	if options.Apply || options.Report != "" {
		guard, err = newCodexWriteGuard(codex)
		if err != nil {
			return err
		}
	}
	if options.Apply {
		if err := preflightQuoteWrites(codex, selected, tree, guard); err != nil {
			return err
		}
	}
	if options.Report != "" {
		if err := guard.check(options.Report); err != nil {
			return err
		}
	}
	report, applyErrors, err := processSelectedQuoteManifests(codex, selected, tree, options.Apply, guard)
	if err != nil {
		return err
	}
	if err := writeQuotesReportWithGuard(guard, codex, options.Report, report); err != nil {
		return errors.Join(err, errors.Join(applyErrors...))
	}
	return errors.Join(applyErrors...)
}

func validateQuoteApply(codex string, selected []*selectedManifestUnder, tree string, apply bool) error {
	if !apply {
		return nil
	}
	for _, entry := range selected {
		if !entry.output {
			continue
		}
		if tree == "" {
			actual, err := os.ReadFile(entry.m.out)
			if err != nil {
				return fmt.Errorf("%s: read output: %w", entry.m.out, err)
			}
			if err := rejectForeignOutput(codex, entry.m.out, actual); err != nil {
				return err
			}
		}
		if err := validateFragmentHeaders(codex, entry.m.parts); err != nil {
			return err
		}
	}
	return nil
}

func processSelectedQuoteManifests(codex string, selected []*selectedManifestUnder, tree string, apply bool, guard *codexWriteGuard) (quotesReport, []error, error) {
	var report quotesReport
	seen := map[string]bool{}
	var applyErrors []error
	for _, entry := range selected {
		if !entry.output {
			continue
		}
		output, moves, skips, err := processQuoteManifest(codex, entry, tree, apply, guard)
		if err != nil {
			var manualErr manualOutputError
			if !errors.As(err, &manualErr) {
				return quotesReport{}, nil, err
			}
			applyErrors = append(applyErrors, err)
		}
		report.Outputs = append(report.Outputs, output)
		report.Untouched = append(report.Untouched, skips...)
		for _, move := range moves {
			if !seen[move.fragmentPath] {
				report.FragmentsMoved++
				seen[move.fragmentPath] = true
			}
		}
	}
	return report, applyErrors, nil
}

func preflightQuoteWrites(codex string, selected []*selectedManifestUnder, tree string, guard *codexWriteGuard) error {
	for _, entry := range selected {
		if !entry.output {
			continue
		}
		_, moves, _, err := processQuoteManifest(codex, entry, tree, false, nil)
		if err != nil {
			return err
		}
		if len(moves) == 0 {
			continue
		}
		for _, move := range moves {
			if err := guard.check(move.fragmentPath, move.fragmentPath); err != nil {
				return err
			}
		}
		if err := guard.check(entry.path, entry.path); err != nil {
			return err
		}
		out := entry.m.out
		if tree != "" {
			out = outputInTree(tree, entry.rel, entry.m.out)
		}
		if err := guard.check(out); err != nil {
			return err
		}
	}
	return nil
}

func selectQuoteManifests(codex string, options QuotesToBasisOptions) ([]*selectedManifestUnder, string, error) {
	paths, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil {
		return nil, "", fmt.Errorf("list manifests: %w", err)
	}
	sort.Strings(paths)
	if options.OutputsUnder == "" {
		selected := make([]*selectedManifestUnder, 0, len(paths))
		for _, path := range paths {
			m, readErr := readManifest(path)
			if readErr != nil {
				return nil, "", fmt.Errorf("%s: %w", path, readErr)
			}
			selected = append(selected, &selectedManifestUnder{path: path, m: m, output: true})
		}
		return selected, "", nil
	}
	abs, err := filepath.Abs(options.OutputsUnder)
	if err != nil {
		return nil, "", fmt.Errorf("resolve output scope: %w", err)
	}
	under := resolvePath(abs)
	tree, err := resolveOptionalTree(options.Tree)
	if err != nil {
		return nil, "", err
	}
	selected, _, problems, err := selectManifestsUnder(newManifestCatalog(paths), filepath.Clean(abs), under, tree)
	if err != nil {
		return nil, "", err
	}
	if len(problems) > 0 {
		return nil, "", fmt.Errorf("select outputs: %s", strings.Join(problems, "; "))
	}
	info, statErr := os.Stat(abs)
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, "", fmt.Errorf("inspect output scope %s: %w", abs, statErr)
	}
	if statErr == nil && !info.IsDir() {
		filtered := selected[:0]
		for _, entry := range selected {
			out, absErr := filepath.Abs(entry.m.out)
			if absErr != nil {
				return nil, "", fmt.Errorf("resolve output %s: %w", entry.m.out, absErr)
			}
			if resolvePath(out) == under {
				entry.rel = filepath.Base(under)
				filtered = append(filtered, entry)
			}
		}
		selected = filtered
	}
	return selected, tree, nil
}

func processQuoteManifest(codex string, entry *selectedManifestUnder, tree string, apply bool, guard *codexWriteGuard) (quoteOutput, []quoteMove, []quoteSkip, error) {
	m := entry.m
	purposeEnabled, err := diskPurposeSetting(codex)
	if err != nil {
		return quoteOutput{}, nil, nil, err
	}
	moves := make([]quoteMove, 0, len(m.parts))
	bodies := make(map[string][]byte, len(m.parts))
	var skips []quoteSkip
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return quoteOutput{}, nil, skips, fmt.Errorf("%s: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return quoteOutput{}, nil, skips, fmt.Errorf("%s: %w", path, err)
		}
		updated, newBody, moved, foundSkips, err := transferUserQuotes(raw, body, id)
		if err != nil {
			return quoteOutput{}, nil, skips, fmt.Errorf("%s: %w", path, err)
		}
		skips = append(skips, foundSkips...)
		rendered, _, err := renderPurpose(path, updated, newBody, purposeEnabled)
		if err != nil {
			return quoteOutput{}, nil, skips, err
		}
		bodies[id] = rendered
		if moved > 0 {
			moves = append(moves, quoteMove{fragmentPath: path, fragmentID: id, updated: updated})
		}
	}
	var after bytes.Buffer
	for _, id := range m.parts {
		after.Write(bodies[id])
	}
	built := after.Bytes()
	if m.header {
		built = generatedHeader(entry.path, built)
	}
	out := m.out
	if tree != "" {
		out = outputInTree(tree, entry.rel, m.out)
	}
	before, err := os.ReadFile(out)
	if err != nil {
		return quoteOutput{}, nil, skips, fmt.Errorf("%s: read output: %w", out, err)
	}
	result := quoteOutput{Output: out, BytesBefore: len(before), BytesAfter: len(built)}
	if apply && len(moves) > 0 {
		for _, move := range moves {
			if err := guard.check(move.fragmentPath, move.fragmentPath); err != nil {
				return quoteOutput{}, nil, skips, err
			}
		}
		if err := guard.check(entry.path, entry.path); err != nil {
			return quoteOutput{}, nil, skips, err
		}
		if err := guard.check(out); err != nil {
			return quoteOutput{}, nil, skips, err
		}
		if sha(before) != m.builtHash {
			result.Reason = "output differs from manifest built_sha256; fragments, manifest and output left unchanged"
			return result, nil, skips, manualOutputError{output: out}
		}
		if err := applyQuoteMoves(guard, entry, moves, built, out); err != nil {
			return quoteOutput{}, nil, skips, err
		}
	}
	return result, moves, skips, nil
}

func applyQuoteMoves(guard *codexWriteGuard, entry *selectedManifestUnder, moves []quoteMove, built []byte, output string) error {
	m := entry.m
	for _, move := range moves {
		if err := writeCodexFileWithGuard(guard, filepath.Dir(filepath.Dir(entry.path)), move.fragmentPath, move.updated, move.fragmentPath); err != nil {
			return fmt.Errorf("%s: write fragment: %w", move.fragmentPath, err)
		}
		m.fragmentHashes[move.fragmentID] = sha(move.updated)
	}
	m.builtHash = sha(built)
	if err := writeManifestWithGuard(guard, entry.path, m, m.links); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), directoryMode); err != nil {
		return fmt.Errorf("%s: create output directory: %w", output, err)
	}
	if err := writeCodexFileWithGuard(guard, filepath.Dir(filepath.Dir(entry.path)), output, built); err != nil {
		return fmt.Errorf("%s: write output: %w", output, err)
	}
	return nil
}

func writeQuotesReportWithGuard(guard *codexWriteGuard, codex, path string, report quotesReport) error {
	sort.Slice(report.Untouched, func(i, j int) bool {
		if report.Untouched[i].Fragment == report.Untouched[j].Fragment {
			return report.Untouched[i].Text < report.Untouched[j].Text
		}
		return report.Untouched[i].Fragment < report.Untouched[j].Fragment
	})
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	if err := writeCodexFileWithGuard(guard, codex, path, data); err != nil {
		return fmt.Errorf("%s: write report: %w", path, err)
	}
	return nil
}

func transferUserQuotes(raw, body []byte, id string) ([]byte, []byte, int, []quoteSkip, error) {
	text := string(body)
	var replacements []string
	var untouched []quoteSkip
	remove := make([][2]int, 0)
	for _, match := range userQuoteParentheses(body) {
		if !match.containsUser {
			continue
		}
		if match.exact {
			replacements = append(replacements, text[match.start:match.end])
			start, stop := quoteRemovalBounds(text, match.start, match.end)
			remove = append(remove, [2]int{start, stop})
		} else {
			untouched = append(untouched, quoteSkip{Fragment: id, Text: text[match.start:match.end]})
		}
	}
	if len(replacements) == 0 {
		return raw, body, 0, untouched, nil
	}
	remove = mergeQuoteRanges(text, remove)
	for n := len(remove) - 1; n >= 0; n-- {
		bounds := remove[n]
		text = text[:bounds[0]] + text[bounds[1]:]
	}
	headerBody := raw[:len(raw)-len(body)]
	updated, ok := setBasis(append(headerBody, []byte(text)...), strings.Join(replacements, "; "))
	if !ok {
		return nil, nil, 0, untouched, fmt.Errorf("%s: cannot move quotes: missing основание field", id)
	}
	newBody, err := fragmentBody(updated)
	if err != nil {
		return nil, nil, 0, untouched, err
	}
	return updated, newBody, len(replacements), untouched, nil
}

func hasUserQuoteInText(body []byte) bool {
	text := string(body)
	return datedUserReference.MatchString(text) || (hasDatedUserQuote(text) && !unquotedWordPointer.MatchString(text)) || undatedColleagueQuote.MatchString(text)
}

func hasDatedUserQuote(text string) bool {
	users := userMention.FindAllStringIndex(text, -1)
	dates := userReferenceDate.FindAllStringIndex(text, -1)
	quotes := openingQuote.FindAllStringIndex(text, -1)
	// Keep the date and quote tied to the same short user reference, counting Unicode characters.
	for _, user := range users {
		for _, date := range dates {
			if user[0] > date[0] || utf8.RuneCountInString(text[user[0]:date[0]]) > 110 {
				continue
			}
			for _, quote := range quotes {
				if quote[0] >= date[0] && utf8.RuneCountInString(text[user[0]:quote[0]]) <= 110 {
					return true
				}
			}
		}
	}
	return false
}

type userQuoteParenthesis struct {
	start, end   int
	containsUser bool
	exact        bool
}

func userQuoteParentheses(body []byte) []userQuoteParenthesis {
	text := string(body)
	var found []userQuoteParenthesis
	for i := 0; i < len(text); i++ {
		if text[i] != '(' {
			continue
		}
		depth, end := 1, i+1
		for ; end < len(text) && depth > 0; end++ {
			switch text[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
		}
		if depth != 0 {
			continue
		}
		candidate := text[i+1 : end-1]
		found = append(found, userQuoteParenthesis{
			start: i, end: end, containsUser: strings.Contains(candidate, "пользователь"),
			exact: exactUserQuote.MatchString(candidate),
		})
		i = end - 1
	}
	return found
}

func mergeQuoteRanges(text string, ranges [][2]int) [][2]int {
	merged := make([][2]int, 0, len(ranges))
	for _, span := range ranges {
		last := len(merged) - 1
		if last >= 0 && span[0] <= merged[last][1] {
			if span[1] > merged[last][1] {
				merged[last][1] = span[1]
			}
			continue
		}
		merged = append(merged, span)
	}
	for i := range merged {
		lineStart := strings.LastIndex(text[:merged[i][0]], "\n") + 1
		if strings.TrimSpace(text[lineStart:merged[i][0]]) == "" {
			for merged[i][1] < len(text) && (text[merged[i][1]] == ' ' || text[merged[i][1]] == '\t') {
				merged[i][1]++
			}
		}
	}
	return merged
}

func quoteRemovalBounds(text string, start, end int) (int, int) {
	lineStart := strings.LastIndex(text[:start], "\n") + 1
	if strings.TrimSpace(text[lineStart:start]) == "" {
		for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
			end++
		}
		return start, end
	}
	for start > lineStart && (text[start-1] == ' ' || text[start-1] == '\t') {
		start--
	}
	return start, end
}

func setBasis(raw []byte, added string) ([]byte, bool) {
	header := rawFragmentHeader(raw)
	lines := bytes.SplitAfter(header, []byte("\n"))
	for i, line := range lines {
		after, ok := bytes.CutPrefix(line, []byte("основание: "))
		if bytes.Equal(line, []byte("основание:\n")) {
			after = nil
			ok = true
		}
		if ok {
			value := bytes.TrimSuffix(after, []byte("\n"))
			if len(value) != 0 {
				added = string(value) + "; " + added
			}
			lines[i] = []byte("основание: " + added + "\n")
			return append(bytes.Join(lines, nil), raw[len(header):]...), true
		}
	}
	return nil, false
}
