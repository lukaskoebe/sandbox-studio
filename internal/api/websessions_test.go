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

	// One session signs out another; a session that is gone is a 404.
	third := login()
	rec = call("GET", "/api/system/sessions", mine)
	if json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Sessions) != 3 || !list.Sessions[0].Current {
		t.Fatalf("sessions = %s", rec.Body)
	}
	theirs := list.Sessions[1].ID
	if rec := call("POST", "/api/system/sessions/"+theirs+"/sign-out", mine); rec.Code != http.StatusNoContent {
		t.Fatalf("sign out one = %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/system/sessions/"+theirs+"/sign-out", mine); rec.Code != http.StatusNotFound {
		t.Fatalf("sign out a gone one = %d %s", rec.Code, rec.Body)
	}
	ok := 0
	for _, c := range []string{other, third} {
		if call("GET", "/api/environments", c).Code == http.StatusOK {
			ok++
		}
	}
	if ok != 1 || call("GET", "/api/environments", mine).Code != http.StatusOK {
		t.Fatalf("after signing one out: %d of the others still on", ok)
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
