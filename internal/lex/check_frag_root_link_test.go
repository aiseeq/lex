package lex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// check must report the same fragments when frag itself is a symlink.
func TestCheckFollowsFragRootLink(t *testing.T) {
	codex, _, m := ticketFixture(t, "- Читай.\n- Пиши.\n")
	ticketHeader(t, codex, m.parts[0], "draft", "код: absent.go")
	orphan := "---\nid: notes\nцель: \nоснование: \nснять_когда: \n---\n- Лишний.\n"
	mustWrite(t, overridePath(codex, "notes"), []byte(orphan))
	want, wantErr := CheckWithWarnings(codex, CheckOptions{})
	for _, part := range []string{"notes.md: fragment is not in any manifest", "absent.go"} {
		if !slices.ContainsFunc(want, func(line string) bool { return strings.Contains(line, part) }) {
			t.Fatalf("plain frag: no warning about %q in %q, err %v", part, want, wantErr)
		}
	}

	store := filepath.Join(filepath.Dir(codex), "store")
	frag := filepath.Join(codex, "frag")
	if err := os.Rename(frag, store); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, frag); err != nil {
		t.Fatal(err)
	}
	got, gotErr := CheckWithWarnings(codex, CheckOptions{})
	if !slices.Equal(got, want) || (gotErr == nil) != (wantErr == nil) {
		t.Fatalf("linked frag: %q, %v; plain frag: %q, %v", got, gotErr, want, wantErr)
	}
}
