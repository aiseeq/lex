package lex

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The goal is not printed, so only the fragment headers tell which rule owns it.
func TestStatusAdvisesAbsorbForReorderedPurposes(t *testing.T) {
	codex, out, mp, m := purposeFixture(t, "- Read the book.\n\n- Write the note.\n- Close the door.\n")
	purposeFragment(t, codex, mp, m, 0, "reading")
	purposeFragment(t, codex, mp, m, 1, "writing")
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Write the note.\n\n- Read the book.\n- Close the door.\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Command, "lex absorb --codex ") || entries[0].Refusal != "" {
		t.Fatalf("status = %+v, %v; want absorb advice", entries, err)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatalf("advised absorb = %v", err)
	}
	owners := map[string]string{}
	for _, id := range mustReadManifest(t, mp).parts {
		raw := mustRead(t, filepath.Join(codex, "frag", filepath.FromSlash(id)+".md"))
		body, err := fragmentBody(raw)
		if err != nil {
			t.Fatal(err)
		}
		owners[strings.TrimSpace(string(body))] = purposeValue(fragmentHeader(raw))
	}
	if owners["- Read the book."] != "reading" || owners["- Write the note."] != "writing" {
		t.Fatalf("goals after absorb = %v", owners)
	}
}

func TestStatusExplainsEditAcrossFragments(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Read the book.\n- Write the note.\n", "book", "note")
	mustWrite(t, out, []byte("- Something else entirely.\n- Another unrelated text.\n- One more line.\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	refusal := entries[0].Refusal
	if entries[0].Command != "" || !strings.Contains(refusal, "one fragment at a time") || strings.Contains(refusal, "draft directory") {
		t.Fatalf("status = %+v; want advice to split the edit", entries[0])
	}
}

func TestStatusChecksOnlyFilesAbsorbWouldWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	codex, out, m := ownerFixture(t, "- Read the book.\n\n- Write the note.\n", "book", "note")
	path := func(i int) string { return filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md") }
	mustWrite(t, out, bytes.Replace(mustRead(t, out), []byte("Read the book"), []byte("Read the long book"), 1))
	status := func() StatusEntry {
		t.Helper()
		entries, err := StatusWithHome(codex, filepath.Dir(codex))
		if err != nil || len(entries) != 1 {
			t.Fatalf("status = %+v, %v", entries, err)
		}
		return entries[0]
	}
	if err := os.Chmod(path(1), 0444); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Command == "" || got.Refusal != "" {
		t.Fatalf("an unrelated read-only fragment changed the advice: %+v", got)
	}
	if err := os.Chmod(path(0), 0444); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Command != "" || !strings.Contains(got.Refusal, "check write permission") {
		t.Fatalf("status = %+v; want a refusal for the read-only fragment", got)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err == nil {
		t.Fatal("absorb accepted a read-only fragment")
	}
}

func TestStatusRefusesReorderThatLosesHeader(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Read the book.\n- Write the note.\n", "book", "note")
	mustWrite(t, out, []byte("- Write the note.\n"))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	absorbErr := Absorb(codex, out, AbsorbOptions{})
	if err != nil || len(entries) != 1 || absorbErr == nil {
		t.Fatalf("status = %+v, %v; absorb = %v, want its refusal", entries, err, absorbErr)
	}
	if entries[0].Command != "" || !strings.Contains(entries[0].Refusal, errAbsorbHeaderLoss.Error()) {
		t.Fatalf("status = %+v; want the refusal absorb gives: %v", entries[0], absorbErr)
	}
}

func TestStatusRefusesReadOnlyManifestForMovedRules(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	codex, out, mp, _ := purposeFixture(t, "- Read the book.\n- Write the note.\n")
	mustWrite(t, out, []byte("- Write the note.\n- Read the book.\n"))
	if err := os.Chmod(mp, 0444); err != nil {
		t.Fatal(err)
	}
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || entries[0].Command != "" || !strings.Contains(entries[0].Refusal, "check write permission") {
		t.Fatalf("status = %+v, %v; want a refusal for the read-only manifest", entries, err)
	}
}

func TestStatusRefusesReadOnlyFragmentForMovedRules(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	codex, out, _, m := purposeFixture(t, "- Read the book.\n- Write the note.\n")
	mustWrite(t, out, []byte("- Write the note.\n- Read the book.\n"))
	if err := os.Chmod(filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md"), 0444); err != nil {
		t.Fatal(err)
	}
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if absorbErr := Absorb(codex, out, AbsorbOptions{}); absorbErr == nil {
		t.Fatal("absorb accepted a read-only fragment")
	}
	if err != nil || len(entries) != 1 || entries[0].Command != "" || !strings.Contains(entries[0].Refusal, "check write permission") {
		t.Fatalf("status = %+v, %v; want a refusal for the read-only fragment", entries, err)
	}
}

func TestStatusHidesForceThatFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	codex, out, _ := ownerFixture(t, "- Read the book.\n- Write the note.\n", "book", "note")
	mustWrite(t, out, []byte("- Write the note.\n"))
	refusal := func() string {
		t.Helper()
		entries, err := StatusWithHome(codex, filepath.Dir(codex))
		if err != nil || len(entries) != 1 || !strings.Contains(entries[0].Refusal, errAbsorbHeaderLoss.Error()) {
			t.Fatalf("status = %+v, %v; want the header loss refusal", entries, err)
		}
		return entries[0].Refusal
	}
	if got := refusal(); !strings.Contains(got, "`lex absorb --force") {
		t.Fatalf("refusal = %q; want absorb --force, which works", got)
	}
	if err := os.Chmod(manifestOf(t, codex, "rules.md"), 0444); err != nil {
		t.Fatal(err)
	}
	if got := refusal(); strings.Contains(got, "`lex absorb --force") {
		t.Fatalf("refusal = %q; absorb --force fails on a read-only manifest", got)
	}
}

// Whatever the edit, status advises absorb exactly when absorb would succeed.
func TestStatusAdviceMatchesAbsorb(t *testing.T) {
	sources := [][]string{
		{"- A one.\n", "\n", "- B two.\n", "- C three.\n"},
		{"- A one.\n", "  detail.\n", "- B two.\n", "- C three.\n"},
	}
	pool := []string{"- A one.\n", "- B two.\n", "- C three.\n", "- A one more.\n", "- New rule.\n", "\n", "  detail.\n", "  Зачем: goal 0\n"}
	for _, mode := range []struct {
		name                                 string
		print, manifestOff, fragment, header bool
	}{
		{name: "not printed"}, {name: "printed", print: true}, {name: "off for the file", print: true, manifestOff: true},
		{name: "fragment changed", fragment: true}, {name: "fragment changed, printed", fragment: true, print: true},
		{name: "doubled header", header: true}, {name: "doubled header, printed", header: true, print: true},
		{name: "doubled header, fragment changed", header: true, fragment: true, print: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewSource(1)) // a repeatable sequence of edits
			advised, refused := 0, 0
			for i := range 100 {
				source := sources[i%len(sources)]
				codex, out, mp, m := purposeFixture(t, strings.Join(source, ""))
				m.purposeOff, m.header = mode.manifestOff, mode.header
				purposeSet(t, codex, mode.print)
				for part := range m.parts {
					purposeFragment(t, codex, mp, m, part, fmt.Sprintf("goal %d", part))
				}
				if err := Build(codex, false); err != nil {
					t.Fatal(err)
				}
				built, header := string(mustRead(t, out)), ""
				if mode.header {
					header, built, _ = strings.Cut(built, "\n")
					header += "\n" + header + "\n"
				}
				lines := strings.SplitAfter(strings.TrimSuffix(built, "\n"), "\n")
				lines[len(lines)-1] += "\n"
				for range 1 + random.Intn(3) {
					at := random.Intn(len(lines))
					switch random.Intn(3) {
					case 0:
						lines[at] = pool[random.Intn(len(pool))]
					case 1:
						other := random.Intn(len(lines))
						lines[at], lines[other] = lines[other], lines[at]
					default:
						lines = append(lines[:at:at], append([]string{pool[random.Intn(len(pool))]}, lines[at:]...)...)
					}
				}
				edited := header + strings.Join(lines, "")
				if i%10 == 0 {
					edited = strings.ReplaceAll(edited, "\n", "\r\n")
				}
				mustWrite(t, out, []byte(edited))
				if mode.fragment {
					path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[len(m.parts)-1])+".md")
					mustWrite(t, path, bytes.Replace(mustRead(t, path), []byte("- C three."), []byte("- C three in the fragment."), 1))
				}
				entries, err := StatusWithHome(codex, filepath.Dir(codex))
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) == 0 || mode.fragment && entries[0].KeepFragments == "" {
					continue
				}
				_, checkErr := CheckWithWarnings(codex, CheckOptions{})
				if checkErr == nil || strings.Contains(checkErr.Error(), "`lex absorb --") != (entries[0].Command != "" || strings.Contains(entries[0].Refusal, "`lex absorb --force")) {
					t.Fatalf("edit %q of %q: status = %+v; check = %v, want the same advice", edited, source, entries[0], checkErr)
				}
				if mode.fragment {
					plain := Absorb(codex, out, AbsorbOptions{})
					if plain == nil || strings.Contains(plain.Error(), "`lex absorb --force") != (entries[0].Command != "") || !strings.Contains(plain.Error(), "lex build --force") {
						t.Fatalf("edit %q of %q: status = %+v; absorb = %v, want the same advice", edited, source, entries[0], plain)
					}
				}
				absorbErr := Absorb(codex, out, AbsorbOptions{Force: mode.fragment})
				if (entries[0].Command != "") != (absorbErr == nil) {
					t.Fatalf("edit %q of %q: status = %q, refusal %q; absorb = %v", edited, source, entries[0].Command, entries[0].Refusal, absorbErr)
				}
				if absorbErr != nil && !mode.fragment {
					forced := Absorb(codex, out, AbsorbOptions{Force: true})
					if strings.Contains(entries[0].Refusal, "`lex absorb --force") != (forced == nil) {
						t.Fatalf("edit %q of %q: refusal %q; absorb --force = %v", edited, source, entries[0].Refusal, forced)
					}
				}
				if absorbErr == nil {
					advised++
				} else {
					refused++
				}
			}
			if advised == 0 || refused == 0 {
				t.Fatalf("edits must cover both outcomes: advised %d, refused %d", advised, refused)
			}
		})
	}
}

func TestCheckNamesStalePurposeInSharedFragment(t *testing.T) {
	codex, out, mp, m := purposeFixture(t, "- Read the book.\n- Write the note.\n")
	purposeSet(t, codex, false)
	purposeFragment(t, codex, mp, m, 0, "reading")
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(out), "other.md")
	mustWrite(t, other, mustRead(t, out))
	m.out = other
	if err := writeManifest(filepath.Join(codex, "manifest", "other.md.yaml"), m, m.links); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Read the long book.\n"+purposeMarker+"reading\n- Write the note.\n"))
	absorbErr := Absorb(codex, out, AbsorbOptions{Shared: true})
	if absorbErr == nil {
		t.Fatal("absorb accepted a goal line that is no longer printed")
	}
	_, err := CheckWithWarnings(codex, CheckOptions{})
	if err == nil || strings.Contains(err.Error(), "lex absorb --shared") || !strings.Contains(err.Error(), "purpose line remains") {
		t.Fatalf("check = %v; want the refusal absorb gives: %v", err, absorbErr)
	}
}

func TestStatusAdvisesSharedUnderDoubledHeader(t *testing.T) {
	codex, out, _ := ticketFixture(t, "- Read the book.\n- Write the note.\n")
	shareFixtureFragment(t, codex, out, "- Read the book.\n")
	manifestPath := manifestOf(t, codex, "rules.md")
	m := mustReadManifest(t, manifestPath)
	m.header = true
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Force: true, Output: out}); err != nil {
		t.Fatal(err)
	}
	header, body, _ := strings.Cut(string(mustRead(t, out)), "\n")
	if !strings.HasPrefix(header, "<!-- lex:") {
		t.Fatalf("no lex header in %q", header)
	}
	mustWrite(t, out, []byte(header+"\n"+header+"\n"+strings.Replace(body, "- Read the book.\n- Write the note.\n", "- Write the note.\n- Read the book.\n", 1)))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	plain := Absorb(codex, out, AbsorbOptions{})
	shared := Absorb(codex, out, AbsorbOptions{Shared: true})
	if plain == nil || shared != nil || !strings.Contains(entries[0].Command, " --shared") {
		t.Fatalf("status = %+v; absorb = %v, absorb --shared = %v; want the advice that works", entries[0], plain, shared)
	}
}

func TestAbsorbRefusalAdvisesBuildThatWorks(t *testing.T) {
	codex, out, m := ticketFixture(t, "- Read the book.\n- Write the note.\n")
	manifestPath := manifestOf(t, codex, "rules.md")
	mustWrite(t, manifestPath, bytes.Replace(mustRead(t, manifestPath), []byte("built_sha256: "+m.builtHash+"\n"), nil, 1))
	path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[0])+".md")
	mustWrite(t, path, bytes.Replace(mustRead(t, path), []byte("Read the book"), []byte("Read the long book"), 1))
	err := Absorb(codex, out, AbsorbOptions{})
	if err == nil || !strings.Contains(err.Error(), "`lex build --force --codex") {
		t.Fatalf("absorb = %v; want lex build --force: the manifest has no built_sha256", err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Force: true, Output: out}); err != nil {
		t.Fatalf("the advised build failed: %v", err)
	}
}
