package lex

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/aiseeq/akit/v2/ticketref"
)

var (
	basisPathToken         = regexp.MustCompile(`(?:~/|/)[^\s,;()<>]+|[\p{L}\p{N}_.-]+(?:/[\p{L}\p{N}_.-]+)+\.[\p{L}\p{N}]+(?::[0-9]+(?:[-–][0-9]+)?)?`)
	basisLineSuffix        = regexp.MustCompile(`:([0-9]+)(?:[-–]([0-9]+))?$`)
	basisRetiredAnnotation = regexp.MustCompile(`^\((?:файл удалён, найдено (?:0[1-9]|[12][0-9]|3[01])\.(?:0[1-9]|1[0-2])(?:\.[0-9]{4}(?:[^\p{L}\p{N}]|$)|[^.\p{L}\p{N}]|$)|прежний путь\))`)
)

const basisTokenTrimChars = "`'\"“”‘’«»[]{}.,;:!?…"
const basisAnnotationTailChars = "`'\"».,;:“”"

var basisEndpointRoots = map[string]bool{
	"2.0": true, "3.0": true, "api": true, "graphql": true,
	"profile": true, "rest": true, "user": true, "users": true,
}

func basisPathWarnings(codex, fragment string, values []string, config purposeConfig, extraRoots ...string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	var warnings []string
	var lookupErrors []error
	seen := map[string]struct{}{}
	temporary, err := temporaryBasisDirectories(codex, config.Temporary)
	if err != nil {
		return nil, err
	}
	for _, basis := range values {
		quotes := basisQuoteSpans(basis)
		for _, loc := range basisPathToken.FindAllStringIndex(basis, -1) {
			token := basis[loc[0]:loc[1]]
			ref := strings.TrimRight(token, basisTokenTrimChars)
			refEnd := loc[0] + len(ref)
			if basisPathIsQuotedProse(basis, loc[0], refEnd, quotes) || hasRetiredBasisAnnotation(basis[refEnd:]) {
				continue
			}
			warning, err := basisTokenWarning(codex, fragment, basis, loc[0], token, seen, temporary, config.Permanent, extraRoots)
			if err != nil {
				lookupErrors = append(lookupErrors, err)
			}
			if warning != "" {
				warnings = append(warnings, warning)
			}
		}
	}
	return warnings, errors.Join(lookupErrors...)
}

const basisTemporaryWarning = ": источник правила лежит во временной папке"

func temporaryBasisDirectories(codex string, configured []string) ([][]string, error) {
	var dirs [][]string
	for _, dir := range configured {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if strings.HasPrefix(dir, "~/") {
			dir = resolveRefTarget(codex, dir)
		} else if !filepath.IsAbs(dir) {
			dir = filepath.Join(codex, filepath.FromSlash(dir))
		}
		written := filepath.Clean(dir)
		paths := []string{written}
		resolved, err := filepath.EvalSymlinks(written)
		if err == nil {
			paths = append(paths, filepath.Clean(resolved))
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("resolve temporary directory %q: %w", written, err)
		}
		dirs = append(dirs, paths)
	}
	return dirs, nil
}

type basisQuoteSpan struct{ start, end int }

func basisQuoteSpans(text string) []basisQuoteSpan {
	var spans []basisQuoteSpan
	var guillemets []int
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		switch r {
		case '«':
			guillemets = append(guillemets, i+size)
		case '»':
			if n := len(guillemets); n > 0 {
				spans = append(spans, basisQuoteSpan{guillemets[n-1], i})
				guillemets = guillemets[:n-1]
			}
		}
		i += size
	}
	return append(spans, basisStraightQuoteSpans(text)...)
}

func basisStraightQuoteSpans(text string) []basisQuoteSpan {
	var spans []basisQuoteSpan
	pending := -1
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '"' {
			if pending >= 0 && basisCanCloseStraightQuote(text, i, i+size) {
				spans = append(spans, basisQuoteSpan{pending + size, i})
				pending = -1
			} else if basisCanOpenStraightQuote(text, i) {
				pending = i
			}
		}
		i += size
	}
	return spans
}

func basisCanOpenStraightQuote(text string, at int) bool {
	if at+1 < len(text) {
		r, _ := utf8.DecodeRuneInString(text[at+1:])
		if unicode.IsSpace(r) {
			return false
		}
	}
	if at == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(text[:at])
	return unicode.IsSpace(r) || strings.ContainsRune("([{«", r)
}

func basisCanCloseStraightQuote(text string, at, after int) bool {
	previous, _ := utf8.DecodeLastRuneInString(text[:at])
	if unicode.IsSpace(previous) {
		return false
	}
	if after >= len(text) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(text[after:])
	if strings.ContainsRune("([{«", r) {
		return false
	}
	return unicode.IsSpace(r) || unicode.IsPunct(r)
}

func basisPathIsQuotedProse(text string, start, end int, spans []basisQuoteSpan) bool {
	for _, span := range spans {
		if start < span.start || end > span.end {
			continue
		}
		for word := range strings.FieldsSeq(text[span.start:span.end]) {
			if !basisPathToken.MatchString(word) && strings.ContainsFunc(word, unicode.IsLetter) {
				return true
			}
		}
	}
	return false
}

func hasRetiredBasisAnnotation(rest string) bool {
	i := 0
	for i < len(rest) {
		r, size := utf8.DecodeRuneInString(rest[i:])
		if !strings.ContainsRune(basisAnnotationTailChars, r) {
			break
		}
		i += size
	}
	if i < len(rest) && rest[i] == ' ' {
		i++
	}
	return validRetiredBasisAnnotation(rest[i:])
}

func validRetiredBasisAnnotation(annotation string) bool {
	if !basisRetiredAnnotation.MatchString(annotation) {
		return false
	}
	depth := 0
	for _, r := range annotation {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

func basisTokenWarning(codex, fragment, basis string, start int, token string, seen map[string]struct{}, temporary [][]string, permanent string, extraRoots []string) (string, error) {
	ref := strings.TrimRight(token, basisTokenTrimChars)
	if isNonFileBasisReference(basis, start, ref) || ref == "" {
		return "", nil
	}
	if _, duplicate := seen[ref]; duplicate {
		return "", nil
	}
	seen[ref] = struct{}{}

	cleanedRef := ref
	ref, line, invalidLine := splitBasisLine(ref)
	target, err := basisReferenceTarget(codex, ref, line, extraRoots...)
	if err != nil {
		return "", fmt.Errorf("%s: check basis reference %q: %w", fragment, token, err)
	}
	if invalidLine || target == "" {
		return fragment + basisPathWarning + " " + strconv.Quote(cleanedRef), nil
	}
	inside, err := basisTargetIsInTemporary(target, temporary)
	if err != nil {
		return "", fmt.Errorf("%s: check basis reference %q: %w", fragment, token, err)
	}
	if !inside {
		return "", nil
	}
	warning := fragment + basisTemporaryWarning + " " + strconv.Quote(cleanedRef)
	if permanent != "" {
		warning += "; перенеси источник в " + strconv.Quote(permanent)
	}
	return warning, nil
}

func basisTargetIsInTemporary(target string, temporary [][]string) (bool, error) {
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("stat source %q: %w", target, err)
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	paths := []string{filepath.Clean(target)}
	resolved, err := filepath.EvalSymlinks(target)
	if err == nil {
		paths = append(paths, filepath.Clean(resolved))
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("resolve source %q: %w", target, err)
	}
	for _, dirPaths := range temporary {
		for _, dir := range dirPaths {
			for _, source := range paths {
				rel, err := filepath.Rel(dir, source)
				if err == nil && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func isNonFileBasisReference(basis string, start int, ref string) bool {
	return strings.HasPrefix(ref, "//") ||
		(start > 0 && (basis[start-1] == ':' || hasBasisPathWordBefore(basis, start))) ||
		(strings.HasPrefix(ref, "/") && !strings.Contains(ref[1:], "/") && filepath.Ext(ref) == "") ||
		isBasisEndpointPath(ref)
}

func splitBasisLine(ref string) (string, int, bool) {
	match := basisLineSuffix.FindStringSubmatch(ref)
	if len(match) < 2 {
		return ref, 0, false
	}
	line, ok := parseBasisLine(match[1])
	if len(match) > 2 && match[2] != "" {
		line, ok = parseBasisLine(match[2])
	}
	if !ok {
		return strings.TrimSuffix(ref, match[0]), 0, true
	}
	return strings.TrimSuffix(ref, match[0]), line, false
}

func parseBasisLine(value string) (int, bool) {
	maxInt := int(^uint(0) >> 1)
	line := 0
	for _, digit := range value {
		n := int(digit - '0')
		if line > (maxInt-n)/10 {
			return 0, false
		}
		line = line*10 + n
	}
	return line, true
}

// basisReferenceTarget returns the file the reference leads to, or "" when there is none.
func basisReferenceTarget(codex, ref string, line int, extraRoots ...string) (string, error) {
	var lookupErrors []error
	targets := basisReferenceTargets(codex, ref, extraRoots...)
	primaryFound := false
	for _, target := range targets {
		_, err := os.Stat(target)
		if err == nil {
			primaryFound = true
			exists, err := basisTargetExists(target, line)
			if err != nil {
				lookupErrors = append(lookupErrors, err)
			} else if exists {
				return target, nil
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			lookupErrors = append(lookupErrors, fmt.Errorf("stat %q: %w", target, err))
		}
	}
	if primaryFound {
		return "", errors.Join(lookupErrors...)
	}
	for _, target := range targets {
		for _, archived := range basisArchivedTargets(target) {
			info, err := os.Stat(archived)
			if err != nil {
				if !errors.Is(err, syscall.ENOTDIR) && !errors.Is(err, os.ErrNotExist) {
					lookupErrors = append(lookupErrors, fmt.Errorf("stat archived basis reference %q: %w", archived, err))
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			exists, err := basisTargetExists(archived, line)
			if err != nil {
				lookupErrors = append(lookupErrors, err)
			} else if exists {
				return archived, nil
			}
		}
	}
	return "", errors.Join(lookupErrors...)
}

// basisArchivedTargets returns the places tk archive moves docs/tasks/<file> to:
// docs/tasks-archive, or docs/tasks/archive when docs/tasks is a symlink.
func basisArchivedTargets(target string) []string {
	tasks := filepath.Dir(target)
	docs := filepath.Dir(tasks)
	if filepath.Base(tasks) != "tasks" || filepath.Base(docs) != "docs" {
		return nil
	}
	name := filepath.Base(target)
	var targets []string
	for _, archive := range ticketref.FolderArchives(tasks) {
		targets = append(targets, filepath.Join(archive, name))
	}
	return targets
}

func basisReferenceTargets(codex, ref string, extraRoots ...string) []string {
	if filepath.IsAbs(ref) || strings.HasPrefix(ref, "~/") {
		return []string{resolveRefTarget(codex, ref)}
	}
	roots := []string{codex}
	if home := os.Getenv("HOME"); home != "" {
		roots = append(roots, filepath.Join(home, ".claude", "skills"), home)
	}
	roots = append(roots, extraRoots...)
	seen := map[string]bool{}
	var targets []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		target := filepath.Clean(filepath.Join(root, filepath.FromSlash(ref)))
		if !seen[target] {
			seen[target] = true
			targets = append(targets, target)
		}
	}
	return targets
}

func basisTargetExists(target string, line int) (bool, error) {
	info, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %q: %w", target, err)
	}
	if line <= 0 {
		return true, nil
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return false, fmt.Errorf("read %q: %w", target, err)
	}
	lines := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		lines++
	}
	return line <= lines, nil
}

func isBasisEndpointPath(ref string) bool {
	if !strings.HasPrefix(ref, "/") || filepath.Ext(ref) != "" {
		return false
	}
	root := strings.SplitN(strings.TrimPrefix(ref, "/"), "/", 2)[0]
	return basisEndpointRoots[strings.ToLower(root)]
}

func hasBasisPathWordBefore(text string, index int) bool {
	r, _ := utf8.DecodeLastRuneInString(text[:index])
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_'
}
