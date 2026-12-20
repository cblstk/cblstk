package node

import (
	"bytes"
	"strings"
	"testing"
)

func TestReadyDetector(t *testing.T) {
	const done = `[12:00:01] [Server thread/INFO]: Done (3.141s)! For help, type "help"`
	tests := []struct {
		name   string
		chunks []string
		want   []bool // per chunk: did this chunk complete the Done line
	}{
		{name: "whole line", chunks: []string{done + "\n"}, want: []bool{true}},
		{name: "split across chunks", chunks: []string{done[:20], done[20:] + "\n"}, want: []bool{false, true}},
		{name: "waits for the newline", chunks: []string{done, "\n"}, want: []bool{false, true}},
		{name: "crlf", chunks: []string{done + "\r\n"}, want: []bool{true}},
		{name: "other lines", chunks: []string{"Starting\nLoading\n"}, want: []bool{false}},
		{name: "integer seconds", chunks: []string{"[x]: Done (12s)! For help, type \"help\"\n"}, want: []bool{true}},
		{name: "not a Done line", chunks: []string{"[x]: Done loading! For help\n"}, want: []bool{false}},
		{name: "no log prefix", chunks: []string{"Done (1.0s)! For help\n"}, want: []bool{false}},
		{name: "chat cannot fake it", chunks: []string{"[12:00:01] [Server thread/INFO]: <steve> Done (1.0s)! For help\n"}, want: []bool{false}},
		{name: "nor chat that copies the prefix", chunks: []string{"[12:00:01] [Server thread/INFO]: <steve> ]: Done (1.0s)! For help\n"}, want: []bool{false}},
		{name: "Paper's prefix", chunks: []string{"[12:00:01 INFO]: Done (3.1s)! For help, type \"help\"\n"}, want: []bool{true}},
		{name: "Fabric's logger name", chunks: []string{"[12:00:01] [Server thread/INFO] (Minecraft) Done (3.1s)! For help\n"}, want: []bool{true}},
		{name: "after other lines in one chunk", chunks: []string{"a\nb\n" + done + "\nc\n"}, want: []bool{true}},
		{name: "overlong line is dropped, next line still seen", chunks: []string{strings.Repeat("x", maxLine+10), "\n" + done + "\n"}, want: []bool{false, true}},
		{name: "line of exactly maxLine bytes", chunks: []string{done + strings.Repeat("x", maxLine-len(done)) + "\n"}, want: []bool{true}},
		{
			name:   "tail of an overlong line is not a Done line",
			chunks: []string{strings.Repeat("x", maxLine), "y", "[x]: Done (1s)! For help\n"},
			want:   []bool{false, false, false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := lineDetector{pattern: donePattern}
			for i, chunk := range tt.chunks {
				if got := d.feed([]byte(chunk)); got != tt.want[i] {
					t.Errorf("feed(chunk %d) = %t, want %t", i, got, tt.want[i])
				}
			}
		})
	}
}

// TestSavedLine checks the line a live backup waits for: only the server's
// own "Saved the game", never a player's chat that contains it.
func TestSavedLine(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{line: "[00:00:02] [Server thread/INFO]: Saved the game", want: true},
		{line: "[00:00:02 INFO]: Saved the game", want: true},
		{line: "[00:00:02] [Server thread/INFO] (Minecraft) Saved the game", want: true},
		{line: "[00:00:02] [Server thread/INFO]: Saved the game\r", want: true},
		{line: "[21:40:38] [Server thread/INFO]: System chat: Saved the game", want: true},
		{line: "[21:40:38] [Server thread/INFO]: <steve> System chat: Saved the game", want: false},
		{line: "[21:40:38] [Server thread/INFO]: System chat: Saved the game, said steve", want: false},
		{line: "[00:00:02] [Server thread/INFO]: <steve> ]: Saved the game", want: false},
		{line: "[00:00:02] [Server thread/INFO]: [Server] ]: Saved the game", want: false},
		{line: "[00:00:02] [Server thread/INFO]: <steve> x] [y]: Saved the game", want: false},
		{line: "[00:00:02] [Server thread/INFO]: Saved the game, said steve", want: false},
		{line: "[00:00:02] [Server thread/INFO]: Saving the game (this may take a moment!)", want: false},
		{line: "Saved the game", want: false},
	}
	for _, tt := range tests {
		d := lineDetector{pattern: savedPattern}
		if got := d.feed([]byte(tt.line + "\n")); got != tt.want {
			t.Errorf("feed(%q) = %t, want %t", tt.line, got, tt.want)
		}
	}
}

// TestSaveOffLine: the server's answer to save-off, in each wording, and
// never a player's chat that contains it.
func TestSaveOffLine(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{line: "[00:00:01] [Server thread/INFO]: Automatic saving is now disabled", want: true},
		{line: "[00:00:01] [Server thread/INFO]: Saving is already turned off", want: true},
		{line: "[00:00:01] [Server thread/INFO]: Turned off world auto-saving", want: true},
		{line: "[00:00:01 INFO]: Automatic saving is now disabled\r", want: true},
		// Fabric 26.4, from a Pi's logs/latest.log: a command's answer is system chat
		{line: "[21:40:37] [Server thread/INFO]: System chat: Automatic saving is now disabled", want: true},
		{line: "[21:40:37] [Server thread/INFO]: <steve> System chat: Automatic saving is now disabled", want: false},
		{line: "[00:00:01] [Server thread/INFO]: <steve> ]: Automatic saving is now disabled", want: false},
		{line: "[00:00:01] [Server thread/INFO]: Automatic saving is now disabled, said steve", want: false},
		{line: "[00:00:01] [Server thread/INFO]: Automatic saving is now enabled", want: false},
		{line: "[00:00:01] [Server thread/INFO]: Saved the game", want: false},
	}
	for _, tt := range tests {
		d := lineDetector{pattern: saveOffPattern}
		if got := d.feed([]byte(tt.line + "\n")); got != tt.want {
			t.Errorf("feed(%q) = %t, want %t", tt.line, got, tt.want)
		}
	}
}

func TestReadyDetectorBoundsMemory(t *testing.T) {
	d := lineDetector{pattern: donePattern}
	for i := range 100 {
		d.feed(bytes.Repeat([]byte("y"), 1000))
		if len(d.partial) > maxLine {
			t.Fatalf("after %d KB the partial line holds %d bytes, want at most %d", i+1, len(d.partial), maxLine)
		}
	}
}
