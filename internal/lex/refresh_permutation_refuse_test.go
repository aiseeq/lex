package lex

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshRefusesPermutationThatMisassignsFilledHeaders(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
	report := filepath.Join(root, "quotes.json")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: report}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("refresh after moving citations to the header = %v", err)
	}
	updated := []byte("- Пиши.\n\n- Читай.\n")
	if err := os.WriteFile(out, updated, 0644); err != nil {
		t.Fatal(err)
	}
	before := writerFileHashes(t, codex)
	m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "refresh does not reorder items with filled headers") || !strings.Contains(err.Error(), "restore the entire previous source file") || !strings.Contains(err.Error(), "original separators and final newline") || strings.Contains(err.Error(), "absorb") || strings.Contains(err.Error(), "build --force") {
		t.Fatalf("refresh error = %v; want refusal and only the safe recovery advice", err)
	}
	if !strings.HasSuffix(err.Error(), "refresh refused: full permutation") {
		t.Fatalf("refresh refusal suffix = %v", err)
	}
	for _, id := range m.parts {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("refusal %q does not name moved part %q", err, id)
		}
	}
	if !strings.Contains(err.Error(), "1 → 2") || !strings.Contains(err.Error(), "2 → 1") {
		t.Errorf("refusal %q does not name both new positions", err)
	}
	if got := writerFileHashes(t, codex); !mapsEqual(before, got) {
		t.Fatal("refused refresh changed codex files")
	}
}

func TestRefreshRefusesSeparatorShiftThatWouldSwapBases(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Общее.\n\n- Читай.\n\n- Пиши.\n")
	m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	copyOut := filepath.Join(root, "copy.md")
	mustWrite(t, copyOut, []byte("- Копия.\n"))
	if err := ImportWithOptions(codex, copyOut, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	copyManifest := mustReadManifest(t, manifestOf(t, codex, "copy.md"))
	if err := os.Remove(filepath.Join(codex, "frag", filepath.FromSlash(copyManifest.parts[0])+".md")); err != nil {
		t.Fatal(err)
	}
	copyManifest.parts = []string{m.parts[0]}
	copyManifest.fragmentHashes = map[string]string{}
	if err := writeManifest(manifestOf(t, codex, "copy.md"), copyManifest, nil); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(codex, "purpose.json"), []byte("{\"print\":true}\n"))
	for i, basis := range []string{"общая", "книга", "ручка"} {
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			raw = bytes.Replace(raw, []byte("цель: \n"), []byte("цель: "+basis+"\n"), 1)
		} else {
			raw = bytes.Replace(raw, []byte("основание: \n"), []byte("основание: "+basis+"\n"), 1)
		}
		mustWrite(t, path, raw)
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "CLAUDE.md"), m, nil); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Общее.\n  Зачем: общая\n\n\n- Пиши.\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("refresh = %v; want refusal before replacing fragment bodies", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 || entries[0].Command != "" || !strings.Contains(entries[0].Refusal, errRefreshPermutation.Error()) {
		t.Fatalf("status = %+v, %v; want the same refusal", entries, err)
	}
}

func ownerFixture(t *testing.T, source string, bases ...string) (string, string, manifest) {
	t.Helper()
	codex, out, m := ticketFixture(t, source)
	if len(m.parts) != len(bases) {
		t.Fatalf("parts = %v, want %d", m.parts, len(bases))
	}
	for i, id := range m.parts {
		path := ticketHeader(t, codex, id, "основание", bases[i])
		m.fragmentHashes[id] = sha(mustRead(t, path))
	}
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	return codex, out, m
}

func checkOwnerOperation(t *testing.T, operation, codex, out, updated string, refuse bool) {
	t.Helper()
	root := filepath.Dir(codex)
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte(updated))
	before := fragSymlinkHashes(t, root)
	var err error
	if operation == "refresh" {
		err = ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true})
	} else {
		err = Absorb(codex, out, AbsorbOptions{})
	}
	if refuse {
		if err == nil || !strings.Contains(err.Error(), "would assign basis") || !mapsEqual(before, fragSymlinkHashes(t, root)) {
			t.Fatalf("%s = %v, want owner refusal without writes; first fragment now %q", operation, err, mustRead(t, overridePath(codex, "rules.md/fragment-1")))
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	raw := mustRead(t, overridePath(codex, "rules.md/fragment-1"))
	if got := headerFieldValue(fragmentHeader(raw), "основание"); got != "книга" {
		t.Fatalf("basis after %s = %q, want книга", operation, got)
	}
}

func TestFinalOwnerCheckRefusesRepeatedTextBasisSwap(t *testing.T) {
	for _, tc := range []struct{ operation, name, gap string }{
		{"refresh", "repeat", "\n"},
		{"absorb", "repeat", ""},
		{"refresh", "space", " \n"},
		{"absorb", "space", " \n"},
		{"refresh", "tab", "\t\n"},
		{"absorb", "tab", "\t\n"},
		{"refresh", "nbsp", "\u00a0\n"},
		{"absorb", "nbsp", "\u00a0\n"},
		{"refresh", "files", "\n"},
		{"absorb", "files", ""},
		{"refresh", "frag", "\n"},
		{"absorb", "frag", ""},
		// Refresh already rejects a symlink named rules.md as an unlisted file.
		{"absorb", "topic", ""},
	} {
		t.Run(tc.operation+"/"+tc.name, func(t *testing.T) {
			codex, out, m := ownerFixture(t, "- Читай.\n"+tc.gap+"- Пиши.\n- Повтор.\n- Повтор.\n", "книга", "ручка", "штамп", "штамп")
			link := func(path string) {
				t.Helper()
				store := filepath.Join(filepath.Dir(codex), "store-"+filepath.Base(path))
				if err := os.Rename(path, store); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(store, path); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "files":
				for _, id := range m.parts {
					link(overridePath(codex, id))
				}
			case "frag":
				link(filepath.Join(codex, "frag"))
			case "topic":
				link(filepath.Dir(overridePath(codex, m.parts[0])))
			}
			checkOwnerOperation(t, tc.operation, codex, out, "- Повтор.\n"+tc.gap+"- Пиши.\n- Повтор.\n- Читай.\n", true)
		})
	}
}

func ownerRecord(basis, body string) string {
	return "---\nid: note\nцель: \nоснование: " + basis + "\nснять_когда: \nзапись: true\n---\n" + body
}

func TestFinalOwnerCheckArchive(t *testing.T) {
	for _, operation := range []string{"refresh", "absorb"} {
		for _, tc := range []struct {
			name, note    string
			other, refuse bool
		}{
			{"only-record", ownerRecord("ручка", "- Пиши.\n"), false, true},
			{"empty", ownerRecord("", "- Пиши.\n"), false, true},
			{"quoted", ownerRecord(`"книга"`, "- Пиши.\n"), false, true},
			{"plus-record", ownerRecord("книга", "- Пиши.\n"), true, false},
			{"indented", ownerRecord("ручка", "  - Пиши.\n"), false, false},
			{"markdown", "notes\n", false, false},
			{"front", "---\ntitle: Заметка\n---\n- Пиши.\n", false, false},
			{"mask", "---\ntitle: Заметка\nоснование: книга\n---\n- Пиши.\n", true, true},
			{"reordered-owner", "---\nid: note\nоснование: ручка\nцель: \nснять_когда: \nзапись: true\n---\n- Пиши.\n", false, true},
			{"reordered", "---\nid: note\nоснование: ручка\nцель: \nснять_когда: \nзапись: true\n---\n- Архив.\n", false, false},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
				if tc.other {
					if err := importData(codex, filepath.Join(filepath.Dir(codex), "other.md"), "other.md", []byte("- Пиши.\n"), false); err != nil {
						t.Fatal(err)
					}
					ticketHeader(t, codex, "other.md/fragment-1", "основание", "ручка")
					if err := Build(codex, false); err != nil {
						t.Fatal(err)
					}
				}
				mustWrite(t, overridePath(codex, "note"), []byte(tc.note))
				checkOwnerOperation(t, operation, codex, out, "- Пиши.\n", tc.refuse)
			})
		}
	}
}

func TestFinalOwnerCheckLinkedDirectory(t *testing.T) {
	for _, operation := range []string{"refresh", "absorb"} {
		for _, tc := range []struct {
			name                  string
			nested, second, cycle bool
		}{
			{"only-record", false, false, false},
			{"nested-only-record", true, false, false},
			{"two-records", false, true, false},
			{"nested-two-records", true, true, false},
			{"cycle", false, true, true},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
				root, frag := filepath.Dir(codex), filepath.Join(codex, "frag")
				if tc.nested {
					if err := os.Rename(frag, filepath.Join(root, "store")); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink("../store", frag); err != nil {
						t.Fatal(err)
					}
				}
				archive := filepath.Join(root, "archive")
				if err := os.Mkdir(archive, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(archive, filepath.Join(frag, "archive")); err != nil {
					t.Fatal(err)
				}
				if tc.cycle {
					if err := os.Symlink(frag, filepath.Join(archive, "back")); err != nil {
						t.Fatal(err)
					}
				}
				basis := "ручка"
				if tc.second {
					mustWrite(t, overridePath(codex, "note"), []byte(ownerRecord(basis, "- Пиши.\n")))
					basis = "книга"
				}
				mustWrite(t, filepath.Join(archive, "note.md"), []byte(ownerRecord(basis, "- Пиши.\n")))
				checkOwnerOperation(t, operation, codex, out, "- Пиши.\n", !tc.second)
			})
		}
	}
}

func TestFinalOwnerCheckBodyLines(t *testing.T) {
	for _, operation := range []string{"refresh", "absorb"} {
		for _, tc := range []struct {
			name, source, updated, archive string
			mask                           bool
		}{
			{"fence", "~~~\nстарое\n~~~\n", "~~~\nа\nб\n~~~\n", "~~~\nа\n\nб\n~~~\n", false},
			{"fence-mask", "~~~\nстарое\n~~~\n", "~~~\nа\nб\n~~~\n", "~~~\nа\n\nб\n~~~\n", true},
			{"fence-tail", "~~~\nстарое\n", "~~~\nа\n", "~~~\nа\n\n", false},
			{"cr-embedded", "- Читай.\n", "- Пи\rши.\n", "- Пи\r \t\rши.\n", false},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				codex, out, _ := ownerFixture(t, tc.source, "книга")
				basis := "ручка"
				if tc.mask {
					mustWrite(t, overridePath(codex, "exact"), []byte(ownerRecord(basis, tc.updated)))
					basis = "книга"
				}
				mustWrite(t, overridePath(codex, "note"), []byte(ownerRecord(basis, tc.archive)))
				checkOwnerOperation(t, operation, codex, out, tc.updated, tc.mask)
			})
		}
	}
}

// Entries that hold no fragments must not block refresh or absorb.
// twoBlockFixture merges "- Пиши." into the fragment of "- Читай."; "- Беги."
// keeps a fragment of its own.
func twoBlockFixture(t *testing.T, bases [2]string) (codex, out string) {
	t.Helper()
	codex, out, m := ownerFixture(t, "- Читай.\n- Беги.\n", bases[0], bases[1])
	path := overridePath(codex, m.parts[0])
	raw := append(mustRead(t, path), "- Пиши.\n"...)
	mustWrite(t, path, raw)
	source := []byte("- Читай.\n- Пиши.\n- Беги.\n")
	mustWrite(t, out, source)
	m.fragmentHashes[m.parts[0]] = sha(raw)
	m.hash, m.builtHash = sha(source), sha(source)
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	return codex, out
}

func TestReorderRefusesToLoseBasis(t *testing.T) {
	for _, tc := range []struct {
		name, operation, updated string
		bases                    [2]string
		refuse                   bool
	}{
		{"refresh moves block out", "refresh", "- Читай.\n- Беги.\n- Пиши.\n", [2]string{"книга", "ручка"}, true},
		{"refresh swaps blocks of one fragment", "refresh", "- Пиши.\n- Читай.\n- Беги.\n", [2]string{"книга", ""}, true},
		{"absorb moves block out", "absorb", "- Читай.\n- Беги.\n- Пиши.\n", [2]string{"книга", "ручка"}, true},
		{"absorb moves block out past a line of spaces", "absorb", "- Читай.\n- Беги.\n \n- Пиши.\n", [2]string{"книга", "ручка"}, true},
		{"absorb swaps blocks of one fragment", "absorb", "- Пиши.\n- Читай.\n- Беги.\n", [2]string{"книга", "ручка"}, false},
		{"refresh splits in the old order", "refresh", "- Читай.\n\n- Пиши.\n\n- Беги.\n", [2]string{"книга", ""}, false},
		{"reorder without bases", "refresh", "- Читай.\n- Беги.\n- Пиши.\n", [2]string{"", ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codex, out := twoBlockFixture(t, tc.bases)
			mustWrite(t, out, []byte(tc.updated))
			before := writerFileHashes(t, codex)
			var err error
			want := errRefreshPermutation
			if tc.operation == "refresh" {
				err = ImportWithOptions(codex, out, ImportOptions{Home: filepath.Dir(codex), Refresh: true})
			} else {
				want = errAbsorbPermutation
				err = Absorb(codex, out, AbsorbOptions{})
			}
			if !tc.refuse {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.HasSuffix(err.Error(), want.Error()) || !mapsEqual(before, writerFileHashes(t, codex)) {
				t.Fatalf("%s = %v; want permutation refusal without writes", tc.operation, err)
			}
		})
	}
}

// The target of an incoming link must keep all of its text.
func TestReorderKeepsIncomingLinkTarget(t *testing.T) {
	for _, tc := range []struct {
		name, operation, updated string
		twoBlocks, symlink       bool
		refuse                   bool
	}{
		{"refresh swaps fragments", "refresh", "- Пиши.\n\n- Читай.\n", false, false, true},
		{"refresh behind a linked frag", "refresh", "- Пиши.\n\n- Читай.\n", false, true, true},
		{"absorb moves whole fragments", "absorb", "- Пиши.\n\n- Читай.\n", false, false, false},
		{"refresh takes a block from the target", "refresh", "- Читай.\n- Беги.\n- Пиши.\n", true, false, true},
		{"refresh returns the last target under its id", "refresh", "- Читай.\n\n- Беги.\n\n- Пиши.\n", true, false, false},
		{"absorb takes a block from the target", "absorb", "- Читай.\n- Беги.\n- Пиши.\n", true, false, true},
		{"absorb swaps blocks inside the target", "absorb", "- Пиши.\n- Читай.\n- Беги.\n", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var codex, out string
			if tc.twoBlocks {
				codex, out = twoBlockFixture(t, [2]string{"", ""})
			} else {
				codex, out, _ = ownerFixture(t, "- Читай.\n\n- Пиши.\n", "", "")
			}
			parts := mustReadManifest(t, manifestOf(t, codex, "rules.md")).parts
			target := parts[0]
			if strings.Contains(tc.name, "last target") {
				target = parts[len(parts)-1]
			}
			amend := filepath.Join(filepath.Dir(out), "amend.md")
			mustWrite(t, amend, []byte("- Поправка.\n"))
			if err := ImportWithOptions(codex, amend, ImportOptions{Home: filepath.Dir(codex)}); err != nil {
				t.Fatal(err)
			}
			m := mustReadManifest(t, manifestOf(t, codex, "amend.md"))
			path := overridePath(codex, m.parts[0])
			link := "снять_когда: \nпереопределяет: " + target + "\nпереопределяет_sha256: " + sha(readFragmentBody(t, codex, target)) + "\n"
			raw := bytes.Replace(mustRead(t, path), []byte("снять_когда: \n"), []byte(link), 1)
			mustWrite(t, path, raw)
			m.fragmentHashes[m.parts[0]] = sha(raw)
			if err := writeManifest(manifestOf(t, codex, "amend.md"), m, m.links); err != nil {
				t.Fatal(err)
			}
			if tc.symlink {
				frag, store := filepath.Join(codex, "frag"), filepath.Join(filepath.Dir(codex), "store")
				if err := os.Rename(frag, store); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(store, frag); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite(t, out, []byte(tc.updated))
			before := purposeRead(t, overridePath(codex, target))
			var err error
			want := errRefreshPermutation
			if tc.operation == "refresh" {
				err = ImportWithOptions(codex, out, ImportOptions{Home: filepath.Dir(codex), Refresh: true})
			} else {
				want = errAbsorbPermutation
				err = Absorb(codex, out, AbsorbOptions{})
			}
			if !tc.refuse {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.HasSuffix(err.Error(), want.Error()) || purposeRead(t, overridePath(codex, target)) != before {
				t.Fatalf("%s = %v; want permutation refusal without writes", tc.operation, err)
			}
		})
	}
}

// Status must not advise a command that refuses the reorder, nor hide one that works.
func TestStatusAdviceForReorder(t *testing.T) {
	for _, tc := range []struct {
		name, updated, command string
		shared                 bool
	}{
		{"absorb keeps a swap inside a fragment", "- Пиши.\n- Читай.\n- Беги.\n", "lex absorb --codex ", false},
		{"nothing keeps a block moved out", "- Читай.\n- Беги.\n- Пиши.\n", "", false},
		{"nothing keeps a block moved out of a shared fragment", "- Читай.\n- Беги.\n- Пиши.\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codex, out := twoBlockFixture(t, [2]string{"книга", "ручка"})
			if tc.shared {
				m := mustReadManifest(t, manifestOf(t, codex, "rules.md"))
				other := filepath.Join(filepath.Dir(out), "other.md")
				mustWrite(t, other, mustRead(t, out))
				m.out = other
				if err := writeManifest(filepath.Join(codex, "manifest", "other.md.yaml"), m, m.links); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite(t, out, []byte(tc.updated))
			entries, err := StatusWithHome(codex, filepath.Dir(codex))
			if err != nil || len(entries) != 1 {
				t.Fatalf("status = %+v, %v; want one entry", entries, err)
			}
			got := entries[0]
			if tc.command == "" && (got.Command != "" || !strings.Contains(got.Refusal, "refused: full permutation")) ||
				tc.command != "" && (!strings.HasPrefix(got.Command, tc.command) || got.Refusal != "") {
				t.Fatalf("status = %+v; want command %q", got, tc.command)
			}
		})
	}
}

// Refresh splits a hand-merged fragment into blocks again.
func TestFinalOwnerCheckBlocksOfOneFragment(t *testing.T) {
	const read, write, run = "- Читай.\n", "- Пиши.\n", "- Беги.\n"
	for _, tc := range []struct {
		name, updated string
		bases         [2]string
		refuse        bool
	}{
		{"second block takes foreign basis", read + write, [2]string{"книга", "ручка"}, true},
		{"second block of unowned fragment", read + write, [2]string{"", "ручка"}, true},
		{"same basis", read + write, [2]string{"книга", "книга"}, false},
		{"foreign basis is empty", read + write, [2]string{"книга", ""}, false},
		{"foreign text deleted with block", read + run, [2]string{"книга", "ручка"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codex, out := twoBlockFixture(t, tc.bases)
			checkOwnerOperation(t, "refresh", codex, out, tc.updated, tc.refuse)
		})
	}
}

func TestFinalOwnerCheckIgnoresBlocksOfRecord(t *testing.T) {
	for _, operation := range []string{"refresh", "absorb"} {
		t.Run(operation, func(t *testing.T) {
			codex, out, _ := ownerFixture(t, "## Старое\n", "книга")
			record := "---\nid: archive/note\nцель: \nоснование: ручка\nснять_когда: \nзапись: true\n---\n## Общее\n\n- Иное.\n"
			path := overridePath(codex, "archive/note")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, path, []byte(record))
			checkOwnerOperation(t, operation, codex, out, "## Общее\n", false)
		})
	}
}

func TestFinalOwnerCheckIgnoresForeignEntries(t *testing.T) {
	for _, operation := range []string{"refresh", "absorb"} {
		for _, tc := range []struct{ name, dir, link, target string }{
			{"non-utf8-dir", "\xff", "", ""},
			{"non-utf8-link", "", "\xfe", "."},
			{"self-link", "", "loop", "loop"},
			{"self-link-md", "", "loop.md", "loop.md"},
			{"file-child", "", "child", "a.txt/child"},
			{"file-child-md", "", "child.md", "a.txt/child"},
		} {
			t.Run(operation+"/"+tc.name, func(t *testing.T) {
				codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
				frag, dir := filepath.Join(codex, "frag"), filepath.Join(filepath.Dir(codex), "dir")
				for _, path := range []string{dir, filepath.Join(frag, tc.dir)} {
					if err := os.MkdirAll(path, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				mustWrite(t, filepath.Join(frag, tc.dir, "a.txt"), []byte("notes\n"))
				mustWrite(t, filepath.Join(dir, "a.txt"), []byte("notes\n"))
				if err := os.Symlink(dir, filepath.Join(frag, "linked")); err != nil {
					t.Fatal(err)
				}
				if tc.link != "" {
					if err := os.Symlink(tc.target, filepath.Join(dir, tc.link)); err != nil {
						t.Fatal(err)
					}
				}
				checkOwnerOperation(t, operation, codex, out, "- Пиши.\n", false)
			})
		}
	}
}

func TestRefreshLinkLoopRefusesBeforeRemovingFragments(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
	if err := os.Symlink("loop", filepath.Join(codex, "frag", "loop")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Пиши.\n"))
	path := overridePath(codex, "rules.md/fragment-1")
	before := mustRead(t, path)
	err := ImportWithOptions(codex, out, ImportOptions{Home: filepath.Dir(codex), Refresh: true})
	if err == nil || !strings.Contains(err.Error(), "inspect fragments") {
		t.Fatalf("refresh = %v, want refusal on the link loop", err)
	}
	if after := mustRead(t, path); !bytes.Equal(before, after) {
		t.Fatalf("fragment changed before the refusal: %q", after)
	}
}

func TestStatusAdvisesAbsorbOverRecordWithHeader(t *testing.T) {
	codex, out, m := ownerFixture(t, "- Читай.\n", "книга")
	m.header = true
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, overridePath(codex, "rules.md/fragment-2"), []byte(ownerRecord("архив", "- Архив.\n")))
	mustWrite(t, out, append(mustRead(t, out), "- Пиши.\n"...))
	entries, err := StatusWithHome(codex, filepath.Dir(codex))
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Command, "lex absorb --codex ") || entries[0].Refusal != "" {
		t.Fatalf("status = %+v, %v, want absorb advice", entries, err)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestStatusRefusesRefreshOverRecord(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
	root := filepath.Dir(codex)
	path := overridePath(codex, "rules.md/fragment-2")
	record := []byte(ownerRecord("архив", "- Архив.\n"))
	mustWrite(t, path, record)
	mustWrite(t, out, []byte("- Читай.\n- Пиши.\n"))
	before := fragSymlinkHashes(t, root)
	entries, err := StatusWithHome(codex, root)
	const reason = "imported fragment would overwrite a record"
	if err != nil || len(entries) != 1 || entries[0].Command != "" || !strings.Contains(entries[0].Refusal, reason) {
		t.Errorf("status = %+v, %v, want record refusal", entries, err)
	}
	err = ImportWithOptions(codex, out, ImportOptions{Home: root, Refresh: true})
	if err == nil || !strings.Contains(err.Error(), reason) || !mapsEqual(before, fragSymlinkHashes(t, root)) {
		t.Fatalf("refresh = %v, want record refusal without writes", err)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(record, mustRead(t, path)) {
		t.Fatal("absorb overwrote the record")
	}
}

func TestRefreshRefusesNestedSameSubheadingPermutation(t *testing.T) {
	cases := []struct{ name, source, updated string }{
		{"ticket without leading blank", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n"},
		{"three sections", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n\n## C\n### Same\n- Повтор.\n", "## C\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n"},
		{"top heading", "# Top\n\n## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "# Top\n\n## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n"},
		{"blank lines in both files", "\n## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "\n## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, codex, out := quoteFixture(t, tc.source)
			mp := manifestOf(t, codex, "CLAUDE.md")
			m := mustReadManifest(t, mp)
			var repeated []string
			for _, id := range m.parts {
				if strings.Contains(string(readFragmentBody(t, codex, id)), "- Повтор.\n") {
					repeated = append(repeated, id)
				}
			}
			if len(repeated) < 2 {
				t.Fatalf("repeated fragment IDs = %v, want at least two", repeated)
			}
			for i, id := range repeated {
				basis := []string{"книга", "ручка", "лампа"}[i]
				path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				raw = []byte(strings.Replace(string(raw), "основание: \n", "основание: (пользователь 03.02: «"+basis+"»)\n", 1))
				mustWrite(t, path, raw)
				m.fragmentHashes[id] = sha(raw)
			}
			if err := writeManifest(mp, m, m.links); err != nil {
				t.Fatal(err)
			}
			if err := Build(codex, false); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, out, []byte(tc.updated))
			before := writerFileHashes(t, codex)
			err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
			if err == nil || !strings.Contains(err.Error(), "refresh refused: full permutation") {
				t.Fatalf("refresh = %v; want refusal for ambiguous nested permutation", err)
			}
			if got := writerFileHashes(t, codex); !mapsEqual(before, got) {
				t.Fatal("refused nested permutation changed codex files")
			}
		})
	}
}

func TestRefreshRefusesNestedSameSubheadingWithSingleHeaderOrIncomingLink(t *testing.T) {
	cases := []struct {
		name, source, updated string
		bases                 []string
		link                  bool
	}{
		{"G1 one header and link", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n", []string{"книга", ""}, true},
		{"G2 one header", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n", []string{"книга", ""}, false},
		{"G3 incoming link", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n", []string{"", ""}, true},
		{"G4 equal headers and link", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n", []string{"общее", "общее"}, true},
		{"G10 duplicate in one section", "## A\n### Same\n- Повтор.\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n- Повтор.\n", []string{"книга", "", "ручка"}, true},
		{"G11 added top heading", "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n", "# Top\n## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n", []string{"книга", "ручка"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, codex, out := quoteFixture(t, tc.source)
			mp := manifestOf(t, codex, "CLAUDE.md")
			m := mustReadManifest(t, mp)
			var repeated []string
			for _, id := range m.parts {
				if strings.Contains(string(readFragmentBody(t, codex, id)), "- Повтор.\n") {
					repeated = append(repeated, id)
				}
			}
			if len(repeated) != len(tc.bases) {
				t.Fatalf("repeated fragment IDs = %v, want %d", repeated, len(tc.bases))
			}
			for i, basis := range tc.bases {
				if basis == "" {
					continue
				}
				path := overridePath(codex, repeated[i])
				raw := strings.Replace(purposeRead(t, path), "основание: \n", "основание: (пользователь 03.02: «"+basis+"»)\n", 1)
				mustWrite(t, path, []byte(raw))
				m.fragmentHashes[repeated[i]] = sha([]byte(raw))
			}
			if err := writeManifest(mp, m, m.links); err != nil {
				t.Fatal(err)
			}
			if tc.link {
				amend := filepath.Join(root, "amend.md")
				mustWrite(t, amend, []byte("- Дополнение.\n"))
				if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
					t.Fatal(err)
				}
				amendID := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
				target := repeated[0]
				addOverride(t, codex, amendID, target, true)
				if err := ConfirmOverrides(codex, amendID); err != nil {
					t.Fatal(err)
				}
				if err := BuildWithOptions(codex, BuildOptions{Output: amend}); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite(t, out, []byte(tc.updated))
			before := writerFileHashes(t, codex)
			err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
			if err == nil || !strings.Contains(err.Error(), "refresh refused: full permutation") {
				t.Fatalf("refresh = %v; want refusal before write", err)
			}
			if !mapsEqual(before, writerFileHashes(t, codex)) {
				t.Fatal("refused refresh changed codex files")
			}
		})
	}
}

func TestRefreshP4LeadingBlankPermutation(t *testing.T) {
	root, codex, out := quoteFixture(t, "\n- Читай.\n\n- Пиши.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	for i, basis := range []string{"книга", "ручка"} {
		path := overridePath(codex, m.parts[i])
		raw := strings.Replace(purposeRead(t, path), "основание: \n", "основание: (пользователь 03.02: «"+basis+"»)\n", 1)
		mustWrite(t, path, []byte(raw))
		m.fragmentHashes[m.parts[i]] = sha([]byte(raw))
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("\n- Пиши.\n\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	want := "refresh does not reorder items with filled headers (CLAUDE.md/fragment-2: 3 → 2); to avoid losing headers, restore the entire previous source file, including its original separators and final newline: refresh refused: full permutation"
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("p4 refresh = %v; want main-compatible refusal suffix %q", err, want)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused p4 refresh changed codex files")
	}
}

func TestRefreshNestedSameSubheadingSeparatorMovesWithSection(t *testing.T) {
	root, codex, out := quoteFixture(t, "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	var repeated []string
	for _, id := range m.parts {
		if strings.Contains(string(readFragmentBody(t, codex, id)), "- Повтор.\n") {
			repeated = append(repeated, id)
		}
	}
	for i, basis := range []string{"книга", "ручка"} {
		path := overridePath(codex, repeated[i])
		raw := strings.Replace(purposeRead(t, path), "основание: \n", "основание: (пользователь 03.02: «"+basis+"»)\n", 1)
		mustWrite(t, path, []byte(raw))
		m.fragmentHashes[repeated[i]] = sha([]byte(raw))
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("## B\n### Same\n- Повтор.\n## A\n### Same\n- Повтор.\n\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("N2-r refresh = %v; want main-compatible success", err)
	}
	if err := Build(codex, true); err != nil {
		t.Fatalf("N2-r build --check = %v; want source to match fragments", err)
	}
}

func TestAbsorbAcceptsLeadingBlankWithFilledHeader(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n- Пиши (пользователь 03.02: «ручка»).\n")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("\n- Читай.\n- Пиши.\n"))
	if err := Absorb(codex, out, AbsorbOptions{DraftDir: codex}); err != nil {
		t.Fatalf("absorb after adding a leading blank line = %v", err)
	}
}

func TestAbsorbRefusesNestedSameSubheadingPermutation(t *testing.T) {
	_, codex, out := quoteFixture(t, "## A\n### Same\n- Повтор.\n\n## B\n### Same\n- Повтор.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	var repeated []string
	for _, id := range m.parts {
		if strings.Contains(string(readFragmentBody(t, codex, id)), "- Повтор.\n") {
			repeated = append(repeated, id)
		}
	}
	for i, id := range repeated {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw := strings.Replace(purposeRead(t, path), "основание: \n", "основание: (пользователь 03.02: «"+[]string{"книга", "ручка"}[i]+"»)\n", 1)
		mustWrite(t, path, []byte(raw))
		m.fragmentHashes[id] = sha([]byte(raw))
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("## B\n### Same\n- Повтор.\n\n## A\n### Same\n- Повтор.\n"))
	before := writerFileHashes(t, codex)
	err := Absorb(codex, out, AbsorbOptions{DraftDir: codex})
	if err == nil || !strings.Contains(err.Error(), "absorb refused: full permutation") {
		t.Fatalf("absorb = %v; want ambiguous nested permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused nested absorb changed codex files")
	}
}

func TestRefreshRefusesR3LeadingBlankPermutation(t *testing.T) {
	root, codex, out := quoteFixture(t, "\nВступление.\n\n- Читай.\n\n- Пиши.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	var repeated []string
	for _, id := range m.parts {
		if strings.Contains(string(readFragmentBody(t, codex, id)), "- Читай.\n") || strings.Contains(string(readFragmentBody(t, codex, id)), "- Пиши.\n") {
			repeated = append(repeated, id)
		}
	}
	if len(repeated) != 2 {
		t.Fatalf("R3 text fragment IDs = %v, want two", repeated)
	}
	for i, item := range []struct{ body, basis string }{{"- Читай.", "книга"}, {"- Пиши.", "ручка"}} {
		id := repeated[i]
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw := purposeRead(t, path)
		raw = strings.Replace(raw, "основание: \n", "основание: (пользователь 03.02: «"+item.basis+"»)\n", 1)
		mustWrite(t, path, []byte(raw))
		m.fragmentHashes[id] = sha([]byte(raw))
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("\nВступление.\n\n- Пиши.\n\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("refresh = %v; want R3 permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused R3 permutation changed codex files")
	}
}

func TestRefreshPermutationMarkerTextDoesNotDisableRefusal(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n- Пример.\n  Зачем: буквальный текст\n")
	report := filepath.Join(root, "quotes.json")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: report}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Пиши.\n\n- Читай.\n- Пример.\n  Зачем: буквальный текст\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "refresh does not reorder items with filled headers") {
		t.Fatalf("refresh with literal purpose marker = %v, want refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh with literal purpose marker changed codex")
	}
}

func TestStatusRefusesPermutationInsteadOfRecommendingAbsorb(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).")
	report := filepath.Join(root, "quotes.json")
	if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: report}); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Пиши.\n\n- Читай."))
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	entry := entries[0]
	if entry.Command != "" || entry.Refusal == "" || !strings.Contains(entry.Refusal, "permutation") || strings.Contains(entry.Command, "absorb") {
		t.Fatalf("status entry = %+v; want permutation refusal and no absorb advice", entry)
	}
}

func TestRefreshPermutationRefusalNamesEveryMovedFilledHeader(t *testing.T) {
	root, codex, out := quoteFixture(t, "- А.\n\n- Б.\n- В.\n\n- Г.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	for i, basis := range []string{"один", "два", "три", "четыре"} {
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		mustWrite(t, path, raw)
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Б.\n\n- А.\n- Г.\n\n- В.\n"))
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil {
		t.Fatal("refresh succeeded; want permutation refusal")
	}
	for _, id := range m.parts {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("refusal %q does not list filled moved header %q", err, id)
		}
	}
}

func TestRefreshMainRefusalsTakePrecedenceOverPermutation(t *testing.T) {
	t.Run("edited fragment body", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[1])+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, path, []byte(strings.Replace(string(raw), "- Пиши.", "- Напиши.", 1)))
		mustWrite(t, out, []byte("- Пиши.\n\n- Читай.\n"))
		err = ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "fragment body was edited") || strings.Contains(err.Error(), "refresh does not reorder") {
			t.Fatalf("refresh = %v; want main's fragment body refusal", err)
		}
	})

	t.Run("whole file CRLF", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, out, []byte("- Пиши.\r\n\r\n- Читай.\r\n"))
		err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "line endings changed to CRLF") || strings.Contains(err.Error(), "refresh does not reorder") {
			t.Fatalf("refresh = %v; want main's CRLF refusal", err)
		}
	})

	t.Run("shared fragment", func(t *testing.T) {
		root := t.TempDir()
		codex := filepath.Join(root, "codex")
		a, b := filepath.Join(root, "rules.md"), filepath.Join(root, "copy.md")
		mustWrite(t, a, []byte("- Shared.\n\n- Alpha.\n"))
		mustWrite(t, b, []byte("- Shared.\n\n"))
		if err := ImportWithOptions(codex, a, ImportOptions{Home: root}); err != nil {
			t.Fatal(err)
		}
		maPath := filepath.Join(codex, "manifest", "rules.md.yaml")
		ma := mustReadManifest(t, maPath)
		shared := ma.parts[0]
		raw, err := os.ReadFile(filepath.Join(codex, "frag", filepath.FromSlash(shared)+".md"))
		if err != nil {
			t.Fatal(err)
		}
		fragPath := filepath.Join(codex, "frag", filepath.FromSlash(shared)+".md")
		raw = []byte(strings.Replace(string(raw), "основание: \n", "основание: общий источник\n", 1))
		mustWrite(t, fragPath, raw)
		ma.fragmentHashes[shared] = sha(raw)
		if err := writeManifest(maPath, ma, ma.links); err != nil {
			t.Fatal(err)
		}
		copyBody := []byte("- Shared.\n\n")
		mustWrite(t, b, copyBody)
		copyManifest := manifest{
			out: b, hash: sha(copyBody), builtHash: sha(copyBody), parts: []string{shared},
			fragmentHashes: map[string]string{shared: sha(raw)},
		}
		if err := writeManifest(filepath.Join(codex, "manifest", "copy.md.yaml"), copyManifest, nil); err != nil {
			t.Fatal(err)
		}
		if err := Build(codex, false); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, a, []byte("- Alpha.\n\n- Shared.\n"))
		err = ImportWithOptions(codex, a, ImportOptions{Refresh: true, Home: root})
		if err == nil || !strings.Contains(err.Error(), "refresh would change a fragment shared with") || strings.Contains(err.Error(), "refresh does not reorder") {
			t.Fatalf("refresh = %v; want main's shared fragment refusal", err)
		}
	})
}

func TestRefreshPermutationUsesProtectedFinalUnitsForSharedFragment(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	out := filepath.Join(root, "rules.md")
	initial := []byte("- Общий.\n- Читай.\n\n- Пиши.\n")
	mustWrite(t, out, initial)
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	m := mustReadManifest(t, filepath.Join(codex, "manifest", "rules.md.yaml"))
	shared := m.parts[0]
	copyOut := filepath.Join(root, "copy.md")
	copyBody := []byte("- Общий.\n")
	mustWrite(t, copyOut, copyBody)
	if err := writeManifest(filepath.Join(codex, "manifest", "copy.md.yaml"), manifest{
		out: copyOut, hash: sha(copyBody), builtHash: sha(copyBody), parts: []string{shared}, fragmentHashes: map[string]string{shared: m.fragmentHashes[shared]},
	}, nil); err != nil {
		t.Fatal(err)
	}
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	amendID := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
	addOverride(t, codex, amendID, m.parts[1], true)
	if err := ConfirmOverrides(codex, amendID); err != nil {
		t.Fatal(err)
	}
	for i, basis := range []string{"книга", "ручка"} {
		path := overridePath(codex, m.parts[i])
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		mustWrite(t, path, raw)
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(filepath.Join(codex, "manifest", "rules.md.yaml"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Общий.\n\n- Пиши.\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "refresh does not reorder items with filled headers") {
		t.Fatalf("refresh = %v; want permutation refusal based on final protected units", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
}

func TestRefreshPermutationAfterTwoSharedFragmentRefreshes(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	out := filepath.Join(root, "rules.md")
	mustWrite(t, out, []byte("- Общий.\n- Введение.\n- Читай.\n\n- Пиши.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	mp := filepath.Join(codex, "manifest", "rules.md.yaml")
	m := mustReadManifest(t, mp)
	sharedID := m.parts[0]
	sharedBody := []byte("- Общий.\n")
	copyOut := filepath.Join(root, "copy.md")
	mustWrite(t, copyOut, sharedBody)
	if err := writeManifest(filepath.Join(codex, "manifest", "copy.md.yaml"), manifest{
		out: copyOut, hash: sha(sharedBody), builtHash: sha(sharedBody), parts: []string{sharedID}, fragmentHashes: map[string]string{sharedID: m.fragmentHashes[sharedID]},
	}, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			t.Fatal(err)
		}
		basis := ""
		if bytes.Contains(body, []byte("Читай")) {
			basis = "книга"
		} else if bytes.Contains(body, []byte("Пиши")) {
			basis = "ручка"
		}
		if basis != "" {
			raw = []byte(strings.Replace(string(raw), "основание: \n", "основание: "+basis+"\n", 1))
			mustWrite(t, path, raw)
			m.fragmentHashes[id] = sha(raw)
		}
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	// The first refresh changes an unfilled item and makes protection move a
	// separator into the next unit while preserving the shared fragment.
	mustWrite(t, out, []byte("- Общий.\n\n- Вступление.\n- Читай.\n\n- Пиши.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("first refresh = %v; want successful separator protection", err)
	}
	mustWrite(t, out, []byte("- Общий.\n\n- Вступление.\n- Пиши.\n\n- Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("second refresh = %v; want permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused second refresh changed codex files")
	}
}

func TestRefreshPermutationRunsAfterMalformedIncomingOverridePreflight(t *testing.T) {
	root, codex, out := quoteFixture(t, "- А.\n\n- Б.\n- В.\n- Г.\n")
	mp := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	for i, basis := range []string{"один", "два", "три", "четыре"} {
		path := overridePath(codex, mp.parts[i])
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		mustWrite(t, path, raw)
		mp.fragmentHashes[mp.parts[i]] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "CLAUDE.md"), mp, mp.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	amend := filepath.Join(root, "amend.md")
	mustWrite(t, amend, []byte("- Поправка.\n"))
	if err := ImportWithOptions(codex, amend, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	amendID := mustReadManifest(t, manifestOf(t, codex, "amend.md")).parts[0]
	addOverride(t, codex, amendID, mp.parts[2], true)
	if err := ConfirmOverrides(codex, amendID); err != nil {
		t.Fatal(err)
	}
	amendPath := overridePath(codex, amendID)
	raw, err := os.ReadFile(amendPath)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.Replace(raw, []byte("цель: причина\nоснование: источник\n"), []byte("основание: источник\nцель: причина\n"), 1)
	mustWrite(t, amendPath, raw)
	mustWrite(t, out, []byte("- Б.\n\n- А.\n- Г.\n- В.\n"))
	before := writerFileHashes(t, codex)
	err = ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
	if err == nil || !strings.Contains(err.Error(), "invalid fragment header: keys out of order") || strings.Contains(err.Error(), "refresh does not reorder") {
		t.Fatalf("refresh = %v; want main's malformed override header refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	if !strings.Contains(entries[0].Command, "lex import --refresh") || strings.Contains(entries[0].Command, "absorb") {
		t.Fatalf("status command = %q; want main's refresh advice for the malformed override", entries[0].Command)
	}
}

func TestRefreshPermutationReview3LeadingLFChanges(t *testing.T) {
	t.Run("preserved leading LF still refuses swapped filled headers", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "\nВступление.\n\n- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, out, []byte("\nВступление.\n\n- Пиши.\n\n- Читай.\n"))
		before := writerFileHashes(t, codex)
		err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if !errorsIsRefreshPermutation(err) {
			t.Fatalf("refresh = %v; want permutation refusal", err)
		}
		if !mapsEqual(before, writerFileHashes(t, codex)) {
			t.Fatal("refused refresh changed codex files")
		}
	})
	t.Run("new leading LF with permutation is refused", func(t *testing.T) {
		root, codex, out := quoteFixture(t, "Вступление.\n\n- Читай (пользователь 03.02: «книга»).\n\n- Пиши (пользователь 03.02: «ручка»).\n")
		if err := QuotesToBasis(codex, QuotesToBasisOptions{Apply: true, Report: filepath.Join(root, "quotes.json")}); err != nil {
			t.Fatal(err)
		}
		if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, out, []byte("\nВступление.\n\n- Пиши.\n\n- Читай.\n"))
		before := writerFileHashes(t, codex)
		err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root})
		if !errorsIsRefreshPermutation(err) {
			t.Fatalf("refresh = %v; want permutation refusal", err)
		}
		if !mapsEqual(before, writerFileHashes(t, codex)) {
			t.Fatal("refused refresh changed codex files")
		}
	})
}

func TestRefreshPermutationAcceptsMultipleUnitsOwnedByOneFilledFragment(t *testing.T) {
	plain := []byte("- Read.\n- Б.\n- В.\n")
	units := split(plain)
	permutation := buildRefreshIndexPermutation(plain, units, []purposeSpan{{id: "rules/fragment-1", start: 0, end: 3}})
	if permutation == nil {
		t.Fatal("same-order units were not recognized as a permutation")
	}
	err := refreshPermutationRefusal("absorb", "rules.md", []preservedFragmentHeader{{id: "rules/fragment-1", hasValues: true}}, []int{0, 0, 0}, permutation)
	if err != nil {
		t.Fatalf("same-owner edit refused: %v", err)
	}
}

func TestRefreshPermutationRecognizesTargetsAfterCleanup(t *testing.T) {
	codex, out, m := ticketFixture(t, "- Intro.\n- Next.\n- Action Читай.\n\n- Action Пиши.\n")
	mustWrite(t, filepath.Join(codex, "purpose.json"), []byte("{\"print\":true}\n"))
	ticketHeader(t, codex, m.parts[0], "цель", "тест")
	ticketHeader(t, codex, m.parts[2], "основание", "книга")
	ticketHeader(t, codex, m.parts[3], "основание", "ручка")
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m.fragmentHashes[id] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Intro.\n\n  Зачем: тест\n- Next.\n- Action Пиши.\n\n- Action Читай.\n"))
	before := writerFileHashes(t, codex)
	err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: filepath.Dir(codex)})
	if !errorsIsRefreshPermutation(err) {
		t.Fatalf("refresh = %v; want permutation refusal", err)
	}
	if !mapsEqual(before, writerFileHashes(t, codex)) {
		t.Fatal("refused refresh changed codex files")
	}
}

func errorsIsRefreshPermutation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "refresh does not reorder items with filled headers")
}

func TestRefreshKeepsMainBehaviorForUnfilledPermutation(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Alpha.\n\n- Beta.\n")
	updated := []byte("- Beta.\n\n- Alpha.\n")
	if err := os.WriteFile(out, updated, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("refresh = %v; want main's successful refresh", err)
	}
}

func TestRefreshKeepsMainBodyMatchesForFilledPermutation(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Alpha.\n- Beta.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mp)
	for i, basis := range []string{"книга", "ручка"} {
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw := []byte(strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+basis+"\n", 1))
		if err := os.WriteFile(path, raw, 0644); err != nil {
			t.Fatal(err)
		}
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(mp, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("- Beta.\n- Alpha.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatalf("refresh = %v; want main's correct body matches", err)
	}
	m = mustReadManifest(t, mp)
	want := map[string]string{"- Alpha.\n": "книга", "- Beta.\n": "ручка"}
	for _, id := range m.parts {
		path := filepath.Join(codex, "frag", filepath.FromSlash(id)+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := fragmentBody(raw)
		if err != nil {
			t.Fatal(err)
		}
		if basis := headerFieldValue(fragmentHeader(raw), "основание"); basis != want[string(body)] {
			t.Errorf("part %s body %q has basis %q, want %q", id, body, basis, want[string(body)])
		}
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "- Beta.\n- Alpha.\n" {
		t.Fatalf("output after refresh = %q, %v; want requested reorder", got, err)
	}
}

func TestRefreshPrintedPurposeKeepsMainLayoutWhenSeparated(t *testing.T) {
	codex, out, m := ticketFixture(t, "- Один.\n- Два.\n- Три.\n")
	root := filepath.Dir(codex)
	mustWrite(t, filepath.Join(codex, "purpose.json"), []byte("{\"print\":true}\n"))

	for i, field := range []struct{ name, value string }{{"основание", "книга"}, {"цель", "тест"}, {"основание", "ручка"}} {
		ticketHeader(t, codex, m.parts[i], field.name, field.value)
		path := filepath.Join(codex, "frag", filepath.FromSlash(m.parts[i])+".md")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m.fragmentHashes[m.parts[i]] = sha(raw)
	}
	if err := writeManifest(manifestOf(t, codex, "rules.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Ноль.\n- Один.\n- Два.\n\n  Зачем: тест\n- Три.\n"))
	if err := ImportWithOptions(codex, out, ImportOptions{Refresh: true, Home: root}); err != nil {
		t.Fatal(err)
	}
	m = mustReadManifest(t, manifestOf(t, codex, "rules.md"))
	found := false
	for _, id := range m.parts {
		raw, err := os.ReadFile(filepath.Join(codex, "frag", filepath.FromSlash(id)+".md"))
		if err != nil {
			t.Fatal(err)
		}
		if headerFieldValue(fragmentHeader(raw), "цель") == "тест" {
			found = true
		}
	}
	if !found {
		t.Fatal("refresh lost the printed purpose header")
	}
}

func headerFieldValue(header []byte, field string) string {
	for line := range strings.SplitSeq(string(header), "\n") {
		if value, ok := strings.CutPrefix(line, field+": "); ok {
			return value
		}
	}
	return ""
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

func TestFinalOwnerCheckRefusesUnreadableRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads files without permission")
	}
	for _, operation := range []string{"refresh", "absorb"} {
		t.Run(operation, func(t *testing.T) {
			codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
			store := filepath.Join(filepath.Dir(codex), "store")
			if err := os.Mkdir(store, 0o755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(store, "note.md")
			mustWrite(t, target, []byte("---\nid: note\nцель: \nоснование: ручка\nснять_когда: \nзапись: true\n---\n- Пиши.\n"))
			if err := os.Symlink(target, overridePath(codex, "note")); err != nil {
				t.Fatal(err)
			}
			if err := Build(codex, true); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, out, []byte("- Пиши.\n"))
			if err := os.Chmod(store, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(store, 0o755) })
			before := mustRead(t, overridePath(codex, "rules.md/fragment-1"))
			var err error
			if operation == "refresh" {
				err = ImportWithOptions(codex, out, ImportOptions{Home: filepath.Dir(codex), Refresh: true})
			} else {
				err = Absorb(codex, out, AbsorbOptions{})
			}
			// Refresh already stops on reading the record; absorb reaches the owner check.
			if err == nil || operation == "absorb" && !strings.Contains(err.Error(), "cannot read fragment note to check owners") {
				t.Fatalf("%s = %v, want refusal on unreadable record", operation, err)
			}
			if after := mustRead(t, overridePath(codex, "rules.md/fragment-1")); !bytes.Equal(before, after) {
				t.Fatalf("%s wrote fragment-1 before refusing: %q", operation, after)
			}
		})
	}
}
