package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Studio's OAuth sign-in to a remote server (docs/mcp.md#signing-in). Only the user starts
// one, from Studio's UI: Studio finds the authorization server (oauth_discover.go), registers
// itself at the server's own registration endpoint (RFC 7591) unless the user brings a client
// ID, and sends the browser to the authorization endpoint with PKCE (S256), a single-use state
// and the server as the resource (RFC 8707). The provider sends the browser back to Studio's
// callback on its own loopback listener, or, when it insists on a redirect Studio can't
// receive, the user pastes the address the browser ended on. The tokens are a studio-only
// secret; oauth_token.go uses and refreshes them.

// CallbackPath is where Studio's own web server receives the browser back from a provider.
const CallbackPath = "/oauth/mcp/callback"

// LoginCookie holds the browser's half of a sign-in: the callback must come back to the browser
// that started it.
const LoginCookie = "studio_mcp_login"

// loginTTL is how long a sign-in may take, from Sign in to the callback.
const loginTTL = 10 * time.Minute

// maxAttempts bounds the sign-ins waiting for a callback; the oldest goes first.
const maxAttempts = 32

// ErrLogin is a sign-in that couldn't start or finish; the message says why, for the user.
var ErrLogin = errors.New("Studio couldn't sign in")

func loginErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrLogin, fmt.Sprintf(format, args...))
}

// errLoginState is a callback or paste whose state Studio doesn't know (any more).
var errLoginState = loginErr("this sign-in was used already or is more than %d minutes old: start it again from Studio", int(loginTTL.Minutes()))

// oauthState is the sign-ins under way and a lock per server, so one refresh runs at a time.
type oauthState struct {
	mu       sync.Mutex
	attempts map[string]*loginAttempt // by state
	// brokerAttempts are the sign-ins local servers' programs asked for, by ID; opened is when
	// each server asked, for the limit; codes the device codes shown, by server and code.
	brokerAttempts map[string]*brokerAttempt
	opened         map[string][]time.Time
	codes          map[string]time.Time
	locks          map[string]*sync.Mutex // by server
	now            func() time.Time       // tests move the clock
}

func (o *oauthState) clock() time.Time {
	if o.now != nil {
		return o.now()
	}
	return time.Now()
}

func (o *oauthState) lock(mcpID string) *sync.Mutex {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.locks == nil {
		o.locks = map[string]*sync.Mutex{}
	}
	if o.locks[mcpID] == nil {
		o.locks[mcpID] = &sync.Mutex{}
	}
	return o.locks[mcpID]
}

// loginAttempt is one sign-in under way, from Sign in to its callback or paste.
type loginAttempt struct {
	ID           string // what the page holds, for a paste
	State        string
	EnvID, MCPID string
	Verifier     string // PKCE
	Server       authServer
	Client       loginClient
	RedirectURI  string
	Scopes       []string
	Browser      [32]byte // the hash of the cookie of the browser that started it
	Session      [32]byte // the hash of the Studio session it was started in
	Created      time.Time
}

// loginClient is the OAuth client Studio signs in as.
type loginClient struct {
	ID, Secret string
	Method     string // how the token endpoint takes the secret: client_secret_basic or client_secret_post
}

// LoginRequest is a sign-in the user starts in Studio's UI.
type LoginRequest struct {
	// RedirectURI is Studio's callback as the browser reaches Studio:
	// http://<loopback host>/oauth/mcp/callback.
	RedirectURI string
	// Browser is the value of the LoginCookie the answer sets; Session the user's Studio
	// session. The callback must carry the one, a paste come from the other.
	Browser, Session string
	// Paste: the browser can't reach the callback, so the user pastes the address it ended on,
	// as from a paired phone, whose sign-in names Studio's loopback callback.
	Paste bool
}

// LoginStart is where the browser goes to sign in.
type LoginStart struct {
	Attempt     string `json:"attempt" doc:"The sign-in's ID, for a paste of the address the browser ended on"`
	URL         string `json:"url" doc:"The authorization server's page, to open in a new tab"`
	Mode        string `json:"mode" enum:"callback,paste" doc:"callback: the provider sends the browser back to Studio; paste: to the user's own redirect URI, and the user pastes the address it ended on"`
	RedirectURI string `json:"redirectUri"`
}

// LoginReply is how the browser came back from the provider: to Studio's callback, or as the
// address the user pasted.
type LoginReply struct {
	// At is the address it came back to without the query, which must be the sign-in's
	// redirect URI exactly.
	At    string
	Query url.Values
	// Browser is the LoginCookie the callback carried. A paste names its Attempt instead and
	// comes from the Studio Session that started it.
	Browser          string
	Attempt, Session string
}

// ParsePasted reads the address the user pasted for a paste.
func ParsePasted(raw string) (at string, query url.Values, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", nil, loginErr("paste the whole address your browser ended on, starting with http")
	}
	q := u.Query()
	if u.Fragment != "" && q.Get("code") == "" && q.Get("error") == "" {
		// The answer belongs in the query (response_mode query); a fragment isn't read.
		return "", nil, loginErr("the address holds the answer after a #, which Studio doesn't read: the provider must answer in the query")
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath(), q, nil
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// CanSignIn tells whether a server signs in with OAuth or could: a remote server without
// secret fields, whose extra headers leave Authorization to the sign-in.
func CanSignIn(m store.MCPServer) bool {
	return !IsPackage(m) && declaredSecrets(m.Secrets) == 0 && (m.Auth == "oauth" || m.Auth == "none") && !hasExtraHeader(m, "Authorization")
}

// StartLogin starts a sign-in to a server: it finds the authorization server, registers a
// client if it must, and returns the address to open. Only the user's click in Studio calls it.
func (s *Service) StartLogin(ctx context.Context, secrets SecretStore, m store.MCPServer, in LoginRequest) (LoginStart, error) {
	if !CanSignIn(m) {
		return LoginStart{}, loginErr("%s doesn't sign in with OAuth", m.Title)
	}
	if !callbackURL(in.RedirectURI) || in.Browser == "" {
		return LoginStart{}, loginErr("open Studio at its own address to sign in")
	}
	e, err := s.endpoint(ctx, m)
	if err != nil {
		return LoginStart{}, err
	}
	as, err := s.discover(ctx, e.URL, s.probe(ctx, e))
	if errors.Is(err, errNoMetadata) {
		return LoginStart{}, loginErr("%s says nothing about how to sign in: it publishes no OAuth metadata", m.Title)
	}
	if err != nil {
		return LoginStart{}, loginErr("%v", err)
	}
	mu := s.oauth.lock(m.ID)
	mu.Lock()
	defer mu.Unlock()
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		l, err = store.MCPLogin{MCPID: m.ID}, nil
	}
	if err != nil {
		return LoginStart{}, err
	}
	redirect, mode := in.RedirectURI, "callback"
	if in.Paste {
		mode = "paste"
	}
	if l.RedirectURI != "" {
		redirect, mode = l.RedirectURI, "paste"
	}
	scopes := as.Scopes
	if l.Scopes != "" {
		scopes = strings.Fields(l.Scopes)
	}
	scopes = union(scopes, strings.Fields(l.StepUp))
	if l.Scopes == "" && slices.Contains(as.Meta.ScopesSupported, "offline_access") && !slices.Contains(scopes, "offline_access") {
		// Asked for where it is offered, so Studio gets a refresh token.
		scopes = append(scopes, "offline_access")
	}
	c, err := s.client(ctx, secrets, m, &l, as, redirect, scopes)
	if err != nil {
		return LoginStart{}, err
	}
	a := &loginAttempt{ID: randomToken(), State: randomToken(), EnvID: m.EnvironmentID, MCPID: m.ID, Verifier: randomToken(), Server: as,
		Client: c, RedirectURI: redirect, Scopes: scopes, Browser: sha256.Sum256([]byte(in.Browser)), Session: sha256.Sum256([]byte(in.Session)),
		Created: s.oauth.clock()}
	au, err := url.Parse(as.Meta.AuthorizationEndpoint)
	if err != nil {
		return LoginStart{}, loginErr("the authorization endpoint: %v", err)
	}
	q := au.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.ID)
	q.Set("redirect_uri", redirect)
	q.Set("state", a.State)
	q.Set("code_challenge", pkceChallenge(a.Verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("resource", as.Resource)
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	au.RawQuery = q.Encode()
	s.oauth.mu.Lock()
	if s.oauth.attempts == nil {
		s.oauth.attempts = map[string]*loginAttempt{}
	}
	now := s.oauth.clock()
	var oldest *loginAttempt
	for k, o := range s.oauth.attempts {
		if now.Sub(o.Created) > loginTTL {
			delete(s.oauth.attempts, k)
		} else if oldest == nil || o.Created.Before(oldest.Created) {
			oldest = o
		}
	}
	if len(s.oauth.attempts) >= maxAttempts && oldest != nil {
		delete(s.oauth.attempts, oldest.State)
	}
	s.oauth.attempts[a.State] = a
	s.oauth.mu.Unlock()
	return LoginStart{Attempt: a.ID, URL: au.String(), Mode: mode, RedirectURI: redirect}, nil
}

// callbackURL tells whether u is Studio's callback on a loopback address. Studio serves it
// over plain HTTP only: a redirect built from a request over TLS isn't one.
func callbackURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "http" || p.Path != CallbackPath || p.RawQuery != "" || p.User != nil {
		return false
	}
	return loopbackHost(p.Hostname())
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// client returns the client Studio signs in as: the user's own, the one it registered with
// this authorization server for this redirect URI, or a new registration (RFC 7591) at the
// server's own registration endpoint. Studio registers nowhere else (D11).
func (s *Service) client(ctx context.Context, secrets SecretStore, m store.MCPServer, l *store.MCPLogin, as authServer, redirect string,
	scopes []string) (loginClient, error) {
	switch {
	case l.ClientSource == "user":
		c := loginClient{ID: l.ClientID}
		if l.ClientSecretID != "" {
			v, err := s.Vault.Value(ctx, m.EnvironmentID, l.ClientSecretID)
			if err != nil {
				return c, loginErr("the client secret: %v", err)
			}
			c.Secret, c.Method = v, secretMethod(as.Meta.TokenAuthMethods)
		}
		return c, nil
	case l.ClientSource == "registered" && l.ClientIssuer == as.Issuer && l.ClientRedirect == redirect && l.ClientID != "":
		c := loginClient{ID: l.ClientID}
		if l.ClientSecretID != "" {
			v, err := s.Vault.Value(ctx, m.EnvironmentID, l.ClientSecretID)
			if err == nil {
				c.Secret, c.Method = v, secretMethod(as.Meta.TokenAuthMethods)
				return c, nil
			}
		} else {
			return c, nil
		}
	}
	if as.Meta.RegistrationEndpoint == "" {
		return loginClient{}, loginErr("%s doesn't let Studio register itself as a client: register an app with the provider, with redirect URI %s, and enter its client ID under Your own client",
			m.Title, redirect)
	}
	c, err := s.register(ctx, as.Meta, redirect, scopes)
	if err != nil {
		return loginClient{}, err
	}
	// A client registered with another server, or for another address, goes.
	if l.ClientSecretID != "" {
		if err := secrets.Delete(ctx, m.EnvironmentID, l.ClientSecretID); err != nil && !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("removing an MCP server's old client secret", "mcp", m.Slug, "err", err)
		}
		l.ClientSecretID = ""
	}
	if c.Secret != "" {
		sec, err := secrets.Create(ctx, store.Secret{EnvironmentID: m.EnvironmentID, Name: uniqueSecretName(ctx, s.Store, m.EnvironmentID, secretName(m.Slug, "CLIENT_SECRET")),
			StudioOnly: true, Note: clientNote(m.Slug)}, c.Secret)
		if err != nil {
			return loginClient{}, loginErr("storing the client secret: %v", err)
		}
		l.ClientSecretID = sec.ID
	}
	l.ClientID, l.ClientSource, l.ClientIssuer, l.ClientRedirect = c.ID, "registered", as.Issuer, redirect
	if err := s.Store.PutMCPLogin(ctx, *l); err != nil {
		return loginClient{}, err
	}
	return c, nil
}

// secretMethod picks how to send a client secret: Basic unless the server takes only the form.
func secretMethod(supported []string) string {
	if len(supported) > 0 && !slices.Contains(supported, "client_secret_basic") && slices.Contains(supported, "client_secret_post") {
		return "client_secret_post"
	}
	return "client_secret_basic"
}

func loginNote(slug string) string  { return "Sign-in of MCP server " + slug }
func clientNote(slug string) string { return "Client secret of MCP server " + slug }

// register registers Studio as a public native client at the server's registration endpoint.
func (s *Service) register(ctx context.Context, meta asMetadata, redirect string, scopes []string) (loginClient, error) {
	appType := "native"
	if !callbackURL(redirect) {
		appType = "web"
	}
	body := map[string]any{"client_name": "Sandbox Studio", "redirect_uris": []string{redirect}, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}, "token_endpoint_auth_method": "none", "application_type": appType}
	if len(scopes) > 0 {
		body["scope"] = strings.Join(scopes, " ")
	}
	raw, _ := json.Marshal(body)
	resp, err := s.oauthPost(ctx, meta.RegistrationEndpoint, "application/json", raw, loginClient{})
	if err != nil {
		return loginClient{}, loginErr("registering Studio as a client: %v", err)
	}
	defer resp.Body.Close()
	b, err := readCapped(resp.Body)
	if err != nil {
		return loginClient{}, loginErr("registering Studio as a client: %v", err)
	}
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AuthMethod   string `json:"token_endpoint_auth_method"`
		Error        string `json:"error"`
	}
	_ = json.Unmarshal(b, &out)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return loginClient{}, loginErr("the server refused to register Studio as a client (HTTP %d%s)", resp.StatusCode, errorCode(out.Error))
	}
	if out.ClientID == "" {
		return loginClient{}, loginErr("the server registered Studio without a client ID")
	}
	c := loginClient{ID: out.ClientID, Secret: out.ClientSecret}
	if c.Secret != "" {
		c.Method = "client_secret_basic"
		if out.AuthMethod == "client_secret_post" {
			c.Method = out.AuthMethod
		}
	}
	return c, nil
}

// errorCode is an OAuth error code for a message, or nothing: only the code's characters, as
// the rest of an error answer may echo what was sent.
func errorCode(code string) string {
	if code == "" || len(code) > 64 || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return ""
	}
	return ": " + code
}

// takeAttempt finds the sign-in a reply belongs to and forgets it, whatever comes of the reply:
// a state is used once.
func (s *Service) takeAttempt(r LoginReply) (*loginAttempt, error) {
	if len(r.Query["state"]) != 1 {
		return nil, errLoginState
	}
	s.oauth.mu.Lock()
	a := s.oauth.attempts[r.Query.Get("state")]
	delete(s.oauth.attempts, r.Query.Get("state"))
	s.oauth.mu.Unlock()
	if a == nil || s.oauth.clock().Sub(a.Created) > loginTTL {
		return nil, errLoginState
	}
	if r.Attempt != "" {
		session := sha256.Sum256([]byte(r.Session))
		if subtle.ConstantTimeCompare([]byte(r.Attempt), []byte(a.ID)) != 1 || subtle.ConstantTimeCompare(session[:], a.Session[:]) != 1 {
			return nil, errLoginState
		}
	} else {
		browser := sha256.Sum256([]byte(r.Browser))
		if r.Browser == "" || subtle.ConstantTimeCompare(browser[:], a.Browser[:]) != 1 {
			return nil, loginErr("this sign-in was started in another browser: start it again from Studio here")
		}
	}
	return a, nil
}

// FinishLogin finishes a sign-in from the provider's reply: the state must be one Studio gave
// out, unused and recent, the reply must come back to the redirect URI exactly, from the
// issuer the sign-in went to (RFC 9207), and the code is exchanged with the PKCE verifier.
// The tokens become the server's, and Studio lists its tools with them.
func (s *Service) FinishLogin(ctx context.Context, secrets SecretStore, r LoginReply) (store.MCPServer, error) {
	a, err := s.takeAttempt(r)
	if err != nil {
		return store.MCPServer{}, err
	}
	m, err := s.Store.MCPServer(ctx, a.EnvID, a.MCPID)
	if err != nil {
		return store.MCPServer{}, err
	}
	if r.At != a.RedirectURI {
		return m, loginErr("the provider sent the browser to %s, not to %s", r.At, a.RedirectURI)
	}
	if len(r.Query["iss"]) > 1 || len(r.Query["code"]) > 1 || len(r.Query["error"]) > 1 {
		return m, loginErr("the reply repeats its parameters")
	}
	iss := r.Query.Get("iss")
	switch {
	case iss == "" && a.Server.Meta.IssParameter:
		return m, loginErr("the reply doesn't say which authorization server sent it")
	case iss != "" && iss != a.Server.Issuer:
		// Its other parameters aren't read: the reply isn't from the server the sign-in went to.
		return m, loginErr("the reply comes from %q, not from %q", iss, a.Server.Issuer)
	}
	if e := r.Query.Get("error"); e != "" {
		return m, loginErr("the provider refused the sign-in%s", errorCode(e))
	}
	code := r.Query.Get("code")
	if code == "" {
		return m, loginErr("the reply holds no code")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {a.RedirectURI}, "code_verifier": {a.Verifier},
		"resource": {a.Server.Resource}}
	tok, err := s.tokenRequest(ctx, a.Server.Meta, a.Client, form)
	if err != nil {
		return m, loginErr("exchanging the code for a token: %v", err)
	}
	mu := s.oauth.lock(m.ID)
	mu.Lock()
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		l, err = store.MCPLogin{MCPID: m.ID}, nil
	}
	if err == nil {
		l.Resource, l.ResourceMetadata, l.Issuer = a.Server.Resource, a.Server.ResourceMetadata, a.Server.Issuer
		l.Metadata, _ = json.Marshal(a.Server.Meta)
		l.StepUp, l.SignedInAt = "", time.Now()
		l.Granted = tok.Scope
		if l.Granted == "" {
			l.Granted = strings.Join(a.Scopes, " ")
		}
		l.ExpiresAt = tok.expiry()
		if err = s.saveTokens(ctx, secrets, m, &l, loginTokens{Access: tok.AccessToken, Refresh: tok.RefreshToken}); err == nil {
			err = s.Store.PutMCPLogin(ctx, l)
		}
	}
	mu.Unlock()
	if err != nil {
		return m, err
	}
	if m.Auth != "oauth" {
		m.Auth = "oauth"
		if m, err = s.Store.UpdateMCPServer(ctx, m); err != nil {
			return m, err
		}
	}
	s.closeLoginCards(ctx, m, "signed-in")
	s.closeServer(m.ID)
	s.afterLogin(ctx, m)
	return s.Store.MCPServer(ctx, m.EnvironmentID, m.ID)
}

// afterLogin lists a server's tools with its new sign-in: a server signed in to for the first
// time has them pinned as at setup, read-only ones allowed; otherwise a difference raises the
// mcp.tools card.
func (s *Service) afterLogin(ctx context.Context, m store.MCPServer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connectTimeout)
	defer cancel()
	listed, err := s.listUpstream(ctx, m)
	if err != nil {
		s.failed(ctx, m, err)
		return
	}
	pinned, err := s.Store.MCPTools(ctx, m.ID)
	if err == nil && len(pinned) == 0 {
		var tools []store.MCPTool
		if tools, err = SetupTools(listed); err == nil {
			for i := range tools {
				tools[i].MCPID = m.ID
			}
			if err = s.Store.PutMCPTools(ctx, tools); err == nil {
				s.proposedPolicies(ctx, m)
			}
		}
	} else if err == nil {
		_, err = s.Sync(ctx, m, listed)
	}
	if err != nil {
		s.failed(ctx, m, err)
		return
	}
	if serr := s.Store.SetMCPServerStatus(ctx, m.EnvironmentID, m.ID, "ready", ""); serr == nil {
		s.publish(m.EnvironmentID, m.ID)
	}
}

// LoginClient is the client the user brings, one they registered with the provider, and what
// a sign-in asks for. An empty ClientID goes back to Studio registering itself.
type LoginClient struct {
	ClientID string
	// ClientSecret is a confidential client's secret: nil keeps the stored one, "" removes it.
	ClientSecret *string
	// RedirectURI is the client's own redirect URI when the provider won't take Studio's
	// callback: the sign-in then ends with a paste. "" is Studio's callback.
	RedirectURI string
	// Scopes are asked for instead of the ones the server's metadata names.
	Scopes string
}

var scopeToken = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]{1,200}$`)

// SetLoginClient sets the client and scopes a server's sign-in uses. The tokens stay until a
// sign-in or refresh replaces them.
func (s *Service) SetLoginClient(ctx context.Context, secrets SecretStore, m store.MCPServer, c LoginClient) (store.MCPServer, error) {
	if !CanSignIn(m) {
		return m, loginErr("%s doesn't sign in with OAuth", m.Title)
	}
	c.ClientID, c.RedirectURI, c.Scopes = strings.TrimSpace(c.ClientID), strings.TrimSpace(c.RedirectURI), strings.TrimSpace(c.Scopes)
	if len(c.ClientID) > 500 || strings.ContainsAny(c.ClientID, " \t\r\n") {
		return m, loginErr("a client ID is one word of at most 500 characters")
	}
	for _, sc := range strings.Fields(c.Scopes) {
		if !scopeToken.MatchString(sc) {
			return m, loginErr("scope %q isn't a scope: words of printable characters without quotes or backslashes", sc)
		}
	}
	if c.RedirectURI != "" {
		u, err := url.Parse(c.RedirectURI)
		ok := err == nil && u.Host != "" && u.User == nil && u.Fragment == "" && u.RawQuery == "" && len(c.RedirectURI) <= 2000 &&
			(u.Scheme == "https" || u.Scheme == "http" && loopbackHost(u.Hostname()))
		if !ok {
			return m, loginErr("a redirect URI is an https address, or http on this computer, without a query")
		}
		if c.ClientID == "" {
			return m, loginErr("a redirect URI of your own goes with your own client ID")
		}
	}
	mu := s.oauth.lock(m.ID)
	mu.Lock()
	defer mu.Unlock()
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		l, err = store.MCPLogin{MCPID: m.ID}, nil
	}
	if err != nil {
		return m, err
	}
	dropSecret := func() {
		if l.ClientSecretID != "" {
			if err := secrets.Delete(ctx, m.EnvironmentID, l.ClientSecretID); err != nil && !errors.Is(err, store.ErrNotFound) {
				s.log().Warn("removing an MCP server's client secret", "mcp", m.Slug, "err", err)
			}
			l.ClientSecretID = ""
		}
	}
	if c.ClientID == "" {
		if l.ClientSource == "user" {
			dropSecret()
			l.ClientID, l.ClientSource = "", ""
		}
	} else {
		if l.ClientSource != "user" || l.ClientID != c.ClientID {
			dropSecret() // a registered client's, or another client's
		}
		l.ClientID, l.ClientSource, l.ClientIssuer, l.ClientRedirect = c.ClientID, "user", "", ""
		if c.ClientSecret != nil && *c.ClientSecret == "" {
			dropSecret()
		} else if c.ClientSecret != nil {
			v := *c.ClientSecret
			if l.ClientSecretID != "" {
				if _, err := secrets.Update(ctx, m.EnvironmentID, l.ClientSecretID, &v, nil, clientNote(m.Slug), nil); err != nil {
					return m, loginErr("storing the client secret: %v", err)
				}
			} else {
				sec, err := secrets.Create(ctx, store.Secret{EnvironmentID: m.EnvironmentID, Name: uniqueSecretName(ctx, s.Store, m.EnvironmentID, secretName(m.Slug, "CLIENT_SECRET")),
					StudioOnly: true, Note: clientNote(m.Slug)}, v)
				if err != nil {
					return m, loginErr("storing the client secret: %v", err)
				}
				l.ClientSecretID = sec.ID
			}
		}
	}
	l.RedirectURI, l.Scopes = c.RedirectURI, strings.Join(strings.Fields(c.Scopes), " ")
	if err := s.Store.PutMCPLogin(ctx, l); err != nil {
		return m, err
	}
	s.publish(m.EnvironmentID, m.ID)
	return m, nil
}

// LoginState is a server's sign-in as the API shows it. It never holds a token or a secret.
type LoginState struct {
	SignedIn     bool       `json:"signedIn" doc:"Studio holds a token for the server"`
	Issuer       string     `json:"issuer,omitempty" doc:"The authorization server"`
	Scopes       []string   `json:"scopes,omitempty" doc:"The scopes the token was granted"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty" doc:"When the access token runs out; Studio refreshes it before"`
	Refreshable  bool       `json:"refreshable" doc:"Studio holds a refresh token"`
	SignedInAt   *time.Time `json:"signedInAt,omitempty"`
	StepUp       []string   `json:"stepUp,omitempty" doc:"Scopes the server asked for that the sign-in lacks: signing in again asks for them"`
	ClientID     string     `json:"clientId,omitempty"`
	ClientSource string     `json:"clientSource,omitempty" enum:"registered,user" doc:"registered: Studio registered itself at the server; user: the user's own client"`
	ClientSecret bool       `json:"clientSecret" doc:"Studio holds a client secret for the client"`
	RedirectURI  string     `json:"redirectUri,omitempty" doc:"The user's own redirect URI: the sign-in ends with a paste"`
	UserScopes   string     `json:"userScopes,omitempty" doc:"The scopes the user set, asked for instead of the server's"`
	Revocation   bool       `json:"revocation" doc:"Sign out revokes the tokens at the provider"`
}

// Login returns a server's sign-in for the API, or nil for a server that doesn't sign in.
func (s *Service) Login(ctx context.Context, m store.MCPServer) (*LoginState, error) {
	if m.Auth != "oauth" {
		return nil, nil
	}
	l, err := s.Store.MCPLogin(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		return &LoginState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var meta asMetadata
	_ = json.Unmarshal(l.Metadata, &meta)
	v := &LoginState{Issuer: l.Issuer, ClientID: l.ClientID, ClientSource: l.ClientSource, ClientSecret: l.ClientSecretID != "",
		RedirectURI: l.RedirectURI, UserScopes: l.Scopes, StepUp: strings.Fields(l.StepUp), Revocation: meta.RevocationEndpoint != ""}
	if l.TokenSecretID != "" {
		if t, err := s.readTokens(ctx, m.EnvironmentID, l.TokenSecretID); err == nil {
			v.SignedIn, v.Refreshable = true, t.Refresh != ""
			v.Scopes = strings.Fields(l.Granted)
			if !l.ExpiresAt.IsZero() {
				v.ExpiresAt = &l.ExpiresAt
			}
		}
	}
	if !l.SignedInAt.IsZero() {
		v.SignedInAt = &l.SignedInAt
	}
	return v, nil
}

// createLogin sets up a server whose test answered 401 with OAuth metadata: it is stored with
// auth oauth, at needs-login and without tools until the user signs in on its page. ok is false
// for a refusal that isn't such a server's, which fails the setup as before.
func (s *Service) createLogin(ctx context.Context, secrets SecretStore, in Setup, m store.MCPServer, fields []SetupField, values map[string]string,
	u string, cause error) (store.MCPServer, bool, error) {
	var re *refusedError
	if !errors.As(cause, &re) || re.code != http.StatusUnauthorized || m.Auth != "none" || hasExtraHeader(m, "Authorization") {
		return store.MCPServer{}, false, nil
	}
	as, err := s.discover(ctx, u, parseChallenge(re.header))
	if errors.Is(err, errNoMetadata) {
		return store.MCPServer{}, false, nil
	}
	if err != nil {
		return store.MCPServer{}, true, invalid("%s asks for a sign-in, but Studio can't use what it says about it: %v", m.Title, err)
	}
	m.Auth, m.Status, m.StatusNote = "oauth", "needs-login", "Sign in to "+m.Title+" for Studio to list its tools"
	created, err := s.saveNew(ctx, secrets, in, m, fields, values, nil)
	if err != nil {
		return created, true, err
	}
	meta, err := json.Marshal(as.Meta)
	if err != nil {
		return created, true, err
	}
	err = s.Store.PutMCPLogin(ctx, store.MCPLogin{MCPID: created.ID, Resource: as.Resource, ResourceMetadata: as.ResourceMetadata, Issuer: as.Issuer, Metadata: meta})
	return created, true, err
}

// union is a with the words of b it lacks, in order.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, w := range b {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}
