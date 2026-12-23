package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	testCallback      = "http://127.0.0.1:7878/oauth/mcp/callback"
	oauthTrackerEntry = `{"mcpServers":{"tracker":{"type":"http","url":"https://tracker.test/mcp"}}}`
)

// createOAuth sets the tracker up; its 401 makes it an OAuth server waiting for a sign-in.
func (f *fixture) createOAuth() store.MCPServer {
	f.t.Helper()
	m, err := f.createTracker()
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

func (f *fixture) createTracker() (store.MCPServer, error) {
	p, err := ParseCustom([]byte(oauthTrackerEntry))
	if err != nil {
		f.t.Fatal(err)
	}
	return f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
}

// signIn runs a whole sign-in as the user's browser would: Sign in, the provider's page, and
// the callback.
func (f *fixture) signIn(fa *fakeAuth, m store.MCPServer) store.MCPServer {
	f.t.Helper()
	start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "browser-1", Session: "session-1"})
	if err != nil {
		f.t.Fatal(err)
	}
	back := fa.authorize(f.t, start.URL)
	out, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(f.t, back, "browser-1"))
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func callbackReply(t *testing.T, back, browser string) LoginReply {
	t.Helper()
	u, err := url.Parse(back)
	if err != nil {
		t.Fatal(err)
	}
	return LoginReply{At: u.Scheme + "://" + u.Host + u.EscapedPath(), Query: u.Query(), Browser: browser}
}

func pendingLogin(f *fixture) []LoginPayload {
	f.t.Helper()
	list, err := f.st.ApprovalsByKind(f.ctx, KindLogin, store.StatusPending, 10)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []LoginPayload
	for _, a := range list {
		p, err := ReadLogin(a)
		if err != nil {
			f.t.Fatal(err)
		}
		out = append(out, *p)
	}
	return out
}

// A secret extra header other than Authorization, such as a tenant's key, goes along with the
// sign-in: a server that asks for one is still set up waiting for it. An Authorization extra is
// the server's own sign-in.
func TestOAuthWithSecretExtra(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	p, err := ParseCustom([]byte(oauthTrackerEntry))
	if err != nil {
		t.Fatal(err)
	}
	tenant := store.MCPExtra{Kind: store.MCPExtraHeader, Name: "X-Tenant-Key", Secret: true}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "tenant", AssignAll: true,
		Extras: []store.MCPExtra{tenant}, Values: map[string]string{"header:X-Tenant-Key": "tenant-value-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Auth != "oauth" || m.Status != "needs-login" || m.Secrets["header:X-Tenant-Key"] == "" || !CanSignIn(m) {
		t.Fatalf("set up as %+v", m)
	}

	// Authorization is the server's own sign-in.
	auth := store.MCPExtra{Kind: store.MCPExtraHeader, Name: "Authorization", Secret: true}
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "own", AssignAll: true,
		Extras: []store.MCPExtra{auth}, Values: map[string]string{"header:Authorization": "Bearer own"}}); err == nil {
		t.Fatal("a server refusing its own Authorization was set up")
	}
}

// TestOAuthSignIn: a server that answers 401 with OAuth metadata is set up waiting for a sign-in;
// the sign-in registers Studio, exchanges the code with PKCE, pins the tools, and the agent's
// calls carry Studio's token, never the agent's credentials. No token reaches the log or the API.
func TestOAuthSignIn(t *testing.T) {
	fa := newFakeAuth(t)
	f, logs := newOAuthFixture(t, fa)
	m := f.createOAuth()
	if m.Auth != "oauth" || m.Status != "needs-login" {
		t.Fatalf("set up as %s, %s", m.Auth, m.Status)
	}
	if tools, _ := f.st.MCPTools(f.ctx, m.ID); len(tools) != 0 {
		t.Fatalf("tools before a sign-in: %v", tools)
	}
	// Before the sign-in, the agent gets Studio's error, not a 401.
	cs := f.connect("tracker", "")
	if _, err := cs.CallTool(f.ctx, &sdk.CallToolParams{Name: "search"}); err == nil {
		t.Fatal("a call before the sign-in went through")
	}

	start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "browser-1", Session: "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	q := mustQuery(t, start.URL)
	if start.Mode != "callback" || q.Get("redirect_uri") != testCallback || q.Get("code_challenge_method") != "S256" ||
		q.Get("resource") != "https://tracker.test/mcp" || q.Get("scope") != "tracker:read offline_access" || q.Get("client_id") != "client-1" {
		t.Fatalf("authorization request %s", start.URL)
	}
	back := fa.authorize(t, start.URL)
	m, err = f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, back, "browser-1"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Status != "ready" || m.Auth != "oauth" {
		t.Fatalf("after the sign-in: %s %q", m.Status, m.StatusNote)
	}
	tools, _ := f.st.MCPTools(f.ctx, m.ID)
	if len(tools) != 2 || tools[0].Policy != store.MCPAllow {
		t.Fatalf("pinned %+v", tools)
	}
	cs = f.connect("tracker", "")
	if got := text(call(t, cs, "search", map[string]any{"text": "x"})); got != "search done" {
		t.Fatalf("call: %q", got)
	}
	for _, b := range fa.bearers {
		if b == "Bearer agent-token" {
			t.Fatal("the agent's credentials reached the server")
		}
	}
	// A second sign-in reuses the registered client.
	f.signIn(fa, m)
	if fa.registered != 1 {
		t.Fatalf("registered %d times", fa.registered)
	}

	v, err := f.svc.Login(f.ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if !v.SignedIn || !v.Refreshable || v.ExpiresAt == nil || !slices.Equal(v.Scopes, []string{"tracker:read", "offline_access"}) || !v.Revocation {
		t.Fatalf("view %+v", v)
	}
	view, _ := json.Marshal(struct {
		M store.MCPServer
		V *LoginState
	}{m, v})
	for _, tok := range fa.tokens() {
		if strings.Contains(string(view), tok) || strings.Contains(logs.String(), tok) {
			t.Fatalf("token %s in the API answer or the log", tok)
		}
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

// TestOAuthState: a state is used once, for ten minutes, by the browser that started it; a
// paste needs the sign-in's ID and Studio session.
func TestOAuthState(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	m := f.createOAuth()
	begin := func() string {
		start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "browser-1", Session: "session-1"})
		if err != nil {
			t.Fatal(err)
		}
		return fa.authorize(t, start.URL)
	}

	back := begin()
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, back, "browser-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, back, "browser-1")); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "used already") {
		t.Fatalf("a reused state: %v", err)
	}

	back = begin()
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, back, "browser-2")); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "another browser") {
		t.Fatalf("another browser: %v", err)
	}
	// It was used up by that try.
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, back, "browser-1")); !errors.Is(err, ErrLogin) {
		t.Fatalf("after a wrong browser: %v", err)
	}

	back = begin()
	f.svc.oauth.now = func() time.Time { return time.Now().Add(loginTTL + time.Minute) }
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, back, "browser-1")); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "minutes old") {
		t.Fatalf("an expired state: %v", err)
	}
	f.svc.oauth.now = nil

	// A paste: the sign-in's ID and session must match.
	start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "browser-1", Session: "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	at, q, err := ParsePasted(fa.authorize(t, start.URL))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, LoginReply{At: at, Query: q, Attempt: start.Attempt, Session: "session-2"}); !errors.Is(err, ErrLogin) {
		t.Fatalf("a paste from another session: %v", err)
	}
	start, _ = f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "browser-1", Session: "session-1"})
	at, q, _ = ParsePasted(fa.authorize(t, start.URL))
	if got, err := f.svc.FinishLogin(f.ctx, f.vault, LoginReply{At: at, Query: q, Attempt: start.Attempt, Session: "session-1"}); err != nil || got.Status != "ready" {
		t.Fatalf("a paste: %v, %s", err, got.Status)
	}

	// A paired phone's sign-in: paste mode with the loopback callback, bound to the device.
	start, err = f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "browser-3", Session: "device:abc", Paste: true})
	if err != nil || start.Mode != "paste" || start.RedirectURI != testCallback {
		t.Fatalf("a device's sign-in: %+v, %v", start, err)
	}
	at, q, _ = ParsePasted(fa.authorize(t, start.URL))
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, LoginReply{At: at, Query: q, Attempt: start.Attempt, Session: "device:xyz"}); !errors.Is(err, ErrLogin) {
		t.Fatalf("a paste from another device: %v", err)
	}
}

// TestOAuthRedirect: the reply must come back to the redirect URI exactly.
func TestOAuthRedirect(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	m := f.createOAuth()
	for _, at := range []string{"http://127.0.0.1:7879/oauth/mcp/callback", "http://127.0.0.1:7878/oauth/mcp/callback/", "http://localhost:7878/oauth/mcp/callback",
		"https://127.0.0.1:7878/oauth/mcp/callback", "http://127.0.0.1:7878/oauth/mcp/Callback"} {
		start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "b", Session: "s"})
		if err != nil {
			t.Fatal(err)
		}
		r := callbackReply(t, fa.authorize(t, start.URL), "b")
		r.At = at
		if _, err := f.svc.FinishLogin(f.ctx, f.vault, r); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "not to") {
			t.Fatalf("%s: %v", at, err)
		}
	}
	// Studio's callback is the only redirect URI it starts a sign-in with, on loopback.
	for _, bad := range []string{"http://example.com/oauth/mcp/callback", "http://127.0.0.1:7878/elsewhere", "https://127.0.0.1/oauth/mcp/callback", ""} {
		if _, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: bad, Browser: "b"}); !errors.Is(err, ErrLogin) {
			t.Fatalf("redirect %q: %v", bad, err)
		}
	}
	if got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID); got.Status != "needs-login" {
		t.Fatalf("status %s", got.Status)
	}
}

// TestOAuthIssuer: metadata that names another issuer is refused, and so is a reply from
// another issuer, or one without iss from a server that says it sends it (RFC 9207).
func TestOAuthIssuer(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	fa.set(func(fa *fakeAuth) { fa.issuer = "https://evil.test" })
	if _, err := f.createTracker(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `names issuer "https://evil.test"`) {
		t.Fatalf("a wrong issuer at setup: %v", err)
	}
	fa.set(func(fa *fakeAuth) { fa.issuer = "https://auth.test" })
	m := f.createOAuth()
	fa.set(func(fa *fakeAuth) { fa.issuer = "https://evil.test" })
	if _, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "b"}); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "names issuer") {
		t.Fatalf("a wrong issuer at sign-in: %v", err)
	}
	fa.set(func(fa *fakeAuth) { fa.issuer = "https://auth.test" })

	for _, iss := range []string{"https://evil.test", ""} {
		start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "b"})
		if err != nil {
			t.Fatal(err)
		}
		r := callbackReply(t, fa.authorize(t, start.URL), "b")
		r.Query.Set("iss", iss)
		if iss == "" {
			r.Query.Del("iss")
		}
		if _, err := f.svc.FinishLogin(f.ctx, f.vault, r); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "authorization server") && !strings.Contains(err.Error(), "comes from") {
			t.Fatalf("iss %q: %v", iss, err)
		}
	}
	// A server that doesn't send iss is taken at its word.
	fa.set(func(fa *fakeAuth) { fa.issParam = false })
	if got := f.signIn(fa, m); got.Status != "ready" {
		t.Fatalf("without iss: %s", got.Status)
	}
}

// TestOAuthPrivate: Studio fetches no metadata from, and sends no one to, a private address
// or anything but https.
func TestOAuthPrivate(t *testing.T) {
	for _, c := range []struct{ prm, as string }{
		{"https://127.0.0.1/.well-known/oauth-protected-resource", ""},
		{"https://10.1.2.3/.well-known/oauth-protected-resource", ""},
		{"https://[::1]/.well-known/oauth-protected-resource", ""},
		{"https://localhost/.well-known/oauth-protected-resource", ""},
		{"http://tracker.test/.well-known/oauth-protected-resource/mcp", ""},
		{"", "https://192.168.1.1"},
		{"", "http://auth.test"},
	} {
		fa := newFakeAuth(t)
		f, _ := newOAuthFixture(t, fa)
		fa.set(func(fa *fakeAuth) {
			if c.prm != "" {
				fa.prm = c.prm
			}
			if c.as != "" {
				fa.prmAS = c.as
			}
		})
		_, err := f.createTracker()
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "private address") && !strings.Contains(err.Error(), "isn't https") {
			t.Fatalf("%+v: %v", c, err)
		}
	}
	for _, raw := range []string{"https://100.64.0.1/x", "https://169.254.169.254/latest", "https://0.0.0.0/", "https://u:p@auth.test/", "https://auth.test/#x"} {
		if _, err := checkOAuthURL(raw); err == nil {
			t.Fatalf("%s passed", raw)
		}
	}
}

// TestOAuthPKCE: the code is exchanged with the verifier of its sign-in only.
func TestOAuthPKCE(t *testing.T) {
	fa := newFakeAuth(t)
	f, logs := newOAuthFixture(t, fa)
	m := f.createOAuth()
	start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "b"})
	if err != nil {
		t.Fatal(err)
	}
	back := fa.authorize(t, start.URL)
	r := callbackReply(t, back, "b")
	f.svc.oauth.mu.Lock()
	f.svc.oauth.attempts[r.Query.Get("state")].Verifier = randomToken()
	f.svc.oauth.mu.Unlock()
	_, err = f.svc.FinishLogin(f.ctx, f.vault, r)
	if !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("a wrong verifier: %v", err)
	}
	// The token endpoint's description, which echoes the code, isn't shown.
	if strings.Contains(err.Error(), r.Query.Get("code")) || strings.Contains(logs.String(), r.Query.Get("code")) {
		t.Fatalf("the code leaked: %v", err)
	}
	if v, _ := f.svc.Login(f.ctx, m); v.SignedIn {
		t.Fatal("signed in with a wrong verifier")
	}
}

// TestOAuthRefresh: tokens are refreshed before they run out and on a 401; a refresh the
// authorization server refuses leaves the server at needs-login with an mcp.login card, and
// the agent gets Studio's error. Signing in again closes the card.
func TestOAuthRefresh(t *testing.T) {
	fa := newFakeAuth(t)
	f, logs := newOAuthFixture(t, fa)
	m := f.signIn(fa, f.createOAuth())
	cs := f.connect("tracker", "")
	call(t, cs, "search", nil)

	// Running out within refreshLead: the job refreshes it.
	l, _ := f.st.MCPLogin(f.ctx, m.ID)
	l.ExpiresAt = time.Now().Add(time.Minute)
	if err := f.st.PutMCPLogin(f.ctx, l); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.refreshLogins(f.ctx); err != nil {
		t.Fatal(err)
	}
	if fa.refreshes != 1 {
		t.Fatalf("refreshed %d times", fa.refreshes)
	}
	call(t, cs, "search", nil)

	// The server forgot the token: a 401, a refresh, and the call goes through.
	fa.expire()
	if got := text(call(t, cs, "search", nil)); got != "search done" || fa.refreshes != 2 {
		t.Fatalf("after a 401: %q, %d refreshes", got, fa.refreshes)
	}

	// The grant is revoked: the refresh fails, and the user is asked to sign in again.
	fa.set(func(fa *fakeAuth) { fa.refuse = true })
	fa.expire()
	_, err := cs.CallTool(f.ctx, &sdk.CallToolParams{Name: "search"})
	if err == nil || !strings.Contains(err.Error(), "sign-in to tracker ran out") || strings.Contains(err.Error(), "401") {
		t.Fatalf("the agent got %v", err)
	}
	got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID)
	if got.Status != "needs-login" || !strings.Contains(got.StatusNote, "Sign in again") {
		t.Fatalf("status %s %q", got.Status, got.StatusNote)
	}
	cards := pendingLogin(f)
	if len(cards) != 1 || cards[0].Reason != "expired" || cards[0].MCPID != m.ID {
		t.Fatalf("cards %+v", cards)
	}
	if v, _ := f.svc.Login(f.ctx, got); v.SignedIn {
		t.Fatal("still signed in after the grant was revoked")
	}
	// More calls raise no more cards.
	_, _ = cs.CallTool(f.ctx, &sdk.CallToolParams{Name: "search"})
	if n := len(pendingLogin(f)); n != 1 {
		t.Fatalf("%d cards", n)
	}

	fa.set(func(fa *fakeAuth) { fa.refuse = false })
	if got := f.signIn(fa, got); got.Status != "ready" {
		t.Fatalf("after signing in again: %s", got.Status)
	}
	if n := len(pendingLogin(f)); n != 0 {
		t.Fatalf("%d cards after signing in", n)
	}
	call(t, f.connect("tracker", ""), "search", nil)
	for _, tok := range fa.tokens() {
		if strings.Contains(logs.String(), tok) {
			t.Fatalf("token %s in the log", tok)
		}
	}
}

// TestOAuthRefreshJobFails: the background refresh that the server refuses asks for a sign-in
// too.
func TestOAuthRefreshJobFails(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	m := f.signIn(fa, f.createOAuth())
	l, _ := f.st.MCPLogin(f.ctx, m.ID)
	l.ExpiresAt = time.Now().Add(time.Minute)
	if err := f.st.PutMCPLogin(f.ctx, l); err != nil {
		t.Fatal(err)
	}
	fa.set(func(fa *fakeAuth) { fa.refuse = true })
	if err := f.svc.refreshLogins(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID); got.Status != "needs-login" || len(pendingLogin(f)) != 1 {
		t.Fatalf("status %s, cards %v", got.Status, pendingLogin(f))
	}
	// Not now dismisses the card.
	a, _ := f.st.ApprovalsByKind(f.ctx, KindLogin, store.StatusPending, 1)
	if err := f.svc.decideLogin(f.ctx, a[0], Decision{Action: Allow}); !errors.Is(err, ErrAction) {
		t.Fatalf("allow: %v", err)
	}
	if err := f.svc.decideLogin(f.ctx, a[0], Decision{Action: Dismiss}); err != nil || len(pendingLogin(f)) != 0 {
		t.Fatalf("dismiss: %v", err)
	}
}

// TestOAuthStepUp: a 403 insufficient_scope raises the card with the scope asked for, and the
// next sign-in asks for it.
func TestOAuthStepUp(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	m := f.signIn(fa, f.createOAuth())
	cs := f.connect("tracker", "")
	_, err := cs.CallTool(f.ctx, &sdk.CallToolParams{Name: "admin"})
	if err == nil || !strings.Contains(err.Error(), "Studio") {
		t.Fatalf("the agent got %v", err)
	}
	cards := pendingLogin(f)
	if len(cards) != 1 || cards[0].Reason != "scope" || !slices.Equal(cards[0].Scopes, []string{"admin"}) {
		t.Fatalf("cards %+v", cards)
	}
	got, _ := f.st.MCPServer(f.ctx, m.EnvironmentID, m.ID)
	if v, _ := f.svc.Login(f.ctx, got); !slices.Equal(v.StepUp, []string{"admin"}) {
		t.Fatalf("view %+v", v)
	}
	start, err := f.svc.StartLogin(f.ctx, f.vault, got, LoginRequest{RedirectURI: testCallback, Browser: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if s := mustQuery(t, start.URL).Get("scope"); s != "tracker:read admin offline_access" {
		t.Fatalf("asks for %q", s)
	}
	if _, err := f.svc.FinishLogin(f.ctx, f.vault, callbackReply(t, fa.authorize(t, start.URL), "b")); err != nil {
		t.Fatal(err)
	}
	if got := text(call(t, f.connect("tracker", ""), "admin", nil)); got != "admin done" || len(pendingLogin(f)) != 0 {
		t.Fatalf("after the step-up: %q", got)
	}
}

// A call the server refuses is told so, though another request of its session is answered
// before the call reads the refusal.
func TestRefusalIsTheCallsOwn(t *testing.T) {
	answer := func(code int) *headerTransport {
		return &headerTransport{status: &statusLog{}, base: roundTrip(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{"Www-Authenticate": {`Bearer error="insufficient_scope", scope="admin"`}},
				Body: http.NoBody, Request: req}, nil
		})}
	}
	refuse, accept := answer(http.StatusForbidden), answer(http.StatusAccepted)
	accept.status = refuse.status
	send := func(ctx context.Context, tr *headerTransport) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://mcp.example.com/", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	call, refusal := withRefusal(t.Context())
	other, none := withRefusal(t.Context())
	send(call, refuse)
	send(call, accept) // a notification of the call's own
	send(other, accept)
	var re *refusedError
	if err := refusal.err(); !errors.As(err, &re) || re.code != http.StatusForbidden || parseChallenge(re.header).Scope != "admin" {
		t.Fatalf("the refused call got %v", err)
	}
	if err := none.err(); err != nil {
		t.Fatalf("the other call got %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestOAuthSignOut: Sign out revokes both tokens and deletes them.
func TestOAuthSignOut(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	m := f.signIn(fa, f.createOAuth())
	l, _ := f.st.MCPLogin(f.ctx, m.ID)
	secretID := l.TokenSecretID
	m, err := f.svc.SignOut(f.ctx, f.vault, m)
	if err != nil {
		t.Fatal(err)
	}
	if len(fa.revoked) != 2 || !strings.HasPrefix(fa.revoked[0], "rt-") || !strings.HasPrefix(fa.revoked[1], "at-") {
		t.Fatalf("revoked %v", fa.revoked)
	}
	if _, err := f.st.SecretByID(f.ctx, m.EnvironmentID, secretID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the tokens' secret: %v", err)
	}
	if v, _ := f.svc.Login(f.ctx, m); v.SignedIn || m.Status != "needs-login" || len(pendingLogin(f)) != 0 {
		t.Fatalf("after sign out: %+v %s", v, m.Status)
	}
	// Deleting the server deletes the secrets Studio made for its sign-in.
	m = f.signIn(fa, m)
	l, _ = f.st.MCPLogin(f.ctx, m.ID)
	if err := f.svc.Delete(f.ctx, f.vault, m); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SecretByID(f.ctx, m.EnvironmentID, l.TokenSecretID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

// TestOAuthOwnClient: the user's own client ID and secret are used instead of a registration,
// and a redirect URI of their own makes the sign-in end with a paste. A server without
// registration needs one.
func TestOAuthOwnClient(t *testing.T) {
	fa := newFakeAuth(t)
	f, _ := newOAuthFixture(t, fa)
	fa.set(func(fa *fakeAuth) { fa.noDCR = true })
	m := f.createOAuth()
	if _, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "b"}); !errors.Is(err, ErrLogin) || !strings.Contains(err.Error(), "Your own client") {
		t.Fatalf("without registration: %v", err)
	}
	own := "https://example.com/done"
	secret := "client-secret-value"
	fa.set(func(fa *fakeAuth) { fa.clients["mine"] = fakeClient{redirect: own, secret: secret} })
	if _, err := f.svc.SetLoginClient(f.ctx, f.vault, m, LoginClient{ClientID: "mine", ClientSecret: &secret, RedirectURI: own}); err != nil {
		t.Fatal(err)
	}
	start, err := f.svc.StartLogin(f.ctx, f.vault, m, LoginRequest{RedirectURI: testCallback, Browser: "b", Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if start.Mode != "paste" || mustQuery(t, start.URL).Get("client_id") != "mine" || fa.registered != 0 {
		t.Fatalf("start %+v", start)
	}
	at, q, err := ParsePasted(fa.authorize(t, start.URL))
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.FinishLogin(f.ctx, f.vault, LoginReply{At: at, Query: q, Attempt: start.Attempt, Session: "s"})
	if err != nil || got.Status != "ready" {
		t.Fatalf("paste: %v %s", err, got.Status)
	}
	v, _ := f.svc.Login(f.ctx, got)
	if v.ClientSource != "user" || !v.ClientSecret || v.RedirectURI != own {
		t.Fatalf("view %+v", v)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), secret) {
		t.Fatal("the client secret is in the view")
	}
	for _, bad := range []LoginClient{{ClientID: "a b"}, {ClientID: "x", RedirectURI: "http://example.com/cb"}, {ClientID: "x", Scopes: `a"b`}, {RedirectURI: own}} {
		if _, err := f.svc.SetLoginClient(f.ctx, f.vault, m, bad); !errors.Is(err, ErrLogin) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}
