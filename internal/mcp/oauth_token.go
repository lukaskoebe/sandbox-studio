package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// The tokens of a server's sign-in: the upstream client sends the access token as
// Authorization: Bearer, Studio refreshes it before it runs out and on a 401, and a refresh
// the authorization server refuses, or a revoked grant, leaves the server at needs-login with
// an mcp.login card. A 403 insufficient_scope raises the card with the scopes asked for. The
// agent never sees any of it: it gets an MCP error naming Studio (server.go).

const (
	// tokenSkew refreshes a token this long before it runs out, for a request.
	tokenSkew = 30 * time.Second
	// refreshLead is how long before it runs out the background job refreshes a token.
	refreshLead = 5 * time.Minute
	// refreshLoginsEvery is how often the background job looks.
	refreshLoginsEvery = time.Minute
)

// KindLogin is the card that asks the user to sign in to a server again: its sign-in ran out
// or was revoked, or the server asks for more access than it grants.
const KindLogin = "mcp.login"

// LoginPayload is what an mcp.login card shows.
type LoginPayload struct {
	MCPID  string   `json:"mcpId"`
	Slug   string   `json:"mcp" doc:"The server's slug"`
	Title  string   `json:"title"`
	Reason string   `json:"reason" enum:"expired,scope,requested" doc:"expired: the sign-in ran out or was revoked; scope: the server asks for more access; requested: a local server's program asks for a sign-in (Broker)"`
	Scopes []string `json:"scopes,omitempty" doc:"The scopes the server asks for that the sign-in lacks"`
	State  string   `json:"state,omitempty" enum:"signed-in,dismissed" doc:"Empty while it waits"`
	// Broker is set for a sign-in a local server's own program asked for (broker_login.go).
	Broker *BrokerLogin `json:"broker,omitempty" doc:"A sign-in a local server's own program asked for, in its broker VM"`
}

// ReadLogin decodes an mcp.login approval for the inbox.
func ReadLogin(a store.Approval) (*LoginPayload, error) {
	var p LoginPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// errSignIn is a sign-in Studio can't use: none yet, or one the authorization server no longer
// honours. Requests get a 401 from Studio for it.
type errSignIn struct{ why string }

func (e *errSignIn) Error() string { return "Studio needs a sign-in: " + e.why }
func (e *errSignIn) Unwrap() error { return ErrUnauthorized }

// refusedError is a server's 401 or 403, with what it said about signing in.
type refusedError struct {
	code   int
	header []string // WWW-Authenticate
}

func (e *refusedError) Error() string { return fmt.Sprintf("%v (HTTP %d)", ErrUnauthorized, e.code) }
func (e *refusedError) Unwrap() error { return ErrUnauthorized }

// loginTokens are what the sign-in's studio-only secret holds.
type loginTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token,omitempty"`
}

func (s *Service) readTokens(ctx context.Context, envID, secretID string) (loginTokens, error) {
	var t loginTokens
	v, err := s.Vault.Value(ctx, envID, secretID)
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(v), &t); err != nil || t.Access == "" {
		return t, errors.New("the sign-in's secret holds no token")
	}
	return t, nil
}

// saveTokens writes a sign-in's tokens into its secret, which it makes if it has none.
func (s *Service) saveTokens(ctx context.Context, secrets SecretStore, m store.MCPServer, l *store.MCPLogin, t loginTokens) error {
	if secrets == nil {
		return errors.New("no vault to keep the tokens in")
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	v := string(raw)
	if l.TokenSecretID != "" {
		_, err := secrets.Update(ctx, m.EnvironmentID, l.TokenSecretID, &v, nil, loginNote(m.Slug), nil)
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	sec, err := secrets.Create(ctx, store.Secret{EnvironmentID: m.EnvironmentID, Name: uniqueSecretName(ctx, s.Store, m.EnvironmentID, secretName(m.Slug, "LOGIN")),
		StudioOnly: true, Note: loginNote(m.Slug)}, v)
	if err != nil {
		return fmt.Errorf("storing the tokens: %w", err)
	}
	l.TokenSecretID = sec.ID
	return nil
}

// secretStore is the vault as a store Studio writes refreshed tokens to.
func (s *Service) secretStore() SecretStore {
	if ss, ok := s.Vault.(SecretStore); ok {
		return ss
	}
	return nil
}

// tokenAnswer is a token endpoint's answer.
type tokenAnswer struct {
	AccessToken  string          `json:"access_token"`
	TokenType    string          `json:"token_type"`
	ExpiresIn    json.RawMessage `json:"expires_in"`
	RefreshToken string          `json:"refresh_token"`
	Scope        string          `json:"scope"`
	Error        string          `json:"error"`
}

// expiry is when the token runs out, zero when the server doesn't say.
func (t tokenAnswer) expiry() time.Time {
	raw := strings.Trim(string(t.ExpiresIn), `"`)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.Now().Add(time.Duration(n) * time.Second)
}

// grantError is a token endpoint refusing a grant or the client (400, 401 or 403): the sign-in
// is over. Other failures may pass.
type grantError struct {
	status int
	code   string
}

func (e *grantError) Error() string {
	return fmt.Sprintf("the authorization server refused (HTTP %d%s)", e.status, errorCode(e.code))
}

// oauthPost posts to an authorization server's endpoint, with the client's secret if it has one.
func (s *Service) oauthPost(ctx context.Context, endpoint, contentType string, body []byte, c loginClient) (*http.Response, error) {
	u, err := checkOAuthURL(endpoint)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sandbox-studio/"+version.Version)
	if c.Secret != "" && c.Method != "client_secret_post" {
		req.SetBasicAuth(url.QueryEscape(c.ID), url.QueryEscape(c.Secret))
	}
	return s.oauthClient().Do(req)
}

// clientForm adds the client to a token or revocation request.
func clientForm(form url.Values, c loginClient) []byte {
	form.Set("client_id", c.ID)
	if c.Secret != "" && c.Method == "client_secret_post" {
		form.Set("client_secret", c.Secret)
	}
	return []byte(form.Encode())
}

// tokenRequest asks the token endpoint for tokens. Its answer's body never reaches a message:
// it may echo what was sent.
func (s *Service) tokenRequest(ctx context.Context, meta asMetadata, c loginClient, form url.Values) (tokenAnswer, error) {
	resp, err := s.oauthPost(ctx, meta.TokenEndpoint, "application/x-www-form-urlencoded", clientForm(form, c), c)
	if err != nil {
		return tokenAnswer{}, err
	}
	defer resp.Body.Close()
	b, err := readCapped(resp.Body)
	if err != nil {
		return tokenAnswer{}, err
	}
	var t tokenAnswer
	jerr := json.Unmarshal(b, &t)
	switch {
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return tokenAnswer{}, &grantError{status: resp.StatusCode, code: t.Error}
	case resp.StatusCode != http.StatusOK:
		return tokenAnswer{}, fmt.Errorf("the authorization server answered HTTP %d", resp.StatusCode)
	case jerr != nil || t.AccessToken == "":
		return tokenAnswer{}, errors.New("the authorization server's answer holds no access token")
	case t.TokenType != "" && !strings.EqualFold(t.TokenType, "bearer"):
		return tokenAnswer{}, fmt.Errorf("the authorization server issued a %q token, not a Bearer one", t.TokenType)
	}
	return t, nil
}

// loginClientOf is the client a stored sign-in uses.
func (s *Service) loginClientOf(ctx context.Context, m store.MCPServer, l store.MCPLogin, meta asMetadata) loginClient {
	c := loginClient{ID: l.ClientID}
	if l.ClientSecretID != "" {
		if v, err := s.Vault.Value(ctx, m.EnvironmentID, l.ClientSecretID); err == nil {
			c.Secret, c.Method = v, secretMethod(meta.TokenAuthMethods)
		}
	}
	return c
}

// accessToken returns a server's access token, refreshed first when it runs out within lead,
// or when the server refused stale, the token a request carried, and no other replaced it.
func (s *Service) accessToken(ctx context.Context, m store.MCPServer, target *url.URL, stale string, lead time.Duration) (string, error) {
	mu := s.oauth.lock(m.ID)
	mu.Lock()
	defer mu.Unlock()
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && l.TokenSecretID == "" {
		return "", &errSignIn{"no one signed in to " + m.Title + " yet, or the sign-in ended"}
	}
	if err != nil {
		return "", err
	}
	// A token goes only to the resource it was issued for (RFC 8707): not to another
	// workspace after a field changed, nor to another host an old SSE server names.
	if target != nil && l.Resource != "" && !resourceCovers(l.Resource, target) {
		return "", &errSignIn{"the sign-in is for " + l.Resource + ", not " + target.Scheme + "://" + target.Host + target.EscapedPath() + ": sign in again"}
	}
	t, err := s.readTokens(ctx, m.EnvironmentID, l.TokenSecretID)
	if err != nil {
		return "", &errSignIn{err.Error()}
	}
	left := time.Until(l.ExpiresAt)
	fresh := l.ExpiresAt.IsZero() || left > lead
	if fresh && (stale == "" || stale != t.Access) {
		return t.Access, nil
	}
	if t.Refresh == "" {
		if stale == "" && (l.ExpiresAt.IsZero() || left > 0) {
			return t.Access, nil // it works until it runs out, and then a sign-in is due
		}
		return "", &errSignIn{"the sign-in ran out"}
	}
	var meta asMetadata
	_ = json.Unmarshal(l.Metadata, &meta)
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.Refresh}}
	if l.Resource != "" {
		form.Set("resource", l.Resource)
	}
	ans, err := s.tokenRequest(ctx, meta, s.loginClientOf(ctx, m, l, meta), form)
	var ge *grantError
	if errors.As(err, &ge) {
		// The grant is over: the tokens go, and the user signs in again.
		s.dropTokens(ctx, m, &l)
		return "", &errSignIn{"the authorization server no longer honours the sign-in (" + ge.Error() + ")"}
	}
	if err != nil {
		return "", fmt.Errorf("refreshing the sign-in: %w", err)
	}
	next := loginTokens{Access: ans.AccessToken, Refresh: ans.RefreshToken}
	if next.Refresh == "" {
		next.Refresh = t.Refresh
	}
	if err := s.saveTokens(ctx, s.secretStore(), m, &l, next); err != nil {
		return "", err
	}
	l.ExpiresAt = ans.expiry()
	if ans.Scope != "" {
		l.Granted = ans.Scope
	}
	if err := s.Store.PutMCPLogin(ctx, l); err != nil {
		return "", err
	}
	return next.Access, nil
}

// dropTokens forgets a sign-in's tokens; the client stays.
func (s *Service) dropTokens(ctx context.Context, m store.MCPServer, l *store.MCPLogin) {
	ctx = context.WithoutCancel(ctx)
	if l.TokenSecretID != "" {
		if ss := s.secretStore(); ss != nil {
			if err := ss.Delete(ctx, m.EnvironmentID, l.TokenSecretID); err != nil && !errors.Is(err, store.ErrNotFound) {
				s.log().Warn("removing an MCP server's tokens", "mcp", m.Slug, "err", err)
			}
		}
	}
	l.TokenSecretID, l.ExpiresAt, l.Granted = "", time.Time{}, ""
	if err := s.Store.PutMCPLogin(ctx, *l); err != nil {
		s.log().Warn("recording an MCP server's ended sign-in", "mcp", m.Slug, "err", err)
	}
}

// loginSecrets are the token values of a server's sign-in, masked in what comes back.
func (s *Service) loginSecrets(ctx context.Context, m store.MCPServer) [][]byte {
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if err != nil || l.TokenSecretID == "" {
		return nil
	}
	t, err := s.readTokens(ctx, m.EnvironmentID, l.TokenSecretID)
	if err != nil {
		return nil
	}
	out := [][]byte{[]byte(t.Access)}
	if t.Refresh != "" {
		out = append(out, []byte(t.Refresh))
	}
	return out
}

// loginSecretIDs are the secrets Studio made for a server's sign-in: its tokens and client
// secret.
func (s *Service) loginSecretIDs(ctx context.Context, m store.MCPServer) []string {
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range []string{l.TokenSecretID, l.ClientSecretID} {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

// loginSource gives a server's bearer token to its upstream client.
type loginSource struct {
	s *Service
	m store.MCPServer
}

// roundTripLogin sends a request with the server's access token, and once more with a
// refreshed one when the server answers 401. A sign-in Studio can't use answers 401 itself,
// as the server would.
func (t *headerTransport) roundTripLogin(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	tok, err := t.login.s.accessToken(ctx, t.login.m, req.URL, "", tokenSkew)
	if err != nil {
		return t.noLogin(req, err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && (req.Body == nil || req.GetBody != nil) {
		next, err := t.login.s.accessToken(ctx, t.login.m, req.URL, tok, tokenSkew)
		if err == nil && next != tok {
			retry := req.Clone(ctx)
			if req.GetBody != nil {
				if retry.Body, err = req.GetBody(); err != nil {
					return t.finish(req, resp), nil
				}
			}
			retry.Header.Set("Authorization", "Bearer "+next)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if resp, err = t.base.RoundTrip(retry); err != nil {
				return nil, err
			}
		} else if err != nil && !errors.Is(err, ErrUnauthorized) {
			t.login.s.log().Info("refreshing an MCP server's sign-in", "mcp", t.login.m.Slug, "err", err)
		}
	}
	return t.finish(req, resp), nil
}

// noLogin answers a request Studio has no usable token for: a 401 of its own for a sign-in
// that is due, the error for anything else.
func (t *headerTransport) noLogin(req *http.Request, err error) (*http.Response, error) {
	if !errors.Is(err, ErrUnauthorized) {
		return nil, err
	}
	resp := &http.Response{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("Studio needs a sign-in")), Request: req}
	return t.finish(req, resp), nil
}

// loginRefused handles an OAuth server's refusal: the sign-in ran out or was revoked, or the
// server asks for more scope (403 insufficient_scope). It raises the mcp.login card when the
// server only now needs a sign-in, or asks for scopes it didn't before, and returns the note.
func (s *Service) loginRefused(ctx context.Context, m store.MCPServer, err error) string {
	ctx = context.WithoutCancel(ctx)
	l, lerr := s.Store.MCPLogin(ctx, m.ID)
	var re *refusedError
	if errors.As(err, &re) && re.code == http.StatusForbidden && lerr == nil {
		if ch := parseChallenge(re.header); ch.Error == "insufficient_scope" {
			have := strings.Fields(l.Granted + " " + l.StepUp)
			var extra []string
			for _, sc := range strings.Fields(ch.Scope) {
				if !slices.Contains(have, sc) && scopeToken.MatchString(sc) {
					extra = append(extra, sc)
				}
			}
			if len(extra) > 0 {
				l.StepUp = strings.Join(union(strings.Fields(l.StepUp), extra), " ")
				if perr := s.Store.PutMCPLogin(ctx, l); perr != nil {
					s.log().Warn("recording the scopes an MCP server asks for", "mcp", m.Slug, "err", perr)
				}
				s.raiseLoginCard(ctx, m, "scope", strings.Fields(l.StepUp))
			}
			if l.StepUp != "" {
				return m.Title + " asks for more access (" + l.StepUp + "): sign in again to grant it"
			}
		}
	}
	if lerr != nil || l.SignedInAt.IsZero() {
		return "Sign in to " + m.Title + " in Studio" // no card: the user is setting it up
	}
	if m.Status != "needs-login" {
		s.raiseLoginCard(ctx, m, "expired", nil)
	}
	return "Sign in again to " + m.Title + ": the sign-in ran out or was revoked"
}

func loginSubject(m store.MCPServer) string { return m.Slug + ": sign in" }

// raiseLoginCard asks the user to sign in to a server again, in place of an older card of it.
func (s *Service) raiseLoginCard(ctx context.Context, m store.MCPServer, reason string, scopes []string) {
	raw, err := json.Marshal(LoginPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, Reason: reason, Scopes: scopes})
	if err != nil {
		return
	}
	a, _, err := s.Store.RequestExactApproval(ctx, store.Approval{EnvironmentID: m.EnvironmentID, Kind: KindLogin, Subject: loginSubject(m), Payload: raw})
	if err != nil {
		s.log().Warn("asking for a sign-in to an MCP server", "mcp", m.Slug, "err", err)
		return
	}
	s.publishApproval(m.EnvironmentID, a.ID, "")
}

// closeLoginCards closes a server's waiting mcp.login cards once the user signed in, or out.
func (s *Service) closeLoginCards(ctx context.Context, m store.MCPServer, state string) {
	s.closeLoginCardsVia(ctx, m, state, "")
}

// closeLoginCardsVia is closeLoginCards for a sign-in of a program that took its answer via a
// way Studio saw, which a card for it shows.
func (s *Service) closeLoginCardsVia(ctx context.Context, m store.MCPServer, state, via string) {
	ctx = context.WithoutCancel(ctx)
	list, err := s.Store.ApprovalsByKind(ctx, KindLogin, store.StatusPending, 500)
	if err != nil {
		return
	}
	for _, a := range list {
		p, err := ReadLogin(a)
		if err != nil || a.EnvironmentID != m.EnvironmentID || p.MCPID != m.ID {
			continue
		}
		p.State = state
		if p.Broker != nil && via != "" {
			p.Broker.Via = via
		}
		status := store.StatusApproved
		if state == "dismissed" {
			status = store.StatusDismissed
		}
		raw, _ := json.Marshal(p)
		if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err == nil {
			s.publishApproval(a.EnvironmentID, a.ID, "")
		}
	}
}

// decideLogin settles an mcp.login card: Not now dismisses it. The card's Sign in starts a
// sign-in from Studio's UI instead, which closes the card when it is done.
func (s *Service) decideLogin(ctx context.Context, a store.Approval, d Decision) error {
	if d.Action != Dismiss {
		return fmt.Errorf("%w: sign in from the server's page in Studio", ErrAction)
	}
	p, err := ReadLogin(a)
	if err != nil {
		return fmt.Errorf("mcp.login card: %w", err)
	}
	p.State = "dismissed"
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, raw); err != nil {
		return err
	}
	s.publishApproval(a.EnvironmentID, a.ID, "")
	return nil
}

// SignOut ends a server's sign-in: the tokens are revoked where the authorization server
// offers revocation (RFC 7009) and deleted. The client stays for the next sign-in.
func (s *Service) SignOut(ctx context.Context, secrets SecretStore, m store.MCPServer) (store.MCPServer, error) {
	mu := s.oauth.lock(m.ID)
	mu.Lock()
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		mu.Unlock()
		return m, nil
	}
	if err != nil {
		mu.Unlock()
		return m, err
	}
	if l.TokenSecretID != "" {
		var meta asMetadata
		_ = json.Unmarshal(l.Metadata, &meta)
		if t, err := s.readTokens(ctx, m.EnvironmentID, l.TokenSecretID); err == nil && meta.RevocationEndpoint != "" {
			c := s.loginClientOf(ctx, m, l, meta)
			for _, tok := range []struct{ value, hint string }{{t.Refresh, "refresh_token"}, {t.Access, "access_token"}} {
				if tok.value != "" {
					s.revoke(ctx, meta, c, tok.value, tok.hint, m.Slug)
				}
			}
		}
		if err := secrets.Delete(ctx, m.EnvironmentID, l.TokenSecretID); err != nil && !errors.Is(err, store.ErrNotFound) {
			mu.Unlock()
			return m, err
		}
	}
	l.TokenSecretID, l.ExpiresAt, l.Granted, l.SignedInAt, l.StepUp = "", time.Time{}, "", time.Time{}, ""
	err = s.Store.PutMCPLogin(ctx, l)
	mu.Unlock()
	if err != nil {
		return m, err
	}
	s.closeLoginCards(ctx, m, "dismissed")
	if m.Status != "off" {
		if err := s.Store.SetMCPServerStatus(ctx, m.EnvironmentID, m.ID, "needs-login", "Signed out: sign in to "+m.Title+" for agents to use it"); err != nil {
			return m, err
		}
	}
	s.Changed(m.EnvironmentID, m.ID)
	return s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
}

// revoke asks the authorization server to revoke a token; a failure is logged, without it.
func (s *Service) revoke(ctx context.Context, meta asMetadata, c loginClient, token, hint, slug string) {
	resp, err := s.oauthPost(ctx, meta.RevocationEndpoint, "application/x-www-form-urlencoded",
		clientForm(url.Values{"token": {token}, "token_type_hint": {hint}}, c), c)
	if err != nil {
		s.log().Info("revoking an MCP server's token", "mcp", slug, "err", maskErr(err, [][]byte{[]byte(token)}))
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxMetadata))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		s.log().Info("revoking an MCP server's token", "mcp", slug, "status", resp.StatusCode)
	}
}

// refreshLogins refreshes the tokens that run out within refreshLead. One the authorization
// server won't refresh leaves its server at needs-login, with an mcp.login card.
func (s *Service) refreshLogins(ctx context.Context) error {
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, env := range envs {
		list, err := s.Store.MCPServers(ctx, env.ID)
		if err != nil {
			return err
		}
		for _, m := range list {
			if m.Auth != "oauth" || m.Status == "off" {
				continue
			}
			l, err := s.Store.MCPLogin(ctx, m.ID)
			if err != nil || l.TokenSecretID == "" || l.ExpiresAt.IsZero() || time.Until(l.ExpiresAt) > refreshLead {
				continue
			}
			if _, err := s.accessToken(ctx, m, nil, "", refreshLead); errors.Is(err, ErrUnauthorized) {
				s.failed(ctx, m, err)
			} else if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", m.Slug, err))
			}
		}
	}
	return errors.Join(errs...)
}
