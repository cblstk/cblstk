package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// okHandler answers 200 to anything, so a test sees only what guard does.
var okHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func TestGuardHost(t *testing.T) {
	tests := []struct {
		host string
		want int
	}{
		{host: "127.0.0.1:8080", want: http.StatusOK},
		{host: "127.0.0.2:8080", want: http.StatusOK},
		{host: "localhost:8080", want: http.StatusOK},
		{host: "LocalHost:8080", want: http.StatusOK},
		{host: "[::1]:8080", want: http.StatusOK},
		{host: "evil.example:8080", want: http.StatusForbidden}, // DNS rebinding
		{host: "evil.example", want: http.StatusForbidden},
		{host: "localhost.evil.example:8080", want: http.StatusForbidden},
		{host: "127.0.0.1.nip.io:8080", want: http.StatusForbidden},
		{host: "192.168.1.5:8080", want: http.StatusForbidden},
		{host: "0.0.0.0:8080", want: http.StatusForbidden},
		{host: "localhost:9090", want: http.StatusForbidden}, // another port
		{host: "localhost", want: http.StatusForbidden},      // port 80
		{host: "", want: http.StatusForbidden},
		{host: "localhost:", want: http.StatusForbidden},
	}
	h := guard(okHandler, Site{Port: "8080"})
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = tt.host
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("Host %q: status %d, want %d", tt.host, rec.Code, tt.want)
			}
		})
	}
}

func TestGuardHostOnPort80(t *testing.T) {
	h := guard(okHandler, Site{Port: "80"})
	for host, want := range map[string]int{
		"localhost":    http.StatusOK,
		"[::1]":        http.StatusOK,
		"127.0.0.1":    http.StatusOK,
		"localhost:80": http.StatusOK,
		"evil.example": http.StatusForbidden,
		"[evil]":       http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q on port 80: status %d, want %d", host, rec.Code, want)
		}
	}
}

func TestGuardCrossOrigin(t *testing.T) {
	const host = "localhost:8080"
	tests := []struct {
		name      string
		method    string
		websocket bool
		header    map[string]string
		want      int
	}{
		{name: "same-origin POST", method: http.MethodPost, header: map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://" + host}, want: http.StatusOK},
		{name: "POST typed in by the user", method: http.MethodPost, header: map[string]string{"Sec-Fetch-Site": "none"}, want: http.StatusOK},
		{name: "cross-site POST", method: http.MethodPost, header: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://evil.example"}, want: http.StatusForbidden},
		{name: "same-site POST from another port", method: http.MethodPost, header: map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://localhost:3000"}, want: http.StatusForbidden},
		{name: "old browser, foreign Origin", method: http.MethodPost, header: map[string]string{"Origin": "http://evil.example"}, want: http.StatusForbidden},
		{name: "old browser, null Origin", method: http.MethodPost, header: map[string]string{"Origin": "null"}, want: http.StatusForbidden},
		{name: "old browser, own Origin", method: http.MethodPost, header: map[string]string{"Origin": "http://" + host}, want: http.StatusOK},
		{name: "not a browser", method: http.MethodPost, want: http.StatusOK},
		{name: "cross-site DELETE", method: http.MethodDelete, header: map[string]string{"Sec-Fetch-Site": "cross-site"}, want: http.StatusForbidden},
		{name: "cross-site GET is a plain read", method: http.MethodGet, header: map[string]string{"Sec-Fetch-Site": "cross-site"}, want: http.StatusOK},
		{name: "same-origin WebSocket", method: http.MethodGet, websocket: true, header: map[string]string{"Origin": "http://" + host}, want: http.StatusOK},
		{name: "cross-site WebSocket", method: http.MethodGet, websocket: true, header: map[string]string{"Origin": "http://evil.example"}, want: http.StatusForbidden},
		{name: "cross-site WebSocket by fetch metadata", method: http.MethodGet, websocket: true, header: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "http://" + host}, want: http.StatusForbidden},
		{name: "WebSocket from another port", method: http.MethodGet, websocket: true, header: map[string]string{"Origin": "http://localhost:3000"}, want: http.StatusForbidden},
	}
	h := guard(okHandler, Site{Port: "8080"})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/", nil)
			req.Host = host
			if tt.websocket {
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
			}
			for k, v := range tt.header {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("status %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestGuardSecurityHeaders(t *testing.T) {
	h := guard(okHandler, Site{Port: "8080"})
	for name, host := range map[string]string{"allowed": "localhost:8080", "refused": "evil.example:8080"} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = host
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			want := map[string]string{
				"Content-Security-Policy": contentSecurityPolicy,
				"X-Content-Type-Options":  "nosniff",
				"Referrer-Policy":         "no-referrer",
			}
			for k, v := range want {
				if got := rec.Header().Get(k); got != v {
					t.Errorf("%s = %q, want %q", k, got, v)
				}
			}
		})
	}
}
