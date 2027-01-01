package static

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"testing"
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
