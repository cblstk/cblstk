package release

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
)

func mustParse(t testing.TB, s string) Version {
	t.Helper()
	v, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestParse(t *testing.T) {
	for _, s := range []string{"v0.0.1", "v0.7.3", "v1.0.0", "v10.20.30"} {
		if got := mustParse(t, s); got.String() != s || got.IsZero() {
			t.Errorf("Parse(%q) = %q, zero %v", s, got, got.IsZero())
		}
	}
}

// A version from GitHub ends up in a command that root runs.
func TestParseRefusesAnythingElse(t *testing.T) {
	for _, s := range []string{
		"", "v", "dev", "latest", "0.7.3", "V0.7.3", "v0.7", "v0.7.3.1", "v0..3", "v.7.3", "v0.7.",
		"v1.2.3;rm", "v1.2.3 ", " v1.2.3", "v1.2.3\n", "v1.2.3\nv1.2.4", "v1.2.$(id)", "v1.2.3/../..", "v1.2.`id`",
		"v1.2.3-rc1", "v1.2.3+dirty", "v0.7.4-0.20261225143730-8e0fcf083873",
		"v+1.2.3", "v-1.2.3", "v01.2.3", "v1.2.03", "v1.2.0x3", "v1_0.2.3", "v1.2.٣",
		"v1.2.99999999999999999999", "v0.0.0", "v" + strings.Repeat("1", 1<<20) + ".0.0",
	} {
		if got, err := Parse(s); !errors.Is(err, ErrInvalid) || !got.IsZero() {
			t.Errorf("Parse(%.40q) = %q, %v; want ErrInvalid", s, got, err)
		} else if len(err.Error()) > 200 {
			t.Errorf("Parse(%.40q)'s error has %d bytes", s, len(err.Error()))
		}
	}
}

func TestCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"v0.7.3", "v0.7.3", 0},
		{"v0.7.4", "v0.7.3", 1},
		{"v0.10.0", "v0.9.0", 1},
		{"v0.7.10", "v0.7.9", 1},
		{"v1.0.0", "v0.99.99", 1},
		{"v0.8.0", "v0.7.99", 1},
	}
	for _, tt := range tests {
		a, b := mustParse(t, tt.a), mustParse(t, tt.b)
		if got := a.Compare(b); got != tt.want {
			t.Errorf("%s against %s = %d, want %d", a, b, got, tt.want)
		}
		if got := b.Compare(a); got != -tt.want {
			t.Errorf("%s against %s = %d, want %d", b, a, got, -tt.want)
		}
	}
}

// github answers for GitHub's API with one status and body.
func github(t *testing.T, status int, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/cblstk/cblstk/releases/latest" || r.URL.RawQuery != "" {
			t.Errorf("GitHub was asked for %s", r.URL)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := NewClient()
	c.API = srv.URL
	return c
}

func TestLatest(t *testing.T) {
	c := github(t, http.StatusOK, `{"tag_name": "v0.7.4", "name": "x", "html_url": "https://evil.example", "prerelease": false}`)
	if got, err := c.Latest(t.Context()); err != nil || got != mustParse(t, "v0.7.4") {
		t.Errorf("Latest = %v, %v", got, err)
	}
}

func TestLatestFails(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error // nil: any error
	}{
		{name: "no release", status: http.StatusNotFound, want: metadata.ErrNotFound},
		{name: "too many requests", status: http.StatusTooManyRequests, want: metadata.ErrTooMany},
		{name: "GitHub's rate limit", status: http.StatusForbidden},
		{name: "broken JSON", status: http.StatusOK, body: `{"tag_name": "v0.7`},
		{name: "no tag", status: http.StatusOK, body: `{}`, want: ErrInvalid},
		{name: "hostile tag", status: http.StatusOK, body: `{"tag_name": "v1.2.3;rm -rf /"}`, want: ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := github(t, tt.status, tt.body).Latest(t.Context())
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) || !got.IsZero() {
				t.Errorf("Latest = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := github(t, http.StatusOK, "").Latest(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Latest = %v, want context.Canceled", err)
	}
}

func TestPage(t *testing.T) {
	if got := mustParse(t, "v0.7.4").Page(); got != "https://github.com/cblstk/cblstk/releases/tag/v0.7.4" {
		t.Errorf("Page = %s", got)
	}
}

func TestUpdateCommands(t *testing.T) {
	want := `curl -fsSLO https://raw.githubusercontent.com/cblstk/cblstk/v0.7.4/deploy/install.sh &&
curl -fsSLO https://raw.githubusercontent.com/cblstk/cblstk/v0.7.4/deploy/update.sh &&
sudo sh update.sh v0.7.4`
	if got := mustParse(t, "v0.7.4").UpdateCommands(); got != want {
		t.Errorf("UpdateCommands =\n%s\nwant\n%s", got, want)
	}
}

// The notice, its commands and install.sh must mean the same repository.
func TestSameRepositoryAsInstall(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "deploy", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "\nREPO=https://github.com/" + repository + "\n"; !strings.Contains(string(script), want) {
		t.Errorf("install.sh doesn't have %q", want)
	}
}
