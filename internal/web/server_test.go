package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
