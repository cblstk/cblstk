package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// get sends GET path to h as a logged-in browser on the panel's own host
// would.
func get(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "localhost:8080"
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: goodToken})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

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
				"/static/fonts/JetBrainsMono-Regular-a9cb1cd8.woff2",
				"/static/fonts/JetBrainsMono-Bold-c503cc5e.woff2",
				"light-dark(",
				`[data-theme="light"]`,
				`[data-theme="dark"]`,
			},
		},
		{
			name:       "regular font",
			givePath:   "/static/fonts/JetBrainsMono-Regular-a9cb1cd8.woff2",
			wantStatus: http.StatusOK,
			wantType:   "font/woff2",
		},
		{
			name:       "bold font",
			givePath:   "/static/fonts/JetBrainsMono-Bold-c503cc5e.woff2",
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
				`data-testid="line"`,
				"<title>Servers - Cobblestack</title>",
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
	handler := NewHandler(Site{Port: "8080"}, &fakePanel{}, &fakeAccounts{}, slog.New(slog.DiscardHandler))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := get(handler, tt.givePath).Result()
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

// TestPagesAreNotKept checks that htmx keeps no copy of a page in the browser's storage,
// where it would stay after a logout, also of a page that is sent with no-store.
func TestPagesAreNotKept(t *testing.T) {
	h := NewHandler(Site{Port: "8080"}, &fakePanel{}, &fakeAccounts{}, slog.New(slog.DiscardHandler))
	body := get(h, "/").Body.String()
	m := regexp.MustCompile(`<meta name="htmx-config" content='([^']*)'`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the page doesn't configure htmx")
	}
	var config struct {
		HistoryCacheSize     *int
		RefreshOnHistoryMiss bool
	}
	if err := json.Unmarshal([]byte(m[1]), &config); err != nil {
		t.Fatal(err)
	}
	if config.HistoryCacheSize == nil || *config.HistoryCacheSize != 0 {
		t.Error("htmx keeps pages: want a historyCacheSize of 0")
	}
	if !config.RefreshOnHistoryMiss {
		t.Error("going back puts a page together from a request of htmx's: want it loaded as a whole")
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
	handler := NewHandler(Site{Port: "8080"}, &fakePanel{}, &fakeAccounts{}, slog.New(slog.DiscardHandler))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want, err := os.ReadFile(tt.wantFile)
			if err != nil {
				t.Fatalf("read brand source: %v", err)
			}
			if got := get(handler, tt.givePath).Body.Bytes(); string(got) != string(want) {
				t.Errorf("%s differs from %s", tt.givePath, tt.wantFile)
			}
		})
	}
}

// CLAUDE.md: templates use the CSS variables from cblstk.css, never hex colours.
func TestTemplatesHaveNoHexColours(t *testing.T) {
	hex := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)
	styled := regexp.MustCompile(`style=[^>]*(color|background|--)[^>]*`)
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
		if found := styled.FindAll(src, -1); len(found) > 0 {
			t.Errorf("%s has a colour in %q, use a class of cblstk.css", file, found)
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
	go func() {
		done <- Serve(ctx, ln, PublicURL{}, &fakePanel{}, &fakeAccounts{}, slog.New(slog.DiscardHandler))
	}()

	res, err := http.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("GET / status = %d, want %d", res.StatusCode, http.StatusOK)
	}

	// The real server is guarded: a rebinding Host is refused.
	req, err := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example"
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET with a foreign Host: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("GET with a foreign Host: status %d, want %d", res.StatusCode, http.StatusForbidden)
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("Serve after cancel = %v, want nil", err)
	}
	if _, err := http.Get("http://" + ln.Addr().String() + "/"); err == nil {
		t.Error("server still answers after shutdown")
	}
}

func TestServeOnUnixSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ln, mustPublicURL(t, "https://panel.example"), &fakePanel{}, &fakeAccounts{}, slog.New(slog.DiscardHandler))
	}()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	// Only the proxy reaches the socket, and it passes on the public host:
	// no loopback Host is the panel's there, not even one whose empty port
	// matches the socket's lack of a TCP port.
	for host, want := range map[string]int{"panel.example": http.StatusOK, "localhost": http.StatusForbidden, "localhost:": http.StatusForbidden, "127.0.0.1:": http.StatusForbidden} {
		req, err := http.NewRequest(http.MethodGet, "http://socket/login", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET /login over the socket: %v", err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("GET /login over the socket with Host %q: %d, want %d", host, res.StatusCode, want)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Serve after cancel = %v, want nil", err)
	}
}

func TestServeRefusesASocketWithoutProxy(t *testing.T) {
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "panel.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if err := Serve(t.Context(), ln, PublicURL{}, &fakePanel{}, &fakeAccounts{}, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("Serve on a Unix socket with no public URL: no error")
	}
}
