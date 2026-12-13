// Package console keeps a Minecraft server's recent console output and fans
// new output out to live readers. The node keeps one per server, and so does
// the supervisor the systemd runner starts inside each server's unit.
package console

import (
	"bytes"
	"sync"
)

const (
	// HistorySize is how much output a server's console keeps for replay.
	HistorySize = 256 << 10
	// subscriberBuffer is how many chunks a live reader may fall behind
	// before it is dropped.
	subscriberBuffer = 16
)

// Buffer keeps a server's recent output and fans new output out to live
// subscribers. A subscriber that falls behind is dropped: its channel is
// closed and the client reconnects, getting the history again.
type Buffer struct {
	size int

	mu      sync.Mutex
	history []byte
	subs    map[chan []byte]struct{}
	ended   bool // the process has exited; new subscribers get a closed channel
}

// NewBuffer returns a Buffer that keeps the last size bytes of output.
func NewBuffer(size int) *Buffer {
	return &Buffer{size: size, subs: make(map[chan []byte]struct{})}
}

// Append appends p to the history and sends it to every subscriber.
func (c *Buffer) Append(p []byte) {
	chunk := bytes.Clone(p)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.history = append(c.history, chunk...)
	c.trim()
	for ch := range c.subs {
		select {
		case ch <- chunk:
		default:
			delete(c.subs, ch)
			close(ch)
		}
	}
}

// trim drops the oldest output beyond size. The history then starts at a
// line start, unless the kept part holds no line break at all.
func (c *Buffer) trim() {
	cut := len(c.history) - c.size
	if cut <= 0 {
		return
	}
	if c.history[cut-1] != '\n' {
		if i := bytes.IndexByte(c.history[cut:], '\n'); i >= 0 {
			cut += i + 1
		}
	}
	n := copy(c.history, c.history[cut:])
	c.history = c.history[:n]
}

// Subscribe returns a copy of the history and a channel of everything
// written after it. cancel removes the subscription; it is safe to call
// more than once.
func (c *Buffer) Subscribe() (history []byte, live <-chan []byte, cancel func()) {
	ch := make(chan []byte, subscriberBuffer)
	c.mu.Lock()
	defer c.mu.Unlock()
	history = bytes.Clone(c.history)
	if c.ended {
		close(ch)
		return history, ch, func() {}
	}
	c.subs[ch] = struct{}{}
	return history, ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subs[ch]; ok {
			delete(c.subs, ch)
			close(ch)
		}
	}
}

// End closes every subscriber, for when the process has exited.
func (c *Buffer) End() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ended = true
	for ch := range c.subs {
		delete(c.subs, ch)
		close(ch)
	}
}

// Begin accepts live subscribers again, for a new run of the server.
func (c *Buffer) Begin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ended = false
}
