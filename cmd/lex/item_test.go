package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestItemCommandAddsAndSetsFields(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	codex, output := subHeaderFixture(t)
	stdout, stderr, err := captureRunWithStderr(t, "item", "add", "--codex", codex, "--after", "Original rule.", "- Second rule.", output)
	if err != nil || !strings.Contains(stdout, "added ") {
		t.Fatalf("add = %q, %v", stdout, err)
	}
	if data, _ := os.ReadFile(output); !strings.HasSuffix(string(data), "\n\nOriginal rule.\n\n- Second rule.\n") {
		t.Fatalf("output = %q", data)
	}
	// The printed command names only the empty fields and works as printed.
	_, command, found := strings.Cut(stderr, "give the rule its fields: lex ")
	if !found || !strings.Contains(command, "--goal '…' --basis '…'") {
		t.Fatalf("stderr = %q", stderr)
	}
	words, err := exec.Command(bash, "-c", `printf '%s\n' `+strings.TrimSpace(command)).Output()
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, err = captureRunWithStderr(t, strings.Split(strings.TrimSuffix(string(words), "\n"), "\n")...)
	if err != nil || strings.Contains(stderr, "give the rule") {
		t.Fatalf("the printed command: %v, stderr %q", err, stderr)
	}
}

func TestItemCommandUsageErrors(t *testing.T) {
	codex, output := subHeaderFixture(t)
	for _, args := range [][]string{
		{},
		{"swap", "--codex", codex, "a", output},
		{"del", "a", output},
		{"del", "--codex", codex, output},
		{"del", "--codex", codex, "", output},
		{"del", "--codex", codex, "--goal", "x", "a", output},
		{"del", "--codex", codex, "--after", "x", "a", output},
		{"add", "--codex", codex, "- a", output},
		{"add", "--codex", codex, "--after", "x", "--before", "y", "- a", output},
		{"add", "--codex", codex, "--after", "", "- a", output},
		{"move", "--codex", codex, "a", output},
		{"set", "--codex", codex, "a", output},
		{"set", "--codex", codex, "a", output, "--goal"},
		{"set", "--codex", codex, "--bogus", "x", "a", output},
	} {
		if _, err := captureRun(t, append([]string{"item"}, args...)...); err == nil || exitCode(err) != 2 {
			t.Errorf("%q: err = %v, want a usage error", args, err)
		}
	}
}
