package templates

import (
	"io/fs"
	"maps"
	"os"
	"regexp"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/web/static"
)

// TestIconsAreInTheFont compares the icons that have a name here with the list
// that the icon font was cut from: one that is missing there would show as an
// empty box, and one that is only there would be sent for nothing.
func TestIconsAreInTheFont(t *testing.T) {
	src, err := os.ReadFile("icons.go")
	if err != nil {
		t.Fatal(err)
	}
	list, err := fs.ReadFile(static.FS, "fonts/symbols.txt")
	if err != nil {
		t.Fatal(err)
	}
	pairs := func(text []byte, form string) map[string]string {
		found := map[string]string{}
		for _, m := range regexp.MustCompile(form).FindAllSubmatch(text, -1) {
			if name, twice := found[string(m[1])]; twice {
				t.Errorf("%s is there twice, as %s and %s", m[1], name, m[2])
			}
			found[string(m[1])] = string(m[2])
		}
		return found
	}
	named := pairs(src, `(?m)^\tIcon\w+\s+(?:Icon\s+)?= 0x(F[0-9A-F]{4}) // (nf-(?:md|linux)-\w+)$`)
	cut := pairs(list, `(?m)^U\+(F[0-9A-F]{4}) # (nf-(?:md|linux)-\w+)$`)
	if len(named) == 0 || !maps.Equal(named, cut) {
		t.Errorf("icons.go has %v\nsymbols.txt has %v", named, cut)
	}
}
