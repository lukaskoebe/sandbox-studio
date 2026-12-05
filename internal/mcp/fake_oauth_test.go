package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeAuth is an authorization server at https://auth.test and an MCP server it protects at
// https://tracker.test/mcp, over TLS on one loopback listener that Studio's test transport
// dials for every name. The MCP server's admin tool wants scope admin (step-up).
type fakeAuth struct {
	t   *testing.T
	srv *httptest.Server
	h   http.Handler

	mu         sync.Mutex
	issuer     string // what its metadata names as issuer
	prm        string // where the 401 points for the resource metadata
	prmAS      string // the authorization server the resource metadata names
	issParam   bool   // it sends iss in the reply (RFC 9207)
	noDCR      bool
	expiresIn  int
	clients    map[string]fakeClient
	codes      map[string]fakeCode
	access     map[string]string // token → scopes
	refresh    map[string]string // token → scopes
	refuse     bool              // refuses every refresh: the grant was revoked
	revoked    []string
	registered int
	refreshes  int
	bearers    []string // the Authorization headers the MCP server got
}

type fakeClient struct{ redirect, secret string }

type fakeCode struct{ client, redirect, challenge, resource, scope string }

func newFakeAuth(t *testing.T) *fakeAuth {
	f := &fakeAuth{t: t, issuer: "https://auth.test", prm: "https://tracker.test/.well-known/oauth-protected-resource/mcp", prmAS: "https://auth.test",
		issParam: true, expiresIn: 3600, clients: map[string]fakeClient{}, codes: map[string]fakeCode{}, access: map[string]string{}, refresh: map[string]string{}}
	f.h = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return f.server() },
		&sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// client reaches the fake for every name, trusting its certificate.
func (f *fakeAuth) client() *http.Client {
	tr := f.srv.Client().Transport.(*http.Transport).Clone()
	addr := f.srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	tr.TLSClientConfig = tr.TLSClientConfig.Clone()
	tr.TLSClientConfig.ServerName = "example.com" // the name httptest's certificate is for
	tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	return &http.Client{Transport: tr}
}

func (f *fakeAuth) set(fn func(f *fakeAuth)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeAuth) server() *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "tracker", Version: "1"}, nil)
	obj := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	for _, name := range []string{"search", "admin"} {
		s.AddTool(&sdk.Tool{Name: name, Description: "Does " + name + ".", InputSchema: obj, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				return textResult(name + " done"), nil
			})
	}
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAuth) serve(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.Host)
	if host == "" {
		host = r.Host
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch host + " " + r.Method + " " + r.URL.Path {
	case "tracker.test GET /.well-known/oauth-protected-resource/mcp":
		writeJSON(w, 200, map[string]any{"resource": "https://tracker.test/mcp", "authorization_servers": []string{f.prmAS}, "scopes_supported": []string{"tracker:read"}})
	case "auth.test GET /.well-known/oauth-authorization-server":
		meta := map[string]any{"issuer": f.issuer, "authorization_endpoint": "https://auth.test/authorize", "token_endpoint": "https://auth.test/token",
			"revocation_endpoint": "https://auth.test/revoke", "code_challenge_methods_supported": []string{"S256"},
			"scopes_supported": []string{"tracker:read", "admin", "offline_access"}, "authorization_response_iss_parameter_supported": f.issParam}
		if !f.noDCR {
			meta["registration_endpoint"] = "https://auth.test/register"
		}
		writeJSON(w, 200, meta)
	case "auth.test POST /register":
		var in struct {
			RedirectURIs []string `json:"redirect_uris"`
			AppType      string   `json:"application_type"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.RedirectURIs) != 1 || in.AppType != "native" || in.AuthMethod != "none" {
			writeJSON(w, 400, map[string]string{"error": "invalid_client_metadata"})
			return
		}
		f.registered++
		id := fmt.Sprintf("client-%d", f.registered)
		f.clients[id] = fakeClient{redirect: in.RedirectURIs[0]}
		writeJSON(w, 201, map[string]string{"client_id": id})
	case "auth.test POST /token":
		f.token(w, r)
	case "auth.test POST /revoke":
		_ = r.ParseForm()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		delete(f.access, r.PostForm.Get("token"))
		delete(f.refresh, r.PostForm.Get("token"))
		w.WriteHeader(200)
	case "tracker.test POST /mcp", "tracker.test GET /mcp", "tracker.test DELETE /mcp":
		f.serveMCP(w, r)
	default:
		http.NotFound(w, r)
	}
}

// serveMCP wants a token it issued; admin wants scope admin. Called with f.mu held.
func (f *fakeAuth) serveMCP(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	f.bearers = append(f.bearers, auth)
	scopes, ok := f.access[strings.TrimPrefix(auth, "Bearer ")]
	if !strings.HasPrefix(auth, "Bearer ") || !ok {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q, scope="tracker:read"`, f.prm))
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	if bytes.Contains(body, []byte(`"name":"admin"`)) && !slices.Contains(strings.Fields(scopes), "admin") {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope="tracker:read admin", resource_metadata=%q`, f.prm))
		http.Error(w, "more scope", http.StatusForbidden)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	f.mu.Unlock()
	defer f.mu.Lock()
	f.h.ServeHTTP(w, r)
}

// token is the token endpoint. Called with f.mu held.
func (f *fakeAuth) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	q := r.PostForm
	clientID := q.Get("client_id")
	if id, secret, ok := r.BasicAuth(); ok {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
		if c, known := f.clients[id]; !known || c.secret != secret {
			writeJSON(w, 401, map[string]string{"error": "invalid_client"})
			return
		}
		clientID = id
	}
	issue := func(scope string) {
		at, rt := "at-"+randomToken(), "rt-"+randomToken()
		f.access[at], f.refresh[rt] = scope, scope
		writeJSON(w, 200, map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": f.expiresIn, "refresh_token": rt, "scope": scope})
	}
	switch q.Get("grant_type") {
	case "authorization_code":
		c, ok := f.codes[q.Get("code")]
		delete(f.codes, q.Get("code"))
		sum := sha256.Sum256([]byte(q.Get("code_verifier")))
		if !ok || c.client != clientID || c.redirect != q.Get("redirect_uri") || c.resource != q.Get("resource") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant", "error_description": "code " + q.Get("code") + " verifier " + q.Get("code_verifier")})
			return
		}
		issue(c.scope)
	case "refresh_token":
		scope, ok := f.refresh[q.Get("refresh_token")]
		if f.refuse || !ok || q.Get("resource") != "https://tracker.test/mcp" {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		f.refreshes++
		delete(f.refresh, q.Get("refresh_token"))
		issue(scope)
	default:
		writeJSON(w, 400, map[string]string{"error": "unsupported_grant_type"})
	}
}

// authorize is the user's browser at the authorization endpoint, which agrees at once: it
// returns where the provider sends the browser back.
func (f *fakeAuth) authorize(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || u.Host != "auth.test" || u.Path != "/authorize" {
		t.Fatalf("sent to %s", raw)
	}
	q := u.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.clients[q.Get("client_id")]
	if !ok || c.redirect != q.Get("redirect_uri") || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("resource") != "https://tracker.test/mcp" || q.Get("state") == "" {
		t.Fatalf("authorization request %s (clients %v)", raw, f.clients)
	}
	code := "code-" + randomToken()
	f.codes[code] = fakeCode{client: q.Get("client_id"), redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"),
		resource: q.Get("resource"), scope: q.Get("scope")}
	back := url.Values{"code": {code}, "state": {q.Get("state")}}
	if f.issParam {
		back.Set("iss", f.issuer)
	}
	return q.Get("redirect_uri") + "?" + back.Encode()
}

// expire makes every access token unknown, as if they all ran out.
func (f *fakeAuth) expire() {
	f.set(func(f *fakeAuth) { f.access = map[string]string{} })
}

// tokens are every token it issued, still valid or not.
func (f *fakeAuth) tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, b := range f.bearers {
		if t := strings.TrimPrefix(b, "Bearer "); t != "" && t != b {
			out = append(out, t)
		}
	}
	for t := range f.refresh {
		out = append(out, t)
	}
	return append(out, f.revoked...)
}

// newOAuthFixture is a Studio with one computer whose MCP client reaches the fake, and a log.
func newOAuthFixture(t *testing.T, fa *fakeAuth) (*fixture, *bytes.Buffer) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "blub", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	vault := &fakeVault{st: st, values: map[string]string{}}
	svc := &Service{Store: st, Vault: vault, HTTPClient: fa.client(), Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	f := &fixture{t: t, ctx: ctx, st: st, vault: vault, svc: svc, sb: sb}
	f.agent = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sb, err := st.LookupSandbox(r.Context(), sb.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		svc.serve(sb).ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		f.agent.CloseClientConnections()
		f.agent.Close()
		svc.Close()
		fa.srv.CloseClientConnections()
	})
	return f, &logs
}
