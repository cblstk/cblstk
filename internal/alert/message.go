package alert

import (
	"fmt"
	"time"
)

// Event is what a Message is about. Receivers of JSON know events by these
// names, so they never change.
type Event string

// The events.
const (
	Crashed      Event = "server_crashed"
	Runs         Event = "server_runs" // again, after a crash
	BackupFailed Event = "backup_failed"
	BackupWorks  Event = "backup_works" // again, after a failure
	CopyFailed   Event = "offsite_copy_failed"
	CopyWorks    Event = "offsite_copy_works" // again, after a failure
	Test         Event = "test"
)

// Over is the event that ends e, a failure. Every other event is its own.
func (e Event) Over() Event {
	switch e {
	case Crashed:
		return Runs
	case BackupFailed:
		return BackupWorks
	case CopyFailed:
		return CopyWorks
	}
	return e
}

// Message is one alert.
type Message struct {
	Event    Event
	Server   string // the server's name; "" for a Test
	ExitCode int    // of a server that Crashed; negative if a signal killed it
	At       time.Time
}

// title is what a message is headed with, where it has a heading.
const title = "cblstk"

// Text is m in plain words, on one line.
func (m Message) Text() string {
	switch m.Event {
	case Crashed:
		if m.ExitCode < 0 {
			return m.Server + " crashed: its process was killed."
		}
		return fmt.Sprintf("%s crashed with exit code %d.", m.Server, m.ExitCode)
	case Runs:
		return m.Server + " runs again after its crash."
	case BackupFailed:
		return "A scheduled backup of " + m.Server + " failed. cblstk's log says why, and it is tried again every minute."
	case BackupWorks:
		return "Scheduled backups of " + m.Server + " work again."
	case CopyFailed:
		return "An off-site copy of " + m.Server + " failed. cblstk's log says why, and it is tried again."
	case CopyWorks:
		return "Off-site copies of " + m.Server + " work again."
	case Test:
		return "This is a test: alerts from cblstk arrive here."
	}
	return string(m.Event)
}
