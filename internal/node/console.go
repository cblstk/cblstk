package node

import (
	"bytes"
	"regexp"
	"sync"
)

const (
	// subscriberBuffer is how many chunks a live reader may fall behind
	// before it is dropped.
	subscriberBuffer = 16
	// maxLine is the longest line the ready detector keeps; longer lines
	// are skipped.
	maxLine = 4096
)

// console keeps a server's recent output and fans new output out to live
// subscribers. A subscriber that falls behind is dropped: its channel is
// closed and the client reconnects, getting the history again.
type console struct {
	size int

	mu      sync.Mutex
	history []byte
	subs    map[chan []byte]struct{}
	ended   bool // the process has exited; new subscribers get a closed channel
}

func newConsole(size int) *console {
	return &console{size: size, subs: make(map[chan []byte]struct{})}
}

// write appends p to the history and sends it to every subscriber.
func (c *console) write(p []byte) {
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
func (c *console) trim() {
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

// subscribe returns a copy of the history and a channel of everything
// written after it. cancel removes the subscription; it is safe to call
// more than once.
func (c *console) subscribe() (history []byte, live <-chan []byte, cancel func()) {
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

// end closes every subscriber, for when the process has exited.
func (c *console) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ended = true
	for ch := range c.subs {
		delete(c.subs, ch)
		close(ch)
	}
}

// begin accepts live subscribers again, for a new run of the server.
func (c *console) begin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ended = false
}

// donePattern matches the line a Minecraft server logs once it accepts players,
// e.g. `[12:00:01] [Server thread/INFO]: Done (3.141s)! For help, type "help"`.
// The "]: " before Done keeps a chat message like "<steve> Done (1s)!" out.
var donePattern = regexp.MustCompile(`\]: Done \(\d+(?:\.\d+)?s\)! For help`)

// readyDetector finds the Done line in console output that arrives in
// arbitrary chunks.
type readyDetector struct {
	partial  []byte // the current line so far
	skipping bool   // the current line passed maxLine and is ignored
}

// feed scans a chunk and reports whether it completed a Done line.
func (d *readyDetector) feed(chunk []byte) bool {
	found := false
	for {
		i := bytes.IndexByte(chunk, '\n')
		if i < 0 {
			d.add(chunk)
			return found
		}
		d.add(chunk[:i])
		if !d.skipping && donePattern.Match(d.partial) {
			found = true
		}
		d.partial, d.skipping = d.partial[:0], false
		chunk = chunk[i+1:]
	}
}

// add appends part of a line, giving up on lines longer than maxLine.
func (d *readyDetector) add(part []byte) {
	if d.skipping {
		return
	}
	if len(d.partial)+len(part) > maxLine {
		d.partial, d.skipping = d.partial[:0], true
		return
	}
	d.partial = append(d.partial, part...)
}
