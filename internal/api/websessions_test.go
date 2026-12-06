package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// Sign out everywhere ends every browser session, the asking one included; the list marks the
// asking session as current.
func TestSignOutEverywhere(t *testing.T) {
	_, s := newTestServer(t)
	auth, err := webauth.New(make([]byte, 32), func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.UseSessions(t.Context(), s.Store); err != nil {
		t.Fatal(err)
	}
	s.Auth = auth
	mux := http.NewServeMux()
	s.Register(mux)
	h := Guard(auth.Middleware(mux))
	login := func() string {
		rec := do(h, "POST", "http://127.0.0.1:7878/api/auth/exchange", `{"token":"`+auth.IssueLogin()+`"}`)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("exchange = %d %s", rec.Code, rec.Body)
		}
		return rec.Result().Cookies()[0].String()
	}
	mine, other := login(), login()
	call := func(method, path, cookie string) *httptest.ResponseRecorder {
		return do(h, method, "http://127.0.0.1:7878"+path, "", "Cookie", cookie, "Origin", "http://127.0.0.1:7878")
	}

	rec := call("GET", "/api/system/sessions", mine)
	var list struct {
		Sessions []webauth.WebSession `json:"sessions"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Sessions) != 2 || list.Sessions[0].Current == list.Sessions[1].Current {
		t.Fatalf("sessions = %d %s", rec.Code, rec.Body)
	}

	rec = call("POST", "/api/system/sessions/sign-out-everywhere", mine)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ended":2`) {
		t.Fatalf("sign out everywhere = %d %s", rec.Code, rec.Body)
	}
	for _, c := range []string{mine, other} {
		if rec := call("GET", "/api/environments", c); rec.Code != http.StatusUnauthorized {
			t.Fatalf("a session after Sign out everywhere = %d", rec.Code)
		}
	}
	if rows, err := s.Store.WebSessions(t.Context(), time.Now()); err != nil || len(rows) != 0 {
		t.Fatalf("rows left = %v, %v", rows, err)
	}
}
