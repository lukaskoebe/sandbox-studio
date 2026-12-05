package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// Discovery of a remote server's authorization server, as MCP's authorization spec has it:
// the protected resource metadata (RFC 9728) that the server's 401 points at, or that the
// well-known URLs hold, names the authorization server, whose metadata (RFC 8414, OpenID
// Connect Discovery) names its endpoints. Every URL is https, on a host that isn't a private
// address, fetched through the public dialer without following redirects, and size-capped.
// Nothing here starts a sign-in: only the user does, in Studio's UI (oauth.go).

const (
	// maxMetadata bounds a metadata document and any other answer of an authorization server.
	maxMetadata = 256 << 10
	// oauthTimeout bounds one request to a server's metadata or an authorization server.
	oauthTimeout = 15 * time.Second
)

// errNoMetadata is a server that refused Studio but says nothing about signing in.
var errNoMetadata = errors.New("the server publishes no OAuth protected resource metadata")

// challenge is what a server's 401 or 403 says about signing in (WWW-Authenticate: Bearer).
type challenge struct {
	ResourceMetadata string
	Scope            string
	Error            string // insufficient_scope asks for more access
}

func parseChallenge(header []string) challenge {
	list, err := oauthex.ParseWWWAuthenticate(header)
	if err != nil {
		return challenge{}
	}
	for _, c := range list {
		if c.Scheme == "bearer" {
			return challenge{ResourceMetadata: c.Params["resource_metadata"], Scope: c.Params["scope"], Error: c.Params["error"]}
		}
	}
	return challenge{}
}

// authServer is what discovery found: the resource Studio asks tokens for, the scopes to ask
// for, and the authorization server that issues them.
type authServer struct {
	Resource         string
	ResourceMetadata string
	Scopes           []string
	Issuer           string
	Meta             asMetadata
}

// asMetadata is the part of an authorization server's metadata Studio uses, and keeps.
type asMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	RevocationEndpoint    string   `json:"revocation_endpoint,omitempty"`
	ScopesSupported       []string `json:"scopes_supported,omitempty"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported,omitempty"`
	TokenAuthMethods      []string `json:"token_endpoint_auth_methods_supported,omitempty"`
	IssParameter          bool     `json:"authorization_response_iss_parameter_supported,omitempty"`
}

type resourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// checkOAuthURL refuses a URL Studio must not fetch or send the user to: anything but https,
// credentials or a fragment in it, and a host that is localhost or a private address. A name
// that resolves to a private address is refused by the public dialer when it connects.
func checkOAuthURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%q is no URL", raw)
	}
	switch {
	case u.Scheme != "https":
		return nil, fmt.Errorf("%s isn't https", raw)
	case u.Host == "" || u.User != nil || u.Fragment != "" || u.RawFragment != "":
		return nil, fmt.Errorf("%s isn't a plain https URL", raw)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, fmt.Errorf("%s points at a private address", raw)
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && !policy.Public(ip) {
		return nil, fmt.Errorf("%s points at a private address", raw)
	}
	return u, nil
}

// oauthClient reaches authorization servers and metadata as Studio reaches the servers: public
// addresses only. It follows no redirect.
func (s *Service) oauthClient() *http.Client {
	base := defaultTransport
	if s.HTTPClient != nil && s.HTTPClient.Transport != nil {
		base = s.HTTPClient.Transport
	}
	return &http.Client{Transport: base, Timeout: oauthTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// readCapped reads an answer of at most maxMetadata.
func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxMetadata+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxMetadata {
		return nil, fmt.Errorf("the answer is larger than %d KiB", maxMetadata>>10)
	}
	return b, nil
}

// getJSON fetches a metadata document. A status other than 200 comes back without an error,
// for the caller to try the next URL.
func (s *Service) getJSON(ctx context.Context, raw string, v any) (int, error) {
	u, err := checkOAuthURL(raw)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sandbox-studio/"+version.Version)
	resp, err := s.oauthClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	b, err := readCapped(resp.Body)
	if err != nil {
		return resp.StatusCode, fmt.Errorf("%s: %w", raw, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return resp.StatusCode, fmt.Errorf("%s: %w", raw, err)
	}
	return resp.StatusCode, nil
}

// probe asks a server without credentials, for the 401 that says how to sign in. An answer
// that isn't a 401 has no challenge.
func (s *Service) probe(ctx context.Context, e endpoint) challenge {
	ctx, cancel := context.WithTimeout(ctx, oauthTimeout)
	defer cancel()
	var req *http.Request
	var err error
	if e.Kind == "sse" {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, e.URL, nil)
		if err == nil {
			req.Header.Set("Accept", "text/event-stream")
		}
	} else {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"sandbox-studio","version":%q}}}`, version.Version)
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, e.URL, bytes.NewReader([]byte(body)))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
		}
	}
	if err != nil {
		return challenge{}
	}
	for k, v := range e.Headers {
		req.Header[k] = slices.Clone(v)
	}
	req.Header.Set("User-Agent", "sandbox-studio/"+version.Version)
	resp, err := s.oauthClient().Do(req)
	if err != nil {
		return challenge{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return challenge{}
	}
	return parseChallenge(resp.Header.Values("WWW-Authenticate"))
}

// discover finds the authorization server of the server at serverURL from its challenge.
func (s *Service) discover(ctx context.Context, serverURL string, ch challenge) (authServer, error) {
	su, err := url.Parse(serverURL)
	if err != nil || su.Scheme != "https" || su.Host == "" {
		return authServer{}, fmt.Errorf("Studio signs in only to a server reached over https, not %s", serverURL)
	}
	origin := su.Scheme + "://" + su.Host
	var candidates []string
	if ch.ResourceMetadata != "" {
		// The server's own pointer is the only one used when it gives one.
		candidates = []string{ch.ResourceMetadata}
	} else {
		if p := strings.TrimSuffix(su.EscapedPath(), "/"); p != "" {
			candidates = append(candidates, origin+"/.well-known/oauth-protected-resource"+p)
		}
		candidates = append(candidates, origin+"/.well-known/oauth-protected-resource")
	}
	var prm resourceMetadata
	found := ""
	for _, c := range candidates {
		code, err := s.getJSON(ctx, c, &prm)
		if err != nil {
			return authServer{}, fmt.Errorf("the protected resource metadata: %w", err)
		}
		if code == http.StatusOK {
			found = c
			break
		}
		if ch.ResourceMetadata != "" {
			return authServer{}, fmt.Errorf("the protected resource metadata at %s answered HTTP %d", c, code)
		}
	}
	if found == "" {
		return authServer{}, errNoMetadata
	}
	if !resourceCovers(prm.Resource, su) {
		return authServer{}, fmt.Errorf("the protected resource metadata is for %q, not for %s", prm.Resource, serverURL)
	}
	if len(prm.AuthorizationServers) == 0 {
		return authServer{}, errors.New("the protected resource metadata names no authorization server")
	}
	out := authServer{Resource: prm.Resource, ResourceMetadata: found, Scopes: prm.ScopesSupported}
	if ch.Scope != "" {
		out.Scopes = strings.Fields(ch.Scope)
	}
	out.Issuer, out.Meta, err = s.authServerMetadata(ctx, prm.AuthorizationServers[0])
	return out, err
}

// resourceCovers tells whether a protected resource metadata's resource is the server's URL or
// a part of its origin above it, so that a token for it is a token for this server only.
func resourceCovers(resource string, server *url.URL) bool {
	r, err := url.Parse(resource)
	if err != nil || r.Fragment != "" || r.User != nil || !strings.EqualFold(r.Scheme, server.Scheme) || !strings.EqualFold(r.Host, server.Host) {
		return false
	}
	rp, sp := strings.TrimSuffix(r.EscapedPath(), "/"), strings.TrimSuffix(server.EscapedPath(), "/")
	return rp == "" || sp == rp || strings.HasPrefix(sp, rp+"/")
}

// authServerMetadata fetches an authorization server's metadata from the well-known URLs in
// the order MCP's spec gives, and checks it: the issuer it names must be the one asked for
// (RFC 8414 section 3.3), its endpoints https on public hosts, and PKCE with S256 offered.
func (s *Service) authServerMetadata(ctx context.Context, issuer string) (string, asMetadata, error) {
	iu, err := checkOAuthURL(issuer)
	if err != nil {
		return "", asMetadata{}, fmt.Errorf("the authorization server: %w", err)
	}
	if iu.RawQuery != "" {
		return "", asMetadata{}, fmt.Errorf("the authorization server %s has a query", issuer)
	}
	origin := iu.Scheme + "://" + iu.Host
	var urls []string
	if p := strings.TrimSuffix(iu.EscapedPath(), "/"); p != "" {
		urls = []string{origin + "/.well-known/oauth-authorization-server" + p, origin + "/.well-known/openid-configuration" + p,
			origin + p + "/.well-known/openid-configuration"}
	} else {
		urls = []string{origin + "/.well-known/oauth-authorization-server", origin + "/.well-known/openid-configuration"}
	}
	for _, u := range urls {
		var m asMetadata
		code, err := s.getJSON(ctx, u, &m)
		if err != nil {
			return "", asMetadata{}, fmt.Errorf("the authorization server's metadata: %w", err)
		}
		if code != http.StatusOK {
			continue
		}
		// The issuer must be the one the metadata was asked for, or a client could be sent to
		// another server's endpoints. A trailing slash is all that may differ.
		if m.Issuer != issuer && strings.TrimSuffix(m.Issuer, "/") != strings.TrimSuffix(issuer, "/") {
			return "", asMetadata{}, fmt.Errorf("the authorization server's metadata names issuer %q, not %q", m.Issuer, issuer)
		}
		if err := checkMetadata(&m); err != nil {
			return "", asMetadata{}, err
		}
		return m.Issuer, m, nil
	}
	return "", asMetadata{}, fmt.Errorf("the authorization server %s publishes no metadata", issuer)
}

// checkMetadata checks the endpoints Studio uses and drops an optional one it won't.
func checkMetadata(m *asMetadata) error {
	for name, u := range map[string]string{"authorization": m.AuthorizationEndpoint, "token": m.TokenEndpoint} {
		if u == "" {
			return fmt.Errorf("the authorization server names no %s endpoint", name)
		}
		if _, err := checkOAuthURL(u); err != nil {
			return fmt.Errorf("the authorization server's %s endpoint: %w", name, err)
		}
	}
	if _, err := checkOAuthURL(m.RegistrationEndpoint); m.RegistrationEndpoint != "" && err != nil {
		m.RegistrationEndpoint = ""
	}
	if _, err := checkOAuthURL(m.RevocationEndpoint); m.RevocationEndpoint != "" && err != nil {
		m.RevocationEndpoint = ""
	}
	if !slices.Contains(m.CodeChallengeMethods, "S256") {
		return errors.New("the authorization server doesn't offer PKCE with S256, which MCP requires, so Studio won't sign in to it")
	}
	return nil
}
