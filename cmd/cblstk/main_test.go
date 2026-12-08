package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		giveArgs   []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{
			name:       "no args prints usage to stderr",
			giveArgs:   nil,
			wantCode:   2,
			wantStdout: "",
			wantStderr: "Usage: cblstk <command>",
		},
		{
			name:       "help prints usage to stdout",
			giveArgs:   []string{"help"},
			wantCode:   0,
			wantStdout: "Usage: cblstk <command>",
			wantStderr: "",
		},
		{
			name:       "-h prints usage to stdout",
			giveArgs:   []string{"-h"},
			wantCode:   0,
			wantStdout: "Usage: cblstk <command>",
			wantStderr: "",
		},
		{
			name:       "--help prints usage to stdout",
			giveArgs:   []string{"--help"},
			wantCode:   0,
			wantStdout: "Usage: cblstk <command>",
			wantStderr: "",
		},
		{
			name:       "unknown command",
			giveArgs:   []string{"frobnicate"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: `unknown command "frobnicate"`,
		},
		{
			name:       "version",
			giveArgs:   []string{"version"},
			wantCode:   0,
			wantStdout: "cblstk ",
			wantStderr: "",
		},
		{
			name:       "version rejects extra arguments",
			giveArgs:   []string{"version", "extra"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "version takes no arguments",
		},
		{
			name:       "version rejects unknown flags",
			giveArgs:   []string{"version", "-x"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "flag provided but not defined: -x",
		},
		{
			name:       "all is not implemented yet",
			giveArgs:   []string{"all"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "cblstk all: not implemented yet (M1)",
		},
		{
			name:       "panel is not implemented yet",
			giveArgs:   []string{"panel"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "cblstk panel: not implemented yet (M1)",
		},
		{
			name:       "node is not implemented yet",
			giveArgs:   []string{"node"},
			wantCode:   2,
			wantStdout: "",
			wantStderr: "cblstk node: not implemented yet (M1)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.giveArgs, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			checkOutput(t, "stdout", stdout.String(), tt.wantStdout)
			checkOutput(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

// checkOutput requires got to be empty when want is empty, and to contain want otherwise.
func checkOutput(t *testing.T, stream, got, want string) {
	t.Helper()
	if want == "" {
		if got != "" {
			t.Errorf("%s = %q, want it empty", stream, got)
		}
		return
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, want it to contain %q", stream, got, want)
	}
}
