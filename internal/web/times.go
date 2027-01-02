package web

import (
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// How pages say a time, always in UTC. panel.js says it in the browser's zone, to the same
// precision.
const (
	bySecond = "2006-01-02 15:04:05 UTC" // what a backup is named by
	byMinute = "2006-01-02 15:04 UTC"
	byDay    = "2006-01-02"
)

// timeOf is at as a page says it, in layout.
func timeOf(at time.Time, layout string) templates.Part {
	at = at.UTC()
	return templates.Part{Text: at.Format(layout), At: at.Format(time.RFC3339)}
}

// sentenceWith is a sentence with a time in it.
func sentenceWith(before string, at templates.Part, after string) templates.Sentence {
	return templates.Sentence{{Text: before}, at, {Text: after}}
}
