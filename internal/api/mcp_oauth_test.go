package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
)

// oauthUpstream is an authorization server at https://auth.test and an MCP server it protects
// at https://notes.test/mcp, on one TLS listener the returned client dials for every name. Its
// authorize turns an authorization request into the address the browser comes back to.
func oauthUpstream(t *testing.T) (client *http.Client, authorize func(raw string) string, issued func() []string) {
	var mu sync.Mutex
	codes := map[string]string{} // code → PKCE challenge
	tokens := map[string]bool{}
	var all []string
	mcpH := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		s := sdk.NewServer(&sdk.Implementation{Name: "notes", Version: "1"}, nil)
		s.AddTool(&sdk.Tool{Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`), Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				return &sdk.CallToolResult{}, nil
			})
		return s
	}, &sdk.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true})
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(r.Host, ":")
		mu.Lock()
		defer mu.Unlock()
		switch host + " " + r.URL.Path {
		case "notes.test /.well-known/oauth-protected-resource/mcp":
			reply(w, 200, map[string]any{"resource": "https://notes.test/mcp", "authorization_servers": []string{"https://auth.test"}})
		case "auth.test /.well-known/oauth-authorization-server":
			reply(w, 200, map[string]any{"issuer": "https://auth.test", "authorization_endpoint": "https://auth.test/authorize",
				"token_endpoint": "https://auth.test/token", "registration_endpoint": "https://auth.test/register", "code_challenge_methods_supported": []string{"S256"}})
		case "auth.test /register":
			reply(w, 201, map[string]string{"client_id": "c1"})
		case "auth.test /token":
			_ = r.ParseForm()
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if codes[r.PostForm.Get("code")] != base64.RawURLEncoding.EncodeToString(sum[:]) {
				reply(w, 400, map[string]string{"error": "invalid_grant"})
				return
			}
			delete(codes, r.PostForm.Get("code"))
			at := "token-" + r.PostForm.Get("code")
			tokens[at] = true
			all = append(all, at)
			reply(w, 200, map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 3600})
		case "notes.test /mcp":
			if !tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://notes.test/.well-known/oauth-protected-resource/mcp"`)
				http.Error(w, "sign in", http.StatusUnauthorized)
				return
			}
			mu.Unlock()
			defer mu.Lock()
			mcpH.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, srv.Listener.Addr().String())
	}
	tr.TLSClientConfig = tr.TLSClientConfig.Clone()
	tr.TLSClientConfig.ServerName = "example.com"
	authorize = func(raw string) string {
		u, _ := url.Parse(raw)
		q := u.Query()
		mu.Lock()
		defer mu.Unlock()
		code := "code" + q.Get("state")[:8]
		codes[code] = q.Get("code_challenge")
		return q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	}
	issued = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), all...)
	}
	return &http.Client{Transport: tr}, authorize, issued
}

// TestMCPLogin: a server that asks for OAuth is set up waiting for a sign-in; Sign in answers
// with the provider's address and a cookie for this browser; the callback finishes the sign-in
// in that browser only, and no token is ever in an answer.
func TestMCPLogin(t *testing.T) {
	h, s := newTestServer(t)
	client, authorize, issued := oauthUpstream(t)
	s.MCP = &mcp.Service{Store: s.Store, Vault: s.Vault, Bus: s.Bus, Log: s.Log, HTTPClient: client}
	t.Cleanup(s.MCP.Close)
	env, err := s.Store.CreateEnvironment(context.Background(), "work")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID
	rec := do(h, "POST", base+"/mcp", `{"json":"{\"mcpServers\":{\"notes\":{\"type\":\"http\",\"url\":\"https://notes.test/mcp\"}}}"}`)
	var v MCPServerView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusCreated || v.Auth != "oauth" || v.Status != "needs-login" ||
		v.Login == nil || v.Login.SignedIn {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "POST", base+"/mcp/"+v.ID+"/test", ""); !strings.Contains(rec.Body.String(), `"login":true`) {
		t.Fatalf("test: %s", rec.Body)
	}

	rec = do(h, "POST", base+"/mcp/"+v.ID+"/login", "", "Cookie", "studio_session=s1")
	var start mcp.LoginStart
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || rec.Code != 200 || start.RedirectURI != "http://localhost:7878/oauth/mcp/callback" {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	cookie := rec.Header().Get("Set-Cookie")
	if !strings.HasPrefix(cookie, mcp.LoginCookie+"=") || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Lax") {
		t.Fatalf("cookie %q", cookie)
	}
	back := authorize(start.URL)

	// The callback in another browser, without the cookie, is refused and uses the state up.
	rec = do(h, "GET", back, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "another browser") || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("callback without the cookie: %d %s", rec.Code, rec.Body)
	}
	browser := strings.Split(cookie, ";")[0]
	rec = do(h, "POST", base+"/mcp/"+v.ID+"/login", "", "Cookie", "studio_session=s1; "+browser)
	_ = json.Unmarshal(rec.Body.Bytes(), &start)
	if rec.Header().Get("Set-Cookie") != cookie {
		t.Fatalf("a second sign-in got another cookie: %q", rec.Header().Get("Set-Cookie"))
	}
	back = authorize(start.URL)
	rec = do(h, "GET", back, "", "Cookie", browser)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Signed in to notes") || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "GET", base+"/mcp/"+v.ID, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || v.Status != "ready" || v.Login == nil || !v.Login.SignedIn || v.Tools.Allow != 1 {
		t.Fatalf("after the sign-in: %s", rec.Body)
	}
	for _, tok := range issued() {
		if strings.Contains(rec.Body.String(), tok) {
			t.Fatalf("token in %s", rec.Body)
		}
	}
	// The secret holding the tokens is listed, without its value.
	rec = do(h, "GET", base+"/secrets", "")
	if !strings.Contains(rec.Body.String(), "MCP_NOTES_LOGIN") {
		t.Fatalf("secrets: %s", rec.Body)
	}
	for _, tok := range issued() {
		if strings.Contains(rec.Body.String(), tok) {
			t.Fatalf("token in %s", rec.Body)
		}
	}

	// A paste from another session is refused.
	rec = do(h, "POST", base+"/mcp/"+v.ID+"/login", "", "Cookie", "studio_session=s1")
	_ = json.Unmarshal(rec.Body.Bytes(), &start)
	pasted, _ := json.Marshal(map[string]string{"url": authorize(start.URL)})
	if rec := do(h, "POST", base+"/mcp/"+v.ID+"/login/"+start.Attempt+"/paste", string(pasted), "Cookie", "studio_session=s2"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("paste from another session: %d %s", rec.Code, rec.Body)
	}

	// From a paired phone over TLS: paste mode with Studio's loopback callback, since the remote
	// listener serves none, and the paste must come from the same device.
	phone := func(id string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.TLS = &tls.ConnectionState{}
			h.ServeHTTP(w, r.WithContext(remote.WithDevice(r.Context(), remote.Device{ID: id})))
		})
	}
	rec = do(phone("d1"), "POST", base+"/mcp/"+v.ID+"/login", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &start); err != nil || rec.Code != 200 || start.Mode != "paste" ||
		start.RedirectURI != "http://127.0.0.1:7878/oauth/mcp/callback" {
		t.Fatalf("login from a phone: %d %s", rec.Code, rec.Body)
	}
	pasted, _ = json.Marshal(map[string]string{"url": authorize(start.URL)})
	if rec := do(phone("d2"), "POST", base+"/mcp/"+v.ID+"/login/"+start.Attempt+"/paste", string(pasted)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("paste from another device: %d %s", rec.Code, rec.Body)
	}
	rec = do(phone("d1"), "POST", base+"/mcp/"+v.ID+"/login", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &start)
	pasted, _ = json.Marshal(map[string]string{"url": authorize(start.URL)})
	if rec := do(phone("d1"), "POST", base+"/mcp/"+v.ID+"/login/"+start.Attempt+"/paste", string(pasted)); rec.Code != 200 {
		t.Fatalf("paste from the phone: %d %s", rec.Code, rec.Body)
	}

	rec = do(h, "DELETE", base+"/mcp/"+v.ID+"/login", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || v.Status != "needs-login" || v.Login.SignedIn {
		t.Fatalf("sign out: %d %s", rec.Code, rec.Body)
	}
}
