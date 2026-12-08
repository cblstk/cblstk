package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	tests := []struct {
		name         string
		givePath     string
		wantStatus   int
		wantType     string
		wantContains []string
	}{
		{
			name:       "favicon",
			givePath:   "/static/favicon.svg",
			wantStatus: http.StatusOK,
			wantType:   "image/svg+xml",
		},
		{
			name:       "logo",
			givePath:   "/static/logo.svg",
			wantStatus: http.StatusOK,
			wantType:   "image/svg+xml",
		},
		{
			name:       "stylesheet",
			givePath:   "/static/css/cblstk.css",
			wantStatus: http.StatusOK,
			wantType:   "text/css",
			wantContains: []string{
				"--accent:",
				"@font-face",
				"/static/fonts/JetBrainsMono-Regular.woff2",
				"/static/fonts/JetBrainsMono-Bold.woff2",
				"light-dark(",
				`[data-theme="light"]`,
				`[data-theme="dark"]`,
			},
		},
		{
			name:       "regular font",
			givePath:   "/static/fonts/JetBrainsMono-Regular.woff2",
			wantStatus: http.StatusOK,
			wantType:   "font/woff2",
		},
		{
			name:       "bold font",
			givePath:   "/static/fonts/JetBrainsMono-Bold.woff2",
			wantStatus: http.StatusOK,
			wantType:   "font/woff2",
		},
		{
			name:         "font license ships with the fonts",
			givePath:     "/static/fonts/OFL.txt",
			wantStatus:   http.StatusOK,
			wantType:     "text/plain",
			wantContains: []string{"SIL OPEN FONT LICENSE"},
		},
		{
			name:       "home page uses the layout",
			givePath:   "/",
			wantStatus: http.StatusOK,
			wantType:   "text/html",
			wantContains: []string{
				`<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">`,
				`<link rel="stylesheet" href="/static/css/cblstk.css">`,
				`src="/static/logo.svg"`,
				`cbl<span class="ember">stk</span>`,
				"<title>Cobblestack</title>",
			},
		},
		{
			name:       "unknown page",
			givePath:   "/nope",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "static css dir has no listing",
			givePath:   "/static/css/",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "static root has no listing",
			givePath:   "/static/",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "missing static file",
			givePath:   "/static/missing.svg",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "embed source is not served",
			givePath:   "/static/static.go",
			wantStatus: http.StatusNotFound,
		},
	}
	handler := NewHandler()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.givePath, nil))
			res := rec.Result()
			if res.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", res.StatusCode, tt.wantStatus)
			}
			if got := res.Header.Get("Content-Type"); tt.wantType != "" && !strings.HasPrefix(got, tt.wantType) {
				t.Errorf("Content-Type = %q, want %q", got, tt.wantType)
			}
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			for _, want := range tt.wantContains {
				if !strings.Contains(string(body), want) {
					t.Errorf("body does not contain %q", want)
				}
			}
		})
	}
}

// The served copies must stay byte-identical to the brand sources in docs/brand.
func TestBrandAssetsMatchDocs(t *testing.T) {
	tests := []struct {
		name     string
		givePath string
		wantFile string
	}{
		{name: "favicon", givePath: "/static/favicon.svg", wantFile: "../../docs/brand/cblstk-favicon-16.svg"},
		{name: "logo", givePath: "/static/logo.svg", wantFile: "../../docs/brand/cblstk-mark.svg"},
	}
	handler := NewHandler()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want, err := os.ReadFile(tt.wantFile)
			if err != nil {
				t.Fatalf("read brand source: %v", err)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.givePath, nil))
			if got := rec.Body.Bytes(); string(got) != string(want) {
				t.Errorf("%s differs from %s", tt.givePath, tt.wantFile)
			}
		})
	}
}

// CLAUDE.md: templates use the CSS variables from cblstk.css, never hex colours.
func TestTemplatesHaveNoHexColours(t *testing.T) {
	hex := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
	files, err := filepath.Glob("../../web/templates/*.templ")
	if err != nil {
		t.Fatalf("glob templates: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no templates found")
	}
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if found := hex.FindAll(src, -1); len(found) > 0 {
			t.Errorf("%s contains hex colours %q, use a CSS variable from cblstk.css", file, found)
		}
	}
}

func TestServe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, ln) }()

	res, err := http.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("GET / status = %d, want %d", res.StatusCode, http.StatusOK)
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("Serve after cancel = %v, want nil", err)
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/"); err == nil {
		t.Error("server still answers after shutdown")
	}
}
