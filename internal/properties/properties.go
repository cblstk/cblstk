package properties

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// File is a parsed .properties file. The zero value is an empty one.
type File struct {
	lines []line
}

// line is one logical line: a property, a comment or a blank line.
type line struct {
	raw        string // with its end, and with every line it goes on over
	property   bool
	key, value string
}

// Parse reads text. It takes anything: a line is a comment, blank, or a
// property, if only one without a value.
func Parse(text string) File {
	var f File
	latin1 := !utf8.ValidString(text) // as Minecraft reads such a file
	for text != "" {
		var l line
		l.raw, text = cutLine(text)
		content := l.raw
		if latin1 {
			content = fromLatin1(content)
		}
		l.property, l.key, l.value = parseLine(content)
		f.lines = append(f.lines, l)
	}
	return f
}

// Get returns key's value. A key that is there twice has its last one.
func (f File) Get(key string) (value string, ok bool) {
	if i := f.index(key); i >= 0 {
		return f.lines[i].value, true
	}
	return "", false
}

// Set gives key a value, in its place, or at the end if it is new.
func (f *File) Set(key, value string) {
	l := line{raw: escapeKey(key) + "=" + escapeValue(value) + "\n", property: true, key: key, value: value}
	i := f.index(key)
	switch {
	case i < 0:
		f.endLastLine()
		f.lines = append(f.lines, l)
	case f.lines[i].value != value:
		f.lines[i] = l
	}
}

func (f File) String() string {
	var b strings.Builder
	for _, l := range f.lines {
		b.WriteString(l.raw)
	}
	return b.String()
}

func (f File) index(key string) int {
	for i := len(f.lines) - 1; i >= 0; i-- {
		if l := f.lines[i]; l.property && l.key == key {
			return i
		}
	}
	return -1
}

// endLastLine makes room for a line after the last one, which may have no
// end, or go on over lines that hold nothing.
func (f *File) endLastLine() {
	if len(f.lines) == 0 {
		return
	}
	last := &f.lines[len(f.lines)-1]
	for last.property && goesOn(trimEnd(last.raw)) {
		last.raw = strings.TrimSuffix(trimEnd(last.raw), `\`)
	}
	if trimEnd(last.raw) == last.raw {
		last.raw += "\n"
	}
}

const blanks = " \t\f"

// cutLine cuts the first logical line off text: a property that ends in a
// backslash goes on over the next line.
func cutLine(text string) (first, rest string) {
	n := naturalLine(text)
	start := strings.TrimLeft(text[:n], blanks)
	if start != "" && (start[0] == '#' || start[0] == '!') {
		return text[:n], text[n:]
	}
	for from := 0; goesOn(trimEnd(text[from:n])); {
		from = n
		n += naturalLine(text[n:])
	}
	return text[:n], text[n:]
}

// naturalLine is the length of text's first line, its end included.
func naturalLine(text string) int {
	i := strings.IndexAny(text, "\r\n")
	switch {
	case i < 0:
		return len(text)
	case strings.HasPrefix(text[i:], "\r\n"):
		return i + 2
	}
	return i + 1
}

func trimEnd(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	if strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\r") {
		return s[:len(s)-1]
	}
	return s
}

// goesOn reports whether s ends in a backslash that nothing escapes.
func goesOn(s string) bool {
	return (len(s)-len(strings.TrimRight(s, `\`)))%2 == 1
}

// parseLine reads one logical line.
func parseLine(raw string) (property bool, key, value string) {
	s := join(raw)
	if s == "" || s[0] == '#' || s[0] == '!' {
		return false, "", ""
	}
	end := keyEnd(s)
	rest := strings.TrimLeft(s[end:], blanks)
	if rest != "" && (rest[0] == '=' || rest[0] == ':') {
		rest = strings.TrimLeft(rest[1:], blanks)
	}
	return true, unescape(s[:end]), unescape(rest)
}

// join puts the lines raw goes on over together, without what joins them
// and the blanks that start each.
func join(raw string) string {
	var b strings.Builder
	for raw != "" {
		n := naturalLine(raw)
		s := strings.TrimLeft(trimEnd(raw[:n]), blanks)
		raw = raw[n:]
		if goesOn(s) {
			s = s[:len(s)-1]
		}
		b.WriteString(s)
	}
	return b.String()
}

// keyEnd is where the key that s starts with ends.
func keyEnd(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '=', ':', ' ', '\t', '\f':
			return i
		}
	}
	return len(s)
}

var (
	unescapes = map[byte]string{'t': "\t", 'n': "\n", 'r': "\r", 'f': "\f"}
	escapes   = map[rune]string{'\\': `\\`, '\t': `\t`, '\n': `\n`, '\r': `\r`, '\f': `\f`}
)

// unescape reads a key or a value. Neither ends in a backslash that nothing
// escapes: join takes it off.
func unescape(s string) string {
	var units []uint16 // \u escapes are UTF-16: a rune can take two
	var b strings.Builder
	flush := func() {
		b.WriteString(string(utf16.Decode(units)))
		units = units[:0]
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			flush()
			b.WriteByte(s[i])
			continue
		}
		i++
		if unit, ok := unicodeEscape(s[i:]); ok {
			units = append(units, unit)
			i += 4
			continue
		}
		flush()
		if c, ok := unescapes[s[i]]; ok {
			b.WriteString(c)
		} else {
			b.WriteByte(s[i])
		}
	}
	flush()
	return b.String()
}

// unicodeEscape reads the uXXXX that s starts with.
func unicodeEscape(s string) (uint16, bool) {
	if len(s) < 5 || s[0] != 'u' {
		return 0, false
	}
	n, err := strconv.ParseUint(s[1:5], 16, 16)
	return uint16(n), err == nil
}

// escapeValue writes s in ASCII, which every version of Minecraft reads.
func escapeValue(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case escapes[r] != "":
			b.WriteString(escapes[r])
		case r == ' ' && i == 0:
			b.WriteString(`\ `)
		case r < ' ' || r > '~':
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, `\u%04x`, unit)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var keyEscaper = strings.NewReplacer(" ", `\ `, "=", `\=`, ":", `\:`, "#", `\#`, "!", `\!`)

func escapeKey(s string) string {
	return keyEscaper.Replace(strings.TrimPrefix(escapeValue("x"+s), "x"))
}

func fromLatin1(s string) string {
	runes := make([]rune, len(s))
	for i := range len(s) {
		runes[i] = rune(s[i])
	}
	return string(runes)
}
