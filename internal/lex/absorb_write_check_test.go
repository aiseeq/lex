package lex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Absorb checks every file and directory it will change before the first write.
func TestAbsorbRefusesReadOnlyFilesBeforeWriting(t *testing.T) {
	fragment := func(n int) func(string, manifest) string {
		return func(codex string, m manifest) string { return overridePath(codex, m.parts[n]) }
	}
	const edited = "- Читай вслух.\n\n- Пиши вслух.\n"
	for name, test := range map[string]struct {
		path func(codex string, m manifest) string
		mode os.FileMode
		text string
	}{
		"manifest":      {func(codex string, _ manifest) string { return manifestOf(t, codex, "rules.md") }, 0o444, edited},
		"last fragment": {fragment(1), 0o444, edited},
		"removed":       {fragment(1), 0o444, "- Читай.\n"},
		"directory": {func(codex string, m manifest) string { return filepath.Dir(overridePath(codex, m.parts[0])) },
			0o555, "- Читай вслух.\n\n- Пиши.\n\n- Думай.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			codex, out, m := ownerFixture(t, "- Читай.\n\n- Пиши.\n", "книга", "ручка")
			path := test.path(codex, m)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, test.mode); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(path, info.Mode()); err != nil {
					t.Error(err)
				}
			})
			mustWrite(t, out, []byte(test.text))
			before := writerFileHashes(t, codex)
			if err := Absorb(codex, out, AbsorbOptions{Force: true}); !errors.Is(err, fs.ErrPermission) {
				t.Errorf("absorb = %v; want a permission refusal", err)
			}
			if !mapsEqual(before, writerFileHashes(t, codex)) {
				t.Error("refused absorb changed codex files")
			}
		})
	}
}

// Opening a FIFO blocks until a writer appears, so no command may read one.
func TestCommandsDoNotOpenFIFOInFrag(t *testing.T) {
	for name, run := range map[string]func(codex, out string) error{
		"status": func(codex, out string) error { _, err := StatusWithHome(codex, filepath.Dir(codex)); return err },
		"check":  func(codex, out string) error { _, err := CheckWithWarnings(codex, CheckOptions{}); return err },
		"refresh": func(codex, out string) error {
			return ImportWithOptions(codex, out, ImportOptions{Home: filepath.Dir(codex), Refresh: true})
		},
		"absorb": func(codex, out string) error { return Absorb(codex, out, AbsorbOptions{}) },
		"import": func(codex, _ string) error {
			fresh := filepath.Join(filepath.Dir(codex), "loose")
			if err := os.WriteFile(fresh, []byte("- Стой.\n"), 0o644); err != nil {
				return err
			}
			err := ImportWithOptions(codex, fresh, ImportOptions{Home: filepath.Dir(codex)})
			if !errors.Is(err, errSpecialFragment) {
				t.Errorf("import over a FIFO = %v; want %v", err, errSpecialFragment)
			}
			return nil
		},
		"confirm": func(codex, _ string) error { return ConfirmCodeLinks(codex, "rules.md/pipe.md") },
		"listed": func(codex, out string) error {
			path := overridePath(codex, mustReadManifest(t, manifestOf(t, codex, "rules.md")).parts[1])
			if err := os.Remove(path); err != nil {
				return err
			}
			if err := syscall.Mkfifo(path, 0o644); err != nil {
				return err
			}
			err := Absorb(codex, out, AbsorbOptions{})
			if !errors.Is(err, errSpecialFragment) {
				t.Errorf("absorb of a listed FIFO = %v; want %v", err, errSpecialFragment)
			}
			return Build(codex, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			codex, out, _ := ownerFixture(t, "- Читай.\n\n- Пиши.\n", "книга", "ручка")
			for _, file := range []string{"rules.md/pipe.md", "loose/fragment-1.md"} {
				path := filepath.Join(codex, "frag", filepath.FromSlash(file))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := syscall.Mkfifo(path, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite(t, out, []byte("- Читай.\n\n- Пиши вслух.\n"))
			done := make(chan struct{})
			go func() {
				defer close(done)
				if err := run(codex, out); err != nil {
					t.Logf("%s: %v", name, err)
				}
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatalf("%s opened a FIFO and hangs", name)
			}
		})
	}
}
