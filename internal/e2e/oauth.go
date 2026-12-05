//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The fake upstream also serves an MCP server that wants an OAuth sign-in, at
// https://mcp-login.example.test/mcp, and its authorization server at https://auth.example.test,
// for Studio's sign-in (docs/mcp.md#signing-in). The MCP server answers 401 with
// WWW-Authenticate: Bearer resource_metadata=… to a request without a token it issued, and
// otherwise serves the fake tracker's tools. The authorization server registers clients
// (RFC 7591), checks PKCE S256 and the redirect URI exactly, and issues access and refresh
// tokens. The browser can't reach it: a test sends its authorize URL to Authorize, through the
// control API, and has the browser go where that says. ExpireLogins makes every token issued so
// far useless, refresh tokens too, as a revoked grant does.
const (
	OAuthMCPHost = "mcp-login.example.test"
	OAuthHost    = "auth.example.test"
	oauthIssuer  = "https://" + OAuthHost
)

type oauthCode struct {
	client, redirect, challenge, resource string
}

type oauthUpstream struct {
	mu       sync.Mutex
	n        int
	clients  map[string]string // client ID → its one redirect URI
	codes    map[string]oauthCode
	access   map[string]bool
	refresh  map[string]string // refresh token → client ID
	issued   int
	refused  int
	mcp      http.Handler
	mcpState mcpUpstream
}

func (o *oauthUpstream) init() {
	if o.clients == nil {
		o.clients, o.codes, o.access, o.refresh = map[string]string{}, map[string]oauthCode{}, map[string]bool{}, map[string]string{}
	}
}

func (o *oauthUpstream) next(prefix string) string {
	o.n++
	return fmt.Sprintf("%s-%d", prefix, o.n)
}

// Authorize answers an authorization request at https://auth.example.test/authorize, as the
// provider's page does once the user signs in: with the address it sends the browser to.
func (u *Upstream) Authorize(raw string) (string, error) {
	o := &u.oauth
	q, err := url.Parse(raw)
	if err != nil || q.Host != OAuthHost || q.Path != "/authorize" {
		return "", errors.New("not an authorization request of the fake authorization server")
	}
	v := q.Query()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.init()
	redirect, ok := o.clients[v.Get("client_id")]
	switch {
	case !ok:
		return "", errors.New("unknown client_id")
	case v.Get("redirect_uri") != redirect:
		return "", fmt.Errorf("redirect_uri %q isn't the client's %q", v.Get("redirect_uri"), redirect)
	case v.Get("response_type") != "code" || v.Get("code_challenge_method") != "S256" || v.Get("code_challenge") == "" || v.Get("state") == "":
		return "", errors.New("want response_type code, PKCE S256 and a state")
	case v.Get("resource") != "https://"+OAuthMCPHost+"/mcp":
		return "", fmt.Errorf("resource %q isn't the MCP server", v.Get("resource"))
	}
	code := o.next("code")
	o.codes[code] = oauthCode{client: v.Get("client_id"), redirect: redirect, challenge: v.Get("code_challenge"), resource: v.Get("resource")}
	back := url.Values{"code": {code}, "state": {v.Get("state")}, "iss": {oauthIssuer}}
	return redirect + "?" + back.Encode(), nil
}

// ExpireLogins makes every token issued so far useless: access tokens answer 401, and
// refreshing answers invalid_grant. Tokens issued after work.
func (u *Upstream) ExpireLogins() {
	o := &u.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	o.init()
	clear(o.access)
	clear(o.refresh)
}

// OAuthStats are how many tokens the fake authorization server issued, and how many requests
// its MCP server refused for a missing or bad token.
func (u *Upstream) OAuthStats() (issued, refused int) {
	o := &u.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.issued, o.refused
}

func (u *Upstream) serveOAuth(w http.ResponseWriter, r *http.Request) bool {
	host := hostOnly(r.Host)
	if host != OAuthHost && host != OAuthMCPHost {
		return false
	}
	o := &u.oauth
	o.mu.Lock()
	locked := true
	o.init()
	defer func() {
		if locked {
			o.mu.Unlock()
		}
	}()
	switch host + r.URL.Path {
	case OAuthMCPHost + "/.well-known/oauth-protected-resource/mcp":
		writeJSON(w, http.StatusOK, map[string]any{"resource": "https://" + OAuthMCPHost + "/mcp",
			"authorization_servers": []string{oauthIssuer}, "scopes_supported": []string{"tracker"}})
	case OAuthHost + "/.well-known/oauth-authorization-server":
		writeJSON(w, http.StatusOK, map[string]any{"issuer": oauthIssuer,
			"authorization_endpoint": oauthIssuer + "/authorize", "token_endpoint": oauthIssuer + "/token",
			"registration_endpoint": oauthIssuer + "/register", "revocation_endpoint": oauthIssuer + "/revoke",
			"scopes_supported": []string{"tracker", "offline_access"}, "code_challenge_methods_supported": []string{"S256"},
			"token_endpoint_auth_methods_supported":          []string{"none"},
			"authorization_response_iss_parameter_supported": true})
	case OAuthHost + "/register":
		var body struct {
			RedirectURIs []string `json:"redirect_uris"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || len(body.RedirectURIs) != 1 || body.AuthMethod != "none" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata"})
			break
		}
		id := o.next("client")
		o.clients[id] = body.RedirectURIs[0]
		writeJSON(w, http.StatusCreated, map[string]any{"client_id": id, "redirect_uris": body.RedirectURIs, "token_endpoint_auth_method": "none"})
	case OAuthHost + "/token":
		o.token(w, r)
	case OAuthHost + "/revoke":
		_ = r.ParseForm()
		delete(o.access, r.PostForm.Get("token"))
		delete(o.refresh, r.PostForm.Get("token"))
		w.WriteHeader(http.StatusOK)
	case OAuthMCPHost + "/mcp":
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !o.access[token] || r.Header.Get("Cookie") != "" || r.Header.Get("Mcp-Session-Id") != "" {
			o.refused++
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://`+OAuthMCPHost+`/.well-known/oauth-protected-resource/mcp", scope="tracker"`)
			http.Error(w, "sign in", http.StatusUnauthorized)
			break
		}
		if o.mcp == nil {
			// It listens on loopback under another name, which go-sdk refuses as DNS rebinding.
			o.mcp = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return o.mcpState.server() },
				&sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
		}
		h := o.mcp
		o.mu.Unlock()
		locked = false
		h.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
	return true
}

// token answers the token endpoint: a code for tokens, with the PKCE verifier and the same
// redirect URI and resource, or a refresh token for new ones. o.mu is held.
func (o *oauthUpstream) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	f := r.PostForm
	client := f.Get("client_id")
	switch f.Get("grant_type") {
	case "authorization_code":
		c, ok := o.codes[f.Get("code")]
		delete(o.codes, f.Get("code"))
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || c.client != client || c.redirect != f.Get("redirect_uri") || c.resource != f.Get("resource") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
	case "refresh_token":
		if o.refresh[f.Get("refresh_token")] != client || client == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		delete(o.refresh, f.Get("refresh_token"))
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	access, refresh := o.next("access"), o.next("refresh")
	o.access[access], o.refresh[refresh] = true, client
	o.issued++
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "refresh_token": refresh, "token_type": "Bearer",
		"expires_in": 3600, "scope": "tracker offline_access"})
}
