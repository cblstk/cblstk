package world

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"strings"
	"testing"
)

// backup returns a gzipped tar stream of regular files (name: content),
// in order.
func backup(t *testing.T, files ...[2]string) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		hdr := &tar.Header{Name: f[0], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(f[1])), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestRestoreCapsEntriesAndBytes(t *testing.T) {
	lim := limits{entries: 2, bytes: 10}
	tests := []struct {
		name    string
		give    [][2]string
		wantErr bool
	}{
		{name: "at both caps", give: [][2]string{{"a", "12345"}, {"b", "12345"}}},
		{name: "one entry too many", give: [][2]string{{"a", ""}, {"b", ""}, {"c", ""}}, wantErr: true},
		{name: "one byte too many", give: [][2]string{{"a", "12345"}, {"b", "123456"}}, wantErr: true},
		{name: "one file over the cap", give: [][2]string{{"a", strings.Repeat("x", 11)}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()

			err = restore(backup(t, tt.give...), root, lim)

			if gotErr := err != nil; gotErr != tt.wantErr {
				t.Fatalf("restore: %v, want an error: %v", err, tt.wantErr)
			}
			_, markErr := root.Lstat(TemplateMarker)
			if marked := markErr == nil; marked == tt.wantErr {
				t.Errorf("marker written: %v, want %v", marked, !tt.wantErr)
			}
		})
	}
}

func TestRestoreDefaultCaps(t *testing.T) {
	if restoreLimits.entries != 1_000_000 || restoreLimits.bytes != 64<<30 {
		t.Errorf("caps = %+v, want 1 000 000 entries and 64 GiB", restoreLimits)
	}
}

func TestRestoreTailCap(t *testing.T) {
	tests := []struct {
		name    string
		tail    int
		wantErr bool
	}{
		{name: "a tail at the cap", tail: maxTail},
		{name: "one byte over", tail: maxTail + 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tarred bytes.Buffer
			tw := tar.NewWriter(&tarred)
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			var b bytes.Buffer
			gz := gzip.NewWriter(&b)
			if _, err := gz.Write(append(tarred.Bytes(), make([]byte, tt.tail)...)); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()

			if err := restore(&b, root, restoreLimits); (err != nil) != tt.wantErr {
				t.Errorf("restore: %v, want an error: %t", err, tt.wantErr)
			}
		})
	}
}
