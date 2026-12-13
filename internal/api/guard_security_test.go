package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGuardRejectsDifferentSchemeAndMalformedOrigins(t *testing.T) {
	h := Guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, origin := range []string{
		"https://localhost:7878", "null", "http://user@localhost:7878",
		"http://localhost:7878/path", "http://localhost:7878?query", "http://localhost:7878#fragment",
	} {
		t.Run(origin, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://localhost:7878/api/auth/exchange", nil)
			r.Header.Set("Origin", origin)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("origin %q accepted: %d", origin, w.Code)
			}
		})
	}
}

// Studio's own pages can't be framed by another site; previews and DevTools, on hosts under
// .localhost, keep their own framing rules, and a handler's own policy wins.
func TestGuardFraming(t *testing.T) {
	h := Guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/own-policy" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, c := range []struct{ url, csp, xfo string }{
		{"http://127.0.0.1:7878/", "frame-ancestors 'self'", "SAMEORIGIN"},
		{"http://localhost:7878/api/environments", "frame-ancestors 'self'", "SAMEORIGIN"},
		{"http://[::1]:7878/settings", "frame-ancestors 'self'", "SAMEORIGIN"},
		{"http://127.0.0.1:7878/own-policy", "default-src 'none'", "SAMEORIGIN"},
		{"http://3000-sb1.localhost:7878/", "", ""},
		{"http://3000-sb1.LocalHost.:7878/", "", ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, c.url, nil))
		if csp, xfo := w.Header().Get("Content-Security-Policy"), w.Header().Get("X-Frame-Options"); csp != c.csp || xfo != c.xfo {
			t.Errorf("%s: Content-Security-Policy %q, X-Frame-Options %q; want %q, %q", c.url, csp, xfo, c.csp, c.xfo)
		}
	}
}
