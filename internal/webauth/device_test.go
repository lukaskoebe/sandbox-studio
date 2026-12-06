package webauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestDeviceCookieRefused: loopback never takes a paired device's cookie, even beside a valid
// session; the remote listener is the one place it counts (internal/remote).
func TestDeviceCookieRefused(t *testing.T) {
	a := testAuth(t)
	rec := exchange(t, a, "localhost:7878", a.IssueLogin())
	session := rec.Result().Cookies()[0]
	for _, path := range []string{"/api/environments", "/api/auth/status", "/"} {
		req := httptest.NewRequest(http.MethodGet, "http://localhost:7878"+path, nil)
		req.AddCookie(&http.Cookie{Name: DeviceCookie, Value: "dev1.secret"})
		req.AddCookie(session)
		got := httptest.NewRecorder()
		a.Middleware(downstream()).ServeHTTP(got, req)
		if got.Code != http.StatusForbidden || got.Header().Get("X-Downstream") != "" {
			t.Errorf("%s with a device cookie: %d, want 403", path, got.Code)
		}
	}
	// Without it, the session works and the status says this is the host.
	req := httptest.NewRequest(http.MethodGet, "http://localhost:7878/api/auth/status", nil)
	req.AddCookie(session)
	got := httptest.NewRecorder()
	a.Middleware(downstream()).ServeHTTP(got, req)
	var status struct {
		Authenticated bool   `json:"authenticated"`
		Remote        bool   `json:"remote"`
		Tier          string `json:"tier"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &status); err != nil || !status.Authenticated || status.Remote || status.Tier != "local" {
		t.Fatalf("status = %s (%v)", got.Body.String(), err)
	}
}
