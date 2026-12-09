package node

import (
	"bytes"
	"strings"
	"testing"
)

// drain reads everything currently buffered in ch without blocking.
func drain(ch <-chan []byte) (data string, open bool) {
	var b strings.Builder
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return b.String(), false
			}
			b.Write(chunk)
		default:
			return b.String(), true
		}
	}
}

func TestConsoleHistory(t *testing.T) {
	tests := []struct {
		name   string
		size   int
		writes []string
		want   string
	}{
		{name: "empty", size: 16, writes: nil, want: ""},
		{name: "fits", size: 16, writes: []string{"a\n", "b\n"}, want: "a\nb\n"},
		{name: "exactly full", size: 4, writes: []string{"a\n", "b\n"}, want: "a\nb\n"},
		{name: "overflow trims to the next line start", size: 8, writes: []string{"line1\n", "line2\n"}, want: "line2\n"},
		{name: "overflow cut on a line start keeps that line", size: 8, writes: []string{"aaaa\nbbbb\ncc\n"}, want: "bbbb\ncc\n"},
		{name: "overflow cut mid-line inside one chunk", size: 7, writes: []string{"aaaa\nbbbb\ncc\n"}, want: "cc\n"},
		{name: "overflow with no newline left keeps the tail", size: 4, writes: []string{"abcdefgh"}, want: "efgh"},
		{name: "one byte over", size: 4, writes: []string{"abcde"}, want: "bcde"},
		{name: "cut just before a newline", size: 4, writes: []string{"abc\nxy\n"}, want: "xy\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newConsole(tt.size)
			for _, w := range tt.writes {
				c.write([]byte(w))
			}
			history, _, cancel := c.subscribe()
			defer cancel()
			if got := string(history); got != tt.want {
				t.Errorf("history = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConsoleLiveAfterHistory(t *testing.T) {
	c := newConsole(64)
	c.write([]byte("old\n"))
	history, live, cancel := c.subscribe()
	defer cancel()
	c.write([]byte("new1\n"))
	c.write([]byte("new2\n"))

	got, open := drain(live)
	if string(history) != "old\n" || got != "new1\nnew2\n" || !open {
		t.Errorf("history %q, live %q (open %t); want %q, %q, open", history, got, open, "old\n", "new1\nnew2\n")
	}
}

func TestConsoleCopiesWrites(t *testing.T) {
	c := newConsole(64)
	_, live, cancel := c.subscribe()
	defer cancel()
	buf := []byte("first\n")
	c.write(buf)
	copy(buf, "XXXXX\n") // the runner reuses nothing, but the console must not rely on that
	history, _, cancel2 := c.subscribe()
	defer cancel2()
	if got, _ := drain(live); got != "first\n" {
		t.Errorf("live = %q, want %q", got, "first\n")
	}
	if string(history) != "first\n" {
		t.Errorf("history = %q, want %q", history, "first\n")
	}
}

func TestConsoleDropsSlowSubscriber(t *testing.T) {
	c := newConsole(1 << 10)
	_, slow, cancelSlow := c.subscribe()
	defer cancelSlow()
	_, fast, cancelFast := c.subscribe()
	defer cancelFast()

	var fastGot strings.Builder
	for i := range subscriberBuffer + 1 {
		c.write([]byte{byte('a' + i%26)})
		chunk := <-fast // the fast reader keeps up
		fastGot.Write(chunk)
	}
	got, open := drain(slow)
	if open {
		t.Error("slow subscriber still open after falling behind")
	}
	if len(got) != subscriberBuffer {
		t.Errorf("slow subscriber got %d chunks before being dropped, want %d", len(got), subscriberBuffer)
	}
	if fastGot.Len() != subscriberBuffer+1 {
		t.Errorf("fast subscriber got %d chunks, want %d", fastGot.Len(), subscriberBuffer+1)
	}
	c.write([]byte("z"))
	if got, open := drain(fast); got != "z" || !open {
		t.Errorf("fast subscriber after a drop: %q (open %t), want %q open", got, open, "z")
	}
}

func TestConsoleCancel(t *testing.T) {
	c := newConsole(64)
	_, live, cancel := c.subscribe()
	cancel()
	cancel() // safe twice
	c.write([]byte("after\n"))
	if got, open := drain(live); open || got != "" {
		t.Errorf("after cancel: %q (open %t), want nothing and closed", got, open)
	}
}

func TestConsoleEndAndBegin(t *testing.T) {
	c := newConsole(64)
	_, before, cancel := c.subscribe()
	defer cancel()
	c.write([]byte("run 1\n"))
	c.end()
	c.end() // safe twice

	if got, open := drain(before); open || got != "run 1\n" {
		t.Errorf("subscriber at end: %q (open %t), want %q and closed", got, open, "run 1\n")
	}
	history, after, cancel2 := c.subscribe()
	defer cancel2()
	if _, open := drain(after); open || string(history) != "run 1\n" {
		t.Errorf("subscribe after end: history %q, open %t; want %q and closed", history, open, "run 1\n")
	}

	c.begin()
	history, live, cancel3 := c.subscribe()
	defer cancel3()
	c.write([]byte("run 2\n"))
	if got, open := drain(live); !open || got != "run 2\n" || !bytes.Equal(history, []byte("run 1\n")) {
		t.Errorf("after begin: history %q, live %q (open %t); want %q, %q, open", history, got, open, "run 1\n", "run 2\n")
	}
}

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
		{name: "after other lines in one chunk", chunks: []string{"a\nb\n" + done + "\nc\n"}, want: []bool{true}},
		{name: "overlong line is dropped, next line still seen", chunks: []string{strings.Repeat("x", maxLine+10), "\n" + done + "\n"}, want: []bool{false, true}},
		{name: "line of exactly maxLine bytes", chunks: []string{strings.Repeat("x", maxLine-len(done)) + done + "\n"}, want: []bool{true}},
		{
			name:   "tail of an overlong line is not a Done line",
			chunks: []string{strings.Repeat("x", maxLine), "y", "]: Done (1s)! For help\n"},
			want:   []bool{false, false, false},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var d readyDetector
			for i, chunk := range tt.chunks {
				if got := d.feed([]byte(chunk)); got != tt.want[i] {
					t.Errorf("feed(chunk %d) = %t, want %t", i, got, tt.want[i])
				}
			}
		})
	}
}

func TestReadyDetectorBoundsMemory(t *testing.T) {
	var d readyDetector
	for i := range 100 {
		d.feed(bytes.Repeat([]byte("y"), 1000))
		if len(d.partial) > maxLine {
			t.Fatalf("after %d KB the partial line holds %d bytes, want at most %d", i+1, len(d.partial), maxLine)
		}
	}
}
