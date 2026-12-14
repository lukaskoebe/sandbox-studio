package webauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// memSessions is a SessionStore in memory; fail makes its writes fail.
type memSessions struct {
	mu      sync.Mutex
	rows    []store.WebSession
	fail    bool
	touches int
}

func (m *memSessions) WebSessions(_ context.Context, now time.Time) ([]store.WebSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.WebSession
	for _, w := range m.rows {
		if w.ExpiresAt.After(now) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (m *memSessions) AddWebSession(_ context.Context, w store.WebSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("disk full")
	}
	m.rows = append(m.rows, w)
	return nil
}

func (m *memSessions) DeleteWebSessions(_ context.Context, ids ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("disk full")
	}
	m.rows = slices.DeleteFunc(m.rows, func(w store.WebSession) bool { return len(ids) == 0 || slices.Contains(ids, w.ID) })
	return nil
}

func (m *memSessions) DeleteExpiredWebSessions(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = slices.DeleteFunc(m.rows, func(w store.WebSession) bool { return !w.ExpiresAt.After(now) })
	return nil
}

func (m *memSessions) TouchWebSession(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.touches++
	for i := range m.rows {
		if m.rows[i].ID == id {
			m.rows[i].LastUsedAt = at
		}
	}
	return nil
}

func (m *memSessions) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

func statusOf(t *testing.T, a *Auth, cookie *http.Cookie) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://localhost:7878/api/health", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	a.Middleware(downstream()).ServeHTTP(rec, req)
	return rec.Code
}

func login(t *testing.T, a *Auth) *http.Cookie {
	t.Helper()
	rec := exchange(t, a, "localhost:7878", a.IssueLogin())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("exchange = %d", rec.Code)
	}
	return rec.Result().Cookies()[0]
}

// Logging out deletes the session's row: a copy of the cookie, kept elsewhere, stops working
// too, and the store forgets it.
func TestLogoutEndsCopiesOfTheCookie(t *testing.T) {
	a := testAuth(t)
	st := &memSessions{}
	if err := a.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	cookie := login(t, a)
	other := login(t, a)
	if st.count() != 2 {
		t.Fatalf("store has %d sessions, want 2", st.count())
	}
	copied := &http.Cookie{Name: SessionCookie, Value: cookie.Value}
	req := httptest.NewRequest(http.MethodPost, "http://localhost:7878/api/auth/logout", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	a.Middleware(downstream()).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d", rec.Code)
	}
	if got := statusOf(t, a, copied); got != http.StatusUnauthorized {
		t.Fatalf("a copy of the logged-out cookie = %d, want 401", got)
	}
	if got := statusOf(t, a, other); got != http.StatusNoContent {
		t.Fatalf("another session after a logout = %d, want 204", got)
	}
	if st.count() != 1 {
		t.Fatalf("store has %d sessions after a logout, want 1", st.count())
	}
	// A restart doesn't bring it back.
	restart := testAuth(t)
	if err := restart.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, restart, copied); got != http.StatusUnauthorized {
		t.Fatalf("the logged-out cookie after a restart = %d", got)
	}
	if got := statusOf(t, restart, other); got != http.StatusNoContent {
		t.Fatalf("a live session after a restart = %d", got)
	}
}

// Sign out everywhere ends every session, the asking one too, and the requests under way with
// them, such as event streams.
func TestSignOutEverywhereEndsEverySessionAndItsStreams(t *testing.T) {
	a := testAuth(t)
	st := &memSessions{}
	if err := a.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	first, second := login(t, a), login(t, a)
	streaming := make(chan struct{})
	ended := make(chan error, 1)
	stream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := SessionFrom(r.Context()); !ok || id == "" {
			ended <- errors.New("no session in the request's context")
			return
		}
		close(streaming)
		<-r.Context().Done()
		ended <- nil
	})
	go func() {
		req := httptest.NewRequest(http.MethodGet, "http://localhost:7878/api/events", nil)
		req.AddCookie(first)
		a.Middleware(stream).ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-streaming
	if got := a.Sessions(""); len(got) != 2 {
		t.Fatalf("Sessions = %d, want 2", len(got))
	}
	n, err := a.SignOutEverywhere(t.Context())
	if err != nil || n != 2 {
		t.Fatalf("SignOutEverywhere = %d, %v", n, err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event stream went on after Sign out everywhere")
	}
	for _, c := range []*http.Cookie{first, second} {
		if got := statusOf(t, a, c); got != http.StatusUnauthorized {
			t.Fatalf("a session after Sign out everywhere = %d", got)
		}
	}
	if st.count() != 0 || len(a.Sessions("")) != 0 {
		t.Fatalf("sessions left: store %d, memory %d", st.count(), len(a.Sessions("")))
	}
	// A new login link works as before.
	if got := statusOf(t, a, login(t, a)); got != http.StatusNoContent {
		t.Fatalf("a new session = %d", got)
	}
}

// A store that fails leaves the sessions as they were: no session it doesn't have, and none
// ended in memory that it would bring back after a restart.
func TestSessionsFollowTheStore(t *testing.T) {
	a := testAuth(t)
	st := &memSessions{}
	if err := a.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	cookie := login(t, a)
	st.fail = true
	if rec := exchange(t, a, "localhost:7878", a.IssueLogin()); rec.Code != http.StatusInternalServerError {
		t.Fatalf("exchange with a failing store = %d", rec.Code)
	}
	if _, err := a.SignOutEverywhere(t.Context()); err == nil {
		t.Fatal("SignOutEverywhere with a failing store succeeded")
	}
	if got := statusOf(t, a, cookie); got != http.StatusNoContent {
		t.Fatalf("the session after a failed sign-out = %d", got)
	}
}

// A cookie signed by a Studio from before the sessions table, valid then for 30 days, is
// refused: its holder signs in again with a new login link.
func TestSignedCookiesOfOlderStudiosAreRefused(t *testing.T) {
	a := testAuth(t)
	host := "localhost:7878"
	payload := cookiePayload("session", host, a.now().Add(sessionLifetime).Unix())
	old := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(mac(testKey, "cookie/session/v1", payload))
	if got := statusOf(t, a, &http.Cookie{Name: SessionCookie, Value: old}); got != http.StatusUnauthorized {
		t.Fatalf("an older Studio's session cookie = %d, want 401", got)
	}
}

// A session is bound to its host, needs its own secret, and expires after its lifetime.
func TestSessionChecks(t *testing.T) {
	a := testAuth(t)
	cookie := login(t, a)
	id, _, _ := strings.Cut(cookie.Value, ".")
	for name, value := range map[string]string{
		"wrong secret": id + ".AAAA",
		"no secret":    id,
		"too long":     id + "." + strings.Repeat("a", maxSessionValue),
	} {
		if got := statusOf(t, a, &http.Cookie{Name: SessionCookie, Value: value}); got != http.StatusUnauthorized {
			t.Errorf("%s = %d", name, got)
		}
	}
	later := a.now().Add(sessionLifetime)
	a.now = func() time.Time { return later }
	if got := statusOf(t, a, cookie); got != http.StatusUnauthorized {
		t.Fatalf("an expired session = %d", got)
	}
}

// Past maxSessions the oldest session goes.
func TestOldestSessionGoesPastTheLimit(t *testing.T) {
	a := testAuth(t)
	st := &memSessions{}
	if err := a.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	base := a.now()
	tick := 0
	a.now = func() time.Time { return base.Add(time.Duration(tick) * time.Second) }
	first := login(t, a)
	for range maxSessions {
		tick++
		login(t, a)
	}
	if got := statusOf(t, a, first); got != http.StatusUnauthorized {
		t.Fatalf("the oldest session past the limit = %d", got)
	}
	if st.count() != maxSessions || len(a.Sessions("")) != maxSessions {
		t.Fatalf("sessions kept: store %d, memory %d, want %d", st.count(), len(a.Sessions("")), maxSessions)
	}
}

// The login page tells a browser that never logged in from one whose login ended, and why:
// /api/auth/status and the API's 401s say it as ended.
func TestEndedSaysWhyALoginEnded(t *testing.T) {
	a := testAuth(t)
	host := "localhost:7878"
	ask := func(path string, cookie *http.Cookie) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		a.Middleware(downstream()).ServeHTTP(rec, req)
		var body struct {
			Authenticated bool   `json:"authenticated"`
			Ended         string `json:"ended"`
		}
		if rec.Code != http.StatusNoContent {
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s: %q (%v)", path, rec.Body.String(), err)
			}
		}
		return rec.Code, body.Ended
	}

	payload := cookiePayload("session", host, a.now().Add(sessionLifetime).Unix())
	old := &http.Cookie{Name: SessionCookie, Value: base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(mac(testKey, "cookie/session/v1", payload))}
	loggedOut := login(t, a)
	if _, err := a.SignOutEverywhere(t.Context()); err != nil {
		t.Fatal(err)
	}
	expiring := login(t, a)
	live := login(t, a)
	for name, c := range map[string]struct {
		cookie *http.Cookie
		want   string
	}{
		"no cookie":                       {nil, ""},
		"an empty cookie":                 {&http.Cookie{Name: SessionCookie, Value: ""}, ""},
		"an older Studio's signed cookie": {old, EndedUpdate},
		"a signed-out session":            {loggedOut, EndedSignedOut},
		"a cookie that names no session":  {&http.Cookie{Name: SessionCookie, Value: "nothing.here"}, EndedSignedOut},
	} {
		for _, path := range []string{"/api/auth/status", "/api/health"} {
			if _, got := ask(path, c.cookie); got != c.want {
				t.Errorf("%s on %s: ended = %q, want %q", name, path, got, c.want)
			}
		}
	}
	if code, got := ask("/api/health", live); code != http.StatusNoContent || got != "" {
		t.Fatalf("a live session = %d, ended %q", code, got)
	}

	later := a.now().Add(sessionLifetime)
	a.now = func() time.Time { return later }
	if _, got := ask("/api/auth/status", expiring); got != EndedExpired {
		t.Errorf("an expired session: ended = %q, want %q", got, EndedExpired)
	}
	// Its ID with another secret is no proof that it was this browser's.
	id, _, _ := strings.Cut(expiring.Value, ".")
	if _, got := ask("/api/auth/status", &http.Cookie{Name: SessionCookie, Value: id + ".AAAA"}); got != EndedSignedOut {
		t.Errorf("an expired session's ID with a wrong secret: ended = %q", got)
	}
}

// A login link opened in a browser that has a session for the host already ends that one: the
// new session takes its place instead of adding to the list.
func TestALoginLinkReplacesTheBrowsersSession(t *testing.T) {
	a := testAuth(t)
	st := &memSessions{}
	if err := a.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	old, other := login(t, a), login(t, a)
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	headers.Set("Cookie", old.String())
	rec := request(a, http.MethodPost, "http://localhost:7878/api/auth/exchange", "localhost:7878", headers, `{"token":"`+a.IssueLogin()+`"}`, downstream())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("exchange = %d", rec.Code)
	}
	renewed := rec.Result().Cookies()[0]
	if got := statusOf(t, a, old); got != http.StatusUnauthorized {
		t.Fatalf("the replaced session = %d, want 401", got)
	}
	for _, c := range []*http.Cookie{renewed, other} {
		if got := statusOf(t, a, c); got != http.StatusNoContent {
			t.Fatalf("a session after the replace = %d", got)
		}
	}
	if st.count() != 2 || len(a.Sessions("")) != 2 {
		t.Fatalf("sessions: store %d, memory %d, want 2", st.count(), len(a.Sessions("")))
	}
	// A store that can't keep the new session leaves the browser its old one.
	st.fail = true
	headers.Set("Cookie", renewed.String())
	rec = request(a, http.MethodPost, "http://localhost:7878/api/auth/exchange", "localhost:7878", headers, `{"token":"`+a.IssueLogin()+`"}`, downstream())
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("exchange with a failing store = %d", rec.Code)
	}
	if got := statusOf(t, a, renewed); got != http.StatusNoContent {
		t.Fatalf("the session after a failed replace = %d, want 204", got)
	}
}

// A session's last use is written at most every 10 minutes; the list puts the asking one first,
// then the others by their last use. EndSession ends one, and only it.
func TestSessionsLastUseAndEndOne(t *testing.T) {
	a := testAuth(t)
	now := a.now()
	a.now = func() time.Time { return now }
	st := &memSessions{}
	if err := a.UseSessions(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	first := login(t, a)
	now = now.Add(time.Minute)
	second := login(t, a)
	idOf := func(c *http.Cookie) string { id, _, _ := strings.Cut(c.Value, "."); return id }
	now = now.Add(time.Minute)
	for range 3 {
		statusOf(t, a, first)
	}
	if st.touches != 0 {
		t.Fatalf("touched %d times within 10 minutes of the login", st.touches)
	}
	now = now.Add(15 * time.Minute)
	statusOf(t, a, first)
	statusOf(t, a, first)
	if st.touches != 1 {
		t.Fatalf("touched %d times, want 1", st.touches)
	}
	list := a.Sessions(idOf(second))
	if len(list) != 2 || list[0].ID != idOf(second) || !list[0].Current || list[1].ID != idOf(first) || !list[1].LastUsedAt.Equal(now) {
		t.Fatalf("Sessions = %+v", list)
	}
	if list := a.Sessions(""); list[0].ID != idOf(first) {
		t.Fatalf("by last use: %+v", list)
	}
	if ended, err := a.EndSession(t.Context(), idOf(first)); err != nil || !ended {
		t.Fatalf("EndSession = %v, %v", ended, err)
	}
	if ended, _ := a.EndSession(t.Context(), idOf(first)); ended {
		t.Fatal("EndSession ended a session twice")
	}
	if statusOf(t, a, first) != http.StatusUnauthorized || statusOf(t, a, second) != http.StatusNoContent || st.count() != 1 {
		t.Fatal("EndSession ended the wrong sessions")
	}
}
