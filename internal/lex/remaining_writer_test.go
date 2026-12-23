package lex

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestForeignHeaderBehindInvisiblePrefixRefused(t *testing.T) {
	prefixes := []struct {
		name string
		data []byte
	}{
		{name: "BOM", data: []byte("\xef\xbb\xbf")},
		{name: "ZWSP", data: []byte("\xe2\x80\x8b")},
		{name: "BOM and space", data: []byte("\xef\xbb\xbf ")},
		{name: "BOM before front matter", data: []byte("\xef\xbb\xbf---\nname: x\n---\n")},
	}
	for _, prefix := range prefixes {
		t.Run(prefix.name, func(t *testing.T) {
			t.Run("import", func(t *testing.T) {
				dir := t.TempDir()
				codex := filepath.Join(dir, "codex-b")
				out := filepath.Join(dir, "source.md")
				foreign := append(append([]byte(nil), prefix.data...), generatedMarkerForCodex("source", filepath.Join(dir, "codex-a"))...)
				foreign = append(foreign, []byte("# Source\n")...)
				mustWrite(t, out, foreign)
				err := ImportWithOptions(codex, out, ImportOptions{Home: dir})
				if err == nil || !strings.Contains(err.Error(), "output belongs to codex") || !strings.Contains(err.Error(), filepath.Join(dir, "codex-a")) {
					t.Fatalf("import = %v, want foreign codex refusal", err)
				}
			})

			for _, operation := range []string{"absorb"} {
				t.Run(operation, func(t *testing.T) {
					dir := t.TempDir()
					out := filepath.Join(dir, "source.md")
					codex := filepath.Join(dir, "codex-b")
					body := []byte("# Source\n\n- one\n")
					mustWrite(t, out, body)
					if err := ImportWithOptions(codex, out, ImportOptions{Home: dir}); err != nil {
						t.Fatal(err)
					}
					foreign := append(generatedMarkerForCodex("source", filepath.Join(dir, "codex-a")), body...)
					mustWrite(t, out, append(append([]byte(nil), prefix.data...), foreign...))
					var err error
					err = Absorb(codex, out, AbsorbOptions{})
					if err == nil || !strings.Contains(err.Error(), "output belongs to codex") {
						t.Fatalf("%s = %v, want foreign codex refusal", operation, err)
					}
				})
			}

			t.Run("check and status match unprefixed advice", func(t *testing.T) {
				dir := t.TempDir()
				out := filepath.Join(dir, "source.md")
				codex := filepath.Join(dir, "codex-b")
				body := []byte("# Source\n\n- one\n")
				mustWrite(t, out, body)
				if err := ImportWithOptions(codex, out, ImportOptions{Home: dir}); err != nil {
					t.Fatal(err)
				}
				foreign := append(generatedMarkerForCodex("source", filepath.Join(dir, "codex-a")), body...)
				mustWrite(t, out, foreign)
				_, baseCheckErr := CheckWithWarnings(codex, CheckOptions{})
				if baseCheckErr == nil {
					t.Fatal("check succeeded, want foreign codex advice")
				}
				baseStatus, err := Status(codex)
				if err != nil || len(baseStatus) != 1 {
					t.Fatalf("status without prefix = %#v, %v", baseStatus, err)
				}

				mustWrite(t, out, append(append([]byte(nil), prefix.data...), foreign...))
				_, prefixedCheckErr := CheckWithWarnings(codex, CheckOptions{})
				if prefixedCheckErr == nil || prefixedCheckErr.Error() != baseCheckErr.Error() {
					t.Fatalf("check with prefix = %v, without prefix = %v", prefixedCheckErr, baseCheckErr)
				}
				prefixedStatus, err := Status(codex)
				if err != nil || len(prefixedStatus) != 1 {
					t.Fatalf("status with prefix = %#v, %v", prefixedStatus, err)
				}
				if baseStatus[0].ForeignCodex == "" || prefixedStatus[0].ForeignCodex != baseStatus[0].ForeignCodex || prefixedStatus[0].Command != baseStatus[0].Command || prefixedStatus[0].Refusal != baseStatus[0].Refusal {
					t.Fatalf("status with prefix = %#v, without prefix = %#v", prefixedStatus[0], baseStatus[0])
				}
			})
		})
	}
}

// A worktree copy with a byte order mark before its front matter keeps the foreign header on the
// line after the front matter; the advice names that line, not the fence the mark stands on.

func TestBOMBeforeHeaderRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(dir, codex, out string) error
	}{
		{"absorb", func(_, codex, out string) error { return Absorb(codex, out, AbsorbOptions{}) }},

		{"check", func(_, codex, out string) error { _, err := CheckWithWarnings(codex, CheckOptions{}); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, out, codex, _, data := builtWithHeader(t, "# A\n\n- one\n")
			mustWrite(t, out, append([]byte("\xef\xbb\xbf"), data...))
			before, err := snapshotCodexFiles(codex)
			if err != nil {
				t.Fatal(err)
			}
			err = tc.run(dir, codex, out)
			if err == nil || !strings.Contains(err.Error(), "byte order mark") {
				t.Fatalf("%s = %v, want a refusal naming the byte order mark", tc.name, err)
			}
			after, err := snapshotCodexFiles(codex)
			if err != nil {
				t.Fatal(err)
			}
			if changed := changedCodexFiles(before, after); len(changed) > 0 {
				t.Fatalf("%s changed the codex: %v", tc.name, changed)
			}
		})
	}
	t.Run("status", func(t *testing.T) {
		_, out, codex, _, data := builtWithHeader(t, "# A\n\n- one\n")
		mustWrite(t, out, append([]byte("\xef\xbb\xbf"), data...))
		status, err := Status(codex)
		if err != nil {
			t.Fatal(err)
		}
		if len(status) != 1 || !strings.Contains(status[0].Refusal, "byte order mark") || status[0].Command != "" {
			t.Fatalf("status = %#v, want a byte order mark refusal without a command", status)
		}
	})
}

// A byte order mark before front matter hides the front matter and the header
// after it; absorb names the mark rather than text above the header.

func TestMixedCRLFSharedRefusal(t *testing.T) {
	cases := []struct {
		name       string
		a, b       []byte
		editNeedle string
	}{
		{
			name: "unchanged",
			a:    []byte("# A\r\n\r\nown before\r\n\r\nshared para\n\nown after\r\n"),
			b:    []byte("# B\n\nshared para\n"),
		},
		{
			name:       "ownedit",
			a:          []byte("# A\r\n\r\nown before\r\n\r\nshared para\n\nown after\r\n"),
			b:          []byte("# B\n\nshared para\n"),
			editNeedle: "own before",
		},
		{
			name:       "sharededit",
			a:          []byte("# A\r\n\r\nown before\r\n\r\nshared para\n\nown after\r\n"),
			b:          []byte("# B\n\nshared para\n"),
			editNeedle: "shared para",
		},
		{
			name: "sharedcrlf",
			a:    []byte("# A\n\nown before\n\nshared para\r\n\r\nown after\n"),
			b:    []byte("# B\r\n\r\nshared para\r\n"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			codex := filepath.Join(root, "codex")
			a, b := filepath.Join(root, "docs", "a.md"), filepath.Join(root, "docs", "b.md")
			if err := os.MkdirAll(filepath.Dir(a), directoryMode); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, a, tc.a)
			mustWrite(t, b, tc.b)
			if err := ImportWithOptions(codex, a, ImportOptions{Home: root}); err != nil {
				t.Fatal(err)
			}
			if err := ImportWithOptions(codex, b, ImportOptions{Home: root}); err != nil {
				t.Fatal(err)
			}
			if err := Build(codex, false); err != nil {
				t.Fatal(err)
			}
			built, err := os.ReadFile(a)
			if err != nil {
				t.Fatal(err)
			}
			if uniformLineEnding(absorbLines(built)) != lineEndingMixed {
				t.Fatalf("fixture output endings = %v, want mixed", uniformLineEnding(absorbLines(built)))
			}
			crlf := bytes.ReplaceAll(bytes.ReplaceAll(built, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
			if tc.editNeedle != "" {
				crlf = bytes.Replace(crlf, []byte(tc.editNeedle), []byte(tc.editNeedle+" edited"), 1)
			}
			mustWrite(t, a, crlf)
			bBefore, err := os.ReadFile(b)
			if err != nil {
				t.Fatal(err)
			}
			codexBefore := treeBytes(t, codex)

			for _, operation := range []struct {
				name string
				run  func() error
			}{
				{name: "absorb", run: func() error { return Absorb(codex, a, AbsorbOptions{DraftDir: codex}) }},
			} {
				t.Run(operation.name, func(t *testing.T) {
					err := operation.run()
					assertMixedCRLFRefusal(t, err)
					assertMixedCRLFUnchanged(t, codexBefore, codex, crlf, a, bBefore, b, operation.name)
				})
			}

			entries, err := StatusWithHome(codex, root)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, entry := range entries {
				if entry.Output != a {
					continue
				}
				found = true
				assertMixedCRLFRefusal(t, errors.New(entry.Refusal+" "+entry.Command))
			}
			if !found {
				t.Fatalf("status has no entry for %s", a)
			}

			_, err = CheckWithWarnings(codex, CheckOptions{})
			assertMixedCRLFRefusal(t, err)
			assertMixedCRLFUnchanged(t, codexBefore, codex, crlf, a, bBefore, b, "status or check")
		})
	}
}

func TestSharedDropAdviceSortsAndDeduplicates(t *testing.T) {

	t.Run("absorb", func(t *testing.T) {
		advice, ok, err := sharedDropAdvice(
			"selected.md",
			[]string{"z-shared", "a-shared", "z-shared"},
			[][2]int{{0, 1}, {1, 2}, {2, 3}},
			[][]byte{[]byte("z paragraph\n"), []byte("a paragraph\n"), []byte("z paragraph\n")},
			nil,
			adviceOrderingCatalog(),
		)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Fatal("expected shared-drop advice")
		}
		want := "first delete only the shared paragraphs `a-shared`, `z-shared` (still used by a.md, b.md, z.md)"
		if !strings.Contains(advice, want) {
			t.Fatalf("absorb advice = %q, want sorted unique advice %q", advice, want)
		}
	})
}

func TestAbsorbEditsDraftInPlace(t *testing.T) {
	_, codex, out := quoteFixture(t, "- Поправка первая.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	id := mustReadManifest(t, mp).parts[0]
	path := overridePath(codex, id)
	raw := strings.Replace(purposeRead(t, path), "цель: \n", "цель: Сохранить порядок\n", 1)
	raw = strings.Replace(raw, "снять_когда: \n", "снять_когда: После проверки\ndraft: true\n", 1)
	mustWrite(t, path, []byte(raw))

	before := purposeRead(t, path)
	if !strings.Contains(before, "draft: true\n") {
		t.Fatalf("expected a quoted draft: %s", before)
	}
	mustWrite(t, out, []byte("- Поправка уточнена.\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("draft: true\n", "", "первая", "уточнена").Replace(before)
	if parts := mustReadManifest(t, mp).parts; len(parts) != 1 || parts[0] != id || purposeRead(t, path) != want {
		t.Fatalf("expected same fragment without draft: parts=%v, want %s", parts, want)
	}
}

func TestAbsorbRefusesDeletingDraftOnlyHeader(t *testing.T) {
	root, codex, out := quoteFixture(t, "- First\n- Second\n")
	id := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	path := overridePath(codex, id)
	mustWrite(t, path, []byte(strings.Replace(purposeRead(t, path), "снять_когда: \n", "снять_когда: \ndraft: true\n", 1)))
	mustWrite(t, out, []byte("- Second\n"))
	assertAbsorbRefusal(t, root, codex, out, id, false)
}

func TestStatusAbsorbCanDetachSharedDraft(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первая правка.\n- Второй пункт.\n")
	id := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	path := overridePath(codex, id)
	mustWrite(t, path, []byte(strings.Replace(purposeRead(t, path), "снять_когда: \n", "снять_когда: \ndraft: true\n", 1)))
	shareFixtureFragment(t, codex, out, "- Первая правка.\n")
	mp := manifestOf(t, codex, "CLAUDE.md")
	mustWrite(t, out, []byte("- Второй пункт.\n"))
	before := writerFileHashes(t, root)
	entries, err := StatusWithHome(codex, root)
	want := "lex absorb --codex " + ShellQuoteArg(codex) + " " + ShellQuoteArg(out)
	if err != nil || len(entries) != 1 || entries[0].Refusal != "" || entries[0].Command != want {
		t.Fatalf("status = %+v, %v, want %q", entries, err, want)
	}
	if !maps.Equal(before, writerFileHashes(t, root)) {
		t.Fatal("status wrote files")
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	after := writerFileHashes(t, root)
	if before[mp] == after[mp] || strings.Contains(purposeRead(t, mp), id) {
		t.Fatal("absorb did not detach the shared draft")
	}
	delete(before, mp)
	delete(after, mp)
	if !maps.Equal(before, after) {
		t.Fatal("absorb changed files other than the selected manifest")
	}
	assertManifestHealthy(t, codex)
}

func TestFinalOwnerCheckArchive(t *testing.T) {
	for _, operation := range []string{"absorb"} {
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
					if err := importData(codex, filepath.Join(filepath.Dir(codex), "other.md"), "other.md", []byte("- Пиши.\n")); err != nil {
						t.Fatal(err)
					}
					ticketHeader(t, codex, "other.md/fragment-1", "основание", "ручка")
					if err := Build(codex, false); err != nil {
						t.Fatal(err)
					}
				}
				mustWrite(t, overridePath(codex, "note"), []byte(tc.note))
				checkOwnerOperation(t, codex, out, "- Пиши.\n", tc.refuse)
			})
		}
	}
}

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
			codex, _ := twoBlockFixture(t, tc.bases)
			m := mustReadManifest(t, manifestOf(t, codex, "rules.md"))
			catalog, err := listManifestCatalog(codex)
			if err != nil {
				t.Fatal(err)
			}
			planned := []plannedOwnerFragment{
				{id: m.parts[0], raw: []byte("---\nid: " + m.parts[0] + "\nцель: \nоснование: " + tc.bases[0] + "\nснять_когда: \n---\n" + read)},
				{id: m.parts[1], raw: []byte("---\nid: " + m.parts[1] + "\nцель: \nоснование: " + tc.bases[1] + "\nснять_когда: \n---\n" + strings.TrimPrefix(tc.updated, read))},
			}
			err = refuseChangedFragmentOwners(codex, m.parts, planned, catalog)
			if tc.refuse && (err == nil || !strings.Contains(err.Error(), "would assign basis")) {
				t.Fatalf("owner check = %v, want basis refusal", err)
			}
			if !tc.refuse && err != nil {
				t.Fatalf("owner check = %v, want no refusal", err)
			}
		})
	}
}

func TestFinalOwnerCheckBodyLines(t *testing.T) {
	for _, operation := range []string{"absorb"} {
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
				checkOwnerOperation(t, codex, out, tc.updated, tc.mask)
			})
		}
	}
}

// Entries that hold no fragments must not block absorb.
// twoBlockFixture merges "- Пиши." into the fragment of "- Читай."; "- Беги."
// keeps a fragment of its own.

func TestFinalOwnerCheckIgnoresBlocksOfRecord(t *testing.T) {
	for _, operation := range []string{"absorb"} {
		t.Run(operation, func(t *testing.T) {
			codex, out, _ := ownerFixture(t, "## Старое\n", "книга")
			record := "---\nid: archive/note\nцель: \nоснование: ручка\nснять_когда: \nзапись: true\n---\n## Общее\n\n- Иное.\n"
			path := overridePath(codex, "archive/note")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, path, []byte(record))
			checkOwnerOperation(t, codex, out, "## Общее\n", false)
		})
	}
}

func TestFinalOwnerCheckIgnoresForeignEntries(t *testing.T) {
	for _, operation := range []string{"absorb"} {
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
				checkOwnerOperation(t, codex, out, "- Пиши.\n", false)
			})
		}
	}
}

func TestFinalOwnerCheckLinkedDirectory(t *testing.T) {
	for _, operation := range []string{"absorb"} {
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
				checkOwnerOperation(t, codex, out, "- Пиши.\n", !tc.second)
			})
		}
	}
}

func TestFinalOwnerCheckRefusesRepeatedTextBasisSwap(t *testing.T) {
	for _, tc := range []struct{ name, gap string }{
		{"repeat", ""},
		{"space", " \n"},
		{"tab", "\t\n"},
		{"nbsp", "\u00a0\n"},
		{"files", ""},
		{"frag", ""},
		{"topic", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			checkOwnerOperation(t, codex, out, "- Повтор.\n"+tc.gap+"- Пиши.\n- Повтор.\n- Читай.\n", true)
		})
	}
}

func TestFinalOwnerCheckRefusesUnreadableRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads files without permission")
	}
	for _, operation := range []string{"absorb"} {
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
			err := Absorb(codex, out, AbsorbOptions{})
			if err == nil || !strings.Contains(err.Error(), "cannot read fragment note to check owners") {
				t.Fatalf("absorb = %v, want refusal on unreadable record", err)
			}
			if after := mustRead(t, overridePath(codex, "rules.md/fragment-1")); !bytes.Equal(before, after) {
				t.Fatalf("%s wrote fragment-1 before refusing: %q", operation, after)
			}
		})
	}
}

func TestReorderRefusesToLoseBasis(t *testing.T) {
	for _, tc := range []struct {
		name, updated string
		bases         [2]string
		refuse        bool
	}{
		{"absorb moves block out", "- Читай.\n- Беги.\n- Пиши.\n", [2]string{"книга", "ручка"}, true},
		{"absorb moves block out past a line of spaces", "- Читай.\n- Беги.\n \n- Пиши.\n", [2]string{"книга", "ручка"}, true},
		{"absorb swaps blocks of one fragment", "- Пиши.\n- Читай.\n- Беги.\n", [2]string{"книга", "ручка"}, false},
		{"reorder without bases", "- Читай.\n- Беги.\n- Пиши.\n", [2]string{"", ""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codex, out := twoBlockFixture(t, tc.bases)
			mustWrite(t, out, []byte(tc.updated))
			before := writerFileHashes(t, codex)
			want := errAbsorbPermutation
			err := Absorb(codex, out, AbsorbOptions{})
			if !tc.refuse {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.HasSuffix(err.Error(), want.Error()) || !maps.Equal(before, writerFileHashes(t, codex)) {
				t.Fatalf("absorb = %v; want permutation refusal without writes", err)
			}
		})
	}
}

// The target of an incoming link must keep all of its text.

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

func TestStatusAdvisesAbsorbAroundRecord(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Читай.\n", "книга")
	root := filepath.Dir(codex)
	path := overridePath(codex, "rules.md/fragment-2")
	record := []byte(ownerRecord("архив", "- Архив.\n"))
	mustWrite(t, path, record)
	mustWrite(t, out, []byte("- Читай.\n- Пиши.\n"))
	before := fragSymlinkHashes(t, root)
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Command, "lex absorb --codex ") || entries[0].Refusal != "" {
		t.Fatalf("status = %+v, %v, want absorb advice", entries, err)
	}
	err = Absorb(codex, out, AbsorbOptions{})
	if err != nil {
		t.Fatalf("absorb = %v, want it to allocate a new fragment around the record", err)
	}
	if !bytes.Equal(record, mustRead(t, path)) {
		t.Fatal("absorb overwrote the record")
	}
	if maps.Equal(before, fragSymlinkHashes(t, root)) {
		t.Fatal("absorb did not add the edited fragment")
	}
}

func TestAbsorbAcceptsLeadingBlankWithFilledHeader(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Читай.\n\n- Пиши.\n", "книга", "ручка")
	mustWrite(t, out, []byte("\n- Читай.\n- Пиши.\n"))
	if err := Absorb(codex, out, AbsorbOptions{DraftDir: codex}); err != nil {
		t.Fatalf("absorb after adding a leading blank line = %v", err)
	}
}

func TestStatusRecommendsAbsorbForSafePermutation(t *testing.T) {
	codex, out, _ := ownerFixture(t, "- Читай.\n\n- Пиши.\n", "книга", "ручка")
	root := filepath.Dir(codex)
	mustWrite(t, out, []byte("- Пиши.\n\n- Читай.\n"))
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("status = %+v, %v", entries, err)
	}
	entry := entries[0]
	if !strings.HasPrefix(entry.Command, "lex absorb --codex ") || entry.Refusal != "" {
		t.Fatalf("status entry = %+v; want absorb advice for a safe permutation", entry)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatalf("status-advised absorb = %v", err)
	}
	if err := Build(codex, true); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"rules.md/fragment-1": "книга", "rules.md/fragment-2": "ручка"} {
		got := fragmentHeaderValues(mustRead(t, overridePath(codex, id)))["основание"][0]
		if got != want {
			t.Errorf("fragment %s basis = %q, want %q", id, got, want)
		}
	}
}

func TestStatusShowsForeignOwnerBeforeWritePreflight(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первое правило.\n")
	manifestPath := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, manifestPath)
	m.header = true
	if err := writeManifest(manifestPath, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := Build(codex, false); err != nil {
		t.Fatal(err)
	}
	content := mustReadBytes(t, out)
	content = []byte("<!-- lex: собран из ~/other/manifest/rules.md.yaml. Правь фрагменты в ~/other/frag -->\n" + strings.SplitN(string(content), "\n", 2)[1])
	mustWrite(t, out, content)
	if err := os.Chmod(manifestPath, 0444); err != nil {
		t.Fatal(err)
	}
	entries, err := StatusWithHome(codex, root)
	if err != nil || len(entries) != 1 || entries[0].Refusal != "" || entries[0].ForeignCodex == "" || !strings.Contains(entries[0].Command, "lex build --force") {
		t.Fatalf("status = %+v, %v; want foreign owner diagnosis", entries, err)
	}
}

func TestStatusKeepsAbsorbWithReadOnlyIncomingManifest(t *testing.T) {
	root, codex, out := quoteFixture(t, "- Первое правило.\n")
	mainManifest := manifestOf(t, codex, "CLAUDE.md")
	m := mustReadManifest(t, mainManifest)
	m.header = true
	if err := writeManifest(mainManifest, m, m.links); err != nil {
		t.Fatal(err)
	}
	if err := BuildWithOptions(codex, BuildOptions{Force: true}); err != nil {
		t.Fatal(err)
	}

	incoming := filepath.Join(root, "incoming.md")
	mustWrite(t, incoming, []byte("- Incoming rule.\n"))
	if err := ImportWithOptions(codex, incoming, ImportOptions{Home: root}); err != nil {
		t.Fatal(err)
	}
	incomingManifest := manifestOf(t, codex, "incoming.md")
	if err := os.Chmod(incomingManifest, 0444); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, append(mustRead(t, out), '\n'))

	entries, err := StatusWithHome(codex, root)
	want := "lex absorb --codex " + ShellQuoteArg(codex) + " " + ShellQuoteArg(out)
	if err != nil || len(entries) != 1 || entries[0].Refusal != "" || entries[0].Command != want {
		t.Fatalf("status = %+v, %v; want absorb %q", entries, err, want)
	}
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatalf("absorb with read-only incoming manifest: %v", err)
	}
}

func TestAbsorbKeepsSharedFragmentBytes(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"own paragraph", "own para", "own para edited"},
		{"heading", "# A", "# A edited"},
		{"new paragraph", "own para\n", "own para\n\nnew para\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, codex, a, b := sharedEditFixture(t)
			mustWrite(t, a, []byte("# A\n\nshared para\n\nown para\n"))
			if err := Absorb(codex, a, AbsorbOptions{}); err != nil {
				t.Fatal(err)
			}
			m, err := readManifest(filepath.Join(codex, "manifest", codexKey("docs/a.md")+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			var sharedPath string
			for _, id := range m.parts {
				path := overridePath(codex, id)
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), "shared para") {
					sharedPath = path
				}
			}
			before, err := os.ReadFile(sharedPath)
			if err != nil {
				t.Fatal(err)
			}
			other, err := os.ReadFile(b)
			if err != nil {
				t.Fatal(err)
			}
			want := []byte(strings.Replace("# A\n\nshared para\n\nown para\n", tc.from, tc.to, 1))
			mustWrite(t, a, want)
			if err := Absorb(codex, a, AbsorbOptions{}); err != nil {
				t.Fatalf("absorb: %v", err)
			}
			after, err := os.ReadFile(sharedPath)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("shared fragment changed: before %q, after %q, err %v", before, after, err)
			}
			if err := Build(codex, false); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(a)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("built a = %q, want %q: %v", got, want, err)
			}
			got, err = os.ReadFile(b)
			if err != nil || !bytes.Equal(got, other) {
				t.Fatalf("built b = %q, want %q: %v", got, other, err)
			}
			if _, err := CheckWithWarnings(codex, CheckOptions{}); err != nil {
				t.Fatalf("check: %v", err)
			}
		})
	}
}

func TestAbsorbPreservesQuotedBasisHeader(t *testing.T) {
	_, codex, out := quoteFixture(t, "- Поправка первая.\n")
	id := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md")).parts[0]
	path := overridePath(codex, id)
	quote := "(пользователь 14.04: «Сохранить пример»)"
	raw := strings.Replace(purposeRead(t, path), "основание: \n", "основание: "+quote+"\n", 1)
	mustWrite(t, path, []byte(raw))
	m := mustReadManifest(t, manifestOf(t, codex, "CLAUDE.md"))
	m.fragmentHashes[id] = sha([]byte(raw))
	if err := writeManifest(manifestOf(t, codex, "CLAUDE.md"), m, m.links); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, out, []byte("- Поправка уточнена.\n"))
	if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
		t.Fatal(err)
	}
	got := purposeRead(t, path)
	if !strings.Contains(got, "основание: "+quote+"\n") || !strings.Contains(got, "- Поправка уточнена.\n") {
		t.Fatalf("absorb did not preserve quoted basis while editing body: %s", got)
	}
}

func TestCheckNormalizesDiskRecordWarnings(t *testing.T) {
	codex, _, _, card := ruleCodeFixture(t)
	record := filepath.Join(codex, "frag", "orphan", "record.md")
	if err := os.MkdirAll(filepath.Dir(record), 0755); err != nil {
		t.Fatal(err)
	}
	raw := []byte("---\nid: record\nцель: goal\nоснование: basis\nснять_когда: condition\nзапись: true\nкод: " + filepath.Join(filepath.Dir(card), "missing.md") + "\n---\nrecord body\n")
	mustWrite(t, record, raw)
	canonical, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reorderRequiredHeaderForTest(t, record)
	reordered, err := CheckWithWarnings(codex, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !sameWarningList(withoutHeaderFindings(canonical), withoutHeaderFindings(reordered)) {
		t.Fatalf("disk record warnings changed beyond findings: canonical=%v reordered=%v", canonical, reordered)
	}
	if !hasHeaderFindingLine(reordered, record, "out of order") {
		t.Fatalf("missing path-bound header finding: %v", reordered)
	}
	for _, want := range []string{"target not found", "link unconfirmed"} {
		if !strings.Contains(strings.Join(reordered, "\n"), want) {
			t.Fatalf("missing %q: %v", want, reordered)
		}
	}
}

func TestRuleCodeDebtRestored(t *testing.T) {
	codex, out, frag, card := ruleCodeFixture(t)
	linkRule(t, codex, frag, card)
	linked, err := os.ReadFile(frag)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		mustWrite(t, out, []byte("second rule\n"))
		if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
			t.Fatal(err)
		}
		debt, err := CodeDebt(codex)
		if err != nil || len(debt) != 1 || !strings.Contains(debt[0], card) {
			t.Fatalf("absorb %d: debt %v, error %v", i, debt, err)
		}
		mustWrite(t, out, []byte("first rule\n\nsecond rule\n"))
		if err := Absorb(codex, out, AbsorbOptions{}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			mustWrite(t, frag, linked)
			mp := filepath.Join(codex, "manifest", "rules.md.yaml")
			m, err := readManifest(mp)
			if err != nil {
				t.Fatal(err)
			}
			m.fragmentHashes["rules.md/first-rule-1"] = sha(linked)
			if err := writeManifest(mp, m, m.links); err != nil {
				t.Fatal(err)
			}
		}
	}
	linkRule(t, codex, frag, card)
	debt, err := CodeDebt(codex)
	if err != nil || len(debt) != 0 {
		t.Fatalf("confirmed: debt %v, error %v", debt, err)
	}
}
