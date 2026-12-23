package lex

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeMovedChunkAndParseFragmentNumberEdges(t *testing.T) {
	if got := normalizeMovedChunk([]byte("\n\n"), true); len(got) != 0 {
		t.Fatalf("empty moved chunk = %q", got)
	}
	for _, input := range []string{"x", "999999999999999999999999999999999999"} {
		if n, ok := parseFragmentNumber(input); ok || n != 0 {
			t.Errorf("parseFragmentNumber(%q) = %d, %t", input, n, ok)
		}
	}
}

func TestCheckInvalidViewNamesField(t *testing.T) {
	codex, _, m := ticketFixture(t, "body\n")
	path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	raw := mustRead(t, path)
	mustWrite(t, path, bytes.Replace(raw, []byte("снять_когда: \n"), []byte("снять_когда: \nвид: неизвестный\n"), 1))
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "invalid вид") {
		t.Fatalf("check = %v, warnings %v; want invalid вид warning", err, warnings)
	}
}

func TestAbsorbRefusesStalePurposeWithoutWrites(t *testing.T) {
	codex, out, mp, m := purposeFixture(t, "- item\n")
	purposeSet(t, codex, true)
	purposeFragment(t, codex, mp, m, 0, "reason")
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	purposeSet(t, codex, false)
	// Keep the generated purpose marker in the output after printing was disabled.
	if !strings.Contains(purposeRead(t, out), purposeMarker) {
		t.Fatal("fixture has no stale purpose line")
	}
	before := writerFileHashes(t, filepath.Dir(codex))
	err := Absorb(codex, out, AbsorbOptions{Force: true})
	if err == nil || !strings.Contains(err.Error(), "purpose line remains") {
		t.Fatalf("absorb error = %v, want stale purpose refusal", err)
	}
	if got := writerFileHashes(t, filepath.Dir(codex)); !maps.Equal(before, got) {
		t.Fatal("absorb changed files after refusing stale purpose")
	}
}

func TestStatusAdviceForChangedFragmentsCanBeExecuted(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- first\n\n- second\n", "basis", "basis")
	m := mustReadManifest(t, manifestOf(t, codex, "rules.md"))
	frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	raw := mustRead(t, frag)
	mustWrite(t, frag, bytes.Replace(raw, []byte("- first"), []byte("- edited"), 1))
	mustWrite(t, out, []byte("- file edit\n- second\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Command, "lex absorb --force --codex ") {
		t.Fatalf("status = %+v, %v; want force absorb advice", entries, err)
	}
	// Execute the advised command's operation with its decoded force flag and source path.
	if err := Absorb(codex, out, AbsorbOptions{Force: true}); err != nil {
		t.Fatalf("status-advised absorb: %v", err)
	}
	if err := Build(codex, true); err != nil {
		t.Fatalf("build after advised absorb: %v", err)
	}
	if got := purposeRead(t, out); !strings.Contains(got, "file edit") {
		t.Fatalf("output after advised absorb = %q", got)
	}
}

func TestStatusSharedAdviceAndPurposeRefusal(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- first\n", "basis")
	m := mustReadManifest(t, manifestOf(t, codex, "rules.md"))
	other := filepath.Join(filepath.Dir(out), "other.md")
	mustWrite(t, other, mustRead(t, out))
	m.out = other
	if err := writeManifest(filepath.Join(codex, "manifest", "other.md.yaml"), m, m.links); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- changed\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Command, "--shared") || entries[0].SharedHint == "" {
		t.Fatalf("shared status = %+v, %v", entries, err)
	}
}

func TestStatusRecommendsAndExecutesAbsorb(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- original\n", "basis")
	mustWrite(t, out, []byte("- edited in file\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Command, "lex absorb --codex ") {
		t.Fatalf("status = %+v, %v; want ordinary absorb advice", entries, err)
	}
	args := strings.Fields(entries[0].Command)
	for i := range args {
		args[i] = strings.Trim(args[i], `"`)
	}
	command := exec.Command("go", append([]string{"run", "../../cmd/lex"}, args[1:]...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("run advised command %q: %v\n%s", entries[0].Command, err, output)
	}
	if got := string(mustRead(t, out)); !strings.Contains(got, "edited in file") {
		t.Fatalf("output after advised command = %q", got)
	}
}

func TestStatusChangedLegacySourceNamesBothConflictChoices(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- original\n", "basis")
	manifestPath := manifestOf(t, codex, "rules.md")
	m := mustReadManifest(t, manifestPath)
	m.builtHash = ""
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	mustWrite(t, frag, bytes.Replace(mustRead(t, frag), []byte("- original"), []byte("- fragment edit"), 1))
	mustWrite(t, out, []byte("- file edit\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].ConflictSummary, "recorded source") || !strings.HasPrefix(entries[0].KeepFragments, "lex build --force --codex ") {
		t.Fatalf("status = %+v, %v; want both legacy conflict choices", entries, err)
	}
}

func TestStatusSharedForceAdviceAndPurposeRefusal(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- original\n", "basis")
	m := mustReadManifest(t, manifestOf(t, codex, "rules.md"))
	other := filepath.Join(filepath.Dir(out), "other.md")
	mustWrite(t, other, mustRead(t, out))
	m.out = other
	if err := writeManifest(filepath.Join(codex, "manifest", "other.md.yaml"), m, m.links); err != nil {
		t.Fatal(err)
	}
	frag := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	mustWrite(t, frag, bytes.Replace(mustRead(t, frag), []byte("- original"), []byte("- fragment edit"), 1))
	mustWrite(t, out, []byte("- file edit\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Command, "absorb --force --shared") || entries[0].SharedHint == "" {
		t.Fatalf("shared force status = %+v, %v", entries, err)
	}

	codex, out, mp, m := purposeFixture(t, "- original\n")
	purposeSet(t, codex, true)
	purposeFragment(t, codex, mp, m, 0, "old purpose")
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	sharedOut := filepath.Join(filepath.Dir(out), "other.md")
	mustWrite(t, sharedOut, mustRead(t, out))
	shared := m
	shared.out = sharedOut
	if err := writeManifest(filepath.Join(codex, "manifest", "other.md.yaml"), shared, shared.links); err != nil {
		t.Fatal(err)
	}
	frag = filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	mustWrite(t, frag, bytes.Replace(mustRead(t, frag), []byte("цель: old purpose"), []byte("цель: changed purpose"), 1))
	mustWrite(t, out, append(mustRead(t, out), []byte("- manual edit\n")...))
	entries, err = StatusWithHome(codex, filepath.Dir(codex))
	var refusal *StatusEntry
	for i := range entries {
		if entries[i].Output == out {
			refusal = &entries[i]
			break
		}
	}
	if err != nil || refusal == nil || refusal.Command != "" || !strings.Contains(refusal.Refusal, "purpose") {
		t.Fatalf("purpose refusal status = %+v, %v", entries, err)
	}
}

func TestFragmentBodyAcceptsEmptyViewField(t *testing.T) {
	got, err := fragmentBody([]byte("---\nid: rules.md/part-1\nцель: \nоснование: \nснять_когда: \nвид: \n---\nbody\n"))
	if err != nil || string(got) != "body\n" {
		t.Fatalf("fragmentBody = %q, %v", got, err)
	}
}

func TestFragmentBodyHeaderStructureCases(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"opening", "body\n", "expected opening ---"},
		{"order", "---\nцель: x\nid: x\nоснование: x\nснять_когда: x\n---\nbody\n", "keys out of order"},
		{"missing-field", "---\nid: x\nцель: x\n", "expected основание:"},
		{"missing-close", "---\nid: x\nцель: x\nоснование: x\nснять_когда: x", "missing closing ---"},
		{"kind", "---\nid: x\nцель: x\nоснование: x\nснять_когда: x\nтип: правило\n---\nbody\n", ""},
		{"invalid-view", "---\nid: x\nцель: x\nоснование: x\nснять_когда: x\nвид: unknown\n---\nbody\n", "invalid вид"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := fragmentBody([]byte(tc.raw))
			if tc.want == "" {
				if err != nil || string(body) != "body\n" {
					t.Fatalf("fragmentBody = %q, %v", body, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("fragmentBody error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestInsertedFragmentCountsIgnoresInvalidNumbers(t *testing.T) {
	got := insertedFragmentCounts([]string{"a/no-number", "a/part-x", "a/part-999999999999999999999999999", "a/part-2", "a/part-7", "bare"})
	if got["part"] != 7 || len(got) != 1 {
		t.Fatalf("insertedFragmentCounts = %#v", got)
	}
}

func TestFinishImportReportsCatalogReadFailure(t *testing.T) {
	codex := t.TempDir()
	if err := os.MkdirAll(filepath.Join(codex, "manifest"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(codex, "manifest", "broken.yaml"), []byte("not: [valid"))
	path := filepath.Join(codex, "manifest", "new.md.yaml")
	err := finishImportWithOrphanCleanup(codex, path, manifest{out: "new.md", parts: []string{}, fragmentHashes: map[string]string{}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "broken.yaml") {
		t.Fatalf("finish import error = %v", err)
	}
}

func TestImportRefusesManifestWriteWithoutChangingSource(t *testing.T) {
	root := t.TempDir()
	codex, out := filepath.Join(root, "codex"), filepath.Join(root, "new.md")
	mustWrite(t, out, []byte("body\n"))
	manifest := filepath.Join(codex, "manifest", "new.md.yaml")
	if err := os.MkdirAll(manifest, 0o755); err != nil {
		t.Fatal(err)
	}
	before := mustRead(t, out)
	err := ImportWithOptions(codex, out, ImportOptions{Home: root})
	if err == nil || !strings.Contains(err.Error(), manifest) {
		t.Fatalf("import error = %v, want manifest write path %s", err, manifest)
	}
	if !bytes.Equal(before, mustRead(t, out)) {
		t.Fatal("import changed source after manifest write refusal")
	}
}

func TestCheckCodexWriteRejectsRelativeDanglingFragmentLink(t *testing.T) {
	codex := t.TempDir()
	if err := os.MkdirAll(filepath.Join(codex, "frag", "rules.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("frag", "rules.md", "missing.md"), filepath.Join(codex, "inside.md")); err != nil {
		t.Fatal(err)
	}
	if err := checkCodexWrite(codex, filepath.Join(codex, "inside.md")); err == nil {
		t.Fatal("relative dangling symlink into fragments was allowed")
	}
}

func TestCheckCodexWriteRejectsBrokenProtectedFragmentTree(t *testing.T) {
	codex := t.TempDir()
	frag := filepath.Join(codex, "frag")
	if err := os.MkdirAll(frag, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop", filepath.Join(frag, "loop")); err != nil {
		t.Fatal(err)
	}
	err := checkCodexWrite(codex, filepath.Join(t.TempDir(), "new.md"))
	if err == nil || !strings.Contains(err.Error(), "inspect fragments") {
		t.Fatalf("write guard error = %v", err)
	}
}

func TestCheckCodexWriteRejectsBrokenManifestBeforeWrite(t *testing.T) {
	codex := t.TempDir()
	manifestDir := filepath.Join(codex, "manifest")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(manifestDir, "broken.yaml")
	if err := os.Symlink("missing.yaml", manifest); err != nil {
		t.Fatal(err)
	}
	err := checkCodexWrite(codex, filepath.Join(t.TempDir(), "new.md"))
	if err == nil || !strings.Contains(err.Error(), manifest) {
		t.Fatalf("write guard error = %v", err)
	}
}

func TestAbsorbKeepsIncomingCodeLinkTarget(t *testing.T) {
	codex, out, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	mustWrite(t, out, []byte("changed first rule\n\nsecond rule\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatalf("absorb with incoming code link: %v", err)
	}
	warnings, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "rule text changed") {
		t.Fatalf("check after absorb = %v, %v; want changed text warning for surviving target", warnings, err)
	}
	if _, err := os.Stat(card); err != nil {
		t.Fatalf("incoming code target disappeared: %v", err)
	}
}

func TestUnavailableFragmentDirectoryRejected(t *testing.T) {
	codex := filepath.Join(t.TempDir(), "codex")
	if _, _, err := protectedFragmentPaths(filepath.Join(codex, "frag")); err != nil {
		t.Fatalf("missing fragment directory: %v", err)
	}
}
