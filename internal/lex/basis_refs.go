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
	"unicode"
	"unicode/utf8"
)

var (
	basisPathToken  = regexp.MustCompile(`(?:~/|/)[^\s,;()<>]+|[\p{L}\p{N}_.-]+(?:/[\p{L}\p{N}_.-]+)+\.[\p{L}\p{N}]+(?::[0-9]+(?:[-–][0-9]+)?)?`)
	basisLineSuffix = regexp.MustCompile(`:([0-9]+)(?:[-–]([0-9]+))?$`)
)

var basisEndpointRoots = map[string]bool{
	"2.0": true, "3.0": true, "api": true, "graphql": true,
	"profile": true, "rest": true, "user": true, "users": true,
}

func basisPathWarnings(codex, fragment string, values []string, extraRoots ...string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	var warnings []string
	var lookupErrors []error
	seen := map[string]struct{}{}
	for _, basis := range values {
		for _, loc := range basisPathToken.FindAllStringIndex(basis, -1) {
			token := basis[loc[0]:loc[1]]
			warning, err := basisTokenWarning(codex, fragment, basis, loc[0], token, seen, extraRoots)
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

func basisTokenWarning(codex, fragment, basis string, start int, token string, seen map[string]struct{}, extraRoots []string) (string, error) {
	ref := strings.TrimRight(token, "`'\"“”‘’«»[]{}.,;:!?…")
	if isNonFileBasisReference(basis, start, ref) || ref == "" {
		return "", nil
	}
	if _, duplicate := seen[ref]; duplicate {
		return "", nil
	}
	seen[ref] = struct{}{}

	cleanedRef := ref
	ref, line, invalidLine := splitBasisLine(ref)
	exists, err := basisReferenceExists(codex, ref, line, extraRoots...)
	if err != nil {
		return "", fmt.Errorf("%s: check basis reference %q: %w", fragment, token, err)
	}
	if invalidLine || !exists {
		return fragment + basisPathWarning + " " + strconv.Quote(cleanedRef), nil
	}
	return "", nil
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

func basisReferenceExists(codex, ref string, line int, extraRoots ...string) (bool, error) {
	var lookupErrors []error
	for _, target := range basisReferenceTargets(codex, ref, extraRoots...) {
		exists, err := basisTargetExists(target, line)
		if err != nil {
			lookupErrors = append(lookupErrors, err)
			continue
		}
		if exists {
			return true, nil
		}
	}
	return false, errors.Join(lookupErrors...)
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
