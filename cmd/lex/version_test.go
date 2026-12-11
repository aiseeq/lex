package main

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	settings := func(pairs ...string) *debug.BuildInfo {
		info := &debug.BuildInfo{}
		for i := 0; i < len(pairs); i += 2 {
			info.Settings = append(info.Settings, debug.BuildSetting{Key: pairs[i], Value: pairs[i+1]})
		}
		return info
	}
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"clean commit", settings("vcs.revision", "abc123", "vcs.modified", "false"), true, "lex abc123"},
		{"uncommitted edits", settings("vcs.revision", "abc123", "vcs.modified", "true"), true, ""},
		{"unknown state", settings("vcs.revision", "abc123"), true, ""},
		{"no revision", settings("vcs.modified", "false"), true, ""},
		{"no build information", nil, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildVersion(tc.info, tc.ok)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("buildVersion = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// Whether the test binary knows its commit depends on the build, but the command is known either way.
func TestVersionCommandIsKnown(t *testing.T) {
	_, err := captureRun(t, "--version")
	if err != nil && exitCode(err) == 2 {
		t.Fatalf("lex --version error = %v, want not a usage error", err)
	}
}
