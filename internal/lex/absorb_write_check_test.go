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

// Absorb checks every file it will change before the first write.
func TestAbsorbRefusesReadOnlyFilesBeforeWriting(t *testing.T) {
	for name, readOnly := range map[string]func(codex string, m manifest) string{
		"manifest":      func(codex string, _ manifest) string { return manifestOf(t, codex, "rules.md") },
		"last fragment": func(codex string, m manifest) string { return overridePath(codex, m.parts[1]) },
	} {
		t.Run(name, func(t *testing.T) {
			codex, out, m := ownerFixture(t, "- Читай.\n\n- Пиши.\n", "книга", "ручка")
			if err := os.Chmod(readOnly(codex, m), 0o444); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, out, []byte("- Читай вслух.\n\n- Пиши вслух.\n"))
			before := writerFileHashes(t, codex)
			if err := Absorb(codex, out, AbsorbOptions{}); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("absorb = %v; want a permission refusal", err)
			}
			if !mapsEqual(before, writerFileHashes(t, codex)) {
				t.Fatal("refused absorb changed codex files")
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
