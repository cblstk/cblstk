package node

import (
	"bytes"
	"regexp"
)

// maxLine is the longest line the ready detector keeps; longer lines are
// skipped.
const maxLine = 4096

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
