package webauth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Sessions (docs/design/remote-access.md, finding 2): what a login link gives the host's
// browser, the desktop app, the terminal UI and the studio command is a row in a table, with
// its ID and a secret in the cookie. Logging out deletes the row, and Sign out everywhere every
// row, so a copied cookie stops working then, not when it expires. Every request is checked
// against the copy in memory; the store keeps them across restarts. A cookie signed by a
// Studio from before the table is refused: its holder signs in again with a new login link.

const (
	// maxSessions bounds the sessions kept: past it the oldest goes. Each run of the studio
	// command makes one, and ends it as it exits.
	maxSessions     = 512
	maxSessionValue = 256
	maxUserAgent    = 200
	// touchEvery is how often a session's last use is written: Settings shows it to the
	// minute it needs, without a write per request.
	touchEvery = 10 * time.Minute
)

// SessionStore keeps the sessions across restarts: Studio's database.
type SessionStore interface {
	WebSessions(ctx context.Context, now time.Time) ([]store.WebSession, error)
	AddWebSession(ctx context.Context, w store.WebSession) error
	DeleteWebSessions(ctx context.Context, ids ...string) error
	DeleteExpiredWebSessions(ctx context.Context, now time.Time) error
	TouchWebSession(ctx context.Context, id string, at time.Time) error
}

type session struct {
	store.WebSession
	// live are the requests under way with it, event streams and terminals among them: ending
	// the session ends them.
	live map[*context.CancelFunc]struct{}
}

// WebSession is a session as Settings lists it.
type WebSession struct {
	ID        string    `json:"id"`
	UserAgent string    `json:"userAgent" doc:"The browser or program that signed in, as it named itself"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	// LastUsedAt is kept to 10 minutes; a session from before it was kept has its CreatedAt.
	LastUsedAt time.Time `json:"lastUsedAt" doc:"When a request last came with it, to 10 minutes"`
	Current    bool      `json:"current" doc:"The session of the request that asked"`
}

type sessionKey struct{}

// SessionFrom returns the ID of the session a request on loopback came with.
func SessionFrom(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(sessionKey{}).(string)
	return id, ok
}

// SessionLive reports whether the session id is still on: not logged out, ended or expired.
// What a grant given to one of its requests lasts as long as, such as an artifact's address.
func (a *Auth) SessionLive(id string) bool {
	a.smu.Lock()
	defer a.smu.Unlock()
	s, ok := a.sessions[id]
	return ok && a.now().Before(s.ExpiresAt)
}

// UseSessions keeps the sessions in st from now on, and loads the ones it has. Without a
// store, as in tests, they live in memory only and end with the process.
func (a *Auth) UseSessions(ctx context.Context, st SessionStore) error {
	now := a.now()
	if err := st.DeleteExpiredWebSessions(ctx, now); err != nil {
		return err
	}
	rows, err := st.WebSessions(ctx, now)
	if err != nil {
		return err
	}
	a.smu.Lock()
	defer a.smu.Unlock()
	a.sessionStore = st
	a.sessions = map[string]*session{}
	for _, w := range rows {
		a.sessions[w.ID] = &session{WebSession: w, live: map[*context.CancelFunc]struct{}{}}
	}
	return nil
}

// newSession starts a session for host and returns its cookie's value and when it expires.
// replace, when set, is a session the new one takes the place of: a login link opened in a
// browser that had one for host already, which then ends.
func (a *Auth) newSession(ctx context.Context, host, userAgent, replace string) (string, time.Time, error) {
	id, err := randomString(12)
	if err != nil {
		return "", time.Time{}, err
	}
	secret, err := randomString(32)
	if err != nil {
		return "", time.Time{}, err
	}
	if r := []rune(userAgent); len(r) > maxUserAgent {
		userAgent = string(r[:maxUserAgent])
	}
	sum := sha256.Sum256([]byte(secret))
	now := a.now()
	w := store.WebSession{ID: id, SecretHash: sum[:], Host: host, UserAgent: userAgent, CreatedAt: now, ExpiresAt: now.Add(sessionLifetime),
		LastUsedAt: now}
	a.smu.Lock()
	defer a.smu.Unlock()
	if a.sessions == nil {
		a.sessions = map[string]*session{}
	}
	// Expired sessions go, and past maxSessions the oldest; the one replaced goes once the new
	// one is kept, below.
	var drop []string
	var rest []*session
	for _, s := range a.sessions {
		switch {
		case s.ID == replace:
		case now.Before(s.ExpiresAt):
			rest = append(rest, s)
		default:
			drop = append(drop, s.ID)
		}
	}
	if over := len(rest) + 1 - maxSessions; over > 0 {
		slices.SortFunc(rest, func(x, y *session) int { return cmp.Or(x.CreatedAt.Compare(y.CreatedAt), strings.Compare(x.ID, y.ID)) })
		for _, s := range rest[:over] {
			drop = append(drop, s.ID)
		}
	}
	if len(drop) > 0 {
		if err := a.endLocked(ctx, drop...); err != nil {
			return "", time.Time{}, err
		}
	}
	if a.sessionStore != nil {
		if err := a.sessionStore.AddWebSession(ctx, w); err != nil {
			return "", time.Time{}, err
		}
	}
	a.sessions[id] = &session{WebSession: w, live: map[*context.CancelFunc]struct{}{}}
	if _, ok := a.sessions[replace]; ok && replace != "" && replace != id {
		// Only now: a store that failed above leaves the browser its old session. One that
		// fails here leaves the old session listed, to be signed out by hand.
		_ = a.endLocked(ctx, replace)
	}
	return id + "." + secret, w.ExpiresAt, nil
}

// sessionLocked returns the session r's cookie names, if its secret matches and it is good for
// host now. A cookie of an older Studio, signed and kept nowhere, names no session.
func (a *Auth) sessionLocked(r *http.Request, host string) *session {
	value, ok := singleCookie(r, SessionCookie)
	if !ok || len(value) > maxSessionValue {
		return nil
	}
	id, secret, ok := strings.Cut(value, ".")
	if !ok || id == "" || secret == "" {
		return nil
	}
	s, ok := a.sessions[id]
	if !ok {
		return nil
	}
	sum := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(sum[:], s.SecretHash) != 1 || s.Host != host || !a.now().Before(s.ExpiresAt) {
		return nil
	}
	return s
}

// sessionOf returns the ID of the session r carries for host, if it has a good one.
func (a *Auth) sessionOf(r *http.Request, host string) string {
	a.smu.Lock()
	defer a.smu.Unlock()
	if s := a.sessionLocked(r, host); s != nil {
		return s.ID
	}
	return ""
}

// validSession reports whether r carries a session good for host.
func (a *Auth) validSession(r *http.Request, host string) bool {
	a.smu.Lock()
	defer a.smu.Unlock()
	return a.sessionLocked(r, host) != nil
}

// Why a request's login ended, for the web UI's login page (auth-gate.tsx): /api/auth/status
// and the 401s say it as ended.
const (
	// EndedUpdate: a session cookie signed by a Studio from before the sessions table, which
	// the update to it signed out once.
	EndedUpdate = "update"
	// EndedExpired: the cookie's session ran out after its 30 days.
	EndedExpired = "expired"
	// EndedSignedOut: the cookie names no session Studio has: it logged out, Sign out
	// everywhere ended it, or it ran out and is gone.
	EndedSignedOut = "signed-out"
)

// endedReason says why r, which has no session good for host, has none: one of the Ended
// values, or empty without a session cookie, as from a browser that never logged in. A
// browser drops the cookie once it expires, so that one looks new to Studio.
func (a *Auth) endedReason(r *http.Request, host string) string {
	value, ok := singleCookie(r, SessionCookie)
	if !ok || value == "" {
		return ""
	}
	if a.validCookie(r, SessionCookie, "session", host) {
		return EndedUpdate
	}
	id, secret, _ := strings.Cut(value, ".")
	a.smu.Lock()
	s := a.sessions[id]
	a.smu.Unlock()
	if s != nil && secret != "" && len(value) <= maxSessionValue {
		sum := sha256.Sum256([]byte(secret))
		if subtle.ConstantTimeCompare(sum[:], s.SecretHash) == 1 && !a.now().Before(s.ExpiresAt) {
			return EndedExpired
		}
	}
	return EndedSignedOut
}

// track finds r's session for host and registers r as under way with it, so that ending the
// session ends r. It returns the request to serve, with the session in its context, and the
// function that ends the tracking; ok is false without a session. It notes the session's
// use, written at most every touchEvery.
func (a *Auth) track(r *http.Request, host string) (*http.Request, func(), bool) {
	a.smu.Lock()
	s := a.sessionLocked(r, host)
	if s == nil {
		a.smu.Unlock()
		return r, nil, false
	}
	r, done := a.trackLocked(r, s)
	return r, done, true
}

// trackLocked is track once the session is found; it unlocks smu.
func (a *Auth) trackLocked(r *http.Request, s *session) (*http.Request, func()) {
	ctx, cancel := context.WithCancel(context.WithValue(r.Context(), sessionKey{}, s.ID))
	key := &cancel
	s.live[key] = struct{}{}
	now, st := a.now(), a.sessionStore
	touch := now.Sub(s.LastUsedAt) >= touchEvery
	if touch {
		s.LastUsedAt = now
	}
	id := s.ID
	a.smu.Unlock()
	if touch && st != nil {
		// Only Settings' list reads it: a failed write costs a stale line, not the request.
		_ = st.TouchWebSession(context.WithoutCancel(r.Context()), id, now)
	}
	return r.WithContext(ctx), func() {
		a.smu.Lock()
		delete(s.live, key)
		a.smu.Unlock()
		cancel()
	}
}

// logout ends r's session for host, if it has one.
func (a *Auth) logout(r *http.Request, host string) (bool, error) {
	a.smu.Lock()
	defer a.smu.Unlock()
	s := a.sessionLocked(r, host)
	if s == nil {
		return false, nil
	}
	return true, a.endLocked(r.Context(), s.ID)
}

// SignOutEverywhere ends every session: the host's browsers, the desktop app, the terminal UI
// and running studio commands, the one asking included. Each needs a new login link then.
// Requests under way with them, event streams and terminals among them, end now. It returns
// how many sessions there were.
func (a *Auth) SignOutEverywhere(ctx context.Context) (int, error) {
	a.smu.Lock()
	defer a.smu.Unlock()
	n := 0
	now := a.now()
	for _, s := range a.sessions {
		if now.Before(s.ExpiresAt) {
			n++
		}
	}
	return n, a.endLocked(ctx)
}

// EndSession ends one session, as its own logout would: the host's Settings signs out one
// browser or command this way. It reports whether there was such a session.
func (a *Auth) EndSession(ctx context.Context, id string) (bool, error) {
	a.smu.Lock()
	defer a.smu.Unlock()
	if _, ok := a.sessions[id]; !ok || id == "" {
		return false, nil
	}
	return true, a.endLocked(ctx, id)
}

// Sessions lists the sessions that haven't expired: current first, the session of the request
// that asks, which SessionFrom gives, then the others by their last use, latest first.
func (a *Auth) Sessions(current string) []WebSession {
	a.smu.Lock()
	defer a.smu.Unlock()
	now := a.now()
	out := []WebSession{}
	for _, s := range a.sessions {
		if now.Before(s.ExpiresAt) {
			used := s.LastUsedAt
			if used.Before(s.CreatedAt) {
				used = s.CreatedAt
			}
			out = append(out, WebSession{ID: s.ID, UserAgent: s.UserAgent, CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt, LastUsedAt: used,
				Current: s.ID == current})
		}
	}
	slices.SortFunc(out, func(x, y WebSession) int {
		if x.Current != y.Current {
			if x.Current {
				return -1
			}
			return 1
		}
		return cmp.Or(y.LastUsedAt.Compare(x.LastUsedAt), y.CreatedAt.Compare(x.CreatedAt), strings.Compare(x.ID, y.ID))
	})
	return out
}

// endLocked ends the sessions with ids, or every session without any: their rows go first, so
// that a store that fails leaves them as they were, then the requests they have under way end.
func (a *Auth) endLocked(ctx context.Context, ids ...string) error {
	if a.sessionStore != nil {
		if err := a.sessionStore.DeleteWebSessions(context.WithoutCancel(ctx), ids...); err != nil {
			return err
		}
	}
	end := func(s *session) {
		delete(a.sessions, s.ID)
		for cancel := range s.live {
			(*cancel)()
		}
	}
	if len(ids) == 0 {
		for _, s := range a.sessions {
			end(s)
		}
		return nil
	}
	for _, id := range ids {
		if s, ok := a.sessions[id]; ok {
			end(s)
		}
	}
	return nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
