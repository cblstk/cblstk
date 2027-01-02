package static

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestReadmeNamesWhatIsFromElsewhere checks that the README names, with a link, each Go
// module that go.mod asks for by itself, and each library and font that the panel serves.
func TestReadmeNamesWhatIsFromElsewhere(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	_, section, found := strings.Cut(read("../../README.md"), "\n## Made with\n")
	if !found {
		t.Fatal("the README has no section Made with")
	}
	section, _, _ = strings.Cut(section, "\n## ")

	names := map[string]string{"JetBrains Mono": "fonts/README.md", "Nerd Fonts": "fonts/README.md"}
	for _, m := range regexp.MustCompile(`(?m)^\t(\S+) v\S+$`).FindAllStringSubmatch(read("../../go.mod"), -1) {
		names[m[1]] = "go.mod"
	}
	for _, m := range regexp.MustCompile(`(?m)^\| [a-z-]+ \| (\S+) \|`).FindAllStringSubmatch(read("vendor/README.md"), -1) {
		names[m[1]] = "vendor/README.md"
	}
	if len(names) < 10 {
		t.Fatalf("only %d names in go.mod and vendor/README.md", len(names))
	}
	for name, in := range names {
		if !regexp.MustCompile(`(?m)^\| \[` + regexp.QuoteMeta(name) + `\]\(https://[^)]+\) \| [^|]+ \| [^|]+ \|$`).MatchString(section) {
			t.Errorf("%s has %s, but the README doesn't name it with its source, license and use", in, name)
		}
	}
}
