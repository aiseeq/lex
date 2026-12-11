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

func TestVersionCommand(t *testing.T) {
	modified := "false"
	original := readBuildInfo
	t.Cleanup(func() { readBuildInfo = original })
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "abc123"}, {Key: "vcs.modified", Value: modified},
		}}, true
	}
	if got, err := captureRun(t, "--version"); err != nil || got != "lex abc123\n" {
		t.Fatalf("lex --version = %q, %v", got, err)
	}
	modified = "true"
	if got, err := captureRun(t, "--version"); err == nil || got != "" {
		t.Fatalf("lex --version of an uncommitted build = %q, %v; want an error", got, err)
	}
}
