package console

import (
	"strings"
	"testing"
)

func TestValidCommand(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		want bool
	}{
		{name: "plain", cmd: "say hi", want: true},
		{name: "non-ASCII", cmd: "say héllo wörld", want: true},
		{name: "exactly 1 KiB", cmd: strings.Repeat("a", MaxCommand), want: true},
		{name: "empty", cmd: ""},
		{name: "over 1 KiB", cmd: strings.Repeat("a", MaxCommand+1)},
		{name: "newline", cmd: "say a\nop steve"},
		{name: "trailing newline", cmd: "list\n"},
		{name: "carriage return", cmd: "say a\rop steve"},
		{name: "escape sequence", cmd: "say \x1b[31mred"},
		{name: "nul", cmd: "say \x00"},
		{name: "delete", cmd: "say \x7f"},
		{name: "C1 next line", cmd: "say a\u0085op steve"},
		{name: "invalid utf-8", cmd: "say \xff"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidCommand(tt.cmd); got != tt.want {
				t.Errorf("ValidCommand(%.20q) = %t, want %t", tt.cmd, got, tt.want)
			}
		})
	}
}
