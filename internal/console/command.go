package console

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxCommand is the longest console command accepted, in bytes.
const MaxCommand = 1024

// ValidCommand reports whether cmd may be written to a server's console: a
// single line of 1 to MaxCommand bytes of printable UTF-8, so one command can
// never inject a second one or terminal control codes.
func ValidCommand(cmd string) bool {
	return cmd != "" && len(cmd) <= MaxCommand && utf8.ValidString(cmd) && !strings.ContainsFunc(cmd, unicode.IsControl)
}
