package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiseeq/lex/internal/lex"
)

func projectRepositoryFixture(t *testing.T, inRepo bool) (string, string, string) {
	t.Helper()
	base := t.TempDir()
	project := filepath.Join(base, "project")
	codex := filepath.Join(base, "codex")
	if inRepo {
		codex = filepath.Join(project, "codex")
	}
	output := filepath.Join(project, "nested dir", "instructions.md")
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("Original rule.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if inRepo {
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", project}, args...)...)
			if data, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, data)
			}
		}
		if err := os.MkdirAll(project, 0755); err != nil {
			t.Fatal(err)
		}
		git("init", "-q")
		git("config", "user.email", "test@example.invalid")
		git("config", "user.name", "Test")
	}
	if err := lex.ImportWithOptions(codex, output, lex.ImportOptions{Home: base}); err != nil {
		t.Fatal(err)
	}
	if err := lex.Build(codex, false); err != nil {
		t.Fatal(err)
	}
	if inRepo {
		cmd := exec.Command("git", "-C", project, "add", "--all")
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git add: %v: %s", err, data)
		}
		cmd = exec.Command("git", "-C", project, "commit", "-qm", "initial")
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit: %v: %s", err, data)
		}
	}
	return project, codex, output
}

func TestSubReportsProjectRepositoryOutput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		inRepo     bool
		gitFailure bool
	}{
		{name: "project repository", inRepo: true},
		{name: "outside git"},
		{name: "git error", inRepo: true, gitFailure: true},
		{name: "codex inside project repository", inRepo: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project, codex, output := projectRepositoryFixture(t, tc.inRepo)
			if tc.gitFailure {
				installFailingGit(t)
			}
			stdout, stderr, err := captureStreams(t, func() error {
				return run([]string{"sub", "--codex", codex, "Original", "Updated", output})
			})
			if err != nil {
				t.Fatalf("sub: %v", err)
			}
			switch {
			case tc.gitFailure:
				if !strings.Contains(stderr, "warning: cannot find git repository") || strings.Contains(stdout, "project repository ") {
					t.Fatalf("sub stdout=%q stderr=%q", stdout, stderr)
				}
			case tc.inRepo:
				want := "project repository " + project + ": not committed: " + shellWord(filepath.Join("nested dir", "instructions.md")) + "\n"
				if !strings.Contains(stdout, want) || strings.Count(stdout, projectCommitOrder) != 1 {
					t.Fatalf("sub stdout = %q, want repository line %q and one commit order", stdout, want)
				}
				line := strings.TrimSpace(strings.SplitN(stdout, "project repository ", 2)[1])
				if strings.Contains(line, filepath.Join("codex", "frag")) || strings.Contains(line, filepath.Join("codex", "manifest")) {
					t.Fatalf("sub repository line named codex files: %q", line)
				}
			default:
				if strings.Contains(stdout, "project repository ") || strings.Contains(stdout, projectCommitOrder) {
					t.Fatalf("sub output outside git = %q", stdout)
				}
			}
		})
	}
}

func TestAbsorbReportsProjectRepositoryOutput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		inRepo     bool
		gitFailure bool
	}{
		{name: "project repository", inRepo: true},
		{name: "outside git"},
		{name: "git error", inRepo: true, gitFailure: true},
		{name: "codex inside project repository", inRepo: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project, codex, output := projectRepositoryFixture(t, tc.inRepo)
			if tc.gitFailure {
				installFailingGit(t)
			}
			if err := os.WriteFile(output, []byte("Original rule.\nSecond rule.\n"), 0644); err != nil {
				t.Fatal(err)
			}
			stdout, stderr, err := captureStreams(t, func() error {
				return run([]string{"absorb", "--codex", codex, output})
			})
			if err != nil {
				t.Fatalf("absorb: %v", err)
			}
			switch {
			case tc.gitFailure:
				if !strings.Contains(stderr, "warning: cannot find git repository") || strings.Contains(stdout, "project repository ") {
					t.Fatalf("absorb stdout=%q stderr=%q", stdout, stderr)
				}
			case tc.inRepo:
				want := "project repository " + project + ": not committed: " + shellWord(filepath.Join("nested dir", "instructions.md")) + "\n"
				if !strings.Contains(stdout, want) || strings.Count(stdout, projectCommitOrder) != 1 {
					t.Fatalf("absorb stdout = %q, want repository line %q and one commit order", stdout, want)
				}
				line := strings.TrimSpace(strings.SplitN(stdout, "project repository ", 2)[1])
				if strings.Contains(line, filepath.Join("codex", "frag")) || strings.Contains(line, filepath.Join("codex", "manifest")) {
					t.Fatalf("absorb repository line named codex files: %q", line)
				}
			default:
				if strings.Contains(stdout, "project repository ") || strings.Contains(stdout, projectCommitOrder) {
					t.Fatalf("absorb output outside git = %q", stdout)
				}
			}
		})
	}
}

func TestProjectRepositoryOutputPathAsTyped(t *testing.T) {
	for _, command := range []string{"sub", "absorb"} {
		t.Run(command+" relative path", func(t *testing.T) {
			project, codex, output := projectRepositoryFixture(t, true)
			t.Chdir(filepath.Dir(output))
			args := []string{"sub", "--codex", codex, "Original", "Updated", filepath.Base(output)}
			if command == "absorb" {
				mustWriteFile(t, output, "Original rule.\nSecond rule.\n")
				args = []string{"absorb", "--codex", codex, filepath.Base(output)}
			}
			requireProjectRepositoryLine(t, project, func() error { return run(args) })
		})
	}
	t.Run("folder behind a symlink", func(t *testing.T) {
		project, _, output := projectRepositoryFixture(t, true)
		mustWriteFile(t, output, "Updated rule.\n")
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(filepath.Dir(output), link); err != nil {
			t.Fatal(err)
		}
		requireProjectRepositoryLine(t, project, func() error {
			printProjectRepositoryChanges([]string{filepath.Join(link, filepath.Base(output))})
			return nil
		})
	})
}

func requireProjectRepositoryLine(t *testing.T, project string, action func() error) {
	t.Helper()
	stdout, stderr, err := captureStreams(t, action)
	if err != nil {
		t.Fatal(err)
	}
	want := "project repository " + project + ": not committed: " + shellWord(filepath.Join("nested dir", "instructions.md")) + "\n"
	if !strings.Contains(stdout, want) || strings.Contains(stderr, "cannot make output path relative") {
		t.Fatalf("stdout = %q, stderr = %q, want line %q", stdout, stderr, want)
	}
}

func mustWriteFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func installFailingGit(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho simulated-git-error >&2\nexit 7\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestProjectCommitOrderAppearsInGuide(t *testing.T) {
	stdout, err := captureRun(t, "guide")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, projectCommitOrder) || strings.Contains(stdout, "%s") {
		t.Fatalf("guide commit order = %q", stdout)
	}
}
