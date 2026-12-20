package node

import (
	"bytes"
	"regexp"
)

// maxLine is the longest line a lineDetector keeps; longer lines are
// skipped.
const maxLine = 4096

// logLine is the start of a line the server logs itself: a time in
// brackets, then a thread and level in brackets, and ": " (vanilla,
// `[12:00:01] [Server thread/INFO]: `), or the time and level in one pair
// of brackets (Paper, `[12:00:01 INFO]: `), or a logger name in
// parentheses after them (Fabric, `[12:00:01] [Server thread/INFO]
// (Minecraft) `). It is anchored at the start of the line, and a player's
// chat always comes after it, so nothing a player says can stand in for it.
const logLine = `^\[[^\]]*\](?: \[[^\]]*\])?(?:: | \([^)]*\) )`

// donePattern matches the line a Minecraft server logs once it accepts
// players, e.g. `[12:00:01] [Server thread/INFO]: Done (3.141s)! For help,
// type "help"`.
var donePattern = regexp.MustCompile(logLine + `Done \(\d+(?:\.\d+)?s\)! For help`)

// answer is the start of a server's answer to a console command: logLine,
// then "System chat: " on Fabric 26.4 (`[21:40:37] [Server thread/INFO]:
// System chat: Automatic saving is now disabled`), or nothing on older
// servers. A player's chat still never matches: it starts with its sender.
const answer = logLine + `(?:System chat: )?`

// saveOffPattern matches the line a server logs in answer to save-off:
// autosaving is now off, or it already was (1.13 and later), or 1.12's
// wording.
var saveOffPattern = regexp.MustCompile(answer + `(?:Automatic saving is now disabled|Saving is already turned off|Turned off world auto-saving)\r?$`)

// savedPattern matches the line a server logs once save-all has written its
// world.
var savedPattern = regexp.MustCompile(answer + `Saved the game\r?$`)

// lineDetector finds a line that matches pattern in console output that
// arrives in arbitrary chunks.
type lineDetector struct {
	pattern  *regexp.Regexp
	partial  []byte // the current line so far
	skipping bool   // the current line passed maxLine and is ignored
}

// feed scans a chunk and reports whether it completed a matching line.
func (d *lineDetector) feed(chunk []byte) bool {
	found := false
	for {
		i := bytes.IndexByte(chunk, '\n')
		if i < 0 {
			d.add(chunk)
			return found
		}
		d.add(chunk[:i])
		if !d.skipping && d.pattern.Match(d.partial) {
			found = true
		}
		d.partial, d.skipping = d.partial[:0], false
		chunk = chunk[i+1:]
	}
}

// add appends part of a line, giving up on lines longer than maxLine.
func (d *lineDetector) add(part []byte) {
	if d.skipping {
		return
	}
	if len(d.partial)+len(part) > maxLine {
		d.partial, d.skipping = d.partial[:0], true
		return
	}
	d.partial = append(d.partial, part...)
}
