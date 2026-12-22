package lex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

type outputLink struct {
	path, target string
	targetSet    bool
}

type manifestError struct {
	path string
	err  error
}

func (e *manifestError) Error() string { return e.path + ": " + e.err.Error() }
func (e *manifestError) Unwrap() error { return e.err }

type manifest struct {
	out, hash      string
	parts          []string
	links          []outputLink
	fragmentHashes map[string]string
	builtHash      string
	header         bool
	purposeOff     bool
}

const (
	directoryMode = 0755
	fileMode      = 0644
)

var errInvalidEditedFragmentLineBounds = errors.New("invalid edited fragment line bounds")

func snapshotCodexFiles(codex string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	err := filepath.WalkDir(codex, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		body, err := readCodexFile(path)
		if err != nil {
			return err
		}
		files[path] = body
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: snapshot codex files: %w", codex, err)
	}
	return files, nil
}

func changedCodexFiles(before, after map[string][]byte) []string {
	seen := make(map[string]struct{}, len(before)+len(after))
	for path := range before {
		seen[path] = struct{}{}
	}
	for path := range after {
		seen[path] = struct{}{}
	}
	var changed []string
	for path := range seen {
		old, existed := before[path]
		current, exists := after[path]
		if existed != exists || existed && !bytes.Equal(old, current) {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

func codexKey(rel string) string {
	var b strings.Builder
	for _, r := range rel {
		switch {
		case r == '/':
			b.WriteByte('-')
		case r == '-':
			b.WriteString("%2D")
		case r == '%':
			b.WriteString("%25")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func validateRefresh(codex, topic string, m manifest) error {
	listed := make(map[string]bool, len(m.parts))
	problems := []string{}
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		listed[filepath.Clean(path)] = true
		b, err := readCodexFile(path)
		if err != nil {
			problems = append(problems, path+": "+err.Error())
			continue
		}
		if expected, ok := m.fragmentHashes[id]; !ok || sha(b) != expected {
			problems = append(problems, path+": fragment body was edited")
		}
	}
	root := filepath.Join(codex, "frag", filepath.FromSlash(topic))
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		if !listed[filepath.Clean(path)] {
			if !specialFile(path) {
				b, err := readCodexFile(path)
				if err == nil && fragmentIsRecord(b) {
					return nil
				}
			}
			problems = append(problems, path+": fragment is not listed in manifest")
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		problems = append(problems, root+": "+err.Error())
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return errors.New(strings.Join(problems, "\n"))
}

var errRefreshHeaderLoss = errors.New("refresh would discard a fragment header")
var errImportOverRecord = errors.New("imported fragment would overwrite a record")
var errAbsorbHeaderLoss = errors.New("this change would discard non-empty fragment header fields")

type refreshAssessment struct {
	sourceData         []byte
	headers            []preservedFragmentHeader
	units              [][]byte
	permutation        *refreshIndexPermutation
	permutationRefusal error
	noChange           bool
}

type removedSharedFragment struct {
	id      string
	outputs []string
}

func removedSharedOutputs(removed []removedSharedFragment) []string {
	var outputs []string
	for _, fragment := range removed {
		outputs = append(outputs, fragment.outputs...)
	}
	sort.Strings(outputs)
	return slices.Compact(outputs)
}

func sharedDropTwoPassAdvice(ids, outputs []string, absorbCommand string) string {
	paragraph := "paragraph"
	if len(ids) != 1 {
		paragraph = "paragraphs"
	}
	quotedIDs := make([]string, len(ids))
	for i, id := range ids {
		quotedIDs[i] = "`" + id + "`"
	}
	advice := "; first delete only the shared " + paragraph + " " + strings.Join(quotedIDs, ", ") + " (still used by " + strings.Join(outputs, ", ") + ")"
	if absorbCommand == "lex absorb" {
		return advice + " and run `lex absorb`, then make the other edit and run `lex absorb` again"
	}
	return advice + " and run `lex absorb` (CLI form: `" + absorbCommand + "`) for the first pass, then make the other edit and run `lex absorb` again"
}

// otherOutputsForPart returns the sorted outputs that use part except selected.
func otherOutputsForPart(part, selected string, catalog *manifestCatalog) ([]string, error) {
	outputs, err := catalog.manifestsUsing(part)
	if err != nil {
		return nil, err
	}
	others := make([]string, 0, len(outputs))
	for _, output := range outputs {
		if output != selected {
			others = append(others, output)
		}
	}
	sort.Strings(others)
	return slices.Compact(others), nil
}

func firstSharedOtherOutputs(parts []string, owners []int, selected string, catalog *manifestCatalog) ([]string, error) {
	return firstSharedOutputs(parts, owners, selected, catalog)
}

func firstSharedOutputs(parts []string, owners []int, selected string, catalog *manifestCatalog) ([]string, error) {
	checked := make(map[string]bool)
	for _, owner := range owners {
		if owner < 0 || owner >= len(parts) {
			continue
		}
		part := parts[owner]
		if checked[part] {
			continue
		}
		checked[part] = true
		outputs, err := catalog.manifestsUsing(part)
		if err != nil {
			return nil, err
		}
		others := make([]string, 0, len(outputs))
		for _, output := range outputs {
			if output != selected {
				others = append(others, output)
			}
		}
		if selected == "" {
			if len(outputs) > 1 {
				return outputs, nil
			}
			continue
		}
		if len(others) > 0 {
			sort.Strings(others)
			return slices.Compact(others), nil
		}
	}
	return nil, nil
}

func refreshRemovedSharedOutputs(codex, topic string, m manifest, cleanData []byte, purposeEnabled bool, catalog *manifestCatalog) ([]removedSharedFragment, error) {
	headers, err := readFragmentHeaders(codex, m.parts)
	if err != nil {
		return nil, err
	}
	units := split(cleanData)
	if purposeEnabled {
		units, err = refreshPurposeUnits(cleanData, headers)
		if err != nil {
			return nil, err
		}
	}
	newParts, _, _ := matchImportedHeaders(topic, units, headers)
	newPartSet := make(map[string]bool, len(newParts))
	for _, id := range newParts {
		newPartSet[id] = true
	}
	var removed []removedSharedFragment
	for _, id := range m.parts {
		if newPartSet[id] {
			continue
		}
		outputs, err := otherOutputsForPart(id, m.out, catalog)
		if err != nil {
			return nil, err
		}
		if len(outputs) > 0 {
			removed = append(removed, removedSharedFragment{id: id, outputs: outputs})
		}
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i].id < removed[j].id })
	return removed, nil
}

func assessRefresh(codex, topic, manifestPath string, m manifest, diskData []byte, catalog *manifestCatalog) (refreshAssessment, error) {
	if refusal := textAboveHeaderRefusal(manifestPath, m, diskData); refusal != "" {
		return refreshAssessment{}, fmt.Errorf("%s: %s", m.out, refusal)
	}
	sourceData := diskData
	if m.header {
		sourceData = withoutGeneratedHeader(diskData, manifestPath)
	}
	validationErr := validateRefresh(codex, topic, m)
	purposeEnabled, cleanData, err := prepareRefreshPurpose(codex, m, sourceData)
	if err != nil {
		return refreshAssessment{}, err
	}
	assessment := refreshAssessment{
		sourceData: sourceData,
		noChange:   sha(sourceData) == m.hash,
	}
	if assessment.noChange {
		return assessment, nil
	}
	assessment, err = assessChangedRefresh(codex, topic, manifestPath, m, sourceData, cleanData, purposeEnabled, validationErr, assessment, catalog)
	if err != nil {
		return assessment, err
	}
	return assessment, nil
}

func assessChangedRefresh(codex, topic, manifestPath string, m manifest, sourceData, cleanData []byte, purposeEnabled bool, validationErr error, assessment refreshAssessment, catalog *manifestCatalog) (refreshAssessment, error) {
	var layout purposeLayout
	var err error
	if purposeEnabled {
		layout, err = readPurposeLayout(codex, m)
	} else {
		layout, err = readPlainPartLayout(codex, m)
	}
	if err != nil {
		return assessment, err
	}
	if turnedWhollyCRLF(layout.rendered, sourceData) {
		return assessment, wholeFileCRLFRefusal(m.out, codex, "lex import --refresh", layout.rendered)
	}
	sharedFlag, sharedHint, hintErr := codexSharedForceHintDetailed(codex, m, layout.rendered, sourceData, catalog)
	if hintErr != nil && !sharedHintPlanRefusal(hintErr) {
		return assessment, hintErr
	}
	if absorbBoundaryConflict(hintErr) {
		removed, removalErr := refreshRemovedSharedOutputs(codex, topic, m, cleanData, purposeEnabled, catalog)
		if removalErr != nil {
			return assessment, removalErr
		}
		if len(removed) > 0 {
			return assessment, refreshSharedRemovalConflict(codex, manifestPath, m, sourceData, removed, catalog)
		}
	}
	if sharedFlag != "" {
		return assessment, fmt.Errorf("%s: refresh would edit a shared fragment%s; run `lex absorb%s --codex %s %s`", m.out, sharedHint, sharedFlag, ShellQuoteArg(codex), ShellQuoteArg(m.out))
	}
	otherOutputs, err := refreshRemovedSharedOutputs(codex, topic, m, cleanData, purposeEnabled, catalog)
	if err != nil {
		return assessment, err
	}
	if len(otherOutputs) > 0 {
		return assessment, refreshSharedRemovalRefusal(m.out, codex, otherOutputs, false)
	}
	if validationErr != nil {
		return assessment, validationErr
	}
	assessment.headers, err = readFragmentHeaders(codex, m.parts)
	if err != nil {
		return assessment, err
	}
	permutationUnits := split(cleanData)
	if purposeEnabled {
		assessment.units, err = refreshPurposeUnits(sourceData, assessment.headers)
		if err != nil {
			return assessment, err
		}
	} else {
		assessment.units = permutationUnits
	}
	assessment.permutation = buildRefreshIndexPermutation(layout.plain, permutationUnits, layout.plainSpans)
	assessment.units, assessment.permutationRefusal, err = protectRefreshFragments(codex, topic, m, assessment.units, permutationUnits, assessment.headers, catalog, assessment.permutation)
	return assessment, err
}

func refreshSharedRemovalConflict(codex, manifestPath string, m manifest, actual []byte, removed []removedSharedFragment, catalog *manifestCatalog) error {
	want, err := manifestBody(codex, m)
	if err != nil {
		return err
	}
	if m.header {
		want = generatedHeader(manifestPath, want)
	}
	if fragmentsChangedSinceBuild(codex, manifestPath, m, want) {
		return forceRefusal(codex, m.out, manifestPath, want, actual, m, catalog)
	}
	return refreshSharedRemovalRefusal(m.out, codex, removed, true)
}

func refreshSharedRemovalRefusal(output, codex string, removed []removedSharedFragment, adviseTwoPasses bool) error {
	refusal := fmt.Sprintf("%s: refresh would remove a fragment still used by %s", output, strings.Join(removedSharedOutputs(removed), ", "))
	if adviseTwoPasses && len(removed) > 0 {
		ids := make([]string, 0, len(removed))
		for _, fragment := range removed {
			ids = append(ids, fragment.id)
		}
		sort.Strings(ids)
		ids = slices.Compact(ids)
		command := fmt.Sprintf("lex absorb --codex %s %s", ShellQuoteArg(codex), ShellQuoteArg(output))
		return errors.New(refusal + sharedDropTwoPassAdvice(ids, removedSharedOutputs(removed), command))
	}
	return fmt.Errorf("%s; run `lex absorb --codex %s %s`", refusal, ShellQuoteArg(codex), ShellQuoteArg(output))
}

func absorbBoundaryConflict(err error) bool {
	var draftErr *absorbDraftError
	return errors.As(err, &draftErr) && draftErr.reason == "boundary conflict"
}

type ImportOptions struct {
	Refresh bool
	Home    string
}

func Import(codex, source string, refresh bool) error {
	return ImportWithOptions(codex, source, ImportOptions{Refresh: refresh})
}
func ImportWithOptions(codex, source string, options ImportOptions) error {
	codex, err := canonicalCodex(codex, true)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(source)
	if err != nil {
		return fmt.Errorf("%s: resolve source path: %w", source, err)
	}
	linkPath := abs
	linkTarget, linkErr := os.Readlink(linkPath)
	isLink := linkErr == nil
	real, evalErr := filepath.EvalSymlinks(abs)
	if isLink {
		immediate := linkTarget
		if !filepath.IsAbs(immediate) {
			immediate = filepath.Join(filepath.Dir(linkPath), immediate)
		}
		info, statErr := os.Lstat(immediate)
		if statErr != nil {
			return fmt.Errorf("%s: symlink target %s: %w", linkPath, immediate, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: symlink chain through %s is not supported", linkPath, immediate)
		}
		linkPath = filepath.Join(resolvePath(filepath.Dir(linkPath)), filepath.Base(linkPath))
	}
	if evalErr == nil {
		abs = real
	}
	home := options.Home
	if home == "" {
		current, e := os.UserHomeDir()
		if e != nil {
			return fmt.Errorf("find current user's home: %w", e)
		}
		home = current
	}
	rel, err := filepath.Rel(home, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s: source must be under $HOME", source)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Errorf("%s: %w", abs, err)
	}
	if err := rejectForeignOutput(codex, abs, data); err != nil {
		return err
	}
	var links []outputLink
	if isLink {
		links = append(links, outputLink{path: linkPath, target: linkTarget, targetSet: true})
	}
	return importDataWithLinks(codex, abs, rel, data, options.Refresh, links)
}

func importData(codex, abs, rel string, data []byte, refresh bool) error {
	return importDataWithLinks(codex, abs, rel, data, refresh, nil)
}

type preparedManifestImport struct {
	old              manifest
	preservedHeaders []preservedFragmentHeader
	units            [][]byte
	sourceData       []byte
}

func importDataWithLinks(codex, abs, rel string, data []byte, refresh bool, links []outputLink) error {
	diskHash := sha(data)
	key := codexKey(filepath.ToSlash(rel))
	topic := key
	manifestPath := filepath.Join(codex, "manifest", key+".yaml")
	var old manifest
	var preservedHeaders []preservedFragmentHeader
	var units [][]byte
	var sourceData []byte
	primaryImport := false
	old, err := readManifest(manifestPath)
	if err == nil {
		prepared, done, err := prepareExistingManifestImport(codex, abs, topic, manifestPath, data, refresh, old, links)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		old = prepared.old
		preservedHeaders = prepared.preservedHeaders
		units = prepared.units
		sourceData = prepared.sourceData
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", manifestPath, err)
	} else {
		// Refresh makes the same check before it removes any fragment.
		if err := checkCodexWrite(codex, manifestPath, manifestPath); err != nil {
			return err
		}
		primaryImport = true
	}
	if units == nil {
		units = split(data)
	}
	parts, hashes, orphanCandidates, err := writeFragmentsForImport(codex, topic, units, preservedHeaders, primaryImport)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(manifestPath), directoryMode); err != nil {
		return fmt.Errorf("%s: create manifest directory: %w", manifestPath, err)
	}
	if sourceData == nil {
		sourceData = data
	}
	m := manifest{out: abs, hash: sha(sourceData), builtHash: diskHash, parts: parts, fragmentHashes: hashes, header: old.header, purposeOff: old.purposeOff}
	allLinks := uniqueLinks(append(old.links, links...))
	m.links = allLinks
	return finishImportWithOrphanCleanup(codex, manifestPath, m, allLinks, topic, units, preservedHeaders, primaryImport, orphanCandidates)
}

func prepareExistingManifestImport(codex, abs, topic, manifestPath string, data []byte, refresh bool, old manifest, links []outputLink) (preparedManifestImport, bool, error) {
	if old.out != abs {
		return preparedManifestImport{}, false, fmt.Errorf("%s: manifest key already points to %s", manifestPath, old.out)
	}
	var catalog *manifestCatalog
	var assessment refreshAssessment
	var err error
	if refresh {
		catalog, err = listRefreshManifestCatalog(codex, old.parts)
		if err != nil {
			return preparedManifestImport{}, false, err
		}
		assessment, err = assessRefresh(codex, topic, manifestPath, old, data, catalog)
		if err != nil {
			return preparedManifestImport{}, false, err
		}
	}
	mergedLinks := uniqueLinks(append(old.links, links...))
	unchanged := refresh && assessment.noChange || !refresh && old.hash == sha(data)
	if unchanged {
		if equalLinks(old.links, mergedLinks) {
			return preparedManifestImport{}, true, nil
		}
		old.links = mergedLinks
		return preparedManifestImport{}, true, writeManifest(manifestPath, old, mergedLinks)
	}
	if !refresh {
		return preparedManifestImport{}, false, fmt.Errorf("%s: source changed; re-import with --refresh", abs)
	}
	preservedHeaders, units := assessment.headers, assessment.units
	planned, err := planRefreshFragments(codex, topic, old.parts, assessment, catalog)
	if err != nil {
		return preparedManifestImport{}, false, err
	}
	if err := preflightRefreshWrites(codex, topic, manifestPath, assessment, planned, old, data, mergedLinks); err != nil {
		return preparedManifestImport{}, false, err
	}
	if err := removeRefreshPrivateFragments(codex, old, catalog); err != nil {
		return preparedManifestImport{}, false, err
	}
	return preparedManifestImport{old: old, preservedHeaders: preservedHeaders, units: units, sourceData: assessment.sourceData}, false, nil
}

// planRefreshFragments plans the bodies that status and refresh both check,
// after separator protection and header matching and before refresh removes
// any private fragments.
func planRefreshFragments(codex, topic string, parts []string, assessment refreshAssessment, catalog *manifestCatalog) ([]plannedOwnerFragment, error) {
	units, headers := assessment.units, assessment.headers
	ids, matched, _ := matchImportedHeaders(topic, units, headers)
	if err := validateImportedFragmentTargets(codex, ids); err != nil {
		return nil, err
	}
	if len(headers) > 0 {
		if err := rewriteOverridesAfterRefresh(codex, topic, units, headers, false, false); err != nil {
			return nil, err
		}
	}
	if assessment.permutationRefusal != nil {
		return nil, assessment.permutationRefusal
	}
	planned := make([]plannedOwnerFragment, len(ids))
	for i, id := range ids {
		planned[i] = plannedOwnerFragment{id: id, raw: importedFragmentBody(id, units[i], matched[i], headers)}
	}
	return planned, refuseChangedFragmentOwners(codex, "refresh", parts, planned, catalog)
}

func preflightRefreshWrites(codex, topic, manifestPath string, assessment refreshAssessment, planned []plannedOwnerFragment, old manifest, outputData []byte, links []outputLink) error {
	candidate := old
	candidate.hash = sha(assessment.sourceData)
	candidate.builtHash = sha(outputData)
	candidate.parts = make([]string, len(planned))
	candidate.fragmentHashes = make(map[string]string, len(planned))
	for i, fragment := range planned {
		id, body := fragment.id, fragment.raw
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		candidate.parts[i] = id
		candidate.fragmentHashes[id] = sha(body)
		current, err := readCodexFile(path)
		if err == nil && bytes.Equal(current, body) {
			continue
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := checkCodexFileWritable(path); err != nil {
			return err
		}
	}
	// The manifest is written last. Its guard must refuse before any fragment is removed.
	if err := checkCodexWrite(codex, manifestPath, manifestPath); err != nil {
		return err
	}
	currentManifest, err := readCodexFile(manifestPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err != nil || !bytes.Equal(currentManifest, manifestContent(candidate, links)) {
		if err := checkCodexFileWritable(manifestPath); err != nil {
			return err
		}
	}
	if len(assessment.headers) > 0 {
		return rewriteOverridesAfterRefresh(codex, topic, assessment.units, assessment.headers, false, true)
	}
	return nil
}

func primaryImportOccupiedFragmentIDs(codex string) (map[string]bool, error) {
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return nil, err
	}
	occupied := make(map[string]bool)
	for _, path := range catalog.paths {
		m, err := catalog.read(path)
		if err != nil {
			return nil, err
		}
		for _, part := range m.parts {
			occupied[part] = true
		}
	}
	return occupied, nil
}

func writeFragmentsForImport(codex, topic string, units [][]byte, preservedHeaders []preservedFragmentHeader, primaryImport bool) ([]string, map[string]string, []string, error) {
	orphanCandidates, err := primaryImportOrphanCandidates(codex, topic, primaryImport)
	if err != nil {
		return nil, nil, nil, err
	}
	var occupied map[string]bool
	if primaryImport {
		occupied, err = primaryImportOccupiedFragmentIDs(codex)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	parts, hashes, err := writeImportedFragments(codex, topic, units, preservedHeaders, occupied)
	return parts, hashes, orphanCandidates, err
}

func removeRefreshPrivateFragments(codex string, m manifest, catalog *manifestCatalog) error {
	return removePrivateFragments(codex, m.parts, nil, m.out, catalog)
}

func removePrivateFragments(codex string, candidates, keep []string, selected string, catalog *manifestCatalog) error {
	kept := make(map[string]bool, len(keep))
	for _, id := range keep {
		kept[id] = true
	}
	var privateParts []string
	for _, id := range candidates {
		if kept[id] {
			continue
		}
		others, err := otherOutputsForPart(id, selected, catalog)
		if err != nil {
			return err
		}
		if len(others) == 0 {
			privateParts = append(privateParts, id)
		}
	}
	return removeOldFragments(codex, privateParts, os.Remove)
}

func topicFragmentIDs(codex, topic string) ([]string, error) {
	root := filepath.Join(codex, "frag", filepath.FromSlash(topic))
	fragmentRoot := filepath.Join(codex, "frag")
	var ids []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) && path == root {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: list topic fragments: %w", path, err)
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") || specialFile(path) {
			return nil
		}
		raw, err := readCodexFile(path)
		if err != nil {
			return fmt.Errorf("%s: read topic fragment: %w", path, err)
		}
		if _, err := fragmentBody(raw); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if fragmentIsRecord(raw) {
			return nil
		}
		rel, err := filepath.Rel(fragmentRoot, path)
		if err != nil {
			return err
		}
		ids = append(ids, strings.TrimSuffix(filepath.ToSlash(rel), ".md"))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(ids)
	return ids, nil
}

func validateImportedFragmentTargets(codex string, ids []string) error {
	for _, id := range ids {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if specialFile(path) {
			return fmt.Errorf("%s: %w", path, errSpecialFragment)
		}
		raw, err := readCodexFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: read fragment candidate: %w", path, err)
		}
		if _, err := fragmentBody(raw); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if fragmentIsRecord(raw) {
			return fmt.Errorf("%s: %w", path, errImportOverRecord)
		}
	}
	return nil
}

func primaryImportOrphanCandidates(codex, topic string, primaryImport bool) ([]string, error) {
	if !primaryImport {
		return nil, nil
	}
	return topicFragmentIDs(codex, topic)
}

// Check shared bodies and header loss against the final split, after moving
// separators that would otherwise change shared fragments.
func protectRefreshFragments(codex, topic string, m manifest, units, permutationUnits [][]byte, headers []preservedFragmentHeader, catalog *manifestCatalog, permutation *refreshIndexPermutation) ([][]byte, error, error) {
	ids, _, _ := matchImportedHeaders(topic, units, headers)
	for i, id := range ids {
		others, err := otherOutputsForPart(id, m.out, catalog)
		if err != nil {
			return nil, nil, err
		}
		if len(others) == 0 {
			continue
		}
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: read shared fragment: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return nil, nil, err
		}
		if i+1 < len(units) && bytes.HasPrefix(units[i], body) {
			extra := units[i][len(body):]
			if len(extra) > 0 && len(bytes.TrimSpace(extra)) == 0 {
				units[i+1] = append(append([]byte(nil), extra...), units[i+1]...)
				units[i] = units[i][:len(body)]
			}
		}
	}
	ids, matched, used := matchImportedHeaders(topic, units, headers)
	for i, id := range ids {
		others, err := otherOutputsForPart(id, m.out, catalog)
		if err != nil {
			return nil, nil, err
		}
		if len(others) == 0 {
			continue
		}
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: read shared fragment: %w", path, err)
		}
		if matched[i] < 0 || !bytes.Equal(raw, append(append([]byte(nil), replaceHeaderID(headers[matched[i]].header, id)...), units[i]...)) {
			return nil, nil, fmt.Errorf("%s: refresh would change a fragment shared with %s; run `lex absorb --codex %s %s`", m.out, strings.Join(others, ", "), ShellQuoteArg(codex), ShellQuoteArg(m.out))
		}
	}
	permutationIDs, permutationMatched, _ := matchImportedHeaders(topic, permutationUnits, headers)
	for i, id := range permutationIDs {
		// An empty header need not match when its id returns; links follow the id.
		if permutationMatched[i] < 0 {
			permutationMatched[i] = slices.IndexFunc(headers, func(old preservedFragmentHeader) bool { return old.id == id && !old.hasValues })
		}
	}
	permutationRefusal := refreshPermutationRefusal("refresh", m.out, headers, permutationMatched, permutation)
	if len(units) == len(headers) {
		return units, permutationRefusal, checkRefreshHeaderLoss(codex, m.out, headers, used)
	}
	return units, permutationRefusal, nil
}

func checkRefreshHeaderLoss(codex, out string, headers []preservedFragmentHeader, used []bool) error {
	for i, old := range headers {
		if !used[i] && old.hasValues && !onlyCodeLinks(old.header) {
			path := filepath.Join(codex, "frag", filepath.FromSlash(old.id)+".md")
			return fmt.Errorf("%s: %s (%s): %w", out, old.id, path, errRefreshHeaderLoss)
		}
	}
	return nil
}

// onlyCodeLinks reports whether the debt journal can retain all user-supplied
// values in the header. Confirmation hashes can be regenerated.
func onlyCodeLinks(header []byte) bool {
	links, _ := codeLinks(header)
	return len(links) > 0 && onlyHeaderFields(header, "код", "код_sha256", "текст_sha256")
}

func onlyHeaderFields(header []byte, fields ...string) bool {
	for line := range strings.SplitSeq(string(header), "\n") {
		key, value, _ := fragmentHeaderField(line)
		if key != "id" && value != "" && !slices.Contains(fields, key) {
			return false
		}
	}
	return true
}

func finishImport(codex, manifestPath string, m manifest, links []outputLink, topic string, units [][]byte, preservedHeaders []preservedFragmentHeader) error {
	if err := writeManifest(manifestPath, m, links); err != nil {
		return err
	}
	if len(preservedHeaders) > 0 {
		return rewriteOverridesAfterRefresh(codex, topic, units, preservedHeaders, true, false)
	}
	return nil
}

func finishImportWithOrphanCleanup(codex, manifestPath string, m manifest, links []outputLink, topic string, units [][]byte, preservedHeaders []preservedFragmentHeader, primaryImport bool, candidates []string) error {
	if err := finishImport(codex, manifestPath, m, links, topic, units, preservedHeaders); err != nil {
		return err
	}
	if !primaryImport {
		return nil
	}
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return err
	}
	return removePrivateFragments(codex, candidates, m.parts, m.out, catalog)
}

func writeImportedFragments(codex, topic string, units [][]byte, preservedHeaders []preservedFragmentHeader, occupied map[string]bool) ([]string, map[string]string, error) {
	parts := make([]string, 0, len(units))
	hashes := make(map[string]string, len(units))
	ids, matched, usedHeaders := matchImportedHeadersWithOccupied(topic, units, preservedHeaders, occupied)
	reused := make(map[string]bool)
	if occupied != nil {
		var err error
		ids, reused, err = reuseMatchingOccupiedFragments(codex, topic, units, ids, occupied)
		if err != nil {
			return nil, nil, err
		}
	}
	for _, id := range ids {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if specialFile(path) {
			return nil, nil, fmt.Errorf("%s: %w", path, errSpecialFragment)
		}
		if err := checkCodexWrite(codex, path, path); err != nil {
			return nil, nil, err
		}
	}
	for i, u := range units {
		id := ids[i]
		parts = append(parts, id)
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if existing, err := readCodexFile(path); err == nil && fragmentIsRecord(existing) {
			return nil, nil, fmt.Errorf("%s: %w", path, errImportOverRecord)
		}
		if err := os.MkdirAll(filepath.Dir(path), directoryMode); err != nil {
			return nil, nil, fmt.Errorf("%s: create fragment directory: %w", path, err)
		}
		body := importedFragmentBody(id, u, matched[i], preservedHeaders)
		existing, readErr := readCodexFile(path)
		if readErr == nil && reused[id] {
			hashes[id] = sha(existing)
			continue
		}
		if readErr != nil || !bytes.Equal(existing, body) {
			if err := writeCodexFile(codex, path, body, path); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", path, err)
			}
		}
		hashes[id] = sha(body)
	}
	for i, oldHeader := range preservedHeaders {
		if !usedHeaders[i] && oldHeader.hasValues {
			if err := saveLostCodeLinks(codex, oldHeader); err != nil {
				return nil, nil, err
			}
			fmt.Fprintf(os.Stderr, "warning: %s: non-empty fragment header was not preserved by refresh\n", oldHeader.id)
		}
	}
	return parts, hashes, nil
}

func importedFragmentBody(id string, unit []byte, matchedHeader int, preservedHeaders []preservedFragmentHeader) []byte {
	header := []byte("---\nid: " + id + "\nцель: \nоснование: \nснять_когда: \n---\n")
	if matchedHeader >= 0 {
		header = replaceHeaderID(preservedHeaders[matchedHeader].header, id)
	}
	return append(header, unit...)
}

func reuseMatchingOccupiedFragments(codex, topic string, units [][]byte, ids []string, occupied map[string]bool) ([]string, map[string]bool, error) {
	var candidates []string
	for id := range occupied {
		if strings.HasPrefix(id, topic+"/") {
			candidates = append(candidates, id)
		}
	}
	sort.Strings(candidates)
	used := make(map[string]bool)
	reused := make(map[string]bool)
	for i, unit := range units {
		label := slug(unit)
		if label == "" {
			label = "fragment"
		}
		prefix := topic + "/" + label + "-"
		for _, id := range candidates {
			if used[id] || !strings.HasPrefix(id, prefix) {
				continue
			}
			path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
			if specialFile(path) {
				continue
			}
			raw, err := readCodexFile(path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, nil, fmt.Errorf("%s: read occupied fragment: %w", path, err)
			}
			if fragmentIsRecord(raw) {
				continue
			}
			body, err := fragmentBody(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", path, err)
			}
			if bytes.Equal(body, unit) {
				ids[i] = id
				used[id] = true
				reused[id] = true
				break
			}
		}
	}
	return ids, reused, nil
}

func matchImportedHeaders(topic string, units [][]byte, preservedHeaders []preservedFragmentHeader) ([]string, []int, []bool) {
	return matchImportedHeadersWithOccupied(topic, units, preservedHeaders, nil)
}

func matchImportedHeadersWithOccupied(topic string, units [][]byte, preservedHeaders []preservedFragmentHeader, occupied map[string]bool) ([]string, []int, []bool) {
	counts := map[string]int{}
	usedHeaders := make([]bool, len(preservedHeaders))
	ids := make([]string, len(units))
	labels := make([]string, len(units))
	oldCounts := map[string]int{}
	for _, old := range preservedHeaders {
		name := old.id[strings.LastIndex(old.id, "/")+1:]
		if end := strings.LastIndex(name, "-"); end >= 0 {
			oldCounts[name[:end]]++
		}
	}
	for i, unit := range units {
		label := slug(unit)
		if label == "" {
			label = "fragment"
		}
		if occupied != nil {
			ids[i] = nextFragmentID(topic, label, counts, occupied)
		} else {
			counts[label]++
			ids[i] = fmt.Sprintf("%s/%s-%d", topic, label, counts[label])
		}
		labels[i] = label
	}
	matched := make([]int, len(units))
	for i, unit := range units {
		matched[i] = -1
		for j, old := range preservedHeaders {
			if !usedHeaders[j] && old.bodyHash == sha(unit) {
				matched[i], usedHeaders[j] = j, true
				break
			}
		}
	}
	for i, id := range ids {
		if matched[i] >= 0 || counts[labels[i]] != oldCounts[labels[i]] {
			continue
		}
		for j, old := range preservedHeaders {
			if !usedHeaders[j] && old.id == id {
				matched[i], usedHeaders[j] = j, true
				break
			}
		}
	}
	matchTrailingLineBreaks(units, preservedHeaders, matched, usedHeaders)
	return ids, matched, usedHeaders
}

// A separator can add or remove trailing blank lines without changing
// the text. Keep exact body and ID matches ahead of this fallback.
func matchTrailingLineBreaks(units [][]byte, headers []preservedFragmentHeader, matched []int, used []bool) {
	if len(units) != len(headers) {
		return
	}
	for i, old := range headers {
		if matched[i] < 0 && !used[i] && old.textHash == sha(bytes.TrimRight(units[i], "\r\n")) {
			matched[i], used[i] = i, true
		}
	}
}

type preservedFragmentHeader struct {
	id          string
	header      []byte
	bodyHash    string
	textHash    string
	hasValues   bool
	hasIncoming bool
}

func readFragmentHeaders(codex string, parts []string) ([]preservedFragmentHeader, error) {
	headers := make([]preservedFragmentHeader, 0, len(parts))
	for _, id := range parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: read fragment header: %w", path, err)
		}
		header := fragmentHeader(raw)
		body, err := fragmentBody(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		headers = append(headers, preservedFragmentHeader{
			id: id, header: header, bodyHash: sha(body),
			textHash: sha(bytes.TrimRight(body, "\r\n")), hasValues: fragmentHeaderHasValues(header),
		})
	}
	partIndexes := make(map[string]int, len(headers))
	for i := range headers {
		partIndexes[headers[i].id] = i
	}
	fragRoot := filepath.Join(codex, "frag")
	if _, err := os.Lstat(fragRoot); errors.Is(err, os.ErrNotExist) {
		return headers, nil
	} else if err != nil {
		return nil, fmt.Errorf("%s: scan incoming fragment links: %w", fragRoot, err)
	}
	err := filepath.WalkDir(followRoot(fragRoot), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".md") {
			return nil
		}
		raw, err := readCodexFile(path)
		if err != nil {
			return err
		}
		for _, link := range overrideLinks(raw) {
			if i, ok := partIndexes[link.target]; ok {
				headers[i].hasIncoming = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: scan incoming fragment links: %w", fragRoot, err)
	}
	return headers, nil
}

func fragmentHeaderHasValues(header []byte) bool {
	for line := range strings.SplitSeq(string(header), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok && key != "id" && strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func writeManifest(manifestPath string, m manifest, links []outputLink) error {
	return writeManifestWithGuard(nil, manifestPath, m, links)
}

func writeManifestWithGuard(guard *codexWriteGuard, manifestPath string, m manifest, links []outputLink) error {
	if err := writeCodexFileWithGuard(guard, filepath.Dir(filepath.Dir(manifestPath)), manifestPath, manifestContent(m, links), manifestPath); err != nil {
		return fmt.Errorf("%s: %w", manifestPath, err)
	}
	return nil
}

func manifestContent(m manifest, links []outputLink) []byte {
	var content strings.Builder
	content.WriteString("out: " + strconv.Quote(m.out) + "\nsource_sha256: " + m.hash + "\nbuilt_sha256: " + m.builtHash + "\nheader: " + strconv.FormatBool(m.header) + "\n")
	if m.purposeOff {
		content.WriteString("purpose: false\n")
	}
	if len(links) > 0 {
		content.WriteString("links:\n")
		for _, link := range uniqueLinks(links) {
			content.WriteString("  - path: " + strconv.Quote(link.path) + "\n    target: " + strconv.Quote(link.target) + "\n")
		}
	}
	content.WriteString("parts:\n")
	for _, id := range m.parts {
		content.WriteString("  - " + strconv.Quote(id) + "\n")
	}
	content.WriteString("fragment_sha256:\n")
	for _, id := range m.parts {
		if hash := m.fragmentHashes[id]; hash != "" {
			content.WriteString("  " + strconv.Quote(id) + ": " + hash + "\n")
		}
	}
	return []byte(content.String())
}

func equalLinks(a, b []outputLink) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].path != b[i].path || a[i].target != b[i].target {
			return false
		}
	}
	return true
}

func uniqueLinks(links []outputLink) []outputLink {
	byPath := make(map[string]string, len(links))
	var paths []string
	for _, link := range links {
		if _, exists := byPath[link.path]; !exists {
			paths = append(paths, link.path)
		}
		byPath[link.path] = link.target
	}
	sort.Strings(paths)
	out := make([]outputLink, 0, len(paths))
	for _, path := range paths {
		out = append(out, outputLink{path: path, target: byPath[path]})
	}
	return out
}

func removeOldFragments(codex string, parts []string, remove func(string) error) error {
	for _, id := range parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if err := remove(path); err != nil {
			return fmt.Errorf("%s: remove fragment: %w", path, err)
		}
	}
	return nil
}

func Build(codex string, check bool) error {
	return BuildWithOptions(codex, BuildOptions{Check: check})
}

type BuildOptions struct {
	Check, Force   bool
	Output         string
	WrittenOutputs *[]string
	writeGuard     *codexWriteGuard
}
type BuildCheckOptionsValue struct {
	NoHeader bool
	Output   string
}

var errManualOutputEdits = errors.New("output has manual edits; if you did not make them, another session may be mid-edit — let it finish; your own edit: lex absorb --codex DIR <file> (keep) or lex build --codex DIR --force <file> (discard)")

func BuildCheckOptions(codex string, options BuildCheckOptionsValue) error {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return err
	}
	if !options.NoHeader {
		return BuildWithOptions(codex, BuildOptions{Check: true, Output: options.Output})
	}
	paths, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil {
		return fmt.Errorf("list manifests: %w", err)
	}
	sort.Strings(paths)
	catalog := newManifestCatalog(paths)
	paths, err = selectBuildOutput(catalog, options.Output)
	if err != nil {
		return err
	}
	var linkProblems []string
	manifests := make([]manifest, 0, len(paths))
	for _, path := range paths {
		m, err := catalog.read(path)
		if err != nil {
			return err
		}
		linkProblems = append(linkProblems, diskLinkProblems(m.links, false)...)
		manifests = append(manifests, m)
	}
	if len(linkProblems) > 0 {
		return errors.New(strings.Join(linkProblems, "\n"))
	}
	for i, path := range paths {
		m := manifests[i]
		want, err := buildManifestBody(codex, m)
		if err != nil {
			return err
		}
		actual, err := os.ReadFile(m.out)
		if err != nil {
			return fmt.Errorf("%s: %w", m.out, err)
		}
		if m.header {
			actual = withoutGeneratedHeader(actual, path)
		}
		if !bytes.Equal(actual, want) {
			return fmt.Errorf("%s: built output differs", m.out)
		}
	}
	return nil
}
func BuildWithOptions(codex string, options BuildOptions) error {
	_, err := BuildWithOptionsAndPaths(codex, options)
	return err
}

func BuildWithOptionsAndPaths(codex string, options BuildOptions) ([]string, error) {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return nil, err
	}
	if options.Check {
		return nil, buildWithCanonicalCodex(codex, options)
	}
	before, err := snapshotCodexFiles(codex)
	if err != nil {
		return nil, err
	}
	err = buildWithCanonicalCodex(codex, options)
	after, snapshotErr := snapshotCodexFiles(codex)
	if snapshotErr != nil {
		return nil, errors.Join(err, snapshotErr)
	}
	return changedCodexFiles(before, after), err
}

func buildWithCanonicalCodex(codex string, options BuildOptions) error {
	paths, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil {
		return fmt.Errorf("%s: list manifests: %w", codex, err)
	}
	sort.Strings(paths)
	catalog := newManifestCatalog(paths)
	paths, err = selectBuildOutput(catalog, options.Output)
	if err != nil {
		return err
	}
	if !options.Check && !options.Force {
		if err := guardForeignBuildOutputs(codex, catalog, paths); err != nil {
			return err
		}
	}
	var createdLinks []string
	var createdDirs []string
	if !options.Check {
		for _, path := range paths {
			m, err := catalog.read(path)
			if err != nil {
				return err
			}
			for _, link := range m.links {
				if _, err := os.Lstat(link.path); os.IsNotExist(err) {
					createdLinks = append(createdLinks, link.path)
					createdDirs = append(createdDirs, missingParentDirs(link.path)...)
				} else if err != nil {
					return fmt.Errorf("%s: inspect symlink: %w", link.path, err)
				}
			}
		}
	}
	if err := prepareBuildLinks(catalog, paths, options.Check); err != nil {
		return err
	}
	if !options.Check {
		guard, err := preflightBuildWrites(codex, catalog, paths, createdLinks, createdDirs)
		if err != nil {
			return err
		}
		options.writeGuard = guard
	}
	differences, manualEdits, err := buildManifests(codex, paths, options)
	if err != nil {
		return err
	}
	if len(manualEdits) > 0 {
		return errors.New(strings.Join(manualEdits, "\n"))
	}
	if options.Check && len(differences) > 0 {
		differences = append(differences, fmt.Sprintf("%d of %d differ", len(differences), len(paths)))
		return errors.New(strings.Join(differences, "\n"))
	}
	return nil
}

func preflightBuildWrites(codex string, catalog *manifestCatalog, paths, createdLinks, createdDirs []string) (*codexWriteGuard, error) {
	guard, err := newCodexWriteGuard(codex)
	if err != nil {
		return nil, errors.Join(err, cleanupCreatedBuildPaths(createdLinks, createdDirs))
	}
	for _, path := range paths {
		m, err := catalog.read(path)
		if err == nil {
			err = guard.check(m.out)
		}
		if err == nil {
			err = guard.check(path, path)
		}
		if err != nil {
			return nil, errors.Join(err, cleanupCreatedBuildPaths(createdLinks, createdDirs))
		}
	}
	return guard, nil
}

func removeCreatedBuildLinks(paths []string) error {
	var errs []error
	for i := len(paths) - 1; i >= 0; i-- {
		if err := os.Remove(paths[i]); err != nil && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("%s: remove created symlink: %w", paths[i], err))
		}
	}
	return errors.Join(errs...)
}

func cleanupCreatedBuildPaths(links, dirs []string) error {
	err := removeCreatedBuildLinks(links)
	for i := range dirs {
		if removeErr := os.Remove(dirs[i]); removeErr != nil && !os.IsNotExist(removeErr) && !errors.Is(removeErr, syscall.ENOTEMPTY) {
			err = errors.Join(err, fmt.Errorf("%s: remove created directory: %w", dirs[i], removeErr))
		}
	}
	return err
}

func missingParentDirs(path string) []string {
	var dirs []string
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		if _, err := os.Stat(parent); err == nil {
			break
		}
		dirs = append(dirs, parent)
		if filepath.Dir(parent) == parent {
			break
		}
	}
	return dirs
}

// selectBuildOutput returns the catalog's manifest paths, or only the one that builds output when output is set.
func selectBuildOutput(catalog *manifestCatalog, output string) ([]string, error) {
	if output == "" {
		return catalog.paths, nil
	}
	target, err := filepath.Abs(output)
	if err != nil {
		return nil, fmt.Errorf("resolve output path: %w", err)
	}
	selected, _, err := catalog.findOutputManifest(target)
	if err != nil {
		return nil, err
	}
	return []string{selected}, nil
}

func prepareBuildLinks(catalog *manifestCatalog, paths []string, check bool) error {
	var linkProblems []string
	for _, path := range paths {
		m, err := catalog.read(path)
		if err != nil {
			return err
		}
		if check {
			linkProblems = append(linkProblems, diskLinkProblems(m.links, false)...)
		} else if err := prepareLinks(m.links); err != nil {
			return err
		}
	}
	if len(linkProblems) > 0 {
		return errors.New(strings.Join(linkProblems, "\n"))
	}
	return nil
}

func guardForeignBuildOutputs(codex string, catalog *manifestCatalog, paths []string) error {
	for _, path := range paths {
		m, err := catalog.read(path)
		if err != nil {
			return err
		}
		actual, err := os.ReadFile(m.out)
		if err == nil {
			if err := rejectForeignOutput(codex, m.out, actual); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("%s: %w", m.out, err)
		}
	}
	return nil
}

func buildManifests(codex string, paths []string, options BuildOptions) ([]string, []string, error) {
	var differences []string
	var manualEdits []string
	for _, path := range paths {
		difference, err := buildManifest(codex, path, options)
		if err != nil {
			if errors.Is(err, errManualOutputEdits) && options.Output == "" {
				manualEdits = append(manualEdits, err.Error())
				continue
			}
			return nil, nil, err
		}
		if difference != "" {
			differences = append(differences, difference)
		}
	}
	return differences, manualEdits, nil
}

type editWarningSnapshot struct {
	mtime    string
	fileGit  string
	partsGit string
}

// gitLocalEnv lists the variables of `git rev-parse --local-env-vars`: inherited from a hook or another repository, they would make git report the state of the wrong repository.
var gitLocalEnv = map[string]bool{"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_CONFIG": true, "GIT_CONFIG_PARAMETERS": true, "GIT_CONFIG_COUNT": true, "GIT_OBJECT_DIRECTORY": true, "GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_IMPLICIT_WORK_TREE": true, "GIT_GRAFT_FILE": true, "GIT_INDEX_FILE": true, "GIT_NO_REPLACE_OBJECTS": true, "GIT_REPLACE_REF_BASE": true, "GIT_PREFIX": true, "GIT_SHALLOW_FILE": true, "GIT_COMMON_DIR": true}

// gitStatusEnv runs git for the warning in the repository around the path, with English messages and without taking the index lock another session may need.
func gitStatusEnv() []string {
	env := []string{"LC_ALL=C", "GIT_OPTIONAL_LOCKS=0"}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !gitLocalEnv[key] && key != "LC_ALL" && key != "GIT_OPTIONAL_LOCKS" {
			env = append(env, entry)
		}
	}
	return env
}

func GitStatusEnv() []string { return gitStatusEnv() }

func gitStatus(cwd string, paths ...string) (string, string, error) {
	git, err := exec.LookPath("git")
	if errors.Is(err, exec.ErrNotFound) {
		return "", "", errors.New("git not found")
	}
	if err != nil {
		return "", "", fmt.Errorf("find git: %w", err)
	}
	args := append([]string{"--literal-pathspecs", "-C", cwd, "status", "--porcelain=v1", "--untracked-files=all", "--ignored", "--"}, paths...)
	cmd := exec.Command(git, args...)
	cmd.Env = gitStatusEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err == nil {
		return string(output), "", nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 && strings.Contains(strings.ToLower(stderr.String()), "not a git repository") {
		return "", "not in a git repository", nil
	}
	reason := strings.TrimSpace(stderr.String())
	if reason == "" {
		reason = err.Error()
	}
	reason = strings.NewReplacer("\r", " ", "\n", " ").Replace(reason)
	return "", "", errors.New(reason)
}

func fileGitState(path string) string {
	dir, base := filepath.Dir(path), filepath.Base(path)
	output, absentRepo, err := gitStatus(dir, base)
	if absentRepo != "" {
		return absentRepo
	}
	if err != nil {
		return "unknown (" + err.Error() + ")"
	}
	if output == "" {
		return "committed"
	}
	line := strings.TrimRight(output, "\n")
	if strings.HasPrefix(line, "??") {
		return "untracked"
	}
	if strings.HasPrefix(line, "!!") {
		return "ignored"
	}
	x, y := line[0], line[1]
	if x != ' ' && y != ' ' {
		return "staged and modified"
	}
	if x != ' ' {
		return "staged"
	}
	if y != ' ' {
		return "modified"
	}
	return "committed"
}

func fragmentsGitState(codex string, m manifest, manifestPath string) string {
	paths := make([]string, 0, len(m.parts)+1)
	for _, id := range m.parts {
		paths = append(paths, filepath.Join(codex, "frag", filepath.FromSlash(id)+".md"))
	}
	paths = append(paths, manifestPath)
	output, absentRepo, err := gitStatus(codex, paths...)
	if absentRepo != "" {
		return absentRepo
	}
	if err != nil {
		return "unknown (" + err.Error() + ")"
	}
	if output == "" {
		return "committed"
	}
	if files := strings.Count(strings.TrimSuffix(output, "\n"), "\n") + 1; files > 1 {
		return fmt.Sprintf("uncommitted changes in %d files", files)
	}
	return "uncommitted changes in 1 file"
}

func snapshotEditWarning(output, codex, manifestPath string, m manifest) *editWarningSnapshot {
	info, err := os.Stat(output)
	mtime := ""
	if err != nil {
		mtime = "unknown (" + err.Error() + ")"
	} else {
		mtime = info.ModTime().In(time.Local).Format("2006-01-02 15:04:05 MST")
	}
	return &editWarningSnapshot{
		mtime:    mtime,
		fileGit:  fileGitState(output),
		partsGit: fragmentsGitState(codex, m, manifestPath),
	}
}

func printEditWarning(kind, output string, s *editWarningSnapshot) {
	if kind == "build" {
		fmt.Fprintf(os.Stderr, "warning: %s: --force replaced an edit that was not in the fragments (file changed %s; git: %s; fragments: %s); if you did not make that edit, another session may have been working on this file\n", output, s.mtime, s.fileGit, s.partsGit)
		return
	}
	fmt.Fprintf(os.Stderr, "warning: %s: absorb moved an edit into the fragments (file changed %s; git: %s; fragments: %s); if you did not make that edit, another session may still be working on this file — let it finish before you commit\n", output, s.mtime, s.fileGit, s.partsGit)
}

// buildManifest reads its manifest afresh, not from the catalog: it writes the built hash into the manifest,
// and a later path linked to the same file must see that write.
func buildManifest(codex, path string, options BuildOptions) (string, error) {
	m, err := readManifest(path)
	if err != nil {
		return "", err
	}
	out, err := buildManifestBody(codex, m)
	if err != nil {
		return "", err
	}
	if m.header {
		out = generatedHeader(path, out)
	}
	if options.Check {
		return compareOutput(m.out, out)
	}
	if info, e := os.Lstat(m.out); e == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s: refusing to write through symlink", m.out)
	} else if e != nil && !os.IsNotExist(e) {
		return "", fmt.Errorf("%s: inspect output: %w", m.out, e)
	}
	actual, e := os.ReadFile(m.out)
	if m.builtHash == "" && !options.Force {
		return "", fmt.Errorf("%s: manifest has no built_sha256; use lex absorb or --force", path)
	}
	var warnSnapshot *editWarningSnapshot
	if options.Force && outputHasManualEdits(e, actual, out, m, path, false) {
		warnSnapshot = snapshotEditWarning(m.out, codex, path, m)
	}
	if outputHasManualEdits(e, actual, out, m, path, options.Force) {
		return "", fmt.Errorf("%s: %w", m.out, errManualOutputEdits)
	}
	if e != nil && !os.IsNotExist(e) {
		return "", fmt.Errorf("%s: %w", m.out, e)
	}
	if e = os.MkdirAll(filepath.Dir(m.out), directoryMode); e != nil {
		return "", fmt.Errorf("%s: create output directory: %w", m.out, e)
	}
	if e = writeCodexFileWithGuard(options.writeGuard, codex, m.out, out); e != nil {
		return "", fmt.Errorf("%s: %w", m.out, e)
	}
	recordWrittenOutput(options, m.out)
	if e = updateManifestFieldWithGuard(options.writeGuard, path, "built_sha256", sha(out)); e != nil {
		return "", fmt.Errorf("%s: update manifest: %w", path, e)
	}
	if warnSnapshot != nil {
		printEditWarning("build", m.out, warnSnapshot)
	}
	return "", nil
}

func recordWrittenOutput(options BuildOptions, output string) {
	if options.WrittenOutputs != nil {
		*options.WrittenOutputs = append(*options.WrittenOutputs, output)
	}
}

func manifestScope(m manifest, under, tree string) (bool, []outputLink, error) {
	out, err := filepath.Abs(m.out)
	if err != nil {
		return false, nil, fmt.Errorf("%s: resolve output path: %w", m.out, err)
	}
	scopePath := resolvePath(out)
	if tree != "" {
		scopePath = out
	}
	outputInScope, err := pathUnder(scopePath, under)
	if err != nil {
		return false, nil, err
	}
	var links []outputLink
	for _, link := range m.links {
		inScope, err := pathUnder(link.path, under)
		if err != nil {
			return false, nil, err
		}
		if inScope {
			links = append(links, link)
		}
	}
	return outputInScope, links, nil
}

func pathUnder(path, under string) (bool, error) {
	if !filepath.IsAbs(path) {
		return false, fmt.Errorf("%s: path must be absolute", path)
	}
	rel, err := filepath.Rel(under, filepath.Clean(path))
	if err != nil {
		return false, fmt.Errorf("compare path %s with %s: %w", path, under, err)
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

func diskLinkProblems(links []outputLink, inTree bool) []string {
	var problems []string
	formatMismatch := linkMismatch
	if inTree {
		formatMismatch = linkMismatchInTree
	}
	for _, link := range links {
		info, err := os.Lstat(link.path)
		if os.IsNotExist(err) {
			problems = append(problems, formatMismatch(link, "missing").Error())
			continue
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: inspect symlink: %v", link.path, err))
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			problems = append(problems, formatMismatch(link, "path is occupied by a non-symlink").Error())
			continue
		}
		target, err := os.Readlink(link.path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: read symlink: %v", link.path, err))
		} else if target != link.target {
			problems = append(problems, formatMismatch(link, "points to "+strconv.Quote(target)).Error())
		}
	}
	return problems
}

func prepareLinks(links []outputLink) error {
	for _, link := range links {
		info, err := os.Lstat(link.path)
		if os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(link.path), directoryMode); err != nil {
				return fmt.Errorf("%s: create symlink directory: %w", link.path, err)
			}
			if err := os.Symlink(link.target, link.path); err != nil {
				return fmt.Errorf("%s: create symlink: %w", link.path, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: inspect symlink: %w", link.path, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return linkMismatch(link, "path is occupied by a non-symlink")
		}
		target, err := os.Readlink(link.path)
		if err != nil {
			return fmt.Errorf("%s: read symlink: %w", link.path, err)
		}
		if target != link.target {
			return linkMismatch(link, "points to "+strconv.Quote(target))
		}
	}
	return nil
}

func linkMismatch(link outputLink, state string) error {
	return fmt.Errorf("%s: symlink %s; expected target %q; restore with ln -sfn %s %s or run lex build",
		link.path, state, link.target, ShellQuoteArg(link.target), ShellQuoteArg(link.path))
}

func linkMismatchInTree(link outputLink, state string) error {
	return fmt.Errorf("%s: symlink %s; expected target %q; restore with ln -sfn %s %s",
		link.path, state, link.target, ShellQuoteArg(link.target), ShellQuoteArg(link.path))
}

// ShellQuoteArg formats an argument for a POSIX shell command hint: double quotes as before when the shell
// reads them back unchanged, single quotes otherwise (shell expansion characters, escapes, invalid UTF-8).
func ShellQuoteArg(arg string) string {
	plain := utf8.ValidString(arg)
	for _, r := range arg {
		if r == '$' || r == '`' || r == '\\' || r == '!' || !unicode.IsPrint(r) {
			plain = false
			break
		}
	}
	if plain {
		return strconv.Quote(arg)
	}
	return "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
}

func manifestBody(codex string, m manifest) ([]byte, error) {
	return manifestBodyWithRead(codex, m, readCodexFile)
}

func manifestBodyWithRead(codex string, m manifest, read func(string) ([]byte, error)) ([]byte, error) {
	return manifestBodyWithReadMode(codex, m, read, false)
}

func buildManifestBody(codex string, m manifest) ([]byte, error) {
	return manifestBodyWithReadMode(codex, m, readCodexFile, true)
}

func manifestBodyWithReadMode(codex string, m manifest, read func(string) ([]byte, error), tolerateHeaderFindings bool) ([]byte, error) {
	enabled, err := readPurposeSetting(codex, read)
	if err != nil {
		return nil, err
	}
	enabled = enabled && !m.purposeOff
	var out []byte
	for i, id := range m.parts {
		p := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, e := read(p)
		if e != nil {
			return nil, fmt.Errorf("%s: %w", p, e)
		}
		if tolerateHeaderFindings {
			raw, _, _ = normalizeFragment(raw)
		}
		if fragmentIsRecord(raw) {
			return nil, fmt.Errorf("%s: record must not be in a manifest", p)
		}
		body, e := fragmentBody(raw)
		if e != nil {
			return nil, fmt.Errorf("%s: %w", p, e)
		}
		if i < len(m.parts)-1 && len(body) > 0 && body[len(body)-1] != '\n' {
			return nil, fmt.Errorf("%s: fragment before last has no final newline", p)
		}
		body, _, e = renderPurpose(p, raw, body, enabled)
		if e != nil {
			return nil, e
		}
		out = append(out, body...)
	}
	return out, nil
}
func compareOutput(path string, want []byte) (string, error) {
	actual, e := os.ReadFile(path)
	if e != nil {
		return "", fmt.Errorf("%s: %w", path, e)
	}
	if bytes.Equal(actual, want) {
		return "", nil
	}
	line, a, b := firstDiff(actual, want)
	return fmt.Sprintf("%s: first differing line %d: source %q, built %q", path, line, trunc(a), trunc(b)), nil
}

func generatedHeader(manifestPath string, body []byte) []byte {
	line := generatedMarker(manifestPath)
	lines := bytes.SplitAfter(body, []byte("\n"))
	count := frontMatterLength(lines)
	if count > 0 {
		return bytes.Join(append(append(append([][]byte{}, lines[:count]...), line), lines[count:]...), nil)
	}
	return append(line, body...)
}
func generatedMarker(manifestPath string) []byte {
	key := strings.TrimSuffix(filepath.Base(manifestPath), ".yaml")
	codex := resolvePath(filepath.Dir(filepath.Dir(manifestPath)))
	return generatedMarkerForCodex(key, displayCodexPath(codex))
}

func generatedMarkerForCodex(key, display string) []byte {
	return []byte("<!-- lex: собран из " + display + "/manifest/" + key + ".yaml. Правь фрагменты в " + display + "/frag и запусти `lex build --codex " + display + "`; правку прямо в этом файле перенеси во фрагменты: `lex absorb --codex " + display + " <этот файл>` -->\n")
}

func displayCodexPath(codex string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if relative, relErr := filepath.Rel(resolvePath(home), resolvePath(codex)); relErr == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			if relative == "." {
				return "~"
			}
			return "~/" + filepath.ToSlash(relative)
		}
	}
	return resolvePath(codex)
}

func generatedMarkerForms(manifestPath string) [][]byte {
	codex := resolvePath(filepath.Dir(filepath.Dir(manifestPath)))
	key := strings.TrimSuffix(filepath.Base(manifestPath), ".yaml")
	preferred := displayCodexPath(codex)
	forms := [][]byte{generatedMarkerForCodex(key, preferred)}
	absolute := generatedMarkerForCodex(key, codex)
	if !bytes.Equal(forms[0], absolute) {
		forms = append(forms, absolute)
	}
	return forms
}

// headerLineForms lists each generated marker line ending in LF and in CRLF: an editor may rewrite the header line's ending.
func headerLineForms(manifestPath string) [][]byte {
	var forms [][]byte
	for _, marker := range generatedMarkerForms(manifestPath) {
		line := bytes.TrimSuffix(marker, []byte("\n"))
		for _, ending := range []string{"\n", "\r\n"} {
			forms = append(forms, append(append([]byte(nil), line...), ending...))
		}
	}
	return forms
}

func frontMatterOffset(data []byte) int {
	lines := bytes.SplitAfter(data, []byte("\n"))
	offset := 0
	for _, line := range lines[:frontMatterLength(lines)] {
		offset += len(line)
	}
	return offset
}

// lexMarker opens every lex header line, this codex's or another's.
var lexMarker = []byte("<!-- lex: собран из ")

func hasGeneratedHeader(data []byte) bool {
	return bytes.HasPrefix(data[frontMatterOffset(data):], lexMarker)
}

func expandHeaderCodexPath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if path == "~" {
				return resolvePath(home)
			}
			return resolvePath(filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(path, "~/"))))
		}
	}
	return resolvePath(path)
}

// unknownCodex stands for the owner of a lex header that names no manifest path.
const unknownCodex = "unknown codex"

func rejectForeignOutput(codex, output string, data []byte) error {
	if owner, foreign := foreignOutputOwner(codex, data); foreign {
		return fmt.Errorf("%s: output belongs to codex %s, not codex %s", output, owner, resolvePath(codex))
	}
	return nil
}

// ForeignHeaderPhrase names the lex header of another codex for check and status lines.
func ForeignHeaderPhrase(owner string) string {
	if owner == unknownCodex {
		return "a lex header that names no codex"
	}
	return "the lex header of codex " + owner
}

// foreignOutputOwner reports the codex named by a lex header that is not this codex's ("unknown codex" when the header names none).
func foreignOutputOwner(codex string, data []byte) (string, bool) {
	offset := foreignHeaderLineOffset(data)
	lineEnd := bytes.IndexByte(data[offset:], '\n')
	line := data[offset:]
	if lineEnd >= 0 {
		line = line[:lineEnd]
	}
	markerOffset := bytes.Index(line, lexMarker)
	if markerOffset < 0 || markerOffset > 0 && !invisibleHeaderPrefix(line[:markerOffset]) {
		return "", false
	}
	value := line[markerOffset+len(lexMarker):]
	codex = resolvePath(codex)
	owner := unknownCodex
	if before, _, ok0 := bytes.Cut(value, []byte(".yaml. Правь фрагменты в ")); ok0 {
		manifestDir := []byte("/manifest/")
		if manifestIndex := bytes.LastIndex(before, manifestDir); manifestIndex >= 0 {
			ownerPath := string(value[:manifestIndex])
			owner = expandHeaderCodexPath(ownerPath)
			name := before[manifestIndex+len(manifestDir):]
			if owner == codex && len(name) > 0 && !bytes.Contains(name, []byte("/")) {
				return "", false
			}
		}
	}
	return owner, true
}

// foreignHeaderLineOffset is the offset of the line where a lex header stands: after the front matter,
// also when an invisible prefix before the front matter fence hides it.
func foreignHeaderLineOffset(data []byte) int {
	offset := frontMatterOffset(data)
	if offset > 0 {
		return offset
	}
	first, _, _ := bytes.Cut(data, []byte{'\n'})
	if index := bytes.Index(first, []byte("---")); index > 0 && invisibleHeaderPrefix(data[:index]) {
		if matter := frontMatterOffset(data[index:]); matter > 0 {
			return index + matter
		}
	}
	return 0
}

// invisibleHeaderPrefix reports a prefix that hides a lex header: invisible bytes with at least one
// that is not an ASCII space or tab. A prefix of spaces and tabs alone makes the marker document text (indented code).
func invisibleHeaderPrefix(prefix []byte) bool {
	return invisibleBytes(prefix) && bytes.IndexFunc(prefix, func(r rune) bool { return r != ' ' && r != '\t' }) >= 0
}

func withoutGeneratedHeader(data []byte, manifestPath string) []byte {
	stripped, ok := stripGeneratedHeader(data, manifestPath)
	if ok {
		return stripped
	}
	return data
}

func stripGeneratedHeader(data []byte, manifestPath string) ([]byte, bool) {
	offset := frontMatterOffset(data)
	for _, marker := range headerLineForms(manifestPath) {
		if bytes.HasPrefix(data[offset:], marker) {
			return append(append([]byte{}, data[:offset]...), data[offset+len(marker):]...), true
		}
	}
	return data, false
}

func equalOutputIgnoringGeneratedHeader(actual, want []byte, manifestPath string) bool {
	actual, actualHasHeader := stripGeneratedHeader(actual, manifestPath)
	want, wantHasHeader := stripGeneratedHeader(want, manifestPath)
	return actualHasHeader && wantHasHeader && bytes.Equal(actual, want)
}

func outputMatchesGenerated(actual, want []byte, header bool, manifestPath string) bool {
	return bytes.Equal(actual, want) || header && equalOutputIgnoringGeneratedHeader(actual, want, manifestPath)
}

func fragmentsChangedSinceBuild(codex, manifestPath string, m manifest, want []byte) bool {
	if m.builtHash != "" {
		return !generatedHashMatches(want, m.header, manifestPath, m.builtHash)
	}
	return validateRefresh(codex, manifestKey(manifestPath), m) != nil
}

func generatedHashMatches(want []byte, header bool, manifestPath, expectedHash string) bool {
	if sha(want) == expectedHash {
		return true
	}
	if !header {
		return false
	}
	if sha(withoutGeneratedHeader(want, manifestPath)) == expectedHash {
		return true
	}
	preferred := generatedMarker(manifestPath)
	for _, marker := range generatedMarkerForms(manifestPath) {
		if sha(bytes.Replace(want, preferred, marker, 1)) == expectedHash {
			return true
		}
	}
	return false
}

func outputHasManualEdits(readErr error, actual, want []byte, m manifest, path string, force bool) bool {
	return readErr == nil && sha(actual) != m.builtHash && !bytes.Equal(actual, want) && !force && !outputMatchesGenerated(actual, want, m.header, path)
}

func updateManifestField(path, key, value string) error {
	return updateManifestFieldWithGuard(nil, path, key, value)
}

func updateManifestFieldWithGuard(guard *codexWriteGuard, path, key, value string) error {
	b, err := readCodexFile(path)
	if err != nil {
		return fmt.Errorf("%s: read manifest: %w", path, err)
	}
	lines := strings.SplitAfter(string(b), "\n")
	found := false
	for i, line := range lines {
		if strings.HasPrefix(line, key+": ") {
			lines[i] = key + ": " + value + "\n"
			found = true
		}
	}
	if !found {
		idx := 0
		for idx < len(lines) && !strings.HasPrefix(lines[idx], "parts:") {
			idx++
		}
		lines = append(lines[:idx], append([]string{key + ": " + value + "\n"}, lines[idx:]...)...)
	}
	return writeCodexFileWithGuard(guard, filepath.Dir(filepath.Dir(path)), path, []byte(strings.Join(lines, "")), path)
}

func setManifestHeader(codex, key string, enabled bool) error {
	value := "false"
	if enabled {
		value = "true"
	}
	return updateManifestField(filepath.Join(codex, "manifest", codexKey(key)+".yaml"), "header", value)
}

type AbsorbOptions struct {
	Shared   bool
	Force    bool
	DraftDir string
}

func Absorb(codex, file string, options AbsorbOptions) error {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return err
	}
	return absorbWithCanonicalCodex(codex, file, options)
}

func AbsorbWithPaths(codex, file string, options AbsorbOptions) ([]string, error) {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return nil, err
	}
	before, err := snapshotCodexFiles(codex)
	if err != nil {
		return nil, err
	}
	err = Absorb(codex, file, options)
	after, snapshotErr := snapshotCodexFiles(codex)
	if snapshotErr != nil {
		return nil, errors.Join(err, snapshotErr)
	}
	return changedCodexFiles(before, after), err
}

func absorbWithCanonicalCodex(codex, file string, options AbsorbOptions) error {
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(file)
	if err != nil {
		return fmt.Errorf("resolve output path: %w", err)
	}
	actual, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if err := rejectForeignOutput(codex, target, actual); err != nil {
		return err
	}
	selected, m, err := catalog.findOutputManifest(target)
	if err != nil {
		return err
	}
	if err := validateFragmentHeaders(codex, m.parts); err != nil {
		return err
	}
	if err := rejectTextAboveHeader(file, selected, m, actual); err != nil {
		return err
	}
	read := readCodexFile
	built, err := absorbBuiltBody(codex, target, selected, m, actual, options, catalog)
	if err != nil {
		return err
	}
	fileBytes := actual
	if m.header {
		built = withoutGeneratedHeader(built, selected)
		actual = withoutGeneratedHeader(actual, selected)
	}
	if turnedWhollyCRLF(built, actual) {
		return wholeFileCRLFRefusal(file, codex, "lex absorb", built)
	}
	if bytes.Equal(actual, built) {
		return restoreDeletedHeader(selected, m, fileBytes, built)
	}
	warnSnapshot := snapshotAbsorbEditWarning(target, codex, selected, m, fileBytes)
	purposeEnabled, err := readPurposeSetting(codex, read)
	if err != nil {
		return err
	}
	purposeEnabled = purposeEnabled && !m.purposeOff
	if moved, err := tryAbsorbPurePartMove(codex, selected, m, purposeEnabled, actual, fileBytes, options, catalog); moved || err != nil {
		return warnAfterAbsorb(err, target, warnSnapshot)
	}
	var purpose *purposeLayout
	if purposeEnabled {
		layout, err := readPurposeLayoutWithRead(codex, m, read)
		if err != nil {
			return err
		}
		_, err = layout.strip(actual, m.out)
		if err != nil {
			return err
		}
		built = layout.rendered
		purpose = &layout
	} else {
		built, actual, err = stripPurposeForAbsorb(codex, m, actual, purposeEnabled)
		if err != nil {
			return err
		}
	}
	return warnAfterAbsorb(absorbEditedFragment(codex, selected, m, built, actual, fileBytes, options, purpose, catalog), target, warnSnapshot)
}

func validateFragmentHeaders(codex string, parts []string) error {
	for _, part := range parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(part)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return fmt.Errorf("%s: read fragment: %w", path, err)
		}
		if _, err := fragmentBody(raw); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

func listRefreshManifestCatalog(codex string, parts []string) (*manifestCatalog, error) {
	if err := validateFragmentHeaders(codex, parts); err != nil {
		return nil, err
	}
	return listManifestCatalog(codex)
}

func absorbBuiltBody(codex, target, selected string, m manifest, actual []byte, options AbsorbOptions, catalog *manifestCatalog) ([]byte, error) {
	built, err := manifestBodyWithRead(codex, m, readCodexFile)
	if err != nil {
		return nil, err
	}
	if m.header {
		built = generatedHeader(selected, built)
	}
	if fragmentsChangedSinceBuild(codex, selected, m, built) && !outputMatchesGenerated(actual, built, m.header, selected) && !options.Force {
		return nil, forceRefusal(codex, target, selected, built, actual, m, catalog)
	}
	return built, nil
}

// textAboveHeaderAdvice builds the shared refusal shown by absorb, check and status.
func textAboveHeaderAdvice(line int, hasFrontMatter bool) string {
	advice := fmt.Sprintf("text above lex header (found at line %d); move the text below the header, or if the header line was deleted, restore it ", line)
	if hasFrontMatter {
		return advice + "immediately after the front matter"
	}
	return advice + "as the first line"
}

// byteOrderMark is the UTF-8 byte order mark; lex keeps it as text, so before the lex header it hides the header.
var byteOrderMark = []byte("\xef\xbb\xbf")

// headerLinePrefix finds invisible bytes (a byte order mark, a zero-width or space character) that hide a lex
// header, this codex's or another's: before the marker on the header line, or before the front matter above it.
// It returns them and the line they start on.
func headerLinePrefix(data []byte) ([]byte, int, bool) {
	firstLine := func(b []byte) []byte {
		line, _, _ := bytes.Cut(b, []byte{'\n'})
		return line
	}
	offset := frontMatterOffset(data)
	if index := bytes.Index(firstLine(data[offset:]), lexMarker); index > 0 && invisibleBytes(data[offset:offset+index]) {
		return data[offset : offset+index], bytes.Count(data[:offset], []byte{'\n'}) + 1, true
	}
	if offset > 0 {
		return nil, 0, false
	}
	index := bytes.Index(firstLine(data), []byte("---"))
	if index <= 0 || !invisibleBytes(data[:index]) {
		return nil, 0, false
	}
	rest := data[index:]
	if matter := frontMatterOffset(rest); matter > 0 && bytes.HasPrefix(rest[matter:], lexMarker) {
		return data[:index], 1, true
	}
	return nil, 0, false
}

// invisibleBytes reports whether b is only space and format characters, which an editor shows as nothing.
func invisibleBytes(b []byte) bool {
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError || (!unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r)) {
			return false
		}
		b = b[size:]
	}
	return true
}

// headerPrefixRefusal names the bytes headerLinePrefix found and where to delete them.
func headerPrefixRefusal(prefix []byte, line int) string {
	what, them := fmt.Sprintf("invisible bytes % X stand", prefix), "them"
	if n := bytes.Count(prefix, byteOrderMark); n*len(byteOrderMark) == len(prefix) {
		what = fmt.Sprintf("%d byte order marks (bytes EF BB BF each) stand", n)
		if n == 1 {
			what, them = "a byte order mark (bytes EF BB BF) stands", "it"
		}
	}
	return fmt.Sprintf("%s at the start of line %d, before the lex header, so the header is not recognised; delete %s from line %d", what, line, them, line)
}

// textAboveHeaderRefusal returns the shared refusal when a lex header stands below text other
// than front matter or behind invisible bytes. A header in its place ends the check, so a copy quoted
// further down does not count. A file built without a header keeps such a line as its own text.
func textAboveHeaderRefusal(selected string, m manifest, actual []byte) string {
	if !m.header {
		return ""
	}
	if prefix, line, ok := headerLinePrefix(actual); ok {
		return headerPrefixRefusal(prefix, line)
	}
	forms := headerLineForms(selected)
	top := actual[frontMatterOffset(actual):]
	for _, form := range forms {
		if bytes.HasPrefix(top, form) {
			return ""
		}
	}
	first := -1
	for _, form := range forms {
		for start := 0; start < len(actual); {
			relative := bytes.Index(actual[start:], form)
			if relative < 0 {
				break
			}
			index := start + relative
			if index > 0 && actual[index-1] == '\n' && (first < 0 || index < first) {
				first = index
			}
			start = index + 1
		}
	}
	if first < 0 {
		return ""
	}
	line := bytes.Count(actual[:first], []byte{'\n'}) + 1
	return textAboveHeaderAdvice(line, frontMatterOffset(actual) > 0)
}

// rejectTextAboveHeader adds the file path to the shared refusal text.
func rejectTextAboveHeader(file, selected string, m manifest, actual []byte) error {
	if refusal := textAboveHeaderRefusal(selected, m, actual); refusal != "" {
		return fmt.Errorf("%s: %s", file, refusal)
	}
	return nil
}

func readPlainPartLayout(codex string, m manifest) (purposeLayout, error) {
	l := purposeLayout{owners: map[int]string{}}
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return l, fmt.Errorf("%s: read fragment for absorb: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return l, err
		}
		start := len(absorbLines(l.rendered))
		plainStart := len(absorbLines(l.plain))
		l.rendered = append(l.rendered, body...)
		l.plain = append(l.plain, body...)
		l.spans = append(l.spans, purposeSpan{id: id, start: start, end: len(absorbLines(l.rendered))})
		l.plainSpans = append(l.plainSpans, purposeSpan{id: id, start: plainStart, end: len(absorbLines(l.plain))})
	}
	return l, nil
}

func tryAbsorbPurePartMove(codex, selected string, m manifest, printed bool, actual, fileBytes []byte, options AbsorbOptions, catalog *manifestCatalog) (bool, error) {
	var layout purposeLayout
	var err error
	if printed {
		layout, err = readPurposeLayout(codex, m)
	} else {
		layout, err = readPlainPartLayout(codex, m)
	}
	if err != nil {
		return false, err
	}
	return absorbPurePartMove(codex, selected, m, layout, actual, fileBytes, options, catalog)
}

// restoreDeletedHeader writes the build back into a file whose text equals the fragments but whose lex header line was deleted: nothing in the file is lost, and lex check names absorb for it.
func restoreDeletedHeader(manifestPath string, m manifest, fileBytes, body []byte) error {
	if !m.header {
		return nil
	}
	full := generatedHeader(manifestPath, body)
	if outputMatchesGenerated(fileBytes, full, true, manifestPath) {
		// A restore whose manifest write failed left the file right and the hash stale: record it now.
		if m.builtHash != "" && bytes.Equal(fileBytes, full) && sha(full) != m.builtHash {
			if err := updateManifestField(manifestPath, "built_sha256", sha(full)); err != nil {
				return fmt.Errorf("%s: record the restored file in the manifest: %w", m.out, err)
			}
		}
		return nil
	}
	if info, err := os.Lstat(m.out); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s: refusing to write through symlink", m.out)
	}
	if err := writeCodexFile(filepath.Dir(filepath.Dir(manifestPath)), m.out, full); err != nil {
		return fmt.Errorf("%s: %w", m.out, err)
	}
	if err := updateManifestField(manifestPath, "built_sha256", sha(full)); err != nil {
		return fmt.Errorf("%s: restored the lex header line, but the manifest was not updated: %w; run lex absorb again to record the file", m.out, err)
	}
	fmt.Fprintf(os.Stderr, "%s: restored the lex header line; the text already matched the fragments\n", m.out)
	return nil
}

// warnAfterAbsorb prints the edit warning only when the absorb succeeded.
func warnAfterAbsorb(err error, target string, warning *editWarningSnapshot) error {
	if err == nil && warning != nil {
		printEditWarning("absorb", target, warning)
	}
	return err
}

func snapshotAbsorbEditWarning(target, codex, selected string, m manifest, fileBytes []byte) *editWarningSnapshot {
	if !statusFileChanged(fileBytes, selected, m) {
		return nil
	}
	return snapshotEditWarning(target, codex, selected, m)
}

type lineHunk struct {
	oldStart, oldEnd int
	newStart, newEnd int
}

type preparedFragmentEdit struct {
	part, path  string
	updated     []byte
	hash        string
	startLine   int
	replacement []byte
}

func planEditedFragment(codex, selected string, m manifest, built, actual, fileBytes []byte, options AbsorbOptions, purpose *purposeLayout, catalog *manifestCatalog) ([][2]int, []int, []preparedFragmentEdit, map[int][]lineHunk, error) {
	oldLines, newLines := absorbLines(built), absorbLines(actual)
	var bounds [][2]int
	var err error
	if purpose != nil {
		bounds = make([][2]int, len(m.parts))
		for i, span := range purpose.spans {
			bounds[i] = [2]int{span.start, span.end}
		}
	} else {
		bounds, err = fragmentLineBounds(codex, m.parts)
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	hunks := absorbHunks(oldLines, newLines, bounds)
	if purpose != nil {
		hunks = splitPurposeHunks(purpose.spans, purpose.owners, oldLines, newLines, hunks)
	}
	edits, owners, additions, err := planAbsorbEdits(codex, selected, m, bounds, oldLines, newLines, hunks, fileBytes, options, purpose != nil, catalog)
	return bounds, owners, edits, additions, err
}

func absorbEditedFragment(codex, selected string, m manifest, built, actual, fileBytes []byte, options AbsorbOptions, purpose *purposeLayout, catalog *manifestCatalog) error {
	newLines := absorbLines(actual)
	bounds, _, edits, additions, err := planEditedFragment(codex, selected, m, built, actual, fileBytes, options, purpose, catalog)
	if err != nil {
		return err
	}
	plan, err := planAbsorbManifest(codex, selected, m, bounds, edits, additions, newLines, fileBytes, catalog)
	if err != nil {
		return err
	}
	// With printed goals the goal line under a rule names its fragment, so the plan
	// already follows the file; without them an unchanged rule line keeps its goal.
	if err := checkAbsorbPurposeOwners(codex, m, plan); err != nil && purpose == nil {
		repaired, ok, repairErr := repairAbsorbPurposeOwners(codex, selected, m, actual, fileBytes, catalog)
		if repairErr != nil {
			return repairErr
		}
		if !ok {
			return err
		}
		plan = repaired
	}
	if err := plan.apply(codex, selected, m, actual, fileBytes, options, catalog); err != nil {
		return err
	}
	if options.Force && options.Shared {
		warnSharedOutputsToRebuild(codex, selected, edits, catalog)
	}
	return nil
}

// absorbPurePartMove recognizes a file made solely by reordering complete,
// unique manifest parts. It runs before printed purpose lines are stripped.
func absorbPurePartMove(codex, selected string, m manifest, layout purposeLayout, actual, fileBytes []byte, options AbsorbOptions, catalog *manifestCatalog) (bool, error) {
	order, changedOwners, compact, ok, err := planPurePartMove(codex, m, layout, actual)
	if err != nil || !ok {
		return false, err
	}
	updated := m
	updated.parts = make([]string, len(order))
	updated.fragmentHashes = maps.Clone(m.fragmentHashes)
	updated.builtHash = sha(fileBytes)
	edits := make([]preparedFragmentEdit, 0, len(order))
	for at, source := range order {
		id := m.parts[source]
		updated.parts[at] = id
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return true, fmt.Errorf("%s: read fragment for absorb: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return true, err
		}
		changed := moveFragmentBody(raw, body, normalizeMovePosition(body, at < len(order)-1, compact))
		updated.fragmentHashes[id] = sha(changed)
		edits = append(edits, preparedFragmentEdit{part: id, path: path, updated: changed, hash: sha(changed)})
	}
	// A shared fragment whose bytes change here would change the other files it builds; the
	// line-edit path keeps that fragment and adds a new one for this file, as it did before.
	affected, err := firstSharedEdit(m.parts, changedOwners, catalog)
	if err != nil {
		return true, err
	}
	if len(affected) > 0 {
		return false, nil
	}
	plan := absorbPlan{edits: edits, manifest: updated}
	return true, plan.apply(codex, selected, m, actual, fileBytes, options, catalog)
}

func planPurePartMove(codex string, m manifest, layout purposeLayout, actual []byte) ([]int, []int, bool, bool, error) {
	chunks, compact, ok := purePartMoveChunks(m, layout)
	if !ok {
		return nil, nil, false, false, nil
	}
	order, ok := matchPartMove(chunks, actual, compact)
	if !ok {
		return nil, nil, false, false, nil
	}
	changedOwners := make([]int, 0, len(order))
	for at, source := range order {
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[source])+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return nil, nil, false, false, fmt.Errorf("%s: read fragment for absorb: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return nil, nil, false, false, err
		}
		changed := moveFragmentBody(raw, body, normalizeMovePosition(body, at < len(order)-1, compact))
		if !bytes.Equal(raw, changed) {
			changedOwners = append(changedOwners, source)
		}
	}
	return order, changedOwners, compact, true, nil
}

func purePartMoveChunks(m manifest, layout purposeLayout) ([][]byte, bool, bool) {
	if len(m.parts) < 2 || len(layout.spans) != len(m.parts) {
		return nil, false, false
	}
	seenIDs, seenChunks := map[string]bool{}, map[string]bool{}
	chunks := make([][]byte, len(m.parts))
	compact := true
	for i, id := range m.parts {
		if seenIDs[id] {
			return nil, false, false
		}
		seenIDs[id] = true
		chunks[i] = append([]byte(nil), layout.renderedLines(layout.spans[i])...)
		if trailingNewlines(chunks[i]) > 1 {
			compact = false
		}
		key := string(normalizeMovedChunk(chunks[i], false))
		if len(key) == 0 || seenChunks[key] {
			return nil, false, false
		}
		seenChunks[key] = true
	}
	return chunks, compact, true
}

// matchPartMove requires an exact concatenation of complete rendered parts.
func matchPartMove(chunks [][]byte, actual []byte, compact bool) ([]int, bool) {
	order, used := make([]int, 0, len(chunks)), make([]bool, len(chunks))
	var search func([]byte) bool
	search = func(rest []byte) bool {
		if len(order) == len(chunks) {
			return len(rest) == 0
		}
		for i, chunk := range chunks {
			if used[i] {
				continue
			}
			candidate := normalizeMovePosition(chunk, len(order) < len(chunks)-1, compact)
			if !bytes.HasPrefix(rest, candidate) {
				continue
			}
			used[i] = true
			order = append(order, i)
			if search(rest[len(candidate):]) {
				return true
			}
			order = order[:len(order)-1]
			used[i] = false
		}
		return false
	}
	if !search(actual) {
		return nil, false
	}
	return order, true
}

func (p purposeLayout) renderedLines(span purposeSpan) []byte {
	lines := absorbLines(p.rendered)
	return bytes.Join(lines[span.start:span.end], nil)
}

func normalizeMovedChunk(data []byte, nonLast bool) []byte {
	data = bytes.TrimRight(data, "\n")
	if len(data) == 0 {
		return nil
	}
	if nonLast {
		return append(data, '\n', '\n')
	}
	return append(data, '\n')
}

func normalizeMovePosition(data []byte, nonLast, compact bool) []byte {
	if !compact {
		return normalizeMovedChunk(data, nonLast)
	}
	data = bytes.TrimRight(data, "\n")
	if len(data) == 0 {
		return nil
	}
	return append(data, '\n')
}

func trailingNewlines(data []byte) int {
	n := 0
	for i := len(data) - 1; i >= 0 && data[i] == '\n'; i-- {
		n++
	}
	return n
}

type absorbPlan struct {
	edits       []preparedFragmentEdit
	fragments   map[int][]plannedFragment
	manifest    manifest
	removePaths []string
}

func planAbsorbEdits(codex, selected string, m manifest, bounds [][2]int, oldLines, newLines [][]byte, hunks []lineHunk, fileBytes []byte, options AbsorbOptions, printedPurpose bool, catalog *manifestCatalog) ([]preparedFragmentEdit, []int, map[int][]lineHunk, error) {
	owners, deltas, additions, err := assignAbsorbHunks(codex, bounds, m.parts, oldLines, newLines, hunks, options.DraftDir, manifestKey(selected), m.out, fileBytes)
	if err != nil {
		if absorbBoundaryConflict(err) {
			if advice, ok, adviceErr := sharedDropAdvice(m.out, m.parts, bounds, oldLines, newLines, catalog); adviceErr != nil {
				return nil, nil, nil, adviceErr
			} else if ok {
				var draftErr *absorbDraftError
				if errors.As(err, &draftErr) {
					draftErr.advice = advice
				}
			}
		}
		return nil, nil, nil, err
	}
	edits, err := prepareFragmentEdits(codex, m.parts, bounds, owners, deltas, newLines, additions, printedPurpose)
	if err != nil {
		return nil, nil, nil, err
	}
	headerPresent := hasGeneratedHeader(fileBytes)
	headerAfterLine := -1
	if headerPresent {
		headerAfterLine = bytes.Count(fileBytes[:frontMatterOffset(fileBytes)], []byte("\n"))
	}
	edits, err = validateAndCollapseRepeatedPartEdits(codex, m.parts, owners, edits, bounds, deltas, additions, headerPresent, headerAfterLine)
	if err != nil {
		return nil, nil, nil, err
	}
	editable, err := nonemptyEditedOwners(owners, m.parts, edits)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := validateSharedEdits(m.parts, editable, options.Shared, catalog); err != nil {
		return nil, nil, nil, err
	}
	return edits, editable, additions, nil
}

func sharedDropAdvice(selected string, parts []string, bounds [][2]int, oldLines, newLines [][]byte, catalog *manifestCatalog) (string, bool, error) {
	var ids, outputs []string
	for i, id := range parts {
		if i >= len(bounds) || fragmentLinesPresent(oldLines[bounds[i][0]:bounds[i][1]], newLines) {
			continue
		}
		others, err := otherOutputsForPart(id, selected, catalog)
		if err != nil {
			return "", false, err
		}
		if len(others) == 0 {
			continue
		}
		ids = append(ids, id)
		outputs = append(outputs, others...)
	}
	if len(ids) == 0 {
		return "", false, nil
	}
	sort.Strings(ids)
	ids = slices.Compact(ids)
	sort.Strings(outputs)
	outputs = slices.Compact(outputs)
	return sharedDropTwoPassAdvice(ids, outputs, "lex absorb"), true, nil
}

func fragmentLinesPresent(fragment, output [][]byte) bool {
	var meaningful [][]byte
	for _, line := range fragment {
		if len(bytes.TrimSpace(line)) > 0 {
			meaningful = append(meaningful, line)
		}
	}
	if len(meaningful) == 0 {
		return false
	}
	next := 0
	for _, line := range output {
		if bytes.Equal(line, meaningful[next]) {
			next++
			if next == len(meaningful) {
				return true
			}
		}
	}
	return false
}

func planAbsorbManifest(codex, selected string, m manifest, bounds [][2]int, edits []preparedFragmentEdit, additions map[int][]lineHunk, newLines [][]byte, fileBytes []byte, catalog *manifestCatalog) (absorbPlan, error) {
	updated, removePaths, err := applyAbsorbedEdits(m, edits, fileBytes, catalog)
	if err != nil {
		return absorbPlan{}, err
	}
	fragments, err := planInsertedFragments(codex, selected, m.parts, additions, newLines, catalog)
	if err != nil {
		return absorbPlan{}, err
	}
	positions := slices.Sorted(maps.Keys(fragments))
	inserted := 0
	for _, position := range positions {
		at := survivingInsertionIndex(position, bounds, m.parts, updated.parts) + inserted
		ids := make([]string, 0, len(fragments[position]))
		for _, fragment := range fragments[position] {
			ids = append(ids, fragment.id)
			updated.fragmentHashes[fragment.id] = sha(fragment.raw)
		}
		updated.parts = append(updated.parts[:at], append(ids, updated.parts[at:]...)...)
		inserted += len(ids)
	}
	return absorbPlan{edits: edits, fragments: fragments, manifest: updated, removePaths: removePaths}, nil
}

// Check the final plan before even a failed round trip could write a draft.
func (plan absorbPlan) apply(codex, selected string, m manifest, actual, fileBytes []byte, options AbsorbOptions, catalog *manifestCatalog) error {
	lost, err := plan.checkHeaderLoss(codex, m.parts, options.Force)
	if err != nil {
		return err
	}
	if err := plan.checkReorder(codex, m, catalog); err != nil {
		return err
	}
	if err := verifyAbsorbPlan(codex, plan, actual, options.DraftDir, manifestKey(selected), m.out, fileBytes); err != nil {
		return err
	}
	if err := plan.checkWritable(codex, selected, len(lost) > 0); err != nil {
		return err
	}
	for _, old := range lost {
		if err := saveLostCodeLinks(codex, old); err != nil {
			return err
		}
	}
	return writeAbsorbPlan(selected, plan, catalog)
}

// checkWritable checks every file and directory the plan changes, so a refusal
// leaves the codex as it was.
func (plan absorbPlan) checkWritable(codex, selected string, codeLinksLost bool) error {
	for _, edit := range plan.edits {
		if len(edit.updated) > len(fragmentHeader(edit.updated)) {
			if err := checkCodexWrite(codex, edit.path, edit.path); err != nil {
				return err
			}
			if err := checkCodexFileWritable(edit.path); err != nil {
				return err
			}
		}
	}
	for _, fragments := range plan.fragments {
		for _, fragment := range fragments {
			if err := checkCodexWrite(codex, fragment.path, fragment.path); err != nil {
				return err
			}
			if err := checkCodexDirWritable(filepath.Dir(fragment.path)); err != nil {
				return err
			}
		}
	}
	for _, path := range plan.removePaths {
		if err := checkCodexFileWritable(path); err != nil {
			return err
		}
		if err := checkCodexDirWritable(filepath.Dir(path)); err != nil {
			return err
		}
	}
	if err := checkCodexWrite(codex, selected, selected); err != nil {
		return err
	}
	if err := checkCodexFileWritable(selected); err != nil {
		return err
	}
	if codeLinksLost {
		if err := checkCodexWrite(codex, lostCodePath(codex)); err != nil {
			return err
		}
		if err := checkCodexFileWritable(lostCodePath(codex)); err != nil {
			return err
		}
	}
	return nil
}

// checkReorder refuses a plan that would leave a unit under another basis or link.
func (plan absorbPlan) checkReorder(codex string, m manifest, catalog *manifestCatalog) error {
	if err := plan.checkPermutation(codex, m); err != nil {
		return err
	}
	planned, err := plan.ownerFragments(codex)
	if err != nil {
		return err
	}
	return refuseChangedFragmentOwners(codex, "absorb", m.parts, planned, catalog)
}

func (plan absorbPlan) ownerFragments(codex string) ([]plannedOwnerFragment, error) {
	byID := make(map[string][]byte, len(plan.edits)+len(plan.fragments))
	for _, edit := range plan.edits {
		byID[edit.part] = edit.updated
	}
	for _, fragments := range plan.fragments {
		for _, fragment := range fragments {
			byID[fragment.id] = fragment.raw
		}
	}
	planned := make([]plannedOwnerFragment, 0, len(plan.manifest.parts))
	for _, id := range plan.manifest.parts {
		raw, ok := byID[id]
		if !ok {
			path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
			var err error
			raw, err = readCodexFile(path)
			if err != nil {
				return nil, fmt.Errorf("%s: read fragment for owner check: %w", path, err)
			}
		}
		planned = append(planned, plannedOwnerFragment{id: id, raw: raw})
	}
	return planned, nil
}

func (plan absorbPlan) checkHeaderLoss(codex string, parts []string, force bool) ([]preservedFragmentHeader, error) {
	headers, err := readFragmentHeaders(codex, parts)
	if err != nil {
		return nil, err
	}
	updated := make(map[string][]byte, len(plan.edits))
	for _, edit := range plan.edits {
		// writeAbsorbPlan skips empty bodies. A shared file can survive
		// removal of its ID from just one manifest.
		if len(edit.updated) > len(fragmentHeader(edit.updated)) {
			updated[edit.path] = edit.updated
		}
	}
	for _, path := range plan.removePaths {
		updated[path] = nil
	}
	var lost []preservedFragmentHeader
	for _, old := range headers {
		path := filepath.Join(codex, "frag", filepath.FromSlash(old.id)+".md")
		raw, changed := updated[path]
		header := fragmentHeader(raw)
		if !old.hasValues || !changed || bytes.Equal(header, old.header) {
			continue
		}
		// Editing a draft in place clears its marker and no other field.
		if header != nil && slices.Contains(plan.manifest.parts, old.id) &&
			bytes.Equal(header, headerWithoutDraft(old.header)) && sha(raw[len(header):]) != old.bodyHash {
			continue
		}
		// A deleted rule may take its purpose with it. Purpose ownership
		// was already checked above. Never infer deletion from a replacement.
		deleted, err := plan.mayDiscardDeletedPurpose(codex, parts, old.header, header)
		if err != nil {
			return nil, err
		}
		if deleted {
			continue
		}
		if !force && !onlyCodeLinks(old.header) {
			return nil, fmt.Errorf("%s (%s): %w", old.id, path, errAbsorbHeaderLoss)
		}
		if header == nil {
			lost = append(lost, old)
		}
	}
	return lost, nil
}

func verifyAbsorbPlan(codex string, plan absorbPlan, actual []byte, draftDir, key, output string, fileBytes []byte) error {
	for _, fragments := range plan.fragments {
		for _, fragment := range fragments {
			if _, err := os.Lstat(fragment.path); err == nil {
				return fmt.Errorf("%s: new fragment path already exists", fragment.path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%s: inspect new fragment: %w", fragment.path, err)
			}
		}
	}
	overrides := make(map[string][]byte, len(plan.edits)+len(plan.fragments))
	for _, edit := range plan.edits {
		overrides[edit.path] = edit.updated
	}
	for _, fragments := range plan.fragments {
		for _, fragment := range fragments {
			overrides[fragment.path] = fragment.raw
		}
	}
	read := func(path string) ([]byte, error) {
		if data, ok := overrides[path]; ok {
			return data, nil
		}
		return readCodexFile(path)
	}
	rebuilt, err := manifestBodyWithRead(codex, plan.manifest, read)
	if err != nil {
		return err
	}
	if bytes.Equal(rebuilt, actual) {
		return nil
	}
	line, fileLine, rebuiltLine := firstDiff(actual, rebuilt)
	reason := fmt.Sprintf("absorbed fragments would not rebuild this file: first differing line %d: file %q, rebuilt %q", line, trunc(fileLine), trunc(rebuiltLine))
	return writeAbsorbDraft(codex, draftDir, key, output, fileBytes, reason)
}

func writeAbsorbPlan(selected string, plan absorbPlan, catalog *manifestCatalog) error {
	for _, edit := range plan.edits {
		body, err := fragmentBody(edit.updated)
		if err != nil {
			return fmt.Errorf("%s: %w", edit.path, err)
		}
		if len(body) == 0 {
			continue
		}
		if err := writeCodexFile(filepath.Dir(filepath.Dir(selected)), edit.path, edit.updated, edit.path); err != nil {
			return fmt.Errorf("%s: write fragment: %w", edit.path, err)
		}
	}
	for _, fragments := range plan.fragments {
		for _, fragment := range fragments {
			if err := os.MkdirAll(filepath.Dir(fragment.path), directoryMode); err != nil {
				return fmt.Errorf("%s: create fragment directory: %w", filepath.Dir(fragment.path), err)
			}
			if err := writeCodexFile(filepath.Dir(filepath.Dir(selected)), fragment.path, fragment.raw, fragment.path); err != nil {
				return fmt.Errorf("%s: write new fragment: %w", fragment.path, err)
			}
		}
	}
	if err := writeManifest(selected, plan.manifest, plan.manifest.links); err != nil {
		return err
	}
	catalog.update(selected, plan.manifest)
	return removeAbsorbedFragments(plan.removePaths)
}

func splitPurposeHunks(spans []purposeSpan, owners map[int]string, oldLines, newLines [][]byte, hunks []lineHunk) []lineHunk {
	result := make([]lineHunk, 0, len(hunks))
	for _, hunk := range hunks {
		for _, piece := range splitHunkAtUnchangedLines(hunk, oldLines, newLines) {
			result = append(result, splitPurposeHunk(spans, owners, oldLines, newLines, piece)...)
		}
	}
	return result
}

// splitHunkAtUnchangedLines cuts a diff hunk at every line it leaves unchanged,
// so an unchanged purpose line stays a boundary between edits on either side.
func splitHunkAtUnchangedLines(hunk lineHunk, oldLines, newLines [][]byte) []lineHunk {
	oldPart := oldLines[hunk.oldStart:hunk.oldEnd]
	newPart := newLines[hunk.newStart:hunk.newEnd]
	matches := myersLineMatches(oldPart, newPart)
	if len(matches) == 0 {
		return []lineHunk{hunk}
	}
	result := make([]lineHunk, 0, len(matches)+1)
	oldAt, newAt := 0, 0
	for _, match := range matches {
		if oldAt < match[0] || newAt < match[1] {
			result = append(result, lineHunk{
				oldStart: hunk.oldStart + oldAt, oldEnd: hunk.oldStart + match[0],
				newStart: hunk.newStart + newAt, newEnd: hunk.newStart + match[1],
			})
		}
		oldAt, newAt = match[0]+1, match[1]+1
	}
	if oldAt < len(oldPart) || newAt < len(newPart) {
		result = append(result, lineHunk{
			oldStart: hunk.oldStart + oldAt, oldEnd: hunk.oldEnd,
			newStart: hunk.newStart + newAt, newEnd: hunk.newEnd,
		})
	}
	return result
}

func splitPurposeHunk(spans []purposeSpan, owners map[int]string, oldLines, newLines [][]byte, hunk lineHunk) []lineHunk {
	start, end := hunk.oldStart, hunk.oldEnd
	for _, span := range spans {
		if span.end <= start || span.start >= end {
			continue
		}
		if !purposeSpanCovered(owners, oldLines, span, start, end) {
			break
		}
		start = min(end, span.end)
	}
	for i := len(spans) - 1; i >= 0; i-- {
		span := spans[i]
		if span.start >= end {
			continue
		}
		if span.end <= start {
			break
		}
		if !purposeSpanCovered(owners, oldLines, span, start, end) {
			break
		}
		end = max(start, span.start)
	}
	if start == hunk.oldStart && end == hunk.oldEnd || start >= end {
		return []lineHunk{hunk}
	}
	receiver, ok := purposeReceiverSpan(spans, start, end)
	added := newLines[hunk.newStart:hunk.newEnd]
	if !ok || len(split(bytes.Join(added, nil))) > len(split(bytes.Join(oldLines[start:end], nil))) || !purposeReceiverAccepts(owners, oldLines[receiver.start:receiver.end], added, receiver) {
		return []lineHunk{hunk}
	}
	result := make([]lineHunk, 0, 3)
	if start > hunk.oldStart {
		result = append(result, lineHunk{oldStart: hunk.oldStart, oldEnd: start, newStart: hunk.newStart, newEnd: hunk.newStart})
	}
	result = append(result, lineHunk{oldStart: start, oldEnd: end, newStart: hunk.newStart, newEnd: hunk.newEnd})
	if end < hunk.oldEnd {
		result = append(result, lineHunk{oldStart: end, oldEnd: hunk.oldEnd, newStart: hunk.newEnd, newEnd: hunk.newEnd})
	}
	return result
}

func purposeSpanCovered(owners map[int]string, oldLines [][]byte, span purposeSpan, start, end int) bool {
	if _, ok := ownerForPurposeSpan(owners, span); !ok {
		return false
	}
	for i := span.start; i < span.end; i++ {
		if strings.TrimSpace(string(oldLines[i])) != "" && (i < start || i >= end) {
			return false
		}
	}
	return true
}

func ownerForPurposeSpan(owners map[int]string, span purposeSpan) (string, bool) {
	for i := span.start; i < span.end; i++ {
		if id, ok := owners[i]; ok {
			return id, true
		}
	}
	return "", false
}

// purposeReceiverSpan returns the one fragment that holds the rest [start, end) of a split hunk.
func purposeReceiverSpan(spans []purposeSpan, start, end int) (purposeSpan, bool) {
	for _, span := range spans {
		if span.start <= start && end <= span.end {
			return span, true
		}
	}
	return purposeSpan{}, false
}

// purposeReceiverAccepts tells whether the new lines can belong only to the receiving fragment: its own purpose line
// anchors it, or it is a heading and every new line is a heading. Otherwise the same text could be the removed
// neighbour's rule, edited and stripped of its purpose line.
func purposeReceiverAccepts(owners map[int]string, receiverLines, added [][]byte, receiver purposeSpan) bool {
	if _, ok := ownerForPurposeSpan(owners, receiver); ok {
		return true
	}
	return headingLines(receiverLines) && headingLines(added)
}

// headingLines reports whether the lines hold at least one heading and nothing else but blank lines.
func headingLines(lines [][]byte) bool {
	found := false
	for _, line := range lines {
		text := bytes.TrimSpace(line)
		if len(text) == 0 {
			continue
		}
		if text[0] != '#' {
			return false
		}
		found = true
	}
	return found
}

// mergeTextWithBlankInsertions joins a text insertion and a blank-line insertion separated only by an unchanged blank gap,
// so the blank lines stay with the new text: given to the old neighbour fragment, they would land on the wrong side of it.
func mergeTextWithBlankInsertions(bounds [][2]int, oldLines, newLines [][]byte, hunks []lineHunk) []lineHunk {
	merged := make([]lineHunk, 0, len(hunks))
	for i := 0; i < len(hunks); i++ {
		current := hunks[i]
		if i+1 < len(hunks) && joinsBlankInsertion(bounds, oldLines, newLines, current, hunks[i+1]) {
			current.oldEnd, current.newEnd = hunks[i+1].oldStart, hunks[i+1].newEnd
			i++
		}
		merged = append(merged, current)
	}
	return merged
}

func joinsBlankInsertion(bounds [][2]int, oldLines, newLines [][]byte, first, second lineHunk) bool {
	insertion := func(h lineHunk) bool { return h.oldStart == h.oldEnd && h.newStart < h.newEnd }
	if !insertion(first) || !insertion(second) {
		return false
	}
	if onlyBlankLines(newLines[first.newStart:first.newEnd]) == onlyBlankLines(newLines[second.newStart:second.newEnd]) {
		return false
	}
	gapOld, gapNew := oldLines[first.oldEnd:second.oldStart], newLines[first.newEnd:second.newStart]
	if !onlyBlankLines(gapOld) || !bytes.Equal(bytes.Join(gapOld, nil), bytes.Join(gapNew, nil)) {
		return false
	}
	// Only a gap that ends a fragment separates the two insertions; a blank line inside a fragment does not.
	for _, b := range bounds {
		if b[1] == second.oldStart {
			return true
		}
	}
	return false
}

func assignAbsorbHunks(codex string, bounds [][2]int, parts []string, oldLines, newLines [][]byte, hunks []lineHunk, draftDir, key, output string, fileBytes []byte) ([]int, []int, map[int][]lineHunk, error) {
	hunks = mergeTextWithBlankInsertions(bounds, oldLines, newLines, hunks)
	owners := make([]int, 0, len(hunks))
	deltas := make([]int, len(parts))
	additions := make(map[int][]lineHunk)
	for _, hunk := range hunks {
		assignment, ok := assignAbsorbHunk(bounds, oldLines, newLines, hunk)
		if !ok {
			return nil, nil, nil, writeAbsorbDraft(codex, draftDir, key, output, fileBytes, "boundary conflict")
		}
		for _, owner := range assignment.owners {
			owners = appendUniqueInt(owners, owner)
		}
		for owner, delta := range assignment.deltas {
			deltas[owner] += delta
			if delta != 0 {
				owners = appendUniqueInt(owners, owner)
			}
		}
		if assignment.addition != nil {
			additions[assignment.additionPosition] = append(additions[assignment.additionPosition], *assignment.addition)
		}
	}
	return owners, deltas, additions, nil
}

type absorbHunkAssignment struct {
	owners           []int
	deltas           map[int]int
	additionPosition int
	addition         *lineHunk
}

func assignAbsorbHunk(bounds [][2]int, oldLines, newLines [][]byte, hunk lineHunk) (absorbHunkAssignment, bool) {
	if assignment, ok := assignBlankReplacement(bounds, oldLines, newLines, hunk); ok {
		return assignment, true
	}
	if assignment, ok := assignBlankInsertion(bounds, newLines, hunk); ok {
		return assignment, true
	}
	if assignment, ok := assignBoundaryReplacement(bounds, oldLines, hunk); ok {
		return assignment, true
	}
	return assignAbsorbHunkByOwner(bounds, oldLines, hunk)
}

func assignBlankReplacement(bounds [][2]int, oldLines, newLines [][]byte, hunk lineHunk) (absorbHunkAssignment, bool) {
	if hunk.oldStart >= hunk.oldEnd || hunk.newStart >= hunk.newEnd || len(bounds) == 0 ||
		!onlyBlankLines(oldLines[hunk.oldStart:hunk.oldEnd]) || !onlyBlankLines(newLines[hunk.newStart:hunk.newEnd]) {
		return absorbHunkAssignment{}, false
	}
	// The replaced blank lines already belong to a fragment: that fragment takes the edit.
	part := fragmentOwnerForLines(bounds, hunk.oldStart, hunk.oldEnd)
	if part < 0 {
		return absorbHunkAssignment{}, false
	}
	delta := (hunk.newEnd - hunk.newStart) - (hunk.oldEnd - hunk.oldStart)
	return absorbHunkAssignment{owners: []int{part}, deltas: map[int]int{part: delta}}, true
}

func assignBlankInsertion(bounds [][2]int, newLines [][]byte, hunk lineHunk) (absorbHunkAssignment, bool) {
	if hunk.oldStart != hunk.oldEnd || hunk.newEnd <= hunk.newStart || len(bounds) == 0 ||
		!onlyBlankLines(newLines[hunk.newStart:hunk.newEnd]) {
		return absorbHunkAssignment{}, false
	}
	part := blankNeighbourPart(bounds, hunk.oldStart)
	if part < 0 {
		return absorbHunkAssignment{}, false
	}
	return absorbHunkAssignment{owners: []int{part}, deltas: map[int]int{part: hunk.newEnd - hunk.newStart}}, true
}

// blankNeighbourPart is the old fragment that takes blank lines placed before old line oldStart:
// the fragment of the line above, or the first fragment at the start of the file; -1 when no single fragment owns that line.
func blankNeighbourPart(bounds [][2]int, oldStart int) int {
	if oldStart == 0 {
		return 0
	}
	return fragmentOwnerForLines(bounds, oldStart-1, oldStart)
}

func assignBoundaryReplacement(bounds [][2]int, oldLines [][]byte, hunk lineHunk) (absorbHunkAssignment, bool) {
	if hunk.newEnd <= hunk.newStart {
		return absorbHunkAssignment{}, false
	}
	part := replacedBoundaryBlank(bounds, oldLines, hunk)
	if part < 0 {
		return absorbHunkAssignment{}, false
	}
	return absorbHunkAssignment{owners: []int{part}, deltas: map[int]int{part: hunk.oldStart - hunk.oldEnd}, additionPosition: bounds[part][1], addition: &hunk}, true
}

func assignAbsorbHunkByOwner(bounds [][2]int, oldLines [][]byte, hunk lineHunk) (absorbHunkAssignment, bool) {
	if hunk.oldStart == hunk.oldEnd && hunk.newEnd > hunk.newStart {
		if part, tail, ok := insertionBoundaryPart(bounds, oldLines, hunk.oldStart); ok {
			hunk.newEnd += tail
			position := bounds[part][1]
			if hunk.oldStart == 0 {
				position = bounds[part][0]
			}
			return absorbHunkAssignment{deltas: map[int]int{part: -tail}, additionPosition: position, addition: &hunk}, true
		}
	}
	owner := fragmentForEdit(bounds, hunk.oldStart, hunk.oldEnd, hunk.newEnd-hunk.newStart > hunk.oldEnd-hunk.oldStart)
	if owner < 0 && hunk.newStart == hunk.newEnd {
		removed := deletedFragmentOwners(bounds, oldLines, hunk)
		if len(removed) > 0 {
			deltas := make(map[int]int, len(removed))
			for _, part := range removed {
				lo, hi := max(hunk.oldStart, bounds[part][0]), min(hunk.oldEnd, bounds[part][1])
				deltas[part] = lo - hi
			}
			return absorbHunkAssignment{owners: removed, deltas: deltas}, true
		}
	}
	if owner < 0 {
		return absorbHunkAssignment{}, false
	}
	delta := (hunk.newEnd - hunk.newStart) - (hunk.oldEnd - hunk.oldStart)
	return absorbHunkAssignment{owners: []int{owner}, deltas: map[int]int{owner: delta}}, true
}

func onlyBlankLines(lines [][]byte) bool {
	for _, line := range lines {
		if len(bytes.TrimSpace(line)) != 0 {
			return false
		}
	}
	return len(lines) > 0
}

func appendUniqueInt(values []int, value int) []int {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}

func nonemptyEditedOwners(owners []int, parts []string, edits []preparedFragmentEdit) ([]int, error) {
	var editable []int
	for _, owner := range owners {
		for _, edit := range edits {
			if edit.part != parts[owner] {
				continue
			}
			body, err := fragmentBody(edit.updated)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", edit.path, err)
			}
			if len(body) > 0 {
				editable = appendUniqueInt(editable, owner)
			}
			break
		}
	}
	return editable, nil
}

func applyAbsorbedEdits(m manifest, edits []preparedFragmentEdit, fileBytes []byte, catalog *manifestCatalog) (manifest, []string, error) {
	updated := m
	updated.parts = append([]string(nil), m.parts...)
	updated.fragmentHashes = make(map[string]string, len(m.fragmentHashes))
	maps.Copy(updated.fragmentHashes, m.fragmentHashes)
	var removePaths []string
	for _, edit := range edits {
		body, err := fragmentBody(edit.updated)
		if err != nil {
			return manifest{}, nil, fmt.Errorf("%s: %w", edit.path, err)
		}
		if len(body) == 0 {
			updated.parts = slices.DeleteFunc(updated.parts, func(id string) bool { return id == edit.part })
			delete(updated.fragmentHashes, edit.part)
			affected, err := catalog.manifestsUsing(edit.part)
			if err != nil {
				return manifest{}, nil, err
			}
			if len(affected) <= 1 {
				removePaths = append(removePaths, edit.path)
			}
			continue
		}
		updated.fragmentHashes[edit.part] = edit.hash
	}
	updated.builtHash = sha(fileBytes)
	return updated, removePaths, nil
}

// survivingInsertionIndex translates a boundary in the original rendered line
// stream to the corresponding index after empty fragments have been removed.
func survivingInsertionIndex(position int, bounds [][2]int, originalParts, remainingParts []string) int {
	originalAt := 0
	for i, b := range bounds {
		if position >= b[1] {
			originalAt = i + 1
		}
	}
	remainingAt := 0
	for i := 0; i < min(originalAt, len(originalParts)); i++ {
		if slices.Contains(remainingParts, originalParts[i]) {
			remainingAt++
		}
	}
	return remainingAt
}

func removeAbsorbedFragments(paths []string) error {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("%s: remove fragment: %w", path, err)
		}
	}
	return nil
}

func insertionBoundaryPart(bounds [][2]int, oldLines [][]byte, position int) (int, int, bool) {
	if position == 0 && len(bounds) > 0 {
		return 0, 0, true
	}
	for i, b := range bounds {
		if position < b[0] || position > b[1] {
			continue
		}
		tail, blank := b[1]-position, true
		for _, line := range oldLines[position:b[1]] {
			if strings.TrimSpace(string(line)) != "" {
				blank = false
				break
			}
		}
		if blank {
			return i, tail, true
		}
	}
	return -1, 0, false
}

func replacedBoundaryBlank(bounds [][2]int, oldLines [][]byte, hunk lineHunk) int {
	if hunk.oldStart == hunk.oldEnd || hunk.newStart == hunk.newEnd {
		return -1
	}
	for i, b := range bounds {
		if hunk.oldEnd != b[1] || hunk.oldStart < b[0] {
			continue
		}
		blank := true
		for _, line := range oldLines[hunk.oldStart:hunk.oldEnd] {
			if strings.TrimSpace(string(line)) != "" {
				blank = false
				break
			}
		}
		if blank {
			return i
		}
	}
	return -1
}

func deletedFragmentOwners(bounds [][2]int, oldLines [][]byte, hunk lineHunk) []int {
	var fullyDeleted []int
	for i, b := range bounds {
		if hunk.oldStart <= b[0] && hunk.oldEnd >= b[1] && b[1] > b[0] {
			fullyDeleted = append(fullyDeleted, i)
		}
	}
	if len(fullyDeleted) == 0 {
		return nil
	}
	for i, b := range bounds {
		lo, hi := max(hunk.oldStart, b[0]), min(hunk.oldEnd, b[1])
		if lo >= hi || slices.Contains(fullyDeleted, i) {
			continue
		}
		for _, line := range oldLines[lo:hi] {
			if strings.TrimSpace(string(line)) != "" {
				return nil
			}
		}
		fullyDeleted = append(fullyDeleted, i)
	}
	sort.Ints(fullyDeleted)
	return fullyDeleted
}

type plannedFragment struct {
	id, path string
	raw      []byte
}

func planInsertedFragments(codex, selected string, parts []string, additions map[int][]lineHunk, newLines [][]byte, catalog *manifestCatalog) (map[int][]plannedFragment, error) {
	created := make(map[int][]plannedFragment)
	counts := insertedFragmentCounts(parts)
	occupied, err := occupiedFragmentIDs(codex, catalog, false)
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		occupied[part] = true
	}
	for _, position := range slices.Sorted(maps.Keys(additions)) {
		hunks := additions[position]
		sort.Slice(hunks, func(i, j int) bool { return hunks[i].newStart < hunks[j].newStart })
		for _, hunk := range hunks {
			body := bytes.Join(newLines[hunk.newStart:hunk.newEnd], nil)
			units := attachLeadingBlankUnits(split(body))
			for _, unit := range units {
				label := slug(unit)
				if label == "" {
					label = "fragment"
				}
				if err := validateOccupiedInsertCandidates(codex, selected, label, counts[label], occupied); err != nil {
					return nil, err
				}
				id := nextInsertedFragmentID(selected, label, counts, occupied)
				path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
				raw := append([]byte("---\nid: "+id+"\nцель: \nоснование: \nснять_когда: \n---\n"), unit...)
				created[position] = append(created[position], plannedFragment{id: id, path: path, raw: raw})
			}
		}
	}
	return created, nil
}

func insertedFragmentCounts(parts []string) map[string]int {
	counts := make(map[string]int)
	for _, part := range parts {
		base := filepath.Base(part)
		dash := strings.LastIndexByte(base, '-')
		if dash < 0 {
			continue
		}
		n, valid := parseFragmentNumber(base[dash+1:])
		if !valid {
			continue
		}
		label := base[:dash]
		if n > counts[label] {
			counts[label] = n
		}
	}
	return counts
}

func parseFragmentNumber(text string) (int, bool) {
	maxInt := int(^uint(0) >> 1)
	n := 0
	for i := 0; i < len(text); i++ {
		digit := int(text[i] - '0')
		if digit < 0 || digit > 9 || n > (maxInt-digit)/10 {
			return 0, false
		}
		n = n*10 + digit
	}
	return n, len(text) > 0
}

func occupiedFragmentIDs(codex string, catalog *manifestCatalog, followDirLinks bool) (map[string]bool, error) {
	occupied := make(map[string]bool)
	if catalog != nil {
		for _, path := range catalog.paths {
			m, err := catalog.read(path)
			if err != nil {
				return nil, err
			}
			for _, part := range m.parts {
				occupied[part] = true
			}
		}
	}
	fragRoot := resolvePath(filepath.Join(codex, "frag"))
	var linkedDirs []fs.FileInfo
	var visit fs.WalkDirFunc
	visit = func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if followDirLinks && entry.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(path)
			switch {
			case errors.Is(err, fs.ErrPermission):
				// Like a closed directory inside frag, it may hide an owner.
				return fmt.Errorf("cannot read fragment %s to check owners: %w", strings.TrimSuffix(entry.Name(), ".md"), err)
			case err == nil && info.IsDir():
				// Visit each target once, even when a link points to an ancestor.
				if slices.ContainsFunc(linkedDirs, func(prev fs.FileInfo) bool { return os.SameFile(prev, info) }) {
					return nil
				}
				linkedDirs = append(linkedDirs, info)
				return filepath.WalkDir(followRoot(path), visit)
			case err != nil:
				// A link without a target leads to no fragments.
				return nil
			}
		}
		if entry.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(fragRoot, path)
		if err != nil {
			return err
		}
		occupied[strings.TrimSuffix(filepath.ToSlash(rel), ".md")] = true
		return nil
	}
	err := filepath.WalkDir(fragRoot, visit)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("%s: list fragments: %w", fragRoot, err)
	}
	return occupied, nil
}

// Existing candidates are skipped, but their headers must be valid before planning a write.
func validateOccupiedInsertCandidates(codex, selected, label string, count int, occupied map[string]bool) error {
	for n := count + 1; ; n++ {
		id := fmt.Sprintf("%s/%s-%d", manifestKey(selected), label, n)
		if !occupied[id] {
			return nil
		}
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if specialFile(path) {
			continue
		}
		raw, err := readCodexFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: read fragment: %w", path, err)
		}
		if _, err := fragmentBody(raw); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
}

func nextInsertedFragmentID(selected, label string, counts map[string]int, occupied map[string]bool) string {
	return nextFragmentID(manifestKey(selected), label, counts, occupied)
}

func nextFragmentID(topic, label string, counts map[string]int, occupied map[string]bool) string {
	for counts[label]++; ; counts[label]++ {
		id := fmt.Sprintf("%s/%s-%d", topic, label, counts[label])
		if !occupied[id] {
			occupied[id] = true
			return id
		}
	}
}

// attachLeadingBlankUnits joins leading blank separator units to the first unit with text, so the
// separator does not become a fragment of its own.
func attachLeadingBlankUnits(units [][]byte) [][]byte {
	leading := 0
	for leading < len(units) && len(bytes.TrimSpace(units[leading])) == 0 {
		leading++
	}
	if leading == 0 || leading == len(units) {
		return units
	}
	prefix := bytes.Join(units[:leading], nil)
	units[leading] = append(prefix, units[leading]...)
	return units[leading:]
}

func absorbLines(data []byte) [][]byte {
	if len(data) == 0 {
		return nil
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if len(lines[len(lines)-1]) == 0 {
		return lines[:len(lines)-1]
	}
	return lines
}

func absorbHunks(oldLines, newLines [][]byte, bounds [][2]int) []lineHunk {
	from, to, newFrom, newTo := changedLineRanges(oldLines, newLines)
	owner := fragmentForEdit(bounds, from, to, newTo-newFrom > to-from)
	if owner >= 0 {
		return []lineHunk{{oldStart: from, oldEnd: to, newStart: newFrom, newEnd: newTo}}
	}
	return changedLineHunks(oldLines, newLines)
}

func changedLineRanges(oldLines, newLines [][]byte) (int, int, int, int) {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && bytes.Equal(oldLines[prefix], newLines[prefix]) {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && bytes.Equal(oldLines[len(oldLines)-1-suffix], newLines[len(newLines)-1-suffix]) {
		suffix++
	}
	return prefix, len(oldLines) - suffix, prefix, len(newLines) - suffix
}

func validateAndCollapseRepeatedPartEdits(codex string, parts []string, owners []int, edits []preparedFragmentEdit, bounds [][2]int, deltas []int, additions map[int][]lineHunk, headerPresent bool, headerAfterLine int) ([]preparedFragmentEdit, error) {
	partCounts := make(map[string]int, len(parts))
	for _, part := range parts {
		partCounts[part]++
	}
	// owners index occurrences in parts: a repeated part is absorbed only when every occurrence is edited
	editedOccurrences := make(map[int]bool, len(owners))
	ownerCounts := make(map[string]int, len(owners))
	for _, owner := range owners {
		if !editedOccurrences[owner] {
			editedOccurrences[owner] = true
			ownerCounts[parts[owner]]++
		}
	}
	editByPart := make(map[string]preparedFragmentEdit, len(edits))
	for _, edit := range edits {
		if partCounts[edit.part] < 2 {
			continue
		}
		if previous, ok := editByPart[edit.part]; ok && !bytes.Equal(previous.updated, edit.updated) {
			path := filepath.Join(codex, "frag", filepath.FromSlash(edit.part)+".md")
			return nil, repeatedEditRefusal(path, previous.startLine, previous.replacement, edit.startLine, edit.replacement, edit.startLine, headerPresent, headerAfterLine)
		}
		editByPart[edit.part] = edit
	}
	result := make([]preparedFragmentEdit, 0, len(edits))
	seen := make(map[string]bool, len(editByPart))
	for _, edit := range edits {
		if partCounts[edit.part] < 2 {
			result = append(result, edit)
			continue
		}
		if ownerCounts[edit.part] != partCounts[edit.part] {
			path := filepath.Join(codex, "frag", filepath.FromSlash(edit.part)+".md")
			other := -1
			for i, part := range parts {
				if part == edit.part && !editedOccurrences[i] {
					other = i
					break
				}
			}
			return nil, repeatedUneditedCopyRefusal(path, edit, other, bounds, deltas, additions, edit.startLine, headerPresent, headerAfterLine)
		}
		if !seen[edit.part] {
			result = append(result, edit)
			seen[edit.part] = true
		}
	}
	return result, nil
}

func repeatedUneditedCopyRefusal(path string, edit preparedFragmentEdit, occurrence int, bounds [][2]int, deltas []int, additions map[int][]lineHunk, quoteLine int, headerPresent bool, headerAfterLine int) error {
	start := editedPartStartLine(occurrence, bounds, deltas, additions)
	raw, err := readCodexFile(edit.path)
	if err != nil {
		return fmt.Errorf("%s: %w", edit.path, err)
	}
	body, err := fragmentBody(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", edit.path, err)
	}
	return repeatedEditRefusal(path, edit.startLine, edit.replacement, start+1, body, quoteLine, headerPresent, headerAfterLine)
}

func editedPartStartLine(occurrence int, bounds [][2]int, deltas []int, additions map[int][]lineHunk) int {
	shift := 0
	for i := range occurrence {
		shift += deltas[i]
	}
	for position, hunks := range additions {
		if position > bounds[occurrence][0] {
			continue
		}
		for _, hunk := range hunks {
			shift += hunk.newEnd - hunk.newStart
		}
	}
	return bounds[occurrence][0] + shift
}

func repeatedEditRefusal(path string, lineA int, textA []byte, lineB int, textB []byte, quoteLine int, headerPresent bool, headerAfterLine int) error {
	lineA = fileCopyLine(lineA, headerPresent, headerAfterLine)
	lineB = fileCopyLine(lineB, headerPresent, headerAfterLine)
	quoteLine = fileCopyLine(quoteLine, headerPresent, headerAfterLine)
	if lineB < lineA {
		lineA, lineB = lineB, lineA
		textA, textB = textB, textA
	}
	a, b := absorbLines(textA), absorbLines(textB)
	difference := "end of copy"
	if trailingBlankLines(textA) != trailingBlankLines(textB) {
		difference = "blank line"
	}
	for i, j := 0, 0; i < len(a) || j < len(b); {
		left, right := "", ""
		if i < len(a) {
			left = absorbLineText(a[i])
		}
		if j < len(b) {
			right = absorbLineText(b[j])
		}
		if i < len(a) && j < len(b) && left == right {
			i++
			j++
			continue
		}
		difference = firstCopyDifference(a, b, i, j, left, right, lineA, lineB, quoteLine)
		break
	}
	return fmt.Errorf("%s: fragment occurs more than once in manifest; cannot absorb distinct edits — the copies at line %d and line %d differ at %s; make every copy the same, or edit the fragment and run lex build", path, lineA, lineB, difference)
}

func fileCopyLine(bodyLine int, headerPresent bool, headerAfterLine int) int {
	if headerPresent && bodyLine-1 >= headerAfterLine {
		return bodyLine + 1
	}
	return bodyLine
}

func firstCopyDifference(a, b [][]byte, i, j int, left, right string, lineA, lineB, quoteLine int) string {
	if i >= len(a) || j >= len(b) {
		remaining := a[i:]
		if i >= len(a) {
			remaining = b[j:]
		}
		return firstRemainingDifference(remaining)
	}
	if left == "" || right == "" {
		if left == "" && i+1 < len(a) && absorbLineText(a[i+1]) == right || right == "" && j+1 < len(b) && absorbLineText(b[j+1]) == left {
			return "blank line"
		}
		return quoteDifference(left, right, lineA, lineB, quoteLine)
	}
	return quoteDifference(left, right, lineA, lineB, quoteLine)
}

func quoteDifference(left, right string, lineA, lineB, quoteLine int) string {
	if lineA == quoteLine && left != "" {
		return fmt.Sprintf("%q", left)
	}
	if lineB == quoteLine && right != "" {
		return fmt.Sprintf("%q", right)
	}
	if left != "" {
		return fmt.Sprintf("%q", left)
	}
	if right != "" {
		return fmt.Sprintf("%q", right)
	}
	return "blank line"
}

func firstRemainingDifference(lines [][]byte) string {
	for _, line := range lines {
		text := absorbLineText(line)
		if text != "" {
			return fmt.Sprintf("%q", text)
		}
	}
	return "blank line"
}

func absorbLineText(line []byte) string {
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	return string(line)
}

func trailingBlankLines(data []byte) int {
	count := 0
	for _, line := range absorbLines(data) {
		if absorbLineText(line) == "" {
			count++
		} else {
			count = 0
		}
	}
	return count
}

func validateSharedEdits(parts []string, owners []int, shared bool, catalog *manifestCatalog) error {
	affected, err := firstSharedEdit(parts, owners, catalog)
	if err != nil {
		return err
	}
	if len(affected) > 0 && !shared {
		return fmt.Errorf("shared fragment affects: %s; pass --shared", strings.Join(affected, ", "))
	}
	return nil
}

// firstSharedEdit returns the manifests using the first edited part that more than one manifest builds, or nil.
func firstSharedEdit(parts []string, owners []int, catalog *manifestCatalog) ([]string, error) {
	return firstSharedOutputs(parts, owners, "", catalog)
}

func prepareFragmentEdits(codex string, parts []string, bounds [][2]int, owners, deltas []int, newLines [][]byte, additions map[int][]lineHunk, printedPurpose bool) ([]preparedFragmentEdit, error) {
	edits := make([]preparedFragmentEdit, 0)
	for i, part := range parts {
		if !slices.Contains(owners, i) {
			continue
		}
		lo := editedPartStartLine(i, bounds, deltas, additions)
		hi := lo + (bounds[i][1] - bounds[i][0]) + deltas[i]
		path := filepath.Join(codex, "frag", filepath.FromSlash(part)+".md")
		if lo < 0 || hi < lo || hi > len(newLines) {
			return nil, fmt.Errorf("%s: %w", path, errInvalidEditedFragmentLineBounds)
		}
		raw, err := readCodexFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		replacement := bytes.Join(newLines[lo:hi], nil)
		if printedPurpose {
			replacement = stripPurposeLines(replacement)
		}
		updated := absorbReplaceFragmentBody(raw, body, replacement)
		edits = append(edits, preparedFragmentEdit{part: part, path: path, updated: updated, hash: sha(updated), startLine: lo + 1, replacement: replacement})
	}
	return edits, nil
}

func stripPurposeLines(data []byte) []byte {
	var result []byte
	for _, line := range absorbLines(data) {
		if !bytes.HasPrefix(line, []byte(purposeMarker)) {
			result = append(result, line...)
		}
	}
	return result
}

// changedLineHunks groups edits separated by at least one unchanged line.
func changedLineHunks(oldLines, newLines [][]byte) []lineHunk {
	matches := myersLineMatches(oldLines, newLines)
	hunks := make([]lineHunk, 0)
	oldPos, newPos := 0, 0
	for _, match := range matches {
		if oldPos != match[0] || newPos != match[1] {
			hunks = append(hunks, lineHunk{oldStart: oldPos, oldEnd: match[0], newStart: newPos, newEnd: match[1]})
		}
		oldPos, newPos = match[0]+1, match[1]+1
	}
	if oldPos != len(oldLines) || newPos != len(newLines) {
		hunks = append(hunks, lineHunk{oldStart: oldPos, oldEnd: len(oldLines), newStart: newPos, newEnd: len(newLines)})
	}
	return hunks
}

func myersLineMatches(oldLines, newLines [][]byte) [][2]int {
	n, m := len(oldLines), len(newLines)
	max := n + m
	offset := max + 1
	v := make([]int, 2*max+3)
	trace := make([][]int, 0, max+1)
	distance := 0
	for d := 0; d <= max; d++ {
		trace = append(trace, append([]int(nil), v...))
		if myersDistanceStep(v, offset, d, oldLines, newLines) {
			distance = d
			break
		}
	}
	matches := backtrackMyers(trace, distance, offset, n, m)
	slices.Reverse(matches)
	return matches
}

func myersDistanceStep(v []int, offset, d int, oldLines, newLines [][]byte) bool {
	n, m := len(oldLines), len(newLines)
	for k := -d; k <= d; k += 2 {
		idx := offset + k
		x := 0
		if k == -d || (k != d && v[idx-1] < v[idx+1]) {
			x = v[idx+1]
		} else {
			x = v[idx-1] + 1
		}
		y := x - k
		for x < n && y < m && bytes.Equal(oldLines[x], newLines[y]) {
			x++
			y++
		}
		v[idx] = x
		if x >= n && y >= m {
			return true
		}
	}
	return false
}

func backtrackMyers(trace [][]int, distance, offset, n, m int) [][2]int {
	matches := make([][2]int, 0)
	x, y := n, m
	for d := distance; d >= 0; d-- {
		v := trace[d]
		k := x - y
		idx := offset + k
		prevK := 0
		if k == -d || (k != d && v[idx-1] < v[idx+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[offset+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			matches = append(matches, [2]int{x, y})
		}
		x, y = prevX, prevY
	}
	return matches
}

func fragmentForEdit(bounds [][2]int, from, to int, inserts bool) int {
	owner := fragmentOwnerForLines(bounds, from, to)
	if owner < 0 && inserts && from == to {
		for i, b := range bounds {
			if from > b[0] && from < b[1] {
				return i
			}
			if from == 0 && i == 0 {
				return i
			}
			if from == b[1] && i == len(bounds)-1 {
				return i
			}
		}
	}
	return owner
}
func fragmentOwnerForLines(bounds [][2]int, from, to int) int {
	owner := -1
	for line := from; line < to; line++ {
		for i, b := range bounds {
			if line >= b[0] && line < b[1] {
				if owner >= 0 && owner != i {
					return -1
				}
				owner = i
			}
		}
	}
	return owner
}
func fragmentLineBounds(codex string, parts []string) ([][2]int, error) {
	bounds := make([][2]int, 0, len(parts))
	start := 0
	for _, id := range parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := readCodexFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		count := bytes.Count(body, []byte("\n"))
		if len(body) > 0 && body[len(body)-1] != '\n' {
			count++
		}
		bounds = append(bounds, [2]int{start, start + count})
		start += count
	}
	return bounds, nil
}

type manifestCatalog struct {
	paths   []string
	items   map[string]manifest
	errs    map[string]error
	parts   map[string][]string
	indexed bool
}

func listManifestCatalog(codex string) (*manifestCatalog, error) {
	paths, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("list manifests: %w", err)
	}
	sort.Strings(paths)
	return newManifestCatalog(paths), nil
}

func newManifestCatalog(paths []string) *manifestCatalog {
	return &manifestCatalog{paths: paths, items: make(map[string]manifest, len(paths)), errs: make(map[string]error), parts: make(map[string][]string)}
}

func (catalog *manifestCatalog) read(path string) (manifest, error) {
	if m, ok := catalog.items[path]; ok {
		return m, catalog.errs[path]
	}
	m, err := readManifest(path)
	if err != nil {
		catalog.items[path] = m
		catalog.errs[path] = err
		return m, err
	}
	catalog.items[path] = m
	return m, nil
}

func (catalog *manifestCatalog) update(path string, m manifest) {
	catalog.items[path] = m
	delete(catalog.errs, path)
	catalog.parts = make(map[string][]string)
	catalog.indexed = false
}

func (catalog *manifestCatalog) findOutputManifest(target string) (string, manifest, error) {
	for _, path := range catalog.paths {
		m, err := catalog.read(path)
		if err != nil {
			return "", manifest{}, err
		}
		if m.out == target {
			return path, m, nil
		}
	}
	return "", manifest{}, fmt.Errorf("%s: no manifest output", target)
}

// buildIndex indexes only manifests already in items; manifestsUsing reads
// every path first, so the index it builds covers the whole catalog.
func (catalog *manifestCatalog) buildIndex() {
	if !catalog.indexed {
		for _, path := range catalog.paths {
			m, ok := catalog.items[path]
			if !ok {
				continue
			}
			seen := make(map[string]bool, len(m.parts))
			for _, id := range m.parts {
				if seen[id] {
					continue
				}
				seen[id] = true
				catalog.parts[id] = append(catalog.parts[id], m.out)
			}
		}
		catalog.indexed = true
	}
}

func (catalog *manifestCatalog) manifestsUsing(part string) ([]string, error) {
	for _, path := range catalog.paths {
		if _, err := catalog.read(path); err != nil {
			return nil, err
		}
	}
	catalog.buildIndex()
	return catalog.parts[part], nil
}

// forceRefusal says why absorb refuses a file whose fragments changed since the build, with the commands that keep either side.
func forceRefusal(codex, target, selected string, built, actual []byte, m manifest, catalog *manifestCatalog) error {
	codexArg, fileArg := ShellQuoteArg(codex), ShellQuoteArg(target)
	sharedFlag, sharedHint, hintErr := codexSharedForceHint(codex, m, built, actual, catalog)
	if hintErr != nil {
		return hintErr
	}
	fileChanged := statusFileChanged(actual, selected, m)
	if fileChanged {
		conflict := "file and fragments both changed since the last build"
		if m.builtHash == "" {
			conflict = "the file differs from its recorded source and the fragments differ from the manifest"
		}
		return fmt.Errorf("%s: %s; run `lex absorb --force%s --codex %s %s` to keep the file and lose fragment text edits not in it, or `lex build --force --codex %s %s` to keep the fragments and lose file edits%s", target, conflict, sharedFlag, codexArg, fileArg, codexArg, fileArg, sharedHint)
	}
	conflict := "fragments changed since the last build"
	if m.builtHash == "" {
		conflict = "the fragments differ from the manifest"
	}
	return fmt.Errorf("%s: %s; run `lex build --codex %s %s` to carry fragment edits into the file, or `lex absorb --force%s --codex %s %s` to discard them%s", target, conflict, codexArg, fileArg, sharedFlag, codexArg, fileArg, sharedHint)
}

func sharedHintPlanRefusal(err error) bool {
	return absorbBoundaryConflict(err) || errors.Is(err, errInvalidEditedFragmentLineBounds)
}

type purposeAdviceRefusal struct{ err error }

func (e *purposeAdviceRefusal) Error() string { return e.err.Error() }
func (e *purposeAdviceRefusal) Unwrap() error { return e.err }

func isPurposeAdviceRefusal(err error) bool {
	var refusal *purposeAdviceRefusal
	return errors.As(err, &refusal)
}

func codexSharedForceHint(codex string, m manifest, built, actual []byte, catalog *manifestCatalog) (string, string, error) {
	flag, hint, err := codexSharedForceHintDetailed(codex, m, built, actual, catalog)
	if sharedHintPlanRefusal(err) {
		return "", "", nil
	}
	return flag, hint, err
}

func codexSharedForceHintDetailed(codex string, m manifest, built, actual []byte, catalog *manifestCatalog) (string, string, error) {
	flag, hint, _, err := planSharedForceHint(codex, m, built, actual, catalog)
	return flag, hint, err
}

// adviseRefusedRefresh names absorb for a reorder that refresh refuses, or the
// refusal itself when absorb would not keep the bases either.
func (entry *StatusEntry) adviseRefusedRefresh(codex, target string, m manifest, built, actual []byte, fragmentsChanged bool, catalog *manifestCatalog, refusal error) {
	if errors.Is(refusal, errRefreshPermutation) && !fragmentsChanged {
		if flag, hint, err := planReorderAbsorb(codex, m, built, actual, catalog); err == nil {
			entry.Command = "lex absorb" + flag + " --codex " + target
			entry.SharedHint = hint
			return
		}
	}
	entry.Refusal = pathDetail(m.out, refusal.Error())
}

// planReorderAbsorb returns the flags absorb needs to keep a reorder, or its refusal.
func planReorderAbsorb(codex string, m manifest, built, actual []byte, catalog *manifestCatalog) (flag, hint string, err error) {
	manifestPath, _, err := catalog.findOutputManifest(m.out)
	if err != nil {
		return "", "", err
	}
	// Absorb writes fragments before the manifest, so a read-only file would stop it halfway.
	paths := []string{manifestPath}
	for _, id := range m.parts {
		paths = append(paths, filepath.Join(codex, "frag", filepath.FromSlash(id)+".md"))
	}
	for _, path := range paths {
		if err := checkCodexFileWritable(path); err != nil {
			return "", "", err
		}
	}
	flag, hint, plan, err := planSharedForceHint(codex, m, built, actual, catalog)
	if err != nil || plan == nil { // a nil plan moves whole fragments with their headers
		return flag, hint, err
	}
	if _, err := plan.checkHeaderLoss(codex, m.parts, false); err != nil {
		return "", "", err
	}
	return flag, hint, plan.checkReorder(codex, m, catalog)
}

// planSharedForceHint returns a nil plan when absorb only moves whole private fragments.
func planSharedForceHint(codex string, m manifest, built, actual []byte, catalog *manifestCatalog) (string, string, *absorbPlan, error) {
	selected, parts := m.out, m.parts
	manifestPath, manifest, err := catalog.findOutputManifest(selected)
	if err != nil {
		return "", "", nil, err
	}
	if manifest.header {
		built = withoutGeneratedHeader(built, manifestPath)
		actual = withoutGeneratedHeader(actual, manifestPath)
	}
	layout, err := readPlainPartLayout(codex, manifest)
	if err != nil {
		return "", "", nil, err
	}
	var purpose *purposeLayout
	if enabled, err := diskPurposeSetting(codex); err != nil {
		return "", "", nil, err
	} else if enabled {
		layout, err = readPurposeLayout(codex, manifest)
		if err != nil {
			return "", "", nil, err
		}
		purpose = &layout
		built = layout.rendered
	}
	if turnedWhollyCRLF(built, actual) {
		if uniformLineEnding(absorbLines(built)) == lineEndingMixed {
			return "", "", nil, &purposeAdviceRefusal{err: wholeFileCRLFRefusal(selected, codex, "lex absorb", built)}
		}
		actual = bytes.ReplaceAll(actual, []byte("\r\n"), []byte("\n"))
	}
	_, moveOwners, _, isMove, err := planPurePartMove(codex, manifest, layout, actual)
	if err != nil {
		return "", "", nil, err
	}
	if isMove {
		affected, err := firstSharedOtherOutputs(parts, moveOwners, selected, catalog)
		if err != nil {
			return "", "", nil, err
		}
		if len(affected) == 0 {
			return "", "", nil, nil
		}
	}
	bounds, owners, edits, additions, err := planEditedFragment(codex, selected, manifest, built, actual, actual, AbsorbOptions{Shared: true}, purpose, catalog)
	if err != nil {
		return "", "", nil, err
	}
	plan, err := planAbsorbManifest(codex, manifestPath, manifest, bounds, edits, additions, absorbLines(actual), actual, catalog)
	if err != nil {
		return "", "", nil, err
	}
	others, err := firstSharedOtherOutputs(parts, owners, selected, catalog)
	if err != nil {
		return "", "", nil, err
	}
	if len(others) == 0 {
		return "", "", &plan, nil
	}
	if purpose != nil {
		if _, err := purpose.strip(actual, selected); err != nil {
			return "", "", nil, &purposeAdviceRefusal{err: err}
		}
	}
	if err := plan.checkReorder(codex, manifest, catalog); err != nil {
		return "", "", nil, &purposeAdviceRefusal{err: err}
	}
	return " --shared", "; --shared lets this file replace the fragments shared with " + strings.Join(others, ", ") + ": their edits there that are not in this file are lost", &plan, nil
}

func sharedOutputEdits(codex string, m manifest, actual []byte, sharedParts map[string]bool) (bool, bool, error) {
	var layout purposeLayout
	enabled, err := diskPurposeSetting(codex)
	if err != nil {
		return false, false, err
	}
	if enabled {
		layout, err = readPurposeLayout(codex, m)
	} else {
		layout, err = readPlainPartLayout(codex, m)
	}
	if err != nil {
		return false, false, err
	}
	if m.header {
		actual = withoutGeneratedHeader(actual, m.out)
	}
	oldLines, newLines := absorbLines(layout.rendered), absorbLines(actual)
	hunks := changedLineHunks(oldLines, newLines)
	if enabled {
		hunks = splitPurposeHunks(layout.spans, layout.owners, oldLines, newLines, hunks)
	}
	bounds := make([][2]int, len(layout.spans))
	for i, span := range layout.spans {
		bounds[i] = [2]int{span.start, span.end}
	}
	owners, _, _, err := assignAbsorbHunks(codex, bounds, m.parts, oldLines, newLines, hunks, "", manifestKey(m.out), m.out, actual)
	if err != nil {
		return false, false, err
	}
	sharedChanged, ownChanged := false, false
	for _, owner := range owners {
		if sharedParts[m.parts[owner]] {
			sharedChanged = true
		} else {
			ownChanged = true
		}
	}
	return sharedChanged, ownChanged, nil
}

func warnSharedOutputsToRebuild(codex, selected string, edits []preparedFragmentEdit, catalog *manifestCatalog) {
	seen := make(map[string]bool)
	editedParts := make(map[string]bool, len(edits))
	for _, edit := range edits {
		editedParts[edit.part] = true
	}
	for _, edit := range edits {
		outputs, err := catalog.manifestsUsing(edit.part)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s: cannot list outputs using shared fragment %s: %v\n", selected, edit.part, err)
			return
		}
		for _, output := range outputs {
			if output == selected || seen[output] {
				continue
			}
			seen[output] = true
			_, m, err := catalog.findOutputManifest(output)
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: %s: cannot read manifest for shared output: %v\n", output, err)
				continue
			}
			sharedParts := make(map[string]bool)
			for _, part := range m.parts {
				if editedParts[part] {
					sharedParts[part] = true
				}
			}
			actual, err := os.ReadFile(output)
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: %s: cannot read shared output: %v\n", output, err)
				continue
			}
			sharedChanged, ownChanged, err := sharedOutputEdits(codex, m, actual, sharedParts)
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: %s: cannot compare shared output: %v\n", output, err)
				continue
			}
			if !sharedChanged {
				continue
			}
			if ownChanged {
				fmt.Fprintf(os.Stderr, "warning: %s: its shared part no longer matches the fragments this absorb wrote, and it has own edits; `lex build --force --codex %s %s` will erase its own edits. To keep them, copy the new shared text into the file and run `lex absorb`.\n", output, ShellQuoteArg(codex), ShellQuoteArg(output))
				continue
			}
			fmt.Fprintf(os.Stderr, "warning: %s: its shared part no longer matches the fragments this absorb wrote; `lex build --codex %s %s` replaces that part with the absorbed text\n", output, ShellQuoteArg(codex), ShellQuoteArg(output))
		}
	}
}

func manifestKey(path string) string { return strings.TrimSuffix(filepath.Base(path), ".yaml") }

func headerWithoutDraft(header []byte) []byte {
	var result []byte
	for line := range bytes.SplitAfterSeq(header, []byte("\n")) {
		if bytes.Equal(bytes.TrimSpace(line), []byte("draft: true")) {
			continue
		}
		result = append(result, line...)
	}
	return result
}

func moveFragmentBody(file, old, repl []byte) []byte {
	if bytes.Equal(old, repl) {
		return file
	}
	return replaceFragmentBody(file, old, repl)
}

func replaceFragmentBody(file, old, repl []byte) []byte {
	header := bytes.TrimSuffix(file, old)
	if frontMatter := rawFragmentHeader(header); len(frontMatter) != 0 {
		header = append(headerWithoutDraft(frontMatter), header[len(frontMatter):]...)
	}
	return append(header, repl...)
}

var absorbReplaceFragmentBody = replaceFragmentBody

func fragmentIsDraft(fragment []byte) bool {
	header := rawFragmentHeader(fragment)
	if len(header) == 0 {
		return false
	}
	for line := range bytes.SplitSeq(header, []byte("\n")) {
		if bytes.Equal(bytes.TrimSpace(line), []byte("draft: true")) {
			return true
		}
	}
	return false
}

type absorbDraftError struct {
	output, reason, path string
	advice               string
	draftDirMissing      bool
}

func (e *absorbDraftError) Error() string {
	message := fmt.Sprintf("%s: %s", e.output, e.reason)
	if e.advice != "" {
		message += e.advice
	}
	if e.draftDirMissing {
		return message + "; draft directory must be provided"
	}
	return message + "; draft saved to " + e.path
}

func writeAbsorbDraft(codex, dir, key, output string, data []byte, reason string) error {
	if dir == "" {
		return &absorbDraftError{output: output, reason: reason, draftDirMissing: true}
	}
	if err := os.MkdirAll(filepath.Join(dir, "drafts"), directoryMode); err != nil {
		return fmt.Errorf("create draft directory: %w", err)
	}
	name := manifestKey(key) + "-" + time.Now().UTC().Format("20060102T150405.000000000Z") + ".md"
	p := filepath.Join(dir, "drafts", name)
	if err := writeCodexFile(codex, p, data); err != nil {
		return fmt.Errorf("%s: write draft: %w", p, err)
	}
	return &absorbDraftError{output: output, reason: reason, path: p}
}

type CheckOptions struct {
	Staged       bool
	OutputsUnder string
	Tree         string
	RefsOnly     bool
	Decisions    string
	stagedPaths  *stagedPaths
}

func CheckWithWarnings(codex string, options CheckOptions) ([]string, error) {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return nil, err
	}
	if options.Tree != "" && options.OutputsUnder == "" {
		return nil, errors.New("--tree requires --outputs-under")
	}
	if options.Staged && options.OutputsUnder != "" {
		return nil, errors.New("--staged cannot be combined with --outputs-under")
	}
	if options.Staged {
		options.stagedPaths, err = readStagedPaths()
		if err != nil {
			return nil, err
		}
	}
	var warnings []string
	var checkErr error
	if !options.RefsOnly {
		journal, journalErr := (&corpusReader{}).decisionPathForCheck(codex, options.Decisions, options.stagedPaths)
		switch {
		case options.Staged:
			warnings, checkErr = checkStaged(codex, journal, options.stagedPaths)
		case options.OutputsUnder != "":
			// An empty scope must stay silent about tools.json; checkTextRefs names a broken one when the scope has outputs.
			journalErr = nil
			warnings, checkErr = checkDiskUnder(codex, options.OutputsUnder, options.Tree, journal)
		default:
			warnings, checkErr = checkDisk(codex, journal)
		}
		// A broken tools.json is named after the other problems: they were checked with the journal from --decisions or the default path.
		checkErr = errors.Join(checkErr, journalErr)
		if checkErr != nil {
			return warnings, checkErr
		}
	}
	refWarnings, refErr := checkTextRefs(codex, options)
	warnings = append(warnings, refWarnings...)
	if !options.RefsOnly && !options.Staged && options.OutputsUnder == "" {
		builds, roleErr := RoleBuilds(codex)
		if roleErr != nil {
			return warnings, errors.Join(refErr, roleErr)
		}
		if _, statErr := os.Stat(filepath.Join(codex, "roles.tsv")); statErr == nil {
			warnings = append(warnings, roleBudgetEnabledNote)
		} else if !os.IsNotExist(statErr) {
			return warnings, errors.Join(refErr, statErr)
		}
		for _, build := range builds {
			if build.Rules > build.Limit {
				warnings = append(warnings, RoleBudgetWarning(build))
			}
		}
	}
	return warnings, errors.Join(checkErr, refErr)
}

func resolveOptionalTree(tree string) (string, error) {
	if tree == "" {
		return "", nil
	}
	return resolveTree(tree)
}

func resolveTree(tree string) (string, error) {
	abs, err := filepath.Abs(tree)
	if err != nil {
		return "", fmt.Errorf("%s: resolve tree path: %w", tree, err)
	}
	tree = resolvePath(abs)
	info, err := os.Stat(tree)
	if err != nil {
		return "", fmt.Errorf("%s: %w", tree, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s: tree path is not a directory", tree)
	}
	return tree, nil
}

func relativeOutput(underText, under, out string) (string, error) {
	rel, err := filepath.Rel(underText, out)
	if err != nil {
		return "", fmt.Errorf("compute output path relative to %s: %w", underText, err)
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, nil
	}
	rel, err = filepath.Rel(under, out)
	if err != nil {
		return "", fmt.Errorf("compare output path %s with %s: %w", out, under, err)
	}
	return rel, nil
}

func outputInTree(tree, rel, out string) string {
	if tree == "" {
		return out
	}
	return filepath.Join(tree, rel)
}

func readCheckOutput(tree, path string) ([]byte, error) {
	if tree == "" {
		if err := rejectSymlinkParents(path); err != nil {
			return nil, err
		}
		return os.ReadFile(path)
	}
	return readTreeOutput(path)
}

func readTreeOutput(path string) ([]byte, error) {
	if err := rejectSymlinkParents(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect tree output %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: refusing to read through symlink", path)
	}
	return os.ReadFile(path)
}

func rejectSymlinkParents(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("%s: resolve output path: %w", path, err)
	}
	current := filepath.VolumeName(abs) + string(filepath.Separator)
	parts := strings.Split(strings.TrimPrefix(abs, current), string(filepath.Separator))
	for _, part := range parts[:max(0, len(parts)-1)] {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("%s: inspect output path: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: refusing to read through symlink", current)
		}
	}
	return nil
}

type selectedManifestUnder struct {
	path   string
	m      manifest
	rel    string
	output bool
	links  []outputLink
}

func checkDiskUnder(codex, under, tree, decisionPath string) ([]string, error) {
	abs, err := filepath.Abs(under)
	if err != nil {
		return nil, fmt.Errorf("%s: resolve output path: %w", under, err)
	}
	underText := filepath.Clean(abs)
	under = resolvePath(abs)
	tree, err = resolveOptionalTree(tree)
	if err != nil {
		return nil, err
	}
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return nil, err
	}
	selected, warnings, problems, err := selectManifestsUnder(catalog, underText, under, tree)
	if err != nil {
		return nil, err
	}
	for _, entry := range selected {
		problems = append(problems, diskLinkProblems(entry.links, tree != "")...)
	}
	codexInMain, err := codexInMainTree(codex, under, tree)
	if err != nil {
		return nil, err
	}
	return checkSelectedOutputs(codex, tree, codexInMain, selected, warnings, problems, catalog, decisionPath)
}

// codexInMainTree reports a codex under the checked main tree and outside the --tree copy: lex absorb then changes the main tree's fragments.
func codexInMainTree(codex, under, tree string) (bool, error) {
	if tree == "" {
		return false, nil
	}
	abs, err := filepath.Abs(codex)
	if err != nil {
		return false, fmt.Errorf("%s: resolve codex path: %w", codex, err)
	}
	path := resolvePath(abs)
	inMain, err := pathUnder(path, under)
	if err != nil || !inMain {
		return false, err
	}
	inTree, err := pathUnder(path, tree)
	return !inTree, err
}

func selectManifestsUnder(catalog *manifestCatalog, underText, under, tree string) ([]*selectedManifestUnder, []string, []string, error) {
	selected := make([]*selectedManifestUnder, 0, len(catalog.paths))
	var warnings, problems []string
	for _, path := range catalog.paths {
		m, manifestErr := catalog.read(path)
		if manifestErr != nil && m.out == "" {
			problems = append(problems, invalidManifestProblem(path, manifestErr))
			continue
		}
		outputInScope, scopedLinks, err := manifestScope(m, under, tree)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		if !outputInScope && len(scopedLinks) == 0 {
			continue
		}
		if manifestErr != nil {
			problems = append(problems, invalidManifestProblem(path, manifestErr))
			continue
		}
		entry := &selectedManifestUnder{path: path, m: m, output: outputInScope}
		if outputInScope {
			out, err := filepath.Abs(m.out)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("%s: resolve output path: %w", path, err)
			}
			scopeOut := resolvePath(out)
			if tree != "" {
				scopeOut = out
			}
			entry.rel, err = relativeOutput(underText, under, scopeOut)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("%s: %w", path, err)
			}
		}
		for _, link := range scopedLinks {
			if tree == "" {
				entry.links = append(entry.links, link)
				continue
			}
			rel, err := relativeOutput(underText, under, link.path)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("%s: %w", path, err)
			}
			entry.links = append(entry.links, outputLink{path: filepath.Join(tree, rel), target: link.target})
		}
		selected = append(selected, entry)
	}
	return selected, warnings, problems, nil
}

func checkSelectedOutputs(codex, tree string, codexInMain bool, selected []*selectedManifestUnder, warnings, problems []string, catalog *manifestCatalog, decisionPath string) ([]string, error) {
	hasOutput := false
	for _, entry := range selected {
		hasOutput = hasOutput || entry.output
	}
	if !hasOutput {
		return finishCheck(warnings, problems)
	}
	checker, err := loadToolChecker(codex)
	if err != nil {
		return nil, err
	}
	purposeEnabled, err := diskPurposeSetting(codex)
	if err != nil {
		return nil, err
	}
	checker.purpose = purposeEnabled
	referenced := map[string]bool{}
	codeCache := codeTargetCache{}
	for _, entry := range selected {
		if !entry.output {
			continue
		}
		read := func(path string) ([]byte, error) {
			b, err := readCodexFile(path)
			if err == nil {
				checkRaw, _, _ := normalizeFragment(b)
				w, p := checker.checkWithWarnings(path, checkRaw)
				warnings = append(warnings, w...)
				problems = append(problems, p...)
			}
			return b, err
		}
		body, missing, draftWarnings := checkedManifestBody(codex, entry.path, entry.m, referenced, read, purposeEnabled, decisionPath, codeCache)
		warnings = append(warnings, draftWarnings...)
		problems = append(problems, missing...)
		if len(missing) > 0 {
			continue
		}
		if entry.m.header {
			body = generatedHeader(entry.path, body)
		}
		out := outputInTree(tree, entry.rel, entry.m.out)
		data, err := readCheckOutput(tree, out)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		staleWarnings, stale, staleErr := stalePurposeWarnings(codex, entry.path, entry.m, data, body, checker.purpose, readCodexFile)
		switch {
		case errors.Is(staleErr, errPurposeHypothesisUnavailable):
			// An unbuildable hypothetical output cannot explain the actual mismatch.
		case staleErr != nil:
			problems = append(problems, staleErr.Error())
		default:
			warnings = append(warnings, staleWarnings...)
		}
		if !stale && !outputMatchesGenerated(data, body, entry.m.header, entry.path) {
			var copyOf *outputCopy
			if tree != "" && out != entry.m.out {
				copyOf = &outputCopy{}
			}
			problem, fileEdited := builtDiffers(codex, entry.m, entry.path, body, data, catalog, copyOf)
			if tree != "" {
				problem = labelTreeOutputProblem(problem, entry.m.out, out)
				if fileEdited {
					problem = treeOutputAdvice(problem, entry.m.out, out, codexInMain)
				}
			}
			problems = append(problems, problem)
		}
	}
	return finishCheck(warnings, problems)
}

// checkDisk - сверка собранных файлов на диске со всем кодексом.
func checkDisk(codex, decisionPath string) ([]string, error) {
	checker, err := loadToolChecker(codex)
	if err != nil {
		return nil, err
	}
	purposeEnabled, err := diskPurposeSetting(codex)
	if err != nil {
		return nil, err
	}
	checker.purpose = purposeEnabled
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return nil, err
	}
	referenced := map[string]bool{}
	codeCache := codeTargetCache{}
	var warnings, problems []string
	for _, path := range catalog.paths {
		m, err := catalog.read(path)
		if err != nil {
			problems = append(problems, invalidManifestProblem(path, err))
			continue
		}
		problems = append(problems, diskLinkProblems(m.links, false)...)
		body, missing, draftWarnings := checkedManifestBody(codex, path, m, referenced, readCodexFile, purposeEnabled, decisionPath, codeCache)
		warnings = append(warnings, draftWarnings...)
		problems = append(problems, missing...)
		if len(missing) > 0 {
			continue
		}
		if m.header {
			body = generatedHeader(path, body)
		}
		data, err := os.ReadFile(m.out)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		staleWarnings, stale, staleErr := stalePurposeWarnings(codex, path, m, data, body, checker.purpose, readCodexFile)
		switch {
		case errors.Is(staleErr, errPurposeHypothesisUnavailable):
			// An unbuildable hypothetical output cannot explain the actual mismatch.
		case staleErr != nil:
			problems = append(problems, staleErr.Error())
		default:
			warnings = append(warnings, staleWarnings...)
		}
		if !stale && !outputMatchesGenerated(data, body, m.header, path) {
			problem, _ := builtDiffers(codex, m, path, body, data, catalog, nil)
			problems = append(problems, problem)
		}
	}
	missingManifestProblems, missingManifestErr := missingOnDiskManifestProblems(codex, referenced)
	if missingManifestErr != nil {
		return nil, missingManifestErr
	}
	problems = append(problems, missingManifestProblems...)
	orphanWarnings, err := appendOrphanProblem(codex, referenced)
	if err != nil {
		problems = append(problems, err.Error())
	}
	warnings = append(warnings, orphanWarnings...)
	recordWarnings, err := diskRecordWarnings(codex, referenced, codeCache)
	if err != nil {
		problems = append(problems, err.Error())
	}
	warnings = append(warnings, recordWarnings...)
	toolWarnings, toolProblems := checker.checkDiskFragmentsWithWarnings(codex, referenced)
	warnings = append(warnings, toolWarnings...)
	problems = append(problems, toolProblems...)
	return finishCheck(warnings, problems)
}

// checkStaged - проверка коммита (pre-commit): только то, что в него входит, и версии из индекса.
// Собранный файл проверяется, если в коммите он сам, его манифест или любой его фрагмент; фрагменты и манифест
// читаются из индекса, так что незакоммиченная работа другой сессии (диск) чужой коммит не останавливает,
// а закоммиченный собранный файл совпадает с закоммиченными фрагментами.
func checkStaged(codex, decisionPath string, commit *stagedPaths) ([]string, error) {
	checker, err := loadToolChecker(codex)
	if err != nil {
		return nil, err
	}
	purposePath := filepath.Join(codex, "purpose.json")
	readSetting := func(path string) ([]byte, error) {
		if commit.rel(path) != "" {
			if _, ok := commit.index[commit.rel(path)]; !ok {
				return nil, os.ErrNotExist
			}
		}
		return commit.read(path)
	}
	checker.purpose, err = readPurposeSetting(codex, readSetting)
	if err != nil {
		return nil, err
	}
	if commit.has(purposePath) {
		head, headErr := exec.Command("git", "-C", commit.root, "show", "HEAD:"+commit.rel(purposePath)).Output()
		if headErr == nil {
			headValue, e := readPurposeSetting(codex, func(string) ([]byte, error) { return head, nil })
			if e != nil {
				return nil, e
			}
			checker.purposeChanged = headValue != checker.purpose
		} else {
			checker.purposeChanged = checker.purpose
		}
	}
	// манифесты - и с диска, и из индекса: удалённый только с диска манифест остаётся в коммите и проверяется
	paths, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("list manifests: %w", err)
	}
	catalog := newManifestCatalog(paths)
	paths = mergePaths(paths, commit.indexedUnder(filepath.Join(codex, "manifest"), ".yaml"))
	if err = commit.prefetch(paths); err != nil {
		return nil, err
	}
	referenced := map[string]bool{}
	codeCache := codeTargetCache{}
	var warnings, problems []string
	for _, path := range paths {
		w, p, err := checkStagedManifest(commit, codex, path, referenced, checker, catalog, decisionPath, codeCache)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, w...)
		problems = append(problems, p...)
	}
	orphanWarnings, err := stagedOrphans(commit, codex, referenced, codeCache)
	if err != nil {
		return nil, err
	}
	return finishCheck(append(warnings, orphanWarnings...), problems)
}

// stagedManifestTouched determines whether a manifest is affected by staged content.
func stagedManifestTouched(commit *stagedPaths, codex, path string, m manifest, checker *toolChecker) (bool, error) {
	touched := commit.touches(m, path, codex)
	if touched || !checker.purposeChanged {
		return touched, nil
	}
	return stagedHasPurpose(commit, codex, m)
}

// checkStagedManifest - проверка одного манифеста коммита; части каждого читаемого манифеста индекса
// помечаются в referenced: манифест, удалённый в коммите, сюда не попадает, и его фрагменты станут сиротами.
func checkStagedManifest(commit *stagedPaths, codex, path string, referenced map[string]bool, checker *toolChecker, catalog *manifestCatalog, decisionPath string, codeCache codeTargetCache) (warnings, problems []string, err error) {
	raw, rerr := commit.read(path)
	if rerr != nil {
		if commit.has(path) {
			problems = append(problems, commit.treeProblem(rerr.Error(), path))
		}
		return nil, problems, nil // манифест вне коммита и вне индекса - чужая работа на диске
	}
	m, perr := parseManifest(path, raw)
	if perr != nil {
		if commit.has(path) {
			problems = append(problems, commit.treeProblem(invalidManifestProblem(path, perr), path))
		}
		return nil, problems, nil // битый манифест HEAD чинит его коммит
	}
	for _, id := range m.parts {
		referenced[id] = true
	}
	if linkProblems := stagedLinkProblems(commit, m.links); len(linkProblems) > 0 {
		problems = append(problems, linkProblems...)
	}
	touched, touchErr := stagedManifestTouched(commit, codex, path, m, checker)
	if touchErr != nil {
		return warnings, append(problems, touchErr.Error()), nil
	}
	if !touched {
		return warnings, problems, nil // фрагмент в коммите делает свой манифест задетым, так что сироту это не скроет
	}
	fragPaths := make([]string, 0, len(m.parts)+1)
	for _, id := range m.parts {
		fragPaths = append(fragPaths, filepath.Join(codex, "frag", filepath.FromSlash(id)+".md"))
	}
	if err = commit.prefetch(append(fragPaths, m.out)); err != nil {
		return nil, nil, err
	}
	// фрагменты, прочитанные из индекса, - для подсказки о непроиндексированной правке
	indexed := map[string][]byte{}
	read := func(f string) ([]byte, error) {
		b, err := commit.read(f)
		if err == nil {
			if commit.rel(f) != "" {
				indexed[f] = b
			}
			checkRaw, _, _ := normalizeFragment(b)
			w, p := checker.checkWithWarnings(f, checkRaw)
			warnings = append(warnings, w...)
			problems = append(problems, p...)
		}
		return b, err
	}
	body, missing, draftWarnings := checkedManifestBody(codex, path, m, referenced, read, checker.purpose, decisionPath, codeCache)
	warnings = append(warnings, draftWarnings...)
	problems = append(problems, missing...)
	if len(missing) == 0 {
		diskMissing := stagedDiskMissingFragments(commit, fragPaths, m.parts, path)
		missing = append(missing, diskMissing...)
		problems = append(problems, diskMissing...)
	}
	if len(missing) > 0 {
		return warnings, problems, nil
	}

	if m.header {
		body = generatedHeader(path, body)
	}
	outWarnings, outProblems, outErr := checkStagedManifestOutput(commit, codex, path, m, body, fragPaths, indexed, checker, catalog)
	return append(warnings, outWarnings...), append(problems, outProblems...), outErr
}

func checkStagedManifestOutput(commit *stagedPaths, codex, path string, m manifest, body []byte, fragPaths []string, indexed map[string][]byte, checker *toolChecker, catalog *manifestCatalog) (warnings, problems []string, err error) {
	staged, diskDiff, oerr := commit.output(m.out)
	if oerr != nil {
		return nil, []string{commit.labelProblem(oerr.Error(), m.out)}, nil
	}
	if diskDiff {
		problems = append(problems, commit.labelProblem(m.out+": index and disk differ — stage the whole file (git add) or restore it", m.out))
	}
	staleWarnings, stale, staleErr := stalePurposeWarnings(codex, path, m, staged, body, checker.purpose, commit.read)
	switch {
	case errors.Is(staleErr, errPurposeHypothesisUnavailable):
		// An unbuildable hypothetical output cannot explain the actual mismatch.
	case staleErr != nil:
		problems = append(problems, staleErr.Error())
	default:
		warnings = append(warnings, staleWarnings...)
	}
	if !stale && !outputMatchesGenerated(staged, body, m.header, path) {
		problems = append(problems, commit.stagedDiffers(codex, m, path, body, staged, catalog))
		hints := unstagedFragmentHints(commit, fragPaths, indexed, m.out)
		for i := range hints {
			hints[i] = commit.labelProblem(hints[i], m.out)
		}
		problems = append(problems, hints...)
	}
	return warnings, problems, nil
}

func stagedLinkProblems(commit *stagedPaths, links []outputLink) []string {
	var problems []string
	for _, link := range links {
		if !commit.has(link.path) {
			continue
		}
		rel := commit.rel(link.path)
		current := link
		current.path = commit.treePath(link.path)
		sha, exists := commit.index[rel]
		if !exists {
			problems = append(problems, linkMismatch(current, "removed from the index in this commit").Error())
			continue
		}
		if commit.modes[rel] != "120000" {
			problems = append(problems, stagedLinkIsRegularFile(current).Error())
			continue
		}
		if err := commit.prefetch([]string{link.path}); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		target, exists := commit.blobs[sha]
		if !exists || string(target) != link.target {
			actual := ""
			if exists {
				actual = strconv.Quote(string(target))
			}
			problems = append(problems, linkMismatch(current, "has index target "+actual).Error())
		}
	}
	return problems
}

func stagedLinkIsRegularFile(link outputLink) error {
	return fmt.Errorf("%s: staged as a regular file, expected symlink to %q; restore with ln -sfn %s %s",
		link.path, link.target, ShellQuoteArg(link.target), ShellQuoteArg(link.path))
}

// unstagedFragmentHints - частая причина расхождения: фрагмент правлен и пересобран, но не добавлен в коммит.
func unstagedFragmentHints(commit *stagedPaths, fragPaths []string, indexed map[string][]byte, out string) []string {
	var hints []string
	for _, f := range fragPaths {
		staged, ok := indexed[f]
		if !ok {
			continue // вне репозитория или не прочитан из индекса: последнее checkedManifestBody уже назвал
		}
		diskPath := commit.treePath(f)
		disk, err := os.ReadFile(diskPath)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			hints = append(hints, fmt.Sprintf("%s: fragment missing on disk; restore it with `git checkout -- %s` or remove its reference from the manifest", diskPath, ShellQuoteArg(diskPath)))
		case err != nil:
			hints = append(hints, fmt.Sprintf("%s: read fragment from disk: %v", diskPath, err))
		case !bytes.Equal(staged, disk):
			hints = append(hints, diskPath+": fragment changed on disk but not staged — git add it together with "+commit.treePath(out))
		}
	}
	return hints
}

// stagedOrphans - фрагменты индекса без манифеста; предупреждение, если сироту добавил этот коммит: фрагмент
// в коммите или его часть убрал манифест, изменённый или удалённый в коммите (сирота в HEAD чужие коммиты не блокирует).
func stagedOrphans(commit *stagedPaths, codex string, referenced map[string]bool, codeCache codeTargetCache) ([]string, error) {
	headParts, err := commit.headParts(filepath.Join(codex, "manifest"))
	if err != nil {
		return nil, err
	}
	var warnings []string
	for _, frag := range commit.indexedFragments(filepath.Join(codex, "frag")) {
		if filepath.Ext(frag.abs) != ".md" {
			continue
		}
		if !referenced[frag.id] && (commit.has(frag.abs) || headParts[frag.id]) {
			b, readErr := commit.read(frag.abs)
			if readErr != nil {
				return nil, readErr
			}
			warnings = append(warnings, fragmentHeaderWarnings(frag.abs, b)...)
			b, _, _ = normalizeFragment(b)
			if fragmentIsRecord(b) {
				warnings = append(warnings, codeLinkWarnings(frag.abs, b, codeCache)...)
				warnings = append(warnings, overrideWarnings(codex, frag.id, b, commit.read)...)
				continue
			}
			warnings = append(warnings, frag.abs+": fragment is not in any manifest")
		}
	}
	return warnings, nil
}

// outputCopy is a worktree copy of a manifest output that check reads in place of the output; lex build writes only the output.
type outputCopy struct {
	staged bool // read from the index, so a fixed copy must be staged again
}

// foreignHeaderAction tells how to fix a worktree copy, actual, that carries a foreign header: lex build writes only the manifest output, so the copy's header line itself is fixed.
func (c *outputCopy) foreignHeaderAction(actual, want []byte, m manifest, manifestPath string) string {
	offset := foreignHeaderLineOffset(actual)
	end := len(actual)
	if i := bytes.IndexByte(actual[offset:], '\n'); i >= 0 {
		end = offset + i + 1
	}
	line := bytes.Count(actual[:offset], []byte("\n")) + 1
	var replacement []byte
	action := fmt.Sprintf("if this codex owns the file, delete line %d, the foreign header, from this worktree copy", line)
	if m.header {
		replacement = generatedMarker(manifestPath)
		action = fmt.Sprintf("if this codex owns the file, replace line %d, the foreign header, in this worktree copy with %q", line, strings.TrimSuffix(string(replacement), "\n"))
	}
	action += " (`lex build` writes " + strconv.Quote(m.out) + ", not the copy)"
	if c.staged {
		action += ", then git add the copy"
	}
	fixed := slices.Concat(actual[:offset], replacement, actual[end:])
	if !outputMatchesGenerated(fixed, want, m.header, manifestPath) {
		action += "; the copy has other edits too, so run the check again for them"
	}
	return action
}

// builtDiffers explains why the manifest output m.out differs from its fragments; copyOf is set when actual is a worktree copy of m.out. fileEdited reports advice that keeps an edit made in the file with lex absorb.
func builtDiffers(codex string, m manifest, manifestPath string, want, actual []byte, catalog *manifestCatalog, copyOf *outputCopy) (problem string, fileEdited bool) {
	out := m.out
	codexArg, fileArg := ShellQuoteArg(codex), ShellQuoteArg(out)
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		return fmt.Sprintf("%s: built output differs from its fragments; manifest %s is missing on disk — restore it to disk", out, manifestPath), false
	} else if err != nil {
		return fmt.Sprintf("%s: %v", out, err), false
	}
	if owner, foreign := foreignOutputOwner(codex, actual); foreign {
		action := fmt.Sprintf("if this codex owns the file, run `lex build --force --codex %s %s` to rebuild it from the fragments (edits in the file are lost)", codexArg, fileArg)
		if copyOf != nil {
			action = copyOf.foreignHeaderAction(actual, want, m, manifestPath)
		}
		return fmt.Sprintf("%s: the file carries %s, so lex import and lex absorb refuse it — %s", out, ForeignHeaderPhrase(owner), action), false
	}
	if err := rejectTextAboveHeader(out, manifestPath, m, actual); err != nil {
		return err.Error(), false
	}
	fragmentsChanged := fragmentsChangedSinceBuild(codex, manifestPath, m, want)
	fileChanged := statusFileChanged(actual, manifestPath, m)
	if fragmentsChanged && !fileChanged {
		return fmt.Sprintf("%s: built output differs from its fragments — edit the fragment and run `lex build --codex %s`", out, codexArg), false
	}
	if fragmentsChanged && fileChanged {
		sharedFlag, sharedHint, err := codexSharedForceHint(codex, m, want, actual, catalog)
		if err != nil {
			return fmt.Sprintf("%s: %s", out, pathDetail(out, err.Error())), false
		}
		return fmt.Sprintf("%s: built output differs from its fragments — run `lex absorb --force%s --codex %s %s` to keep the file, or `lex build --force --codex %s %s` to keep the fragments%s", out, sharedFlag, codexArg, fileArg, codexArg, fileArg, sharedHint), true
	}
	sharedFlag, sharedHint, err := codexSharedForceHint(codex, m, want, actual, catalog)
	if err != nil {
		return fmt.Sprintf("%s: %s", out, pathDetail(out, err.Error())), false
	}
	return fmt.Sprintf("%s: built output differs from its fragments — edit the fragment and run `lex build --codex %s`, or keep this edit with `lex absorb%s --codex %s %s`%s", out, codexArg, sharedFlag, codexArg, fileArg, sharedHint), true
}

func finishCheck(warnings, problems []string) ([]string, error) {
	seen := make(map[string]bool, len(warnings))
	deduped := warnings[:0]
	for _, warning := range warnings {
		if isRuleBasisWarning(warning) {
			if seen[warning] {
				continue
			}
			seen[warning] = true
		}
		deduped = append(deduped, warning)
	}
	warnings = deduped
	sort.Strings(problems)
	sort.Strings(warnings)
	if len(problems) > 0 {
		return warnings, errors.New(strings.Join(problems, "\n"))
	}
	return warnings, nil
}

func restorePathCommand(path string) (string, error) {
	rootBytes, err := exec.Command("git", "-C", filepath.Dir(path), "rev-parse", "--show-toplevel").Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", nil
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil
		}
		return "", fmt.Errorf("find git root for %s: %w", path, err)
	}
	root := strings.TrimSpace(string(rootBytes))
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", fmt.Errorf("make %s relative to git root %s: %w", path, root, err)
	}
	rel = filepath.ToSlash(rel)
	prefix := "git -C " + ShellQuoteArg(root) + " checkout "
	indexErr := exec.Command("git", "-C", root, "ls-files", "--error-unmatch", "--", rel).Run()
	if indexErr == nil {
		return prefix + "-- " + ShellQuoteArg(rel), nil
	}
	if errors.Is(indexErr, exec.ErrNotFound) {
		return "", nil
	}
	var indexExitErr *exec.ExitError
	if !errors.As(indexErr, &indexExitErr) {
		return "", fmt.Errorf("check indexed path %s: %w", rel, indexErr)
	}
	headErr := exec.Command("git", "-C", root, "cat-file", "-e", "HEAD:"+rel).Run()
	if headErr == nil {
		return prefix + "HEAD -- " + ShellQuoteArg(rel), nil
	}
	if errors.Is(headErr, exec.ErrNotFound) {
		return "", nil
	}
	var headExitErr *exec.ExitError
	if !errors.As(headErr, &headExitErr) {
		return "", fmt.Errorf("check HEAD path %s: %w", rel, headErr)
	}
	return "", nil
}

func missingFragmentAdvice(path, id, manifestPath string) string {
	command, commandErr := restorePathCommand(path)
	if commandErr != nil {
		return fmt.Sprintf("%s: missing fragment %s; restore it manually or remove %q from manifest %s (could not determine git restore command: %v)", path, id, id, manifestPath, commandErr)
	}
	if command != "" {
		return fmt.Sprintf("%s: missing fragment %s; restore it with `%s` or remove %q from manifest %s", path, id, command, id, manifestPath)
	}
	return fmt.Sprintf("%s: missing fragment %s; restore it from a backup or remove %q from manifest %s", path, id, id, manifestPath)
}

func missingFragmentReadProblem(path, id, manifestPath string, err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return missingFragmentAdvice(path, id, manifestPath)
	}
	return fmt.Sprintf("%s: missing fragment: %v", path, err)
}

func stagedDiskMissingFragments(commit *stagedPaths, paths, ids []string, manifestPath string) (missing []string) {
	for i, path := range paths {
		diskPath := commit.treePath(path)
		if _, err := os.Stat(diskPath); err == nil {
			continue
		} else if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, missingFragmentAdvice(diskPath, ids[i], commit.treePath(manifestPath)))
		} else {
			missing = append(missing, fmt.Sprintf("%s: stat fragment on disk: %v", diskPath, err))
		}
	}
	return missing
}

func checkedManifestBody(codex, manifestPath string, m manifest, referenced map[string]bool, read func(string) ([]byte, error), purposeEnabled bool, decisionPath string, codeCache codeTargetCache) ([]byte, []string, []string) {
	purposeEnabled = purposeEnabled && !m.purposeOff
	var body []byte
	var problems, warnings []string
	for _, id := range m.parts {
		referenced[id] = true
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := read(path)
		if err != nil {
			problems = append(problems, missingFragmentReadProblem(path, id, manifestPath, err))
			continue
		}
		warnings = append(warnings, fragmentHeaderWarnings(path, raw)...)
		raw, _, _ = normalizeFragment(raw)
		if fragmentIsDraft(raw) {
			warnings = append(warnings, path+": draft: true")
		}
		if problem := conflictingRuleKindProblem(path, raw); problem != "" {
			warnings = append(warnings, problem)
		}
		ruleWarnings, ruleErr := ruleFieldWarnings(codex, path, raw, filepath.Dir(m.out))
		warnings = append(warnings, ruleWarnings...)
		if ruleErr != nil {
			problems = append(problems, ruleErr.Error())
		}
		warnings = append(warnings, codeLinkWarnings(path, raw, codeCache)...)
		warnings = append(warnings, overrideWarnings(codex, id, raw, read)...)
		if fragmentIsRecord(raw) {
			problems = append(problems, path+": record must not be in a manifest")
			continue
		}
		part, err := fragmentBody(raw)
		if err != nil {
			problems = append(problems, path+": "+err.Error())
			continue
		}
		if !sameCleanPath(m.out, decisionPath) && fragmentHasNoFields(raw, part) {
			warnings = append(warnings, path+itemHasNoFieldsWarning)
		}
		part, warning, err := renderPurpose(path, raw, part, purposeEnabled)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
		body = append(body, part...)
	}
	return body, problems, warnings
}

// stalePurposeWarnings recognizes only the exact output that this manifest
// would generate with purpose printing enabled. The ordinary output is
// compared first so literal purpose-like text in a fragment remains valid.
func stalePurposeWarnings(codex, manifestPath string, m manifest, actual, plain []byte, enabled bool, read func(string) ([]byte, error)) ([]string, bool, error) {
	if enabled && !m.purposeOff || outputMatchesGenerated(actual, plain, m.header, manifestPath) {
		return nil, false, nil
	}
	var printed []byte
	var owners []string
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := read(path)
		if err != nil {
			return nil, false, errors.Join(errPurposeHypothesisUnavailable, fmt.Errorf("read fragment %s: %w", path, err))
		}
		raw, _, _ = normalizeFragment(raw)
		part, err := fragmentBody(raw)
		if err != nil {
			return nil, false, errors.Join(errPurposeHypothesisUnavailable, fmt.Errorf("parse fragment %s: %w", path, err))
		}
		rendered, _, err := renderPurpose(path, raw, part, true)
		if err != nil {
			return nil, false, errors.Join(errPurposeHypothesisUnavailable, fmt.Errorf("render fragment %s: %w", path, err))
		}
		if !bytes.Equal(part, rendered) {
			owners = append(owners, id)
		}
		printed = append(printed, rendered...)
	}
	if m.header {
		printed = generatedHeader(manifestPath, printed)
	}
	if !outputMatchesGenerated(actual, printed, m.header, manifestPath) {
		return nil, false, nil
	}
	warnings := make([]string, 0, len(owners))
	for _, id := range owners {
		warnings = append(warnings, fmt.Sprintf("%s: purpose line remains after disabling printing; run lex build", id))
	}
	return warnings, true, nil
}

var errPurposeHypothesisUnavailable = errors.New("printed-purpose hypothesis unavailable")

// stagedPaths - пути, входящие в коммит текущего репозитория (git diff --cached), от его корня.
type stagedPaths struct {
	root        string
	mainRoot    string
	paths       map[string]bool
	index       map[string]string // путь от корня -> sha блоба в индексе
	modes       map[string]string
	blobs       map[string][]byte
	headBlobs   map[string][]byte
	headMissing map[string]bool
}

type stagedFragment struct{ abs, id string }

func readStagedPaths() (*stagedPaths, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get current directory: %w", err)
	}
	rootBytes, err := exec.Command("git", "-C", cwd, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, fmt.Errorf("git rev-parse current directory: %w", err)
	}
	root := resolvePath(strings.TrimSpace(string(rootBytes)))
	gitDir, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-dir").Output()
	if err != nil {
		return nil, fmt.Errorf("git rev-parse git-dir in %s: %w", root, err)
	}
	commonDir, err := exec.Command("git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return nil, fmt.Errorf("git rev-parse git-common-dir in %s: %w", root, err)
	}
	var mainRoot string
	if resolvePath(strings.TrimSpace(string(gitDir))) != resolvePath(strings.TrimSpace(string(commonDir))) {
		porcelain, e := exec.Command("git", "-C", root, "worktree", "list", "--porcelain").Output()
		if e != nil {
			return nil, fmt.Errorf("git worktree list in %s: %w", root, e)
		}
		for line := range strings.SplitSeq(string(porcelain), "\n") {
			if after, ok := strings.CutPrefix(line, "worktree "); ok {
				mainRoot = resolvePath(after)
				break
			}
		}
		if mainRoot == "" {
			return nil, fmt.Errorf("git worktree list in %s: no worktree found", root)
		}
	}
	// --no-renames: при переименовании в коммит входят оба пути, старый тоже
	names, err := exec.Command("git", "-C", root, "diff", "--cached", "--no-renames", "--name-only", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("git diff --cached in %s: %w", root, err)
	}
	set := map[string]bool{}
	for name := range strings.SplitSeq(string(names), "\x00") {
		if name != "" {
			set[name] = true
		}
	}
	listing, err := exec.Command("git", "-C", root, "ls-files", "-s", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w", root, err)
	}
	index := map[string]string{}
	modes := map[string]string{}
	for entry := range strings.SplitSeq(string(listing), "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		if f := strings.Fields(meta); len(f) == 3 && f[2] == "0" {
			index[name] = f[1]
			modes[name] = f[0]
		}
	}
	return &stagedPaths{root: root, mainRoot: mainRoot, paths: set, index: index, modes: modes, blobs: map[string][]byte{}, headBlobs: map[string][]byte{}, headMissing: map[string]bool{}}, nil
}

// prefetchHead reads HEAD versions for paths in one cat-file batch. Missing paths are omitted.
func (s *stagedPaths) prefetchHead(paths []string) error {
	var specs []string
	seen := map[string]bool{}
	for _, path := range paths {
		rel := s.rel(path)
		if rel == "" || seen[rel] {
			continue
		}
		if _, ok := s.headBlobs[rel]; ok || s.headMissing[rel] {
			continue
		}
		seen[rel] = true
		specs = append(specs, "HEAD:"+rel)
	}
	if len(specs) == 0 {
		return nil
	}
	sort.Strings(specs)
	cmd := exec.Command("git", "-C", s.root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(specs, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git cat-file --batch HEAD in %s: %w", s.root, err)
	}
	for _, spec := range specs {
		header, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			return fmt.Errorf("git cat-file --batch: truncated output at %s", spec)
		}
		if string(header) == spec+" missing" {
			s.headMissing[strings.TrimPrefix(spec, "HEAD:")] = true
			out = rest
			continue
		}
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[1] != "blob" {
			return fmt.Errorf("git cat-file --batch: unexpected header %q for %s", header, spec)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size+1 > len(rest) {
			return fmt.Errorf("git cat-file --batch: bad size in %q", header)
		}
		s.headBlobs[strings.TrimPrefix(spec, "HEAD:")] = rest[:size]
		out = rest[size+1:]
	}
	return nil
}

func (s *stagedPaths) readHead(path string) ([]byte, bool, error) {
	rel := s.rel(path)
	if rel == "" {
		return nil, false, nil
	}
	if err := s.prefetchHead([]string{path}); err != nil {
		return nil, false, err
	}
	b, ok := s.headBlobs[rel]
	return b, ok, nil
}

// prefetch - блобы индекса для путей одним вызовом git cat-file --batch.
func (s *stagedPaths) prefetch(paths []string) error {
	var shas []string
	seen := map[string]bool{}
	for _, p := range paths {
		rel := s.rel(p)
		sha, ok := s.index[rel]
		if rel == "" || !ok || seen[sha] {
			continue
		}
		if _, cached := s.blobs[sha]; cached {
			continue
		}
		seen[sha] = true
		shas = append(shas, sha)
	}
	if len(shas) == 0 {
		return nil
	}
	cmd := exec.Command("git", "-C", s.root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git cat-file --batch in %s: %w", s.root, err)
	}
	for _, sha := range shas {
		header, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			return fmt.Errorf("git cat-file --batch: truncated output at %s", sha)
		}
		f := strings.Fields(string(header))
		if len(f) != 3 || f[0] != sha {
			return fmt.Errorf("git cat-file --batch: unexpected header %q for %s", header, sha)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size+1 > len(rest) {
			return fmt.Errorf("git cat-file --batch: bad size in %q", header)
		}
		s.blobs[sha] = rest[:size]
		out = rest[size+1:]
	}
	return nil
}

// indexedUnder - пути индекса внутри каталога dir с расширением ext (абсолютные).
func (s *stagedPaths) indexedUnder(dir, ext string) []string {
	base := s.rel(dir)
	if base == "" {
		return nil
	}
	var out []string
	for rel := range s.index {
		if strings.HasPrefix(rel, base+"/") && !strings.Contains(strings.TrimPrefix(rel, base+"/"), "/") && strings.HasSuffix(rel, ext) {
			out = append(out, filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(rel, base+"/"))))
		}
	}
	sort.Strings(out)
	return out
}

// mergePaths - объединение путей без повторов (по раскрытому пути), в порядке сортировки.
func mergePaths(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range append(append([]string{}, a...), b...) {
		k := resolvePath(p)
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// canonicalCodex - путь кодекса абсолютный и с раскрытыми симлинками на входе каждой команды: шапка собранного
// файла и проверка коммита не зависят от формы --codex (относительный, через симлинк).
func canonicalCodex(codex string, allowCreate bool) (string, error) {
	// A codex named by a generated header can start with ~/; callers such as
	// the graft gate pass that path without a shell.
	if codex == "~" || strings.HasPrefix(codex, "~/") {
		codex = expandHeaderCodexPath(codex)
	}
	abs, err := filepath.Abs(codex)
	if err != nil {
		return "", fmt.Errorf("%s: resolve codex path: %w", codex, err)
	}
	abs = resolvePath(abs)
	info, err := os.Stat(abs)
	if os.IsNotExist(err) && allowCreate {
		return abs, nil
	}
	if err != nil {
		return "", fmt.Errorf("%s: inspect codex: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s: codex is not a directory", abs)
	}
	if allowCreate {
		return abs, nil
	}
	manifest := filepath.Join(abs, "manifest")
	info, err = os.Stat(manifest)
	if err != nil {
		return "", fmt.Errorf("%s: codex manifest directory: %w", manifest, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s: codex manifest is not a directory", manifest)
	}
	return abs, nil
}

// resolvePath - абсолютный путь abs с раскрытыми симлинками; несуществующий хвост (удалённый файл) остаётся как есть.
func resolvePath(abs string) string {
	abs = filepath.Clean(abs)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	dir, base := filepath.Split(abs)
	dir = filepath.Clean(dir)
	if dir == abs {
		return abs
	}
	return filepath.Join(resolvePath(dir), base)
}

// rel - путь от корня репозитория или "", если путь вне репозитория или во вложенном репозитории.
func (s *stagedPaths) rel(path string) string {
	abs := filepath.Clean(path)
	if !filepath.IsAbs(abs) {
		return ""
	}
	abs = filepath.Join(resolvePath(filepath.Dir(abs)), filepath.Base(abs))
	base := s.root
	rel, inside := strings.CutPrefix(abs, base+string(filepath.Separator))
	if !inside && s.mainRoot != "" {
		base = s.mainRoot
		rel, inside = strings.CutPrefix(abs, base+string(filepath.Separator))
	}
	if !inside {
		return ""
	}
	// вложенный репозиторий внутри work-tree содержит отдельный проект: его файлы не в этом индексе
	for dir := filepath.Dir(abs); dir != base && strings.HasPrefix(dir, base+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
	}
	return filepath.ToSlash(rel)
}

// treePath maps a path represented by the main checkout into this worktree for disk reads.
func (s *stagedPaths) treePath(path string) string {
	rel := s.rel(path)
	if rel != "" {
		return filepath.Join(s.root, filepath.FromSlash(rel))
	}
	return path
}

// stagedDiffers explains why the staged m.out differs from its fragments, naming the tree it was read from and, for a file edit, what a worktree changes.
func (s *stagedPaths) stagedDiffers(codex string, m manifest, manifestPath string, want, staged []byte, catalog *manifestCatalog) string {
	var copyOf *outputCopy
	if s.treePath(m.out) != m.out {
		copyOf = &outputCopy{staged: true}
	}
	problem, fileEdited := builtDiffers(codex, m, manifestPath, want, staged, catalog, copyOf)
	problem = s.labelProblem(problem, m.out)
	if fileEdited {
		problem = s.stagedOutputAdvice(problem, codex, m.out)
	}
	return problem
}

// inMainCheckout reports a path under the main checkout and outside this worktree, which may itself lie under the main checkout.
func (s *stagedPaths) inMainCheckout(path string) bool {
	sep := string(filepath.Separator)
	return s.mainRoot != "" && strings.HasPrefix(path, s.mainRoot+sep) && path != s.root && !strings.HasPrefix(path, s.root+sep)
}

// stagedOutputAdvice adds to advice that keeps a file edit what a worktree changes: lex absorb reads and lex build rewrites the main checkout's copy of out.
func (s *stagedPaths) stagedOutputAdvice(problem, codex, out string) string {
	tree := s.treePath(out)
	if tree == out {
		return problem
	}
	abs, err := filepath.Abs(codex)
	return treeOutputAdvice(problem, out, tree, err == nil && s.inMainCheckout(resolvePath(abs)))
}

// treeOutputAdvice adds to advice that keeps an edit of tree, the copy of the manifest output out in another tree,
// that lex absorb reads and lex build rewrites out; codexInMain says the codex lies in the main checkout.
func treeOutputAdvice(problem, out, tree string, codexInMain bool) string {
	mainOut, treeOut := strconv.Quote(out), strconv.Quote(tree)
	problem += "; lex builds " + mainOut + " and the edit is in " + treeOut + ": carry the edit into " + mainOut + " before running `lex absorb`"
	if codexInMain {
		problem += ", which changes the fragments in the main checkout"
	}
	return problem + "; `lex build` rewrites " + mainOut + ", not " + treeOut
}

// labelTreeOutputProblem names tree, the copy of the manifest output out that was read, at the start of a problem about out.
func labelTreeOutputProblem(problem, out, tree string) string {
	if tree == out {
		return problem
	}
	prefix := out + ": "
	if after, ok := strings.CutPrefix(problem, prefix); ok {
		return tree + " (built by the codex as " + out + "): " + after
	}
	return problem
}

func (s *stagedPaths) labelProblem(problem, out string) string {
	return labelTreeOutputProblem(problem, out, s.treePath(out))
}

// treeProblem names the worktree copy of a codex file at the start of a problem.
func (s *stagedPaths) treeProblem(problem, path string) string {
	if after, ok := strings.CutPrefix(problem, path+": "); ok {
		return s.treePath(path) + ": " + after
	}
	return problem
}

func (s *stagedPaths) has(path string) bool {
	rel := s.rel(path)
	return rel != "" && s.paths[rel]
}

// read - версия файла из индекса для путей репозитория, иначе с диска.
func (s *stagedPaths) read(path string) ([]byte, error) {
	rel := s.rel(path)
	if rel == "" {
		return readCodexFile(s.treePath(path))
	}
	sha, ok := s.index[rel]
	if !ok {
		if s.paths[rel] {
			return nil, fmt.Errorf("%s: removed from the index in this commit — restore it or remove it from the codex too", path)
		}
		return nil, fmt.Errorf("%s: not in the index — git add it", path)
	}
	if err := s.prefetch([]string{path}); err != nil {
		return nil, err
	}
	blob, ok := s.blobs[sha]
	if !ok {
		return nil, fmt.Errorf("%s: blob %s not read from the index", path, sha)
	}
	return blob, nil
}

// output - собранный файл из индекса и признак расхождения индекса с диском.
func (s *stagedPaths) output(path string) ([]byte, bool, error) {
	if s.rel(path) == "" {
		data, err := readCodexFile(s.treePath(path))
		return data, false, err
	}
	index, err := s.read(path)
	if err != nil {
		return nil, false, err
	}
	disk, err := readCodexFile(s.treePath(path))
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", path, err)
	}
	return index, !bytes.Equal(index, disk), nil
}

func (s *stagedPaths) touches(m manifest, manifestPath, codex string) bool {
	if s.has(m.out) || s.has(manifestPath) {
		return true
	}
	for _, id := range m.parts {
		if s.has(filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")) {
			return true
		}
	}
	return false
}

// headParts - части манифестов каталога dir в HEAD, если этот манифест изменён или удалён в коммите.
// Манифеста нет в HEAD (новый, первый коммит) - частей нет; битый манифест HEAD - тоже: его части
// неизвестны, а починка битого манифеста - его коммит, проверенный выше как манифест коммита.
func (s *stagedPaths) headParts(dir string) (map[string]bool, error) {
	base := s.rel(dir)
	parts := map[string]bool{}
	if base == "" {
		return parts, nil
	}
	var specs []string
	for rel := range s.paths {
		if strings.HasPrefix(rel, base+"/") && strings.HasSuffix(rel, ".yaml") {
			specs = append(specs, "HEAD:"+rel)
		}
	}
	if len(specs) == 0 {
		return parts, nil
	}
	sort.Strings(specs)
	cmd := exec.Command("git", "-C", s.root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(specs, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch HEAD manifests in %s: %w", s.root, err)
	}
	for _, spec := range specs {
		header, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			return nil, fmt.Errorf("git cat-file --batch: truncated output at %s", spec)
		}
		if string(header) == spec+" missing" {
			out = rest
			continue
		}
		f := strings.Fields(string(header))
		if len(f) != 3 || f[1] != "blob" {
			return nil, fmt.Errorf("git cat-file --batch: unexpected header %q for %s", header, spec)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size+1 > len(rest) {
			return nil, fmt.Errorf("git cat-file --batch: bad size in %q", header)
		}
		manifestPath := filepath.Join(s.root, filepath.FromSlash(strings.TrimPrefix(spec, "HEAD:")))
		if m, perr := parseManifest(manifestPath, rest[:size]); perr == nil {
			for _, id := range m.parts {
				parts[id] = true
			}
		} else {
			return nil, fmt.Errorf("HEAD manifest %s: %w", manifestPath, perr)
		}
		out = rest[size+1:]
	}
	return parts, nil
}

// indexedFragments - пути индекса внутри каталога dir (фрагменты кодекса) с id фрагмента.
func (s *stagedPaths) indexedFragments(dir string) []stagedFragment {
	base := s.rel(dir)
	if base == "" {
		return nil
	}
	var out []stagedFragment
	for rel := range s.index {
		if after, ok := strings.CutPrefix(rel, base+"/"); ok {
			id := strings.TrimSuffix(after, ".md")
			out = append(out, stagedFragment{abs: filepath.Join(s.root, filepath.FromSlash(rel)), id: id})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].abs < out[j].abs })
	return out
}

func missingOnDiskManifestProblems(codex string, referenced map[string]bool) ([]string, error) {
	rootBytes, err := exec.Command("git", "-C", codex, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) || errors.Is(err, exec.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("find git root for %s: %w", codex, err)
	}
	root := strings.TrimSpace(string(rootBytes))
	manifestDir, err := filepath.Rel(root, filepath.Join(codex, "manifest"))
	if err != nil {
		return nil, fmt.Errorf("resolve manifest directory: %w", err)
	}
	listing, err := exec.Command("git", "-C", root, "ls-files", "-z", "--", filepath.ToSlash(manifestDir)).Output()
	if err != nil {
		return nil, fmt.Errorf("list indexed files in %s: %w", root, err)
	}
	prefix := filepath.ToSlash(manifestDir) + "/"
	var problems []string
	for rel := range strings.SplitSeq(string(listing), "\x00") {
		if !strings.HasPrefix(rel, prefix) || !strings.HasSuffix(rel, ".yaml") {
			continue
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Stat(path); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("stat manifest %s: %w", path, err)
		}
		raw, err := exec.Command("git", "-C", root, "show", ":"+rel).Output()
		if err != nil {
			return nil, fmt.Errorf("read indexed manifest %s: %w", path, err)
		}
		m, err := parseManifest(path, raw)
		if err != nil {
			problems = append(problems, invalidManifestProblem(path, err))
			continue
		}
		var orphaned []string
		for _, id := range m.parts {
			if referenced[id] {
				continue
			}
			fragment := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
			if _, err := os.Stat(fragment); err == nil {
				orphaned = append(orphaned, id)
				referenced[id] = true
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("stat fragment %s: %w", fragment, err)
			}
		}
		if len(orphaned) > 0 {
			command, commandErr := restorePathCommand(path)
			if commandErr != nil {
				return nil, commandErr
			}
			restore := "restore it from a backup"
			if command != "" {
				restore = "restore it with `" + command + "`"
			}
			problems = append(problems, fmt.Sprintf("%s: manifest is missing on disk; %s; if it was deleted intentionally, remove its unreferenced fragments from the codex: %s", path, restore, strings.Join(orphaned, ", ")))
		}
	}
	return problems, nil
}

func appendOrphanProblem(codex string, referenced map[string]bool) ([]string, error) {
	var warnings []string
	err := walkFragmentFiles(codex, func(path, id string) error {
		if !referenced[id] {
			b, err := readCodexFile(path)
			if err == nil {
				warnings = append(warnings, fragmentHeaderWarnings(path, b)...)
				b, _, _ = normalizeFragment(b)
			}
			if err == nil && fragmentIsRecord(b) {
				return nil
			}
			warnings = append(warnings, fmt.Sprintf("%s: fragment is not in any manifest", path))
		}
		return nil
	})
	return warnings, err
}

var errSpecialFragment = errors.New("not a regular file")

// specialFile reports a FIFO, socket or device: opening one can block forever.
func specialFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && !info.Mode().IsRegular()
}

// readCodexFile refuses a special file instead of waiting on it.
func readCodexFile(path string) ([]byte, error) {
	if specialFile(path) {
		return nil, fmt.Errorf("%s: %w", path, errSpecialFragment)
	}
	return os.ReadFile(path)
}

// followRoot makes WalkDir enter a root that is itself a symlink. Paths passed
// to the callback stay under the unresolved root.
func followRoot(root string) string { return root + string(filepath.Separator) }

func walkFragmentFiles(codex string, visit func(path, id string) error) error {
	root := filepath.Join(codex, "frag")
	return filepath.WalkDir(followRoot(root), func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".md" || specialFile(path) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return visit(path, strings.TrimSuffix(filepath.ToSlash(rel), ".md"))
	})
}

// StatusEntry describes one output file that differs from the codex.
type StatusEntry struct {
	Manifest, Output string
	// Message is the whole status line for a problem that belongs to no manifest on disk.
	Message string
	// Command settles the difference. When KeepFragments is set as well,
	// Command keeps the file's text and drops the fragment edits.
	Command string
	// KeepFragments is set when the fragments changed after the last build too:
	// the command that keeps them and drops the file's edits.
	KeepFragments string
	// SharedHint is printed after the status recommendation's full sentence.
	SharedHint string
	// ConflictSummary describes which versions are known to differ.
	ConflictSummary string
	// ProblemFile distinguishes an unreadable output from fragment errors.
	ProblemFile bool
	// Problem says why the file could not be compared; Command is empty then.
	Problem string
	// Refusal explains why no command is recommended.
	Refusal string
	// ForeignCodex names the codex whose lex header the file carries; Command then rebuilds the file from this codex.
	ForeignCodex string
}

// statusFragmentProblem names the path of a failed file operation once.
func statusFragmentProblem(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Path + ": " + pathErr.Err.Error()
	}
	return err.Error()
}

// statusFileProblem says why the output cannot be read without its path: the status line names the output already.
func statusFileProblem(err error) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return err.Error()
}

// pathDetail removes a leading path when the surrounding diagnostic already names it.
func pathDetail(path, message string) string {
	prefix := path + ": "
	return strings.TrimPrefix(message, prefix)
}

func Status(codex string) ([]StatusEntry, error) { return StatusWithHome(codex, "") }

// statusMissingFragments gives the restore advice for every fragment of m missing on disk; other stat errors are left to the build comparison.
func statusMissingFragments(codex, manifestPath string, m manifest) []string {
	var advice []string
	for _, id := range m.parts {
		fragment := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		if _, err := os.Stat(fragment); errors.Is(err, fs.ErrNotExist) {
			advice = append(advice, missingFragmentAdvice(fragment, id, manifestPath))
		}
	}
	return advice
}

func StatusWithHome(codex, home string) ([]StatusEntry, error) {
	codex, err := canonicalCodex(codex, false)
	if err != nil {
		return nil, err
	}
	if home == "" {
		current, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("find current user's home: %w", err)
		}
		home = current
	}
	catalog, err := listManifestCatalog(codex)
	if err != nil {
		return nil, err
	}
	var changed []StatusEntry
	referenced := map[string]bool{}
	for _, p := range catalog.paths {
		m, err := catalog.read(p)
		if err != nil {
			return nil, err
		}
		for _, id := range m.parts {
			referenced[id] = true
		}
		if advice := statusMissingFragments(codex, p, m); len(advice) > 0 {
			for _, problem := range advice {
				changed = append(changed, StatusEntry{Manifest: p, Output: m.out, Problem: problem})
			}
			continue
		}
		entry := StatusEntry{Manifest: p, Output: m.out}
		actual, err := os.ReadFile(m.out)
		if err != nil {
			entry.Problem = statusFileProblem(err)
			entry.ProblemFile = true
			changed = append(changed, entry)
			continue
		}
		if !statusFileChanged(actual, p, m) {
			continue
		}
		want, err := manifestBody(codex, m)
		if err != nil {
			entry.Problem = statusFragmentProblem(err)
			changed = append(changed, entry)
			continue
		}
		if m.header {
			want = generatedHeader(p, want)
		}
		if outputMatchesGenerated(actual, want, m.header, p) {
			continue
		}
		if err := recommendStatusCommands(&entry, codex, home, p, m, actual, want, catalog); err != nil {
			return nil, err
		}
		changed = append(changed, entry)
	}
	missingManifests, err := missingOnDiskManifestProblems(codex, referenced)
	if err != nil {
		return nil, err
	}
	for _, message := range missingManifests {
		changed = append(changed, StatusEntry{Message: message, Problem: message})
	}
	return changed, nil
}

func statusFileChanged(actual []byte, manifestPath string, m manifest) bool {
	if m.builtHash != "" {
		return sha(actual) != m.builtHash
	}
	source := actual
	if m.header {
		source = withoutGeneratedHeader(actual, manifestPath)
	}
	return sha(source) != m.hash
}

// wouldLoseBasis reports plan refusals that absorb shares with refresh.
func wouldLoseBasis(planErr error) bool {
	return errors.Is(planErr, errRefreshPermutation) || errors.Is(planErr, errFragmentOwner)
}

func recommendStatusCommands(entry *StatusEntry, codex, home, manifestPath string, m manifest, actual, want []byte, catalog *manifestCatalog) error {
	assessment, refreshErr := assessRefresh(codex, manifestKey(manifestPath), manifestPath, m, actual, catalog)
	fragmentsChanged := fragmentsChangedSinceBuild(codex, manifestPath, m, want)
	rel, err := filepath.Rel(home, m.out)
	if err != nil {
		return fmt.Errorf("%s: resolve source path: %w", m.out, err)
	}
	target := ShellQuoteArg(codex) + " " + ShellQuoteArg(filepath.Join(home, rel))
	if owner, foreign := foreignOutputOwner(codex, actual); foreign {
		// lex import and lex absorb refuse such a file; only build --force rebuilds it.
		entry.ForeignCodex = owner
		entry.Command = "lex build --force --codex " + target
		return nil
	}
	if refusal := textAboveHeaderRefusal(manifestPath, m, actual); refusal != "" {
		// lex absorb refuses such a file the same way; no command settles it before the text moves.
		entry.Refusal = refusal
		return nil
	}
	if errors.Is(refreshErr, errRefreshHeaderLoss) {
		entry.Refusal = pathDetail(m.out, refreshErr.Error())
		return nil
	}
	var planErr error
	if refreshErr == nil && !assessment.noChange {
		_, planErr = planRefreshFragments(codex, manifestKey(manifestPath), m.parts, assessment, catalog)
		if wouldLoseBasis(planErr) {
			entry.adviseRefusedRefresh(codex, target, m, want, actual, fragmentsChanged, catalog, planErr)
			return nil
		}
	}
	entry.Command = "lex import --refresh --codex " + target
	if fragmentsChanged {
		entry.KeepFragments = "lex build --force --codex " + target
		sharedFlag, sharedHint, err := codexSharedForceHint(codex, m, want, actual, catalog)
		if err != nil {
			if isPurposeAdviceRefusal(err) {
				entry.Command = ""
				entry.Refusal = pathDetail(m.out, err.Error())
				return nil
			}
			return err
		}
		entry.Command = "lex absorb --force" + sharedFlag + " --codex " + target
		entry.SharedHint = sharedHint
		if m.builtHash == "" {
			entry.ConflictSummary = "the file differs from its recorded source and the fragments differ from the manifest"
		} else {
			entry.ConflictSummary = "the file and its fragments both changed since the last build"
		}
		return nil
	}
	if m.header || refreshErr != nil || assessment.noChange {
		entry.Command = "lex absorb --codex " + target
	}
	sharedFlag, sharedHint, err := codexSharedForceHint(codex, m, want, actual, catalog)
	if err != nil {
		if isPurposeAdviceRefusal(err) {
			entry.Command = ""
			entry.Refusal = pathDetail(m.out, err.Error())
			return nil
		}
		return err
	}
	if sharedFlag != "" {
		entry.Command = "lex absorb" + sharedFlag + " --codex " + target
		entry.SharedHint = sharedHint
	} else if errors.Is(planErr, errImportOverRecord) && !m.header {
		// Only refresh refuses here; absorb picks a free fragment number.
		entry.Command = ""
		entry.Refusal = pathDetail(m.out, planErr.Error())
	}
	return nil
}

func split(data []byte) [][]byte {
	return splitMarkdown(data, false).units
}

func splitMarkdown(data []byte, omitSeparators bool) splitState {
	state := splitState{listIndent: -1, omitSeparators: omitSeparators}
	if len(data) == 0 {
		return state
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	frontMatterLines := frontMatterLength(lines)
	for i := range frontMatterLines {
		state.current = append(state.current, lines[i])
	}
	if frontMatterLines > 0 {
		state.flush()
	}
	for _, line := range lines[frontMatterLines:] {
		state.accept(line)
	}
	state.flush()
	return state
}

type splitState struct {
	omitSeparators bool
	units          [][]byte
	current        [][]byte
	activeFence    byte
	fenceSize      int
	fenceInList    bool
	listIndent     int
}

func frontMatterLength(lines [][]byte) int {
	if len(lines) == 0 || cleanLine(lines[0]) != "---" {
		return 0
	}
	for i := 1; i < len(lines); i++ {
		if cleanLine(lines[i]) == "---" {
			return i + 1
		}
	}
	return 0
}

func cleanLine(line []byte) string {
	return strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
}

func (s *splitState) flush() {
	if len(s.current) == 0 {
		return
	}
	s.units = append(s.units, bytes.Join(s.current, nil))
	s.current = nil
}

func (s *splitState) accept(line []byte) {
	text := cleanLine(line)
	if s.acceptFence(line, text) {
		return
	}
	if strings.TrimSpace(text) == "" {
		if !s.omitSeparators {
			s.acceptBlank(line)
		}
		return
	}
	if heading(text) {
		s.flush()
		s.current = append(s.current, line)
		s.flush()
		s.listIndent = -1
		return
	}
	s.acceptListOrParagraph(line, text)
}

func (s *splitState) acceptFence(line []byte, text string) bool {
	if s.activeFence != 0 {
		s.current = append(s.current, line)
		if closesFence(text, s.activeFence, s.fenceSize) {
			s.activeFence = 0
			if !s.fenceInList {
				s.flush()
				s.listIndent = -1
			}
		}
		return true
	}
	marker, size, indent, ok := opensFence(text)
	if !ok {
		return false
	}
	s.fenceInList = s.listIndent >= 0 && indent > 0
	if !s.fenceInList {
		s.flush()
	}
	s.current = append(s.current, line)
	s.activeFence, s.fenceSize = marker, size
	return true
}

func (s *splitState) acceptBlank(line []byte) {
	if len(s.current) > 0 {
		s.current = append(s.current, line)
		s.flush()
		return
	}
	if len(s.units) > 0 {
		s.units[len(s.units)-1] = append(s.units[len(s.units)-1], line...)
		return
	}
	s.current = append(s.current, line)
}

func (s *splitState) acceptListOrParagraph(line []byte, text string) {
	indent := len(text) - len(strings.TrimLeft(text, " \t"))
	isItem := listLine(text)
	if isItem && indent == 0 {
		s.flush()
		s.current = append(s.current, line)
		s.listIndent = indent
		return
	}
	if indent > 0 && s.listIndent >= 0 {
		s.current = append(s.current, line)
		return
	}
	if isItem {
		s.flush()
		s.current = append(s.current, line)
		s.listIndent = indent
		return
	}
	s.listIndent = -1
	s.current = append(s.current, line)
}

func opensFence(line string) (byte, int, int, bool) {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return 0, 0, indent, false
	}
	s := line[indent:]
	if len(s) < 3 || s[0] != '`' && s[0] != '~' {
		return 0, 0, indent, false
	}
	i := 0
	for i < len(s) && s[i] == s[0] {
		i++
	}
	if i < 3 || s[0] == '`' && strings.Contains(s[i:], "`") {
		return 0, 0, indent, false
	}
	return s[0], i, indent, true
}

func closesFence(line string, marker byte, size int) bool {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return false
	}
	s := line[indent:]
	i := 0
	for i < len(s) && s[i] == marker {
		i++
	}
	return i >= size && strings.TrimSpace(s[i:]) == ""
}

var headingRE = regexp.MustCompile(`^#{1,6}[ \t]+`)
var itemRE = regexp.MustCompile(`^(?:[-*][ \t]+|[0-9]+\.[ \t]+)`)

func heading(s string) bool  { return headingRE.MatchString(s) }
func listLine(s string) bool { return itemRE.MatchString(strings.TrimLeft(s, " \t")) }
func slug(b []byte) string {
	s := strings.TrimSpace(string(b))
	s = strings.TrimLeft(s, "#*-0123456789. \t")
	out := strings.Builder{}
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
			dash = false
		} else if !dash && out.Len() > 0 {
			out.WriteByte('-')
			dash = true
		}
	}
	value := strings.Trim(out.String(), "-")
	if len(value) > 48 {
		runes := []rune(value)
		for len(string(runes)) > 48 {
			runes = runes[:len(runes)-1]
		}
		value = strings.TrimRight(string(runes), "-")
	}
	return value
}
func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func fragmentHeader(raw []byte) []byte {
	return rawFragmentHeader(raw)
}

func rawFragmentHeader(raw []byte) []byte {
	if !bytes.HasPrefix(raw, []byte("---\n")) {
		return nil
	}
	for offset := 4; offset < len(raw); {
		relEnd := bytes.IndexByte(raw[offset:], '\n')
		if relEnd < 0 {
			return nil
		}
		end := offset + relEnd
		if bytes.Equal(raw[offset:end], []byte("---")) {
			return append([]byte(nil), raw[:end+1]...)
		}
		offset = end + 1
	}
	return nil
}

// normalizeFragment returns canonical required-key order when the four keys
// are present exactly once. Other header lines retain their relative order.
// Findings are returned separately so only check decides whether to print them.
func normalizeFragment(raw []byte) ([]byte, []string, bool) {
	header := rawFragmentHeader(raw)
	if len(header) == 0 {
		return raw, nil, false
	}
	lines := bytes.SplitAfter(header, []byte("\n"))
	if len(lines) < len(fragmentRequiredHeaderFields)+2 {
		return raw, nil, false
	}
	fields := make(map[string][]byte, len(fragmentRequiredHeaderFields))
	got := make([]string, 0, len(fragmentRequiredHeaderFields))
	var findings []string
	for _, line := range lines[1 : len(fragmentRequiredHeaderFields)+1] {
		content := bytes.TrimSuffix(line, []byte("\n"))
		key, _, ok := fragmentHeaderField(string(content))
		if !ok {
			return raw, nil, false
		}
		required := key + ":"
		if !fragmentHeaderFieldKey(required) {
			return raw, nil, false
		}
		_, rawValue, _ := bytes.Cut(content, []byte(":"))
		if len(rawValue) > 0 && rawValue[0] != ' ' {
			return raw, nil, false
		}
		if fields[required] != nil {
			return raw, nil, false
		}
		fields[required] = line
		got = append(got, key)
	}
	extraLines := append([][]byte(nil), lines[1+len(fragmentRequiredHeaderFields):len(lines)-1]...)
	invalidKind := false
	for i, line := range extraLines {
		value, isKind := fragmentKindField(string(bytes.TrimSuffix(line, []byte("\n"))))
		if isKind && value != "" && !slices.Contains(fragmentKinds, value) {
			findings = append(findings, fmt.Sprintf("fragment header has invalid вид %q (allowed: шаг, указатель, справка)", value))
			prefix := line[:bytes.Index(line, []byte("вид:"))]
			extraLines[i] = append(bytes.Clone(prefix), []byte("вид: справка\n")...)
			invalidKind = true
		}
	}
	for _, field := range fragmentRequiredHeaderFields {
		if fields[field] == nil {
			return raw, findings, false
		}
	}
	want := make([]string, len(fragmentRequiredHeaderFields))
	for i, field := range fragmentRequiredHeaderFields {
		want[i] = strings.TrimSuffix(field, ":")
	}
	reordered := !slices.Equal(got, want)
	if !reordered && !invalidKind {
		return raw, findings, false
	}
	if reordered {
		findings = append(findings, fmt.Sprintf("fragment header keys are out of order (got %s; want %s)", strings.Join(got, ", "), strings.Join(want, ", ")))
	}
	canonical := make([][]byte, 0, len(lines))
	canonical = append(canonical, lines[0])
	for _, field := range fragmentRequiredHeaderFields {
		canonical = append(canonical, fields[field])
	}
	canonical = append(canonical, extraLines...)
	canonical = append(canonical, lines[len(lines)-1])
	normalizedHeader := bytes.Join(canonical, nil)
	normalized := append(bytes.Clone(normalizedHeader), raw[len(header):]...)
	return normalized, findings, true
}

func replaceHeaderID(header []byte, id string) []byte {
	lines := bytes.SplitAfter(header, []byte("\n"))
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("id: ")) {
			lines[i] = []byte("id: " + id + "\n")
			break
		}
	}
	return bytes.Join(lines, nil)
}

func fragmentHeaderOutOfOrder(b []byte) bool {
	_, findings, _ := normalizeFragment(b)
	for _, finding := range findings {
		if strings.HasPrefix(finding, "fragment header keys are out of order") {
			return true
		}
	}
	return false
}

func fragmentBody(b []byte) ([]byte, error) {
	if !bytes.HasPrefix(b, []byte("---\n")) {
		return nil, errors.New("invalid fragment header: expected opening ---")
	}
	lines := bytes.SplitAfter(b[4:], []byte("\n"))
	want := fragmentRequiredHeaderFields
	if fragmentHeaderOutOfOrder(b) {
		return nil, errors.New("invalid fragment header: keys out of order")
	}
	for i, key := range want {
		if i >= len(lines) {
			return nil, fmt.Errorf("invalid fragment header: missing %s", key)
		}
		line := strings.TrimSuffix(string(lines[i]), "\n")
		if !strings.HasPrefix(line, key+" ") && line != key {
			return nil, fmt.Errorf("invalid fragment header: expected %s", key)
		}
	}
	if len(lines) <= len(want) {
		return nil, errors.New("invalid fragment header: missing closing ---")
	}
	closeAt := len(want)
	if closeAt < len(lines) && strings.TrimSpace(string(lines[closeAt])) == "тип: правило" {
		closeAt++
	}
	for closeAt < len(lines) {
		line := strings.TrimSpace(string(lines[closeAt]))
		if value, isKind := fragmentKindField(line); isKind && value != "" && !slices.Contains(fragmentKinds, value) {
			return nil, errors.New("invalid fragment header: invalid вид")
		}
		if optionalFragmentField(line) {
			closeAt++
			continue
		}
		break
	}
	if closeAt < len(lines) && strings.TrimSpace(string(lines[closeAt])) == "draft: true" {
		closeAt++
	}
	if closeAt >= len(lines) || string(lines[closeAt]) != "---\n" {
		return nil, errors.New("invalid fragment header: expected closing ---")
	}
	consumed := 4
	for _, line := range lines[:closeAt+1] {
		consumed += len(line)
	}
	return b[consumed:], nil
}

var fragmentRequiredHeaderFields = []string{"id:", "цель:", "основание:", "снять_когда:"}

func fragmentHeaderFieldKey(key string) bool {
	switch key {
	case "id:", "цель:", "основание:", "снять_когда:":
		return true
	default:
		return false
	}
}

func optionalFragmentField(line string) bool {
	if value, isKind := fragmentKindField(line); isKind {
		return value == "" || slices.Contains(fragmentKinds, value)
	}
	for _, prefix := range []string{"код: ", "код_sha256: ", "текст_sha256: ", "переопределяет: ", "переопределяет_sha256: ", "переопределяет_обрыв: "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return line == "запись: true"
}

var fragmentKinds = []string{"шаг", "указатель", "справка"}

func fragmentHeaderWarnings(path string, raw []byte) []string {
	_, findings, _ := normalizeFragment(raw)
	warnings := make([]string, len(findings))
	for i, finding := range findings {
		warnings[i] = path + ": " + finding
	}
	return warnings
}

func fragmentKindField(line string) (string, bool) {
	field, value, ok := strings.Cut(strings.TrimSpace(line), ":")
	if !ok || field != "вид" {
		return "", false
	}
	return strings.TrimSpace(value), true
}

func fragmentHeaderField(line string) (string, string, bool) {
	field, value, ok := strings.Cut(line, ":")
	if !ok {
		return "", "", false
	}
	return field, strings.TrimSpace(value), true
}

func ruleFieldWarnings(codex, path string, raw []byte, extraRoots ...string) ([]string, error) {
	values := fragmentHeaderValues(raw)
	header := fragmentHeader(raw)
	body := raw[len(header):]
	var warnings []string
	basisWarnings, err := basisPathWarnings(codex, path, values["основание"], extraRoots...)
	warnings = append(warnings, basisWarnings...)
	if reference := positionalReferenceInFragment(raw, values, header); reference != "" {
		warnings = append(warnings, fmt.Sprintf("%s: ссылка по положению «%s» — назови цель по смыслу", path, reference))
	}
	if fragmentIsRuleByFields(raw, body, values) {
		warnings = append(warnings, ruleOnlyWarnings(path, body, values)...)
	}
	if len(header) > 0 && hasUserQuoteInText(body) {
		warnings = append(warnings, path+textQuoteWarning)
	}
	if len(header) > 0 {
		warnings = append(warnings, emptyBodyWarnings(path, body, values)...)
	}
	return warnings, err
}

// fragmentIsRuleByFields: not a heading, skill header or вид item, and marked тип: правило or with any nonempty rule field.
func fragmentIsRuleByFields(raw, body []byte, values map[string][]string) bool {
	if fragmentIsNotRule(raw, body) {
		return false
	}
	if len(values["тип"]) > 0 && values["тип"][len(values["тип"])-1] == "правило" {
		return true
	}
	for _, field := range []string{"цель", "основание", "снять_когда"} {
		if nonemptyHeaderValue(values, field) {
			return true
		}
	}
	return false
}

// ruleOnlyWarnings are the field warnings of a rule: empty or restating цель, empty основание, and the permanent-rule form of снять_когда.
func ruleOnlyWarnings(path string, body []byte, values map[string][]string) []string {
	var warnings []string
	if !nonemptyHeaderValue(values, "цель") {
		warnings = append(warnings, fmt.Sprintf("%s: rule has empty цель", path))
	} else if goalRestatesBody(values["цель"][len(values["цель"])-1], body) {
		warnings = append(warnings, path+goalRestatesWarning)
	}
	if !nonemptyHeaderValue(values, "основание") {
		warnings = append(warnings, fmt.Sprintf("%s: rule has empty основание", path))
	}
	if nonemptyHeaderValue(values, "снять_когда") {
		warnings = append(warnings, permanentRuleWarnings(path, values["снять_когда"][len(values["снять_когда"])-1])...)
	}
	return warnings
}

// emptyBodyWarnings reports a fragment whose header is followed by no text; one without fields and with only blank lines is a separator.
func emptyBodyWarnings(path string, body []byte, values map[string][]string) []string {
	if len(bytes.TrimSpace(body)) > 0 {
		return nil
	}
	if len(body) > 0 && !fragmentHasHeaderFields(values) {
		return []string{path + blankSeparatorWarning}
	}
	return []string{path + emptyFragmentWarning}
}

// permanentRuleWarnings checks a снять_когда that declares the rule permanent.
// The accepted form is «не снимается — <почему одной фразой>»; such a rule gets
// the hidden permanentRuleNote that only feeds the summary count. A bare «не снимается»
// and one followed only by generic words («суждение», «страховка», «кодом», «принцип»)
// name no reason; «не снимается, пока X» and «пока X — не снимается» are removal
// conditions written as a permanent rule. Inside a longer value («<часть> не снимается: это страховка.»)
// only a generic reason is reported, and the rule is then counted as permanent too.
func permanentRuleWarnings(path, removal string) []string {
	lower := strings.ToLower(strings.TrimSpace(removal))
	at := permanentRulePhraseIndex(lower)
	if at < 0 {
		return nil
	}
	words := removalWords(lower[at+len(permanentRulePrefix):])
	if at > 0 {
		if before := removalWords(lower[:at]); len(before) > 0 && before[0] == "пока" {
			return []string{path + untilRemovalWarning}
		}
		if len(words) > 0 && genericRemovalReason(words) {
			return []string{path + permanentRuleNote, path + genericRemovalWarning}
		}
		return nil
	}
	if len(words) > 0 && words[0] == "пока" {
		return []string{path + untilRemovalWarning}
	}
	warnings := []string{path + permanentRuleNote}
	if len(words) == 0 {
		return append(warnings, path+bareRemovalWarning)
	}
	if genericRemovalReason(words) {
		return append(warnings, path+genericRemovalWarning)
	}
	return warnings
}

// permanentRulePhraseIndex is the byte index of the first «не снимается» standing as whole words in lower, or -1.
func permanentRulePhraseIndex(lower string) int {
	for offset := 0; ; {
		i := strings.Index(lower[offset:], permanentRulePrefix)
		if i < 0 {
			return -1
		}
		at := offset + i
		before, _ := utf8.DecodeLastRuneInString(lower[:at])
		after, _ := utf8.DecodeRuneInString(lower[at+len(permanentRulePrefix):])
		if (at == 0 || !isRemovalWordRune(before)) && !isRemovalWordRune(after) {
			return at
		}
		offset = at + len(permanentRulePrefix)
	}
}

func isRemovalWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func removalWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !isRemovalWordRune(r) })
}

func genericRemovalReason(words []string) bool {
	for _, word := range words {
		if !genericRemovalWords[word] {
			return false
		}
	}
	return true
}

const permanentRulePrefix = "не снимается"

// genericRemovalWords make up a reason that fits any permanent rule and so explains none.
var genericRemovalWords = map[string]bool{"суждение": true, "страховка": true, "кодом": true, "принцип": true, "или": true, "и": true, "это": true}

func fragmentIsNotRule(raw, body []byte) bool {
	values := fragmentHeaderValues(raw)
	if nonemptyHeaderValue(values, "вид") {
		return true
	}
	lines := bytes.Split(body, []byte("\n"))
	if bodyIsHeadingsOnly(body) {
		return true
	}
	first, firstIndex := "", -1
	for i, rawLine := range lines {
		if line := strings.TrimSpace(string(rawLine)); line != "" {
			first = line
			firstIndex = i
			break
		}
	}
	if first != "---" {
		return false
	}
	name, description, closed := false, false, false
	for _, rawLine := range lines[firstIndex+1:] {
		line := strings.TrimSpace(string(rawLine))
		if line == "---" {
			closed = true
			break
		}
		if strings.HasPrefix(line, "name:") {
			name = true
		}
		if strings.HasPrefix(line, "description:") {
			description = true
		}
	}
	if !closed || !name || !description {
		return false
	}
	for _, rawLine := range lines[firstIndex+1:] {
		line := strings.TrimSpace(string(rawLine))
		if line == "---" {
			closed = false
			continue
		}
		if !closed && line != "" && !heading(line) {
			return false
		}
	}
	return true
}

func bodyIsHeadingsOnly(body []byte) bool {
	seen := false
	for rawLine := range bytes.SplitSeq(body, []byte("\n")) {
		line := strings.TrimSpace(string(rawLine))
		if line == "" {
			continue
		}
		seen = true
		if !heading(line) {
			return false
		}
	}
	return seen
}

func conflictingRuleKindProblem(path string, raw []byte) string {
	values := fragmentHeaderValues(raw)
	body, err := fragmentBody(raw)
	if len(values["тип"]) == 0 || values["тип"][len(values["тип"])-1] != "правило" {
		return ""
	}
	if nonemptyHeaderValue(values, "вид") {
		return fmt.Sprintf("%s: fragment header cannot combine тип: правило and non-empty вид", path)
	}
	if err == nil && bodyIsHeadingsOnly(body) {
		return fmt.Sprintf("%s: fragment header cannot combine тип: правило and a headings-only body", path)
	}
	return ""
}

func sameCleanPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	resolvedA, errA := resolvedPath(a)
	resolvedB, errB := resolvedPath(b)
	return errA == nil && errB == nil && resolvedA == resolvedB
}

// resolvedPath is the absolute path with symlinks resolved, so the journal named through a link is still the journal;
// a path that does not exist yet stays absolute.
func resolvedPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	}
	return abs, nil
}

// Rule field and text warnings of lex check, as they follow the fragment path.
const (
	emptyGoalWarning           = ": rule has empty цель"
	goalRestatesWarning        = ": цель пересказывает пункт"
	positionalReferenceWarning = ": ссылка по положению"
	itemHasNoFieldsWarning     = ": item has no fields"
	emptyBasisWarning          = ": rule has empty основание"
	textQuoteWarning           = ": цитата пользователя в тексте, место ей — основание"
	bareRemovalWarning         = ": снять_когда «не снимается» без причины — пиши «не снимается — <почему одной фразой>»"
	genericRemovalWarning      = ": снять_когда «не снимается» с общей причиной без пояснения — пиши «не снимается — <почему одной фразой>»"
	untilRemovalWarning        = ": снять_когда «не снимается, пока X» — это условие снятия, пиши голым условием X"
	basisPathWarning           = ": не найдена ссылка в основании"
	emptyFragmentWarning       = ": фрагмент с шапкой и пустым текстом — допиши текст или убери фрагмент из манифеста"
	blankSeparatorWarning      = ": фрагмент без полей из одних пустых строк — перенеси пустую строку в соседний фрагмент, потом убери этот"
	// permanentRuleNote is not printed by lex check: it only counts permanent rules in the summary.
	permanentRuleNote = ": постоянное правило"
)

func isRuleBasisWarning(warning string) bool {
	return strings.Contains(warning, emptyGoalWarning) ||
		strings.Contains(warning, goalRestatesWarning) ||
		strings.Contains(warning, positionalReferenceWarning) ||
		strings.Contains(warning, emptyBasisWarning) ||
		strings.Contains(warning, textQuoteWarning) ||
		strings.Contains(warning, bareRemovalWarning) ||
		strings.Contains(warning, genericRemovalWarning) ||
		strings.Contains(warning, untilRemovalWarning) ||
		strings.Contains(warning, basisPathWarning) ||
		strings.Contains(warning, emptyFragmentWarning) ||
		strings.Contains(warning, blankSeparatorWarning) ||
		strings.HasSuffix(warning, permanentRuleNote)
}

// IsPermanentRuleNote reports the summary-only entry that lex check does not print.
func IsPermanentRuleNote(warning string) bool {
	return strings.HasSuffix(warning, permanentRuleNote)
}

// RuleWarningSummary returns the closing line of lex check: how many warnings of each rule kind there are.
func RuleWarningSummary(warnings []string) string {
	basis, quote, goal, restates, positional, basisPaths := 0, 0, 0, 0, 0, 0
	bare, generic, until, empty, separators, permanent, overRole := 0, 0, 0, 0, 0, 0, 0
	roleBudgetConfigured := false
	items := make(map[string]bool)
	for _, warning := range warnings {
		if warning == roleBudgetEnabledNote {
			roleBudgetConfigured = true
			continue
		}
		if strings.HasSuffix(warning, roleBudgetWarning) {
			overRole++
			continue
		}
		switch {
		case strings.HasSuffix(warning, itemHasNoFieldsWarning):
			items[strings.TrimSuffix(warning, itemHasNoFieldsWarning)] = true
		case strings.Contains(warning, emptyGoalWarning):
			goal++
		case strings.Contains(warning, goalRestatesWarning):
			restates++
		case strings.Contains(warning, positionalReferenceWarning):
			positional++
		case strings.Contains(warning, basisPathWarning):
			basisPaths++
		case strings.Contains(warning, emptyBasisWarning):
			basis++
		case strings.Contains(warning, textQuoteWarning):
			quote++
		case strings.HasSuffix(warning, permanentRuleNote):
			permanent++
		case strings.Contains(warning, bareRemovalWarning):
			bare++
		case strings.Contains(warning, genericRemovalWarning):
			generic++
		case strings.Contains(warning, untilRemovalWarning):
			until++
		case strings.Contains(warning, emptyFragmentWarning):
			empty++
		case strings.Contains(warning, blankSeparatorWarning):
			separators++
		}
	}
	summary := fmt.Sprintf("правил без основания: %d; фрагментов с цитатой пользователя в тексте: %d; правил без цели: %d; пунктов без полей: %d; цель пересказывает пункт: %d; ссылок по положению: %d; битых ссылок в основании: %d; постоянных правил: %d, из них без причины: %d, с общей причиной: %d; «не снимается, пока»: %d; пустых фрагментов: %d; пустых разделителей: %d", basis, quote, goal, len(items), restates, positional, basisPaths, permanent, bare, generic, until, empty, separators)
	if roleBudgetConfigured {
		summary += fmt.Sprintf("; сборок сверх предела роли: %d", overRole)
	}
	return summary
}

var positionalReferenceTokenRE = regexp.MustCompile(`[\p{L}\p{N}_]+|[«»“”„\x60]`)

func positionalReferenceInFragment(raw []byte, values map[string][]string, header []byte) string {
	texts := []string{string(raw[len(header):])}
	for _, field := range []string{"цель", "снять_когда"} {
		if fieldValues := values[field]; len(fieldValues) > 0 {
			texts = append(texts, fieldValues[len(fieldValues)-1])
		}
	}
	for _, text := range texts {
		if reference := positionalReference(text); reference != "" {
			return reference
		}
	}
	return ""
}

// positionalReference returns one reference to a neighboring text unit: units are scanned from the last to the first, so with several references the last one is reported.
func positionalReference(text string) string {
	visible := positionalReferenceVisibleText(text)
	tokens := positionalReferenceTokenRE.FindAllStringIndex(visible, -1)
	word := make([]string, len(tokens))
	for i, bounds := range tokens {
		word[i] = strings.ToLower(visible[bounds[0]:bounds[1]])
	}
	for unitIndex := len(word) - 1; unitIndex >= 0; unitIndex-- {
		unit := word[unitIndex]
		if !isPositionalTextUnit(unit) {
			continue
		}
		if reference := positionalReferenceAfterUnit(text, visible, tokens, word, unitIndex); reference != "" {
			return reference
		}
		if reference := positionalAdjectiveBeforeUnit(text, visible, tokens, word, unitIndex); reference != "" {
			return reference
		}
	}
	return ""
}

func positionalReferenceAfterUnit(text, visible string, tokens [][]int, words []string, unitIndex int) string {
	end := min(unitIndex+4, len(words)-1)
	for directionIndex := unitIndex + 1; directionIndex <= end; directionIndex++ {
		if !isPositionalAdverb(words[directionIndex]) {
			continue
		}
		if !positionalReferenceGap(visible, tokens[unitIndex][1], tokens[directionIndex][0]) {
			continue
		}
		start := tokens[unitIndex][0]
		if unitIndex > 0 && isPositionalPreposition(words[unitIndex-1]) && positionalReferenceGap(visible, tokens[unitIndex-1][1], start) {
			start = tokens[unitIndex-1][0]
		}
		return positionalReferenceText(text[start:tokens[directionIndex][1]])
	}
	return ""
}

func positionalAdjectiveBeforeUnit(text, visible string, tokens [][]int, words []string, unitIndex int) string {
	if unitIndex == 0 || strings.HasPrefix(words[unitIndex], "шаг") || !isPositionalAdjective(words[unitIndex-1]) || !positionalReferenceGap(visible, tokens[unitIndex-1][1], tokens[unitIndex][0]) {
		return ""
	}
	start := tokens[unitIndex-1][0]
	if unitIndex > 1 && isPositionalPreposition(words[unitIndex-2]) && positionalReferenceGap(visible, tokens[unitIndex-2][1], start) {
		start = tokens[unitIndex-2][0]
	}
	return positionalReferenceText(text[start:tokens[unitIndex][1]])
}

func positionalReferenceGap(text string, start, end int) bool {
	for _, r := range text[start:end] {
		if r == '\n' || r == '\r' {
			return false
		}
		if !unicode.IsSpace(r) && !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}

func positionalReferenceText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func positionalReferenceVisibleText(text string) string {
	visible := []byte(text)
	for i := 0; i < len(text); {
		open, close := "", ""
		switch {
		case strings.HasPrefix(text[i:], "«"):
			open, close = "«", "»"
		case strings.HasPrefix(text[i:], "„"):
			open, close = "„", "“"
		case strings.HasPrefix(text[i:], "“"):
			open, close = "“", "”"
		case text[i] == '`':
			open, close = "`", "`"
		}
		if open == "" {
			i++
			continue
		}
		end := strings.Index(text[i+len(open):], close)
		if end < 0 {
			i += len(open)
			continue
		}
		end += len(open) + len(close)
		for j := i; j < i+end; j++ {
			if visible[j] != '\n' && visible[j] != '\r' {
				visible[j] = '.'
			}
		}
		i += end
	}
	return string(visible)
}

func isPositionalTextUnit(word string) bool {
	for _, prefix := range []string{"строк", "пункт", "абзац", "раздел", "правил", "шаг"} {
		if strings.HasPrefix(word, prefix) {
			return true
		}
	}
	return false
}

func isPositionalAdverb(word string) bool {
	return word == "выше" || word == "ниже"
}

func isPositionalAdjective(word string) bool {
	return strings.HasPrefix(word, "предыдущ") || strings.HasPrefix(word, "следующ")
}

func isPositionalPreposition(word string) bool {
	return word == "по" || word == "в" || word == "на" || word == "из" || word == "к" || word == "с"
}

// goalRestatesBody reports a restatement when at least two meaningful goal stems
// occur in one body sentence and cover at least half of the goal stems.
func goalRestatesBody(goal string, body []byte) bool {
	goalStems := meaningfulStems(goal)
	if len(goalStems) < 2 {
		return false
	}
	for _, sentence := range strings.FieldsFunc(string(body), func(r rune) bool {
		return r == '.' || r == ';' || r == '!' || r == '?' || r == '\n' || r == '\r'
	}) {
		bodyStems := meaningfulStems(sentence)
		common := 0
		for stem := range goalStems {
			if bodyStems[stem] {
				common++
			}
		}
		if common >= 2 && float64(common)/float64(len(goalStems)) >= 0.5 {
			return true
		}
	}
	return false
}

func meaningfulStems(text string) map[string]bool {
	stems := make(map[string]bool)
	for _, token := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
		stem := ruleWordStem(token)
		if len([]rune(stem)) < 3 || ruleStemStopWords[stem] {
			continue
		}
		stems[stem] = true
	}
	return stems
}

var ruleStemStopWords = map[string]bool{
	"этот": true, "который": true, "чтобы": true, "сам": true, "свой": true,
	"быть": true, "если": true, "когда": true, "также": true, "можно": true,
}

func ruleWordStem(word string) string {
	// Strip common Russian inflections so forms such as «пишется» and «пиши»
	// share «пиш», and «самим пользователем» matches «сам пользователь».
	suffixes := []string{"ившись", "ывшись", "ующими", "енными", "аться", "яться", "ётся", "ется", "ится", "ались", "ились", "ывать", "ивать", "овать", "евать", "енный", "анная", "енное", "ого", "ему", "ыми", "ими", "ами", "ями", "ать", "ять", "ить", "еть", "ешь", "ишь", "ете", "ите", "ала", "яли", "или", "али", "ом", "ем", "ым", "им", "ой", "ый", "ий", "ое", "ая", "яя", "ые", "ие", "а", "я", "ы", "и", "ь", "ю", "у", "е", "о"}
	for _, suffix := range suffixes {
		if strings.HasSuffix(word, suffix) && len([]rune(word))-len([]rune(suffix)) >= 3 {
			word = strings.TrimSuffix(word, suffix)
			break
		}
	}
	runes := []rune(word)
	if len(runes) > 5 {
		return string(runes[:5])
	}
	return word
}

func fragmentHasNoFields(raw, body []byte) bool {
	if fragmentIsNotRule(raw, body) {
		return false
	}
	values := fragmentHeaderValues(raw)
	for _, field := range []string{"цель", "основание", "снять_когда", "тип", "вид"} {
		if nonemptyHeaderValue(values, field) {
			return false
		}
	}
	body = bodyAfterFrontMatter(body)
	return containsListItem(body)
}

// fragmentHasHeaderFields reports a nonempty цель, основание, снять_когда, тип or вид.
func fragmentHasHeaderFields(values map[string][]string) bool {
	for _, field := range []string{"цель", "основание", "снять_когда", "тип", "вид"} {
		if nonemptyHeaderValue(values, field) {
			return true
		}
	}
	return false
}

func nonemptyHeaderValue(values map[string][]string, field string) bool {
	return len(values[field]) > 0 && values[field][len(values[field])-1] != ""
}

func containsListItem(body []byte) bool {
	inFence := false
	for line := range bytes.SplitSeq(body, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if bytes.HasPrefix(trimmed, []byte("```")) {
			inFence = !inFence
			continue
		}
		if inFence || !bytes.Equal(line, bytes.TrimLeft(line, " \t")) {
			continue
		}
		if bytes.HasPrefix(line, []byte("- ")) {
			return true
		}
		i := 0
		for i < len(line) && line[i] >= '0' && line[i] <= '9' {
			i++
		}
		if i > 0 && i+2 <= len(line) && line[i] == '.' && line[i+1] == ' ' {
			return true
		}
	}
	return false
}

func bodyAfterFrontMatter(body []byte) []byte {
	lines := bytes.Split(body, []byte("\n"))
	first, firstIndex := "", -1
	for i, rawLine := range lines {
		if line := strings.TrimSpace(string(rawLine)); line != "" {
			first, firstIndex = line, i
			break
		}
	}
	if first != "---" {
		return body
	}
	hasKey := false
	for i := firstIndex + 1; i < len(lines); i++ {
		line := strings.TrimSpace(string(lines[i]))
		if line == "---" {
			if !hasKey {
				return body
			}
			return bytes.Join(lines[i+1:], []byte("\n"))
		}
		if key, _, ok := strings.Cut(line, ":"); ok && key != "" && !strings.ContainsAny(key, " \t-") {
			hasKey = true
		}
	}
	return body
}
func parseManifestLink(line string, m *manifest) (bool, error) {
	if strings.TrimSpace(line) == "" {
		return true, nil
	}
	if after, ok := strings.CutPrefix(line, "  - path: "); ok {
		value, err := strconv.Unquote(after)
		if err != nil {
			return false, fmt.Errorf("decode symlink path: %w", err)
		}
		m.links = append(m.links, outputLink{path: value, targetSet: false})
		return true, nil
	}
	if after, ok := strings.CutPrefix(line, "    target: "); ok && len(m.links) > 0 {
		if m.links[len(m.links)-1].targetSet {
			return false, fmt.Errorf("duplicate symlink target for %s", m.links[len(m.links)-1].path)
		}
		value, err := strconv.Unquote(after)
		if err != nil {
			return false, fmt.Errorf("decode symlink target: %w", err)
		}
		m.links[len(m.links)-1].target = value
		m.links[len(m.links)-1].targetSet = true
		return true, nil
	}
	return false, nil
}

func readManifest(path string) (manifest, error) {
	b, err := readCodexFile(path)
	if err != nil {
		return manifest{}, &manifestError{path: path, err: fmt.Errorf("read manifest: %w", err)}
	}
	return parseManifest(path, b)
}

func invalidManifestProblem(path string, err error) string {
	var manifestErr *manifestError
	if errors.As(err, &manifestErr) {
		return manifestErr.path + ": invalid manifest: " + manifestErr.err.Error()
	}
	return path + ": invalid manifest: " + err.Error()
}

func parseManifest(path string, b []byte) (manifest, error) {
	m := manifest{fragmentHashes: map[string]string{}}
	section := ""
	for line := range strings.SplitSeq(string(b), "\n") {
		next, err := parseManifestLine(line, section, &m)
		if err != nil {
			return m, &manifestError{path: path, err: err}
		}
		section = next
	}
	if m.out == "" || m.hash == "" {
		return m, &manifestError{path: path, err: errors.New("manifest requires out and source_sha256")}
	}
	for _, link := range m.links {
		if !filepath.IsAbs(link.path) || link.target == "" || !link.targetSet {
			return m, &manifestError{path: path, err: errors.New("manifest link requires an absolute path and target")}
		}
	}
	return m, nil
}

func parseManifestLine(line, section string, m *manifest) (string, error) {
	if strings.HasPrefix(line, "links:") && line != "links:" {
		return section, fmt.Errorf("invalid links section %q", line)
	}
	if line == "parts:" || line == "fragment_sha256:" || line == "links:" {
		return strings.TrimSuffix(line, ":"), nil
	}
	switch section {
	case "parts":
		return section, parseManifestPart(line, m)
	case "links":
		handled, err := parseManifestLink(line, m)
		if err != nil {
			return section, err
		}
		if !handled {
			return section, fmt.Errorf("invalid links entry %q", line)
		}
	case "fragment_sha256":
		return section, parseManifestHash(line, m)
	default:
		return section, parseManifestFields(line, m)
	}
	return section, nil
}

func parseManifestPart(line string, m *manifest) error {
	after, ok := strings.CutPrefix(line, "  - ")
	if !ok {
		return nil
	}
	id, err := strconv.Unquote(strings.TrimSpace(after))
	if err != nil {
		return fmt.Errorf("decode part id: %w", err)
	}
	m.parts = append(m.parts, id)
	return nil
}

func parseManifestHash(line string, m *manifest) error {
	if !strings.HasPrefix(line, "  ") {
		return nil
	}
	key, value, ok := strings.Cut(strings.TrimLeft(line, " "), ": ")
	if !ok {
		return fmt.Errorf("invalid fragment_sha256 entry %q", line)
	}
	id, err := strconv.Unquote(key)
	if err != nil {
		return fmt.Errorf("decode fragment hash id: %w", err)
	}
	if value != "" {
		m.fragmentHashes[id] = value
	}
	return nil
}

func parseManifestFields(line string, m *manifest) error {
	if after, ok := strings.CutPrefix(line, "out: "); ok {
		value, err := strconv.Unquote(after)
		if err != nil {
			return fmt.Errorf("decode output path: %w", err)
		}
		m.out = value
	}
	if after, ok := strings.CutPrefix(line, "source_sha256: "); ok {
		m.hash = after
	}
	if after, ok := strings.CutPrefix(line, "built_sha256: "); ok {
		m.builtHash = after
	}
	if after, ok := strings.CutPrefix(line, "header: "); ok {
		m.header = after == "true"
	}
	if after, ok := strings.CutPrefix(line, "purpose: "); ok {
		m.purposeOff = after == "false"
	}
	return nil
}
func firstDiff(a, b []byte) (int, string, string) {
	aa := bytes.Split(a, []byte("\n"))
	bb := bytes.Split(b, []byte("\n"))
	n := max(len(bb), len(aa))
	for i := range n {
		var x, y []byte
		if i < len(aa) {
			x = aa[i]
		}
		if i < len(bb) {
			y = bb[i]
		}
		if !bytes.Equal(x, y) {
			return i + 1, string(x), string(y)
		}
	}
	return n, "", ""
}
func trunc(s string) string {
	if len([]rune(s)) > 120 {
		return string([]rune(s)[:120])
	}
	return s
}
