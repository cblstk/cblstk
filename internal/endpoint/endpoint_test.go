package endpoint

import (
	"errors"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	longest := "https://ha.example/" + strings.Repeat("x", MaxLen-len("https://ha.example/"))
	for give, want := range map[string]string{
		"https://ha.example/api/webhook/s3cret":  "https://ha.example/api/webhook/s3cret",
		" https://ha.example:8443/x?key=s3cret ": "https://ha.example:8443/x?key=s3cret",
		"http://localhost:8123/hook":             "http://localhost:8123/hook",
		"http://127.0.0.1:5678/":                 "http://127.0.0.1:5678/",
		"http://[::1]:5678/":                     "http://[::1]:5678/",
		longest:                                  longest,
	} {
		if got, err := Parse(give); err != nil || got.String() != want {
			t.Errorf("Parse(%.40q) = %v, %v", give, got, err)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	for _, give := range []string{
		"", "ha.example/hook", "http://ha.example/hook", "http://127.0.0.1.example/", "http://localhost.example/", "http://192.168.1.2/",
		"ftp://ha.example/", "https://", "https:///hook", "https://:443/", "https://ha.example/#x", "https://ha.example/\nx", "https://%zz/",
		"https://ha.example/" + strings.Repeat("x", MaxLen),
	} {
		if got, err := Parse(give); !errors.Is(err, ErrInvalid) || got != nil {
			t.Errorf("Parse(%.40q) = %v, %v; want ErrInvalid", give, got, err)
		}
	}
}
