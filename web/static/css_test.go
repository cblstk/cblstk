package static

import (
	"io/fs"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// The tokens for text, and what it is shown on (docs/brand/brand.md).
var (
	textTokens = []string{"text", "secondary", "ember", "iris", "foam", "gold", "love"}
	backings   = []string{"base", "surface", "overlay"}
)

// tokens reads the colours in the stylesheet: each has a light and a dark value.
func tokens(t *testing.T, css []byte) map[string][2]string {
	t.Helper()
	list := map[string][2]string{}
	for _, m := range regexp.MustCompile(`--([a-z-]+):\s*light-dark\((#[0-9A-F]{6}),\s*(#[0-9A-F]{6})\);`).FindAllSubmatch(css, -1) {
		list[string(m[1])] = [2]string{string(m[2]), string(m[3])}
	}
	return list
}

// luminance is the relative luminance of a #RRGGBB colour, as WCAG 2 has it.
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	var sum float64
	for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		c := float64(n) / 255
		if c <= 0.04045 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		sum += weight * c
	}
	return sum
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	x, y := luminance(t, a), luminance(t, b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

func readCSS(t *testing.T) []byte {
	t.Helper()
	css, err := FS.ReadFile("css/cblstk.css")
	if err != nil {
		t.Fatal(err)
	}
	return css
}

// TestTextContrast checks that every colour for text can be read as small text
// on every background, in both themes: AA asks for 4.5.
func TestTextContrast(t *testing.T) {
	list := tokens(t, readCSS(t))
	for _, text := range textTokens {
		for _, backing := range backings {
			for i, theme := range []string{"light", "dark"} {
				a, b := list[text][i], list[backing][i]
				if a == "" || b == "" {
					t.Fatalf("no --%s or --%s in the stylesheet", text, backing)
				}
				if got := contrast(t, a, b); got < 4.5 {
					t.Errorf("--%s on --%s, %s: %.2f, want 4.5", text, backing, theme, got)
				}
			}
		}
	}
}

// TestFieldsCanBeSeen checks the line below a field, which is all that shows where one
// types, and its colour once it has the focus: AA asks for 3.
func TestFieldsCanBeSeen(t *testing.T) {
	css := readCSS(t)
	list := tokens(t, css)
	for what, rule := range map[string]string{
		"a field":                `(?m)^input,\nselect \{[^}]*border-bottom: 1px solid var\(--([a-z]+)\);`,
		"a field with the focus": `(?m)^:is\(input, select\):focus-visible \{[^}]*border-bottom-color: var\(--([a-z]+)\);`,
	} {
		m := regexp.MustCompile(rule).FindSubmatch(css)
		if m == nil {
			t.Errorf("%s has no line below it", what)
			continue
		}
		for i, theme := range []string{"light", "dark"} {
			if got := contrast(t, list[string(m[1])][i], list["base"][i]); got < 3 {
				t.Errorf("the line of %s, %s: %.2f, want 3", what, theme, got)
			}
		}
	}
}

// TestTextUsesTextTokens checks that no text has one of the other colours, which
// are for borders and marks. --c is what an element's colour is set with.
func TestTextUsesTextTokens(t *testing.T) {
	uses := regexp.MustCompile(`(?m)^\s*(?:color|--c):\s*var\(--([a-z-]+)`).FindAllSubmatch(readCSS(t), -1)
	if len(uses) == 0 {
		t.Fatal("the stylesheet colours no text")
	}
	for _, m := range uses {
		if name := string(m[1]); name != "c" && !slices.Contains(textTokens, name) {
			t.Errorf("text has the colour --%s, which is not for text", name)
		}
	}
}

// TestConsoleIsDark checks that the console has one background, whatever the
// theme is, and that the dark theme's colours for text can be read on it.
func TestConsoleIsDark(t *testing.T) {
	css := readCSS(t)
	m := regexp.MustCompile(`--console:\s*(#[0-9A-F]{6});`).FindSubmatch(css)
	if m == nil {
		t.Fatal("no --console of one colour in the stylesheet")
	}
	if !regexp.MustCompile(`(?m)^\.console \{[^}]*color-scheme: dark;`).Match(css) {
		t.Error("the console follows the theme")
	}
	list := tokens(t, css)
	for _, text := range textTokens {
		if got := contrast(t, list[text][1], string(m[1])); got < 4.5 {
			t.Errorf("--%s on the console: %.2f, want 4.5", text, got)
		}
	}
}

// TestClassesAreUsed checks both ways that no class is left over: each one in the stylesheet
// is named by a template, a script or a library, and each one that a template gives an
// element is in the stylesheet. Scripts find elements by their data attributes instead.
func TestClassesAreUsed(t *testing.T) {
	read := func(from fs.FS, patterns ...string) string {
		t.Helper()
		var all strings.Builder
		for _, pattern := range patterns {
			names, err := fs.Glob(from, pattern)
			if err != nil || len(names) == 0 {
				t.Fatalf("%s: %v, %v", pattern, names, err)
			}
			for _, name := range names {
				data, err := fs.ReadFile(from, name)
				if err != nil {
					t.Fatal(err)
				}
				all.Write(data)
			}
		}
		return all.String()
	}
	templates := read(os.DirFS("../templates"), "*.templ")

	styled := map[string]bool{}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(readCSS(t)), "")
	for _, selector := range regexp.MustCompile(`[^{};]+\{`).FindAllString(css, -1) {
		for _, m := range regexp.MustCompile(`\.([a-z][\w-]*)`).FindAllStringSubmatch(selector, -1) {
			styled[m[1]] = true
		}
	}
	named := map[string]bool{}
	notInName := func(r rune) bool { return r != '-' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	for word := range strings.FieldsFuncSeq(templates+read(FS, "js/*.js", "vendor/*/*.js"), notInName) {
		named[word] = true
	}
	for class := range styled {
		// Ace puts ace_ before its names itself, and a state's class is made from its name.
		if !named[class] && !named[strings.TrimPrefix(class, "ace_")] && !strings.HasPrefix(class, "state-") {
			t.Errorf("the stylesheet has .%s, which nothing uses", class)
		}
	}

	given := 0
	for _, m := range regexp.MustCompile(`class=(?:"([^"]*)"|\{([^}]*)\})`).FindAllStringSubmatch(templates, -1) {
		classes := strings.Fields(m[1])
		for _, quoted := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[2], -1) {
			classes = append(classes, strings.Fields(quoted[1])...)
		}
		for _, class := range classes {
			given++
			if !styled[class] {
				t.Errorf("a template has the class %s, which has no style", class)
			}
		}
	}
	if given == 0 {
		t.Fatal("the templates have no classes")
	}
}
