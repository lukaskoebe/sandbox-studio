//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A local server that signs in as its own program does (docs/mcp.md#signing-in-to-a-local-server):
// the scripted server of a package whose name holds -login has an account tool. Called
// without a sign-in, it registers a client with a loopback redirect at the fake authorization
// server (oauth.go), listens on that port of the VM's loopback, and runs open-url with the
// authorize page, as xdg-open would, then answers that the user must sign in. The answer that
// reaches the port, replayed by Studio, is exchanged for a token with PKCE, which the program
// keeps "in the home": it outlives the process and a reinstall, and mcp-forget clears it. A
// package whose name ends in -device also prints a device code to stderr, as gh or az do.

// loginPortBase is the first loopback port a login server listens on.
const loginPortBase = 43100

// startLogin begins a sign-in for a server's process for computer, as its program would.
func (g *Guest) startLogin(server, computer string) error {
	g.mu.Lock()
	up, sess := g.upstream, g.sess
	port := loginPortBase + len(g.loopback)
	g.mu.Unlock()
	if up == nil || sess == nil {
		return errors.New("no authorization server")
	}
	redirect := fmt.Sprintf("http://localhost:%d/callback", port)
	client := up.registerClient(redirect)
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	state := base64.RawURLEncoding.EncodeToString(b[:8])
	resource := "https://" + OAuthMCPHost + "/mcp"
	authorize := oauthIssuer + "/authorize?" + url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "state": {state},
		"resource": {resource}}.Encode()
	g.mu.Lock()
	if g.loopback == nil {
		g.loopback = map[int]func(*http.Request) (int, string){}
	}
	g.loopback[port] = func(r *http.Request) (int, string) {
		q := r.URL.Query()
		if r.URL.Path != "/callback" || q.Get("state") != state {
			return http.StatusBadRequest, "<h1>Wrong sign-in</h1><p>The state doesn't match.</p>"
		}
		token, err := up.redeem(client, redirect, q.Get("code"), verifier, resource)
		if err != nil {
			return http.StatusBadRequest, "<h1>Sign-in failed</h1><p>" + err.Error() + "</p>"
		}
		g.mu.Lock()
		if g.logins == nil {
			g.logins = map[string]string{}
		}
		g.logins[server] = token
		g.mu.Unlock()
		return http.StatusOK, "<html><body><h1>Signed in</h1><p>You can close this window.</p></body></html>"
	}
	g.mu.Unlock()
	params, _ := json.Marshal(agentproto.MCPOpenURL{URL: authorize})
	reply, err := call(sess, agentproto.Call{Method: agentproto.MCPOpenURLMethod, Params: params, MCP: server + "/" + computer})
	if err == nil && reply.Error != "" {
		err = errors.New(reply.Error)
	}
	return err
}

// loginOf is the token a server's program keeps, "" before a sign-in.
func (g *Guest) loginOf(server string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.logins[server]
}

// serveLoopback answers HTTP requests on a tcp stream to a login port.
func serveLoopback(st net.Conn, br *bufio.Reader, answer func(*http.Request) (int, string)) error {
	st.SetDeadline(time.Now().Add(30 * time.Second))
	req, err := http.ReadRequest(br)
	if err != nil {
		return err
	}
	status, body := answer(req)
	_, err = fmt.Fprintf(st, "HTTP/1.1 %d %s\r\nContent-Type: text/html\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(body), body)
	return err
}

// serveMCPForget answers mcp-forget: the program's sign-in is gone from the home.
func (g *Guest) serveMCPForget(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPForget
	if err := agentproto.ReadJSONLine(br, &req); err != nil {
		return err
	}
	if err := req.Check(); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	for _, p := range g.procs {
		if p.Server == req.Server && p.Running {
			g.mu.Unlock()
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: "a process of the server still runs"})
		}
	}
	delete(g.logins, req.Server)
	g.mu.Unlock()
	return agentproto.WriteJSONLine(st, struct{}{})
}

// registerClient registers a client with redirect at the fake authorization server, as a
// program does with dynamic client registration.
func (u *Upstream) registerClient(redirect string) string {
	o := &u.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	o.init()
	id := o.next("client")
	o.clients[id] = redirect
	return id
}

// redeem exchanges a code for an access token, as the token endpoint does.
func (u *Upstream) redeem(client, redirect, code, verifier, resource string) (string, error) {
	o := &u.oauth
	o.mu.Lock()
	defer o.mu.Unlock()
	o.init()
	c, ok := o.codes[code]
	delete(o.codes, code)
	sum := sha256.Sum256([]byte(verifier))
	if !ok || c.client != client || c.redirect != redirect || c.resource != resource || base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
		return "", errors.New("invalid_grant")
	}
	access := o.next("access")
	o.access[access] = true
	o.issued++
	return access, nil
}

// accountTool answers the login server's account tool.
func (g *Guest) accountTool(_ context.Context, server, computer string) string {
	if tok := g.loginOf(server); tok != "" {
		return "signed in with token " + tok
	}
	if err := g.startLogin(server, computer); err != nil {
		return "not signed in, and the sign-in didn't start: " + err.Error()
	}
	return "not signed in: Studio asked the user to sign in"
}
