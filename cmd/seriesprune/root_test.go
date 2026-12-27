package main

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
)

// runCLI executes the CLI the way a user would and returns what it printed.
func runCLI(args ...string) (string, error) {
	var out bytes.Buffer
	cmd := rootCommand(info{version: "1.2.3", commit: "abc123", date: "2026-01-02"})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestRootCommand(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string // expected somewhere in the output
		wantErr string // expected somewhere in the error; empty means success
	}{
		{name: "no arguments prints help", args: []string{}, want: "Available Commands:"},
		{name: "help", args: []string{"--help"}, want: "It is read-only"},
		{name: "version", args: []string{"--version"}, want: "seriesprune version 1.2.3 (commit abc123, built 2026-01-02)\n"},
		{name: "unknown command", args: []string{"bogus"}, wantErr: `unknown command "bogus"`},
		{name: "analyze a query", args: []string{"analyze", "--query", `sum by (job) (rate(http_requests_total{code="500"}[5m]))`}, want: "http_requests_total  1 query  code, job\n"},
		{name: "analyze a query showing every label", args: []string{"analyze", "--query", `up{job="api"}`}, want: "up      1 query  all (names job)\n"},
		{name: "analyze several queries", args: []string{"analyze", "--query", "sum(a)", "--query", "sum(b)"}, want: "b       1 query  none\n"},
		{name: "analyze an invalid query", args: []string{"analyze", "--query", "sum("}, wantErr: "query 1:"},
		{name: "unexpected argument", args: []string{"recommend", "extra"}, wantErr: "extra"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runCLI(tt.args...)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("run(%q) failed: %v", tt.args, err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("run(%q) error = %v, want it to contain %q", tt.args, err, tt.wantErr)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("run(%q) output = %q, want it to contain %q", tt.args, out, tt.want)
			}
		})
	}
}

func TestVersion(t *testing.T) {
	unset := info{version: "dev", commit: "none", date: "unknown"}
	recorded := func(version string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}}
	}
	tests := []struct {
		name  string
		info  info
		build *debug.BuildInfo
		want  string
	}{
		{"release", info{"0.1.0", "abc123", "2026-01-02"}, recorded("v0.0.0-2026"), "0.1.0 (commit abc123, built 2026-01-02)"},
		{"go install", unset, recorded("v0.1.0"), "0.1.0"},
		{"no version recorded", unset, recorded("(devel)"), "dev"},
		{"nothing recorded", unset, nil, "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.info.withRecorded(tt.build).String(); got != tt.want {
				t.Errorf("version = %q, want %q", got, tt.want)
			}
		})
	}
}
