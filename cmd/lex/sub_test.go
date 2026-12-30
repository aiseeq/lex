package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiseeq/lex/internal/lex"
)

// subHeaderFixture is warningFixture with the lex header turned on, as lex sub expects of a built file.
func subHeaderFixture(t *testing.T) (string, string) {
	t.Helper()
	_, codex, output := warningFixture(t)
	manifests, err := filepath.Glob(filepath.Join(codex, "manifest", "*.yaml"))
	if err != nil || len(manifests) != 1 {
		t.Fatalf("manifests = %v, %v", manifests, err)
	}
	data, err := os.ReadFile(manifests[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifests[0], bytes.Replace(data, []byte("header: false"), []byte("header: true"), 1), 0644); err != nil {
		t.Fatal(err)
	}
	if err := lex.BuildWithOptions(codex, lex.BuildOptions{Force: true, Output: output}); err != nil {
		t.Fatal(err)
	}
	return codex, output
}

func TestSubCommandEditsFragment(t *testing.T) {
	codex, output := subHeaderFixture(t)
	stdout, err := captureRun(t, "sub", "--codex", codex, "Original rule.", "Edited rule.", output)
	if err != nil {
		t.Fatalf("sub: %v", err)
	}
	data, _ := os.ReadFile(output)
	if !strings.Contains(string(data), "Edited rule.") {
		t.Fatalf("output = %q", data)
	}
	if !strings.Contains(stdout, "/frag/") || !strings.Contains(stdout, "/manifest/") {
		t.Fatalf("stdout lacks changed codex files: %q", stdout)
	}
	if _, err := captureRun(t, "build", "--codex", codex, "--check"); err != nil {
		t.Fatalf("build --check: %v", err)
	}
	// Markdown list text may start with "-": it is OLD or NEW, not a flag, as in the sub tool. Turning the paragraph
	// into an item changes the fragment structure, so it is refused (exit 1), not a usage error (exit 2).
	_, err = captureRun(t, "sub", "--codex", codex, "Edited rule.", "- Edited rule.", output)
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "structure of fragment") {
		t.Fatalf("sub with NEW starting with -: %v", err)
	}
	_, err = captureRun(t, "sub", "--codex", codex, "- Edited rule.", "Edited rule.", output)
	if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), "found 0") {
		t.Fatalf("sub with OLD starting with -: %v", err)
	}
}

// A refusal advises only a way that works: the header line, a wrong count and a foreign file have none.
func TestSubCommandRefusalAdvice(t *testing.T) {
	codex, output := subHeaderFixture(t)
	before, _ := os.ReadFile(output)
	foreign := filepath.Join(t.TempDir(), "foreign.md")
	if err := os.WriteFile(foreign, before, 0644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ old, repl, file, want, advice string }{
		{"собран из", "взят из", output, "lex header", ""},
		{"нет такого текста", "x", output, "found 0", ""},
		{"Original rule.", "x", foreign, "", ""},
		{"Original rule.", "Original rule.\n\nSecond rule.", output, "structure of fragment", "lex item add "},
	} {
		_, err := captureRun(t, "sub", "--codex", codex, c.old, c.repl, c.file)
		if err == nil || exitCode(err) != 1 || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q: err = %v, want exit 1 and %q", c.old, err, c.want)
		}
		if strings.Contains(err.Error(), "fallback: ") || c.advice == "" && strings.Contains(err.Error(), "lex item") || !strings.Contains(err.Error(), c.advice) {
			t.Errorf("%q: advice in %q, want %q", c.old, err, c.advice)
		}
	}
	opts := subOptions{codex: codex, want: 1, positional: []string{"a", "b", output}}
	advice := subRefusal(&lex.SubRefusal{Reason: "refused"}, opts, output).Error()
	if !strings.HasPrefix(advice, "refused\nfallback: ") || !strings.Contains(advice, "&& lex absorb --codex "+codex+" "+output) {
		t.Errorf("fallback = %q", advice)
	}
	after, _ := os.ReadFile(output)
	if !bytes.Equal(before, after) {
		t.Fatal("refused sub changed the file")
	}
	for _, args := range [][]string{
		{"sub", "--codex", codex, "a", "b"},
		{"sub", "--codex", codex, "-F", "spec", "-n", "2", output},
		{"sub", "a", "b", output},
		{"sub", "--codex", codex, "", "b", output},
		{"sub", "--codex", codex, "--bogus", "a", "b", output},
	} {
		if _, err := captureRun(t, args...); err == nil || exitCode(err) != 2 {
			t.Errorf("%q: err = %v, want usage error", args, err)
		}
	}
}

func TestSubCommandSpecFile(t *testing.T) {
	codex, output := subHeaderFixture(t)
	spec := t.TempDir() + "/spec"
	if err := os.WriteFile(spec, []byte("<<<<<<< SEARCH\nOriginal rule.\n=======\nSpec rule.\n>>>>>>> REPLACE\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRun(t, "sub", "--codex", codex, "-F", spec, output); err != nil {
		t.Fatalf("sub -F: %v", err)
	}
	data, _ := os.ReadFile(output)
	if !strings.Contains(string(data), "Spec rule.") {
		t.Fatalf("output = %q", data)
	}
	// Line ends of a spec written in CRLF are not text: the command passes the spec on byte for byte.
	crlf := strings.ReplaceAll("<<<<<<< SEARCH\nSpec rule.\n=======\nSpec rule in CRLF.\n>>>>>>> REPLACE\n", "\n", "\r\n")
	withCRLF := bytes.Replace(data, []byte("Spec rule."), []byte("Spec rule in CRLF."), 1)
	if err := os.WriteFile(spec, []byte(crlf), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRun(t, "sub", "--codex", codex, "-F", spec, output); err != nil {
		t.Fatalf("sub -F with a CRLF spec: %v", err)
	}
	if data, _ = os.ReadFile(output); !bytes.Equal(data, withCRLF) {
		t.Fatalf("output = %q, want %q", data, withCRLF)
	}
	// A foreign form is shown translated, as the sub tool shows it: a refusal of one of its blocks has no line number.
	if err := os.WriteFile(spec, []byte("FILE "+output+"\nOLD\nno such rule\nNEW\nOther rule.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := captureRunWithStderr(t, "sub", "--codex", codex, "-F", spec, output)
	if err == nil || exitCode(err) != 1 || !strings.HasPrefix(stderr, "lex sub: read FILE OLD/NEW form; translated") || !strings.Contains(stderr, "<<<<<<< SEARCH\nno such rule\n=======\nOther rule.\n") {
		t.Fatalf("sub -F in the FILE form: err = %v, stderr = %q", err, stderr)
	}
	// A spec that names another file, or has no block of a known form, is a usage error and writes nothing.
	for _, text := range []string{
		"other.md\n<<<<<<< SEARCH\nSpec rule.\n=======\nOther rule.\n>>>>>>> REPLACE\n",
		"FILE other.md\nOLD\nSpec rule.\nNEW\nOther rule.\n",
		"@@ -1 +1 @@\n-Spec rule.\n+Other rule.\n",
	} {
		if err := os.WriteFile(spec, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := captureRun(t, "sub", "--codex", codex, "-F", spec, output); err == nil || exitCode(err) != 2 {
			t.Errorf("sub -F %q: err = %v, want usage error", text, err)
		}
		if after, _ := os.ReadFile(output); !bytes.Equal(after, data) {
			t.Errorf("sub -F %q changed the file: %q", text, after)
		}
	}
}

// subSharedFixture builds two outputs from one shared fragment in a codex under HOME/.claude, with a config repository
// beside it, so lex prints the git add line.
func subSharedFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	codex := filepath.Join(home, ".claude", "codex")
	if err := os.MkdirAll(filepath.Join(home, ".claude-config.git"), 0755); err != nil {
		t.Fatal(err)
	}
	frags := map[string]string{"a/own": "# A\n", "b/own": "# B\n", "common/shared": "- общий пункт\n"}
	for id, body := range frags {
		path := filepath.Join(codex, "frag", id+".md")
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		raw := "---\nid: " + id + "\nцель: \nоснование: тест\nснять_когда: тест\n---\n" + body
		if err := os.WriteFile(path, []byte(raw), 0644); err != nil {
			t.Fatal(err)
		}
	}
	outA, outB := filepath.Join(home, "a.md"), filepath.Join(home, "b.md")
	if err := os.MkdirAll(filepath.Join(codex, "manifest"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ key, out, own string }{{"a.md", outA, "a/own"}, {"b.md", outB, "b/own"}} {
		manifest := "out: \"" + item.out + "\"\nsource_sha256: fixture\nbuilt_sha256: \nheader: true\nparts:\n  - \"" + item.own + "\"\n  - \"common/shared\"\nfragment_sha256:\n"
		if err := os.WriteFile(filepath.Join(codex, "manifest", item.key+".yaml"), []byte(manifest), 0644); err != nil {
			t.Fatal(err)
		}
		if err := lex.BuildWithOptions(codex, lex.BuildOptions{Force: true, Output: item.out}); err != nil {
			t.Fatal(err)
		}
	}
	return home, codex, outA, outB
}

func TestSubCommandSharedFragmentAndGitAdd(t *testing.T) {
	home, codex, outA, outB := subSharedFixture(t)
	stdout, err := captureRun(t, "sub", "--codex", codex, "общий пункт", "общий пункт ЖЖ", outA)
	if err != nil {
		t.Fatalf("sub: %v", err)
	}
	if !strings.Contains(stdout, "shared fragment: also rebuilt "+outB+"\n") {
		t.Fatalf("stdout lacks the other output: %q", stdout)
	}
	other, _ := os.ReadFile(outB)
	if !strings.Contains(string(other), "общий пункт ЖЖ") {
		t.Fatalf("other output = %q", other)
	}
	gitAdd := "git --git-dir=" + filepath.Join(home, ".claude-config.git") + " --work-tree=" + home + " add -- "
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, gitAdd) || !strings.Contains(last, filepath.Join(codex, "frag", "common", "shared.md")) ||
		!strings.Contains(last, filepath.Join(codex, "manifest", "a.md.yaml")) || !strings.Contains(last, filepath.Join(codex, "manifest", "b.md.yaml")) {
		t.Fatalf("git add line = %q", last)
	}
}

func TestSubCommandNoChange(t *testing.T) {
	codex, output := subHeaderFixture(t)
	before, _ := os.ReadFile(output)
	stdout, err := captureRun(t, "sub", "--codex", codex, "Original rule.", "Original rule.", output)
	if err != nil {
		t.Fatalf("sub: %v", err)
	}
	if !strings.Contains(stdout, "nothing changed") {
		t.Fatalf("stdout = %q", stdout)
	}
	after, _ := os.ReadFile(output)
	if !bytes.Equal(before, after) {
		t.Fatal("no-op sub changed the file")
	}
}

// The fallback line is a working one-line bash command even when OLD or NEW holds a line break.
func TestSubFallbackQuotesLineBreaks(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for _, arg := range []string{"two\nlines", "tab\tand 'quote' and \\ back", "cr\r\n", "plain - text"} {
		quoted := subShellArg(arg)
		if strings.ContainsAny(quoted, "\n\r") {
			t.Fatalf("%q quoted over lines: %q", arg, quoted)
		}
		out, err := exec.Command(bash, "-c", "printf %s "+quoted).Output()
		if err != nil || string(out) != arg {
			t.Fatalf("bash read %q back as %q (%v)", quoted, out, err)
		}
	}
	codex, output := subHeaderFixture(t)
	opts := subOptions{codex: codex, want: 1, positional: []string{"no such\ntext", "x\n", output}}
	if got := subFallback(opts, output); !strings.Contains(got, "sub -- $'no such\\ntext' $'x\\n' ") {
		t.Fatalf("fallback = %v", got)
	}
}
