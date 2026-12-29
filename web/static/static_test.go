package static

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"strings"
	"testing"
)

// TestVendorChecksums proves every vendored file is byte for byte what was
// verified against the npm registry when it was added: each file in vendor/
// is listed in vendor/SHA256SUMS (sha256sum format) and matches it.
func TestVendorChecksums(t *testing.T) {
	sums, err := FS.ReadFile("vendor/SHA256SUMS")
	if err != nil {
		t.Fatalf("read SHA256SUMS: %v", err)
	}
	listed := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(sums)))
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok || len(sum) != 64 {
			t.Fatalf("SHA256SUMS line %q is not in sha256sum format", sc.Text())
		}
		listed[name] = sum
	}
	if len(listed) == 0 {
		t.Fatal("SHA256SUMS lists no files")
	}

	err = fs.WalkDir(FS, "vendor", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Base(p) == "SHA256SUMS" || path.Base(p) == "README.md" {
			return err
		}
		name := strings.TrimPrefix(p, "vendor/")
		want, ok := listed[name]
		if !ok {
			t.Errorf("%s is not listed in SHA256SUMS", name)
			return nil
		}
		delete(listed, name)
		data, err := FS.ReadFile(p)
		if err != nil {
			return err
		}
		if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != want {
			t.Errorf("%s does not match its SHA256SUMS entry", name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk vendor: %v", err)
	}
	for name := range listed {
		t.Errorf("SHA256SUMS lists %s, which is not vendored", name)
	}
}

// TestFontNames proves that a font's name changes with its content: browsers
// keep a font for a year by its name, so one that changed under the same name
// would not be seen. The name ends in the start of the file's SHA-256.
func TestFontNames(t *testing.T) {
	fonts, err := fs.Glob(FS, "fonts/*.woff2")
	if err != nil || len(fonts) == 0 {
		t.Fatalf("fonts: %v, %v", fonts, err)
	}
	for _, name := range fonts {
		data, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if want := "-" + hex.EncodeToString(sum[:4]) + ".woff2"; !strings.HasSuffix(name, want) {
			t.Errorf("%s must end in %s", name, want)
		}
	}
}
