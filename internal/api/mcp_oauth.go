package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html/template"
	"net"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
	"github.com/lukaskoebe/sandbox-studio/internal/remote"
	"github.com/lukaskoebe/sandbox-studio/internal/webauth"
)

// The OAuth sign-in to a remote MCP server (docs/mcp.md#signing-in). Sign in answers with the
// provider's address, which the page opens in a new tab, and a cookie that binds the sign-in
// to this browser. The provider sends the browser back to GET /oauth/mcp/callback, outside
// /api: Studio's session cookie is SameSite=Strict, so a navigation from the provider's site
// doesn't carry it, and the state, single use, and the cookie stand in for it.

// mcpLoginIn is a request about a server's sign-in, with the browser's address of Studio and
// its cookies.
type mcpLoginIn struct {
	Env     string `path:"env" doc:"Environment ID"`
	ID      string `path:"id" doc:"MCP server ID"`
	scheme  string
	host    string
	session string
	browser string
}

func (in *mcpLoginIn) Resolve(ctx huma.Context) []error {
	in.scheme = "http"
	if ctx.TLS() != nil {
		in.scheme = "https"
	}
	in.host = ctx.Host()
	in.session, in.browser = requestCookies(ctx.Header("Cookie"))
	return nil
}

// loginSession is what binds a paste to who started the sign-in: the Studio session on the
// host, or the paired device on the remote listener, which has no Studio session.
func loginSession(ctx context.Context, session string) string {
	if d, ok := remote.DeviceFrom(ctx); ok {
		return "device:" + d.ID
	}
	return session
}

// loopbackCallback is Studio's callback on its loopback address: what a device's sign-in
// names, so that the provider sees the redirect of a sign-in on the host.
func (s *Server) loopbackCallback() string {
	_, port, _ := net.SplitHostPort(s.Addr)
	return "http://" + net.JoinHostPort("127.0.0.1", port) + mcp.CallbackPath
}

func requestCookies(header string) (session, browser string) {
	cookies, err := http.ParseCookie(header)
	if err != nil {
		return "", ""
	}
	for _, c := range cookies {
		switch c.Name {
		case webauth.SessionCookie:
			session = c.Value
		case mcp.LoginCookie:
			browser = c.Value
		}
	}
	return session, browser
}

// mcpPasteIn is the address the browser ended on, for a sign-in Studio can't receive.
type mcpPasteIn struct {
	Env     string `path:"env" doc:"Environment ID"`
	ID      string `path:"id" doc:"MCP server ID"`
	Attempt string `path:"attempt" doc:"The sign-in's ID, from startMCPLogin"`
	Body    struct {
		URL string `json:"url" maxLength:"8192" doc:"The address the browser ended on after the provider's page"`
	}
	session string
}

func (in *mcpPasteIn) Resolve(ctx huma.Context) []error {
	in.session, _ = requestCookies(ctx.Header("Cookie"))
	return nil
}

// mcpLoginError maps a sign-in that couldn't start or finish to 422, with why.
func mcpLoginError(err error) error {
	if errors.Is(err, mcp.ErrLogin) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return mcpError(err)
}

func (s *Server) registerMCPLogin(api huma.API, tags []string) {
	type startOut struct {
		SetCookie string `header:"Set-Cookie"`
		Body      mcp.LoginStart
	}
	huma.Register(api, huma.Operation{
		OperationID: "startMCPLogin", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/login", Tags: tags,
		Description: "Starts an OAuth sign-in to a remote server: Studio finds its authorization server, registers itself at the server's own registration endpoint unless the user set a client ID, and answers with the provider's address to open in a new tab. " +
			"The provider sends the browser back to Studio's callback, which finishes the sign-in, or for a redirect URI of the user's own the user pastes the address it ended on (pasteMCPLogin). Only the user starts a sign-in.",
	}, func(ctx context.Context, in *mcpLoginIn) (*startOut, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		browser := in.browser
		if browser == "" {
			b := make([]byte, 32)
			_, _ = rand.Read(b)
			browser = base64.RawURLEncoding.EncodeToString(b)
		}
		req := mcp.LoginRequest{RedirectURI: in.scheme + "://" + in.host + mcp.CallbackPath, Browser: browser, Session: loginSession(ctx, in.session)}
		if _, ok := remote.DeviceFrom(ctx); ok {
			// The remote listener serves no callback. The provider sends the phone to its own
			// localhost, where nothing answers, and the owner pastes that address back.
			req.RedirectURI, req.Paste = s.loopbackCallback(), true
		}
		start, err := svc.StartLogin(ctx, s.Vault, m, req)
		if err != nil {
			return nil, mcpLoginError(err)
		}
		cookie := &http.Cookie{Name: mcp.LoginCookie, Value: browser, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 12 * 60 * 60}
		return &startOut{SetCookie: cookie.String(), Body: start}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "pasteMCPLogin", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/login/{attempt}/paste", Tags: tags,
		Description: "Finishes a sign-in from the address the browser ended on, when the provider sent it somewhere Studio can't receive. The same checks apply as at the callback: the state, the redirect URI exactly, the issuer and PKCE.",
	}, func(ctx context.Context, in *mcpPasteIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		at, q, err := mcp.ParsePasted(in.Body.URL)
		if err != nil {
			return nil, mcpLoginError(err)
		}
		done, err := svc.FinishLogin(ctx, s.Vault, mcp.LoginReply{At: at, Query: q, Attempt: in.Attempt, Session: loginSession(ctx, in.session)})
		if err != nil {
			return nil, mcpLoginError(err)
		}
		if done.ID != m.ID {
			return nil, huma.Error422UnprocessableEntity("the address belongs to another server's sign-in")
		}
		v, err := s.mcpView(ctx, done)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	type replayOut struct {
		Body struct {
			mcp.ReplayResult
			Server MCPServerView `json:"server"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "replayMCPLogin", Method: http.MethodPost, Path: "/api/environments/{env}/mcp/{id}/login/{attempt}/replay", Tags: tags,
		Description: "Hands the address the user's browser ended on to a package server's program that asked for a sign-in: Studio sends a GET of its exact path and query to the loopback port the program waits on, in its broker VM, and answers with how the program took it. " +
			"Only an http address on localhost or 127.0.0.1, on that port and the redirect URI's path, is replayed, while the sign-in lasts and the program's process runs.",
	}, func(ctx context.Context, in *mcpPasteIn) (*replayOut, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		res, err := svc.Replay(ctx, m, in.Attempt, in.Body.URL)
		if err != nil {
			return nil, mcpLoginError(err)
		}
		out := &replayOut{}
		out.Body.ReplayResult = res
		if m, err = s.Store.MCPServer(ctx, m.EnvironmentID, m.ID); err != nil {
			return nil, apiError(err)
		}
		out.Body.Server, err = s.mcpView(ctx, m)
		return out, apiError(err)
	})

	type signOutIn struct {
		Env   string `path:"env" doc:"Environment ID"`
		ID    string `path:"id" doc:"MCP server ID"`
		Reset bool   `query:"reset" doc:"For a package server: reset its broker VM's home instead of removing the files its server.json names"`
	}
	huma.Register(api, huma.Operation{
		OperationID: "signOutMCPServer", Method: http.MethodDelete, Path: "/api/environments/{env}/mcp/{id}/login", Tags: tags,
		Description: "Signs out of a server: Studio revokes the tokens where the provider offers revocation and deletes them. Agents can't use the server until the user signs in again. " +
			"For a package server, whose program keeps its own sign-in in its broker VM, Studio stops its processes and removes the files its server.json names, or with reset empties the VM's home and seeds it again as the image left it. The install stays.",
	}, func(ctx context.Context, in *signOutIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		if mcp.IsPackage(m) {
			m, err = svc.ForgetSignIn(ctx, m, in.Reset)
		} else {
			m, err = svc.SignOut(ctx, s.Vault, m)
		}
		if err != nil {
			return nil, mcpLoginError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})

	type clientIn struct {
		Env  string `path:"env" doc:"Environment ID"`
		ID   string `path:"id" doc:"MCP server ID"`
		Body struct {
			ClientID     string  `json:"clientId" maxLength:"500" doc:"A client the user registered with the provider; empty has Studio register itself at the server's registration endpoint"`
			ClientSecret *string `json:"clientSecret,omitempty" maxLength:"4096" doc:"The client's secret, kept as a studio-only secret; absent keeps the stored one, empty removes it"`
			RedirectURI  string  `json:"redirectUri,omitempty" maxLength:"2000" doc:"The client's own redirect URI when the provider won't take Studio's callback: the sign-in ends with a paste"`
			Scopes       string  `json:"scopes,omitempty" maxLength:"2000" doc:"Scopes to ask for instead of the ones the server's metadata names, space separated"`
		}
	}
	huma.Register(api, huma.Operation{
		OperationID: "setMCPLoginClient", Method: http.MethodPut, Path: "/api/environments/{env}/mcp/{id}/login/client", Tags: tags,
		Description: "Sets the OAuth client and scopes the server's sign-in uses. The current tokens stay until a sign-in or refresh replaces them.",
	}, func(ctx context.Context, in *clientIn) (*struct{ Body MCPServerView }, error) {
		svc, m, err := s.mcpServer(ctx, in.Env, in.ID)
		if err != nil {
			return nil, err
		}
		m, err = svc.SetLoginClient(ctx, s.Vault, m, mcp.LoginClient{ClientID: in.Body.ClientID, ClientSecret: in.Body.ClientSecret,
			RedirectURI: in.Body.RedirectURI, Scopes: in.Body.Scopes})
		if err != nil {
			return nil, mcpLoginError(err)
		}
		v, err := s.mcpView(ctx, m)
		return &struct{ Body MCPServerView }{v}, apiError(err)
	})
}

var callbackPage = template.Must(template.New("callback").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Heading}} · Sandbox Studio</title>
<style nonce="{{.Nonce}}">
:root { color-scheme: light dark; font-family: ui-sans-serif, system-ui, sans-serif; }
body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: Canvas; color: CanvasText; }
main { max-width: 28rem; padding: 2rem; }
h1 { font-size: 1.125rem; margin: 0 0 .5rem; }
p { margin: 0 0 1rem; line-height: 1.5; opacity: .8; }
a { color: inherit; }
</style></head>
<body><main><h1>{{.Heading}}</h1><p>{{.Text}}</p>{{if .Back}}<p><a href="{{.Back}}">Back to Studio</a></p>{{end}}</main>
<script nonce="{{.Nonce}}">history.replaceState(null, "", location.pathname)</script>
</body></html>`))

// mcpCallback is where a provider sends the browser back after a sign-in. It finishes the
// sign-in when the state is one Studio gave this browser, unused and recent, and answers with
// a page that says how it went. The address held the code: the page drops it from the
// history and sends no referrer.
func (s *Server) mcpCallback(w http.ResponseWriter, r *http.Request) {
	nonceBytes := make([]byte, 16)
	_, _ = rand.Read(nonceBytes)
	nonce := base64.StdEncoding.EncodeToString(nonceBytes)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+nonce+"'; script-src 'nonce-"+nonce+"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	page := struct{ Heading, Text, Back, Nonce string }{Nonce: nonce}
	status := http.StatusOK
	if s.MCP == nil {
		page.Heading, page.Text, status = "Studio couldn't sign in", "This Studio serves no MCP servers.", http.StatusNotFound
	} else {
		_, browser := requestCookies(r.Header.Get("Cookie"))
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		m, err := s.MCP.FinishLogin(r.Context(), s.Vault, mcp.LoginReply{At: scheme + "://" + r.Host + r.URL.EscapedPath(), Query: r.URL.Query(), Browser: browser})
		switch {
		case err != nil:
			page.Heading, page.Text, status = "Studio couldn't sign in", sentence(loginReason(err)), http.StatusBadRequest
		case m.Status == "ready":
			page.Heading, page.Text = "Signed in to "+m.Title, "Studio holds the sign-in now, and agents can use "+m.Title+". You can close this tab."
		default:
			page.Heading, page.Text = "Signed in to "+m.Title, "Studio holds the sign-in, but couldn't list the tools yet: "+m.StatusNote
		}
		if m.ID != "" {
			page.Back = "/e/" + m.EnvironmentID + "/settings/mcp/" + m.ID
		}
	}
	w.WriteHeader(status)
	_ = callbackPage.Execute(w, page)
}

// sentence starts a message with a capital and ends it with a full stop.
func sentence(msg string) string {
	if msg == "" {
		return msg
	}
	if c := msg[0]; c >= 'a' && c <= 'z' {
		msg = string(c-'a'+'A') + msg[1:]
	}
	if !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return msg
}

// loginReason is why a sign-in failed, without the "Studio couldn't sign in" its error starts
// with.
func loginReason(err error) string {
	msg := err.Error()
	return strings.TrimPrefix(msg, mcp.ErrLogin.Error()+": ")
}
