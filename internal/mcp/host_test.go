package mcp

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
)

// TestServerOnThisMachine: a server at host.studio.internal is reached over plain http through
// DialHost, for its environment and on its port, and addressed as localhost, or the fake's own
// check for DNS rebinding refuses it; what DialHost refuses is the error.
func TestServerOnThisMachine(t *testing.T) {
	up := newFakeUpstream(t, "new")
	// Before the fixture, whose cleanup ends the sessions that Close waits for.
	plain := httptest.NewServer(up.srv.Config.Handler)
	t.Cleanup(plain.Close)
	f := newFixture(t, up)
	var mu sync.Mutex // sessions dial on their own
	var asked []string
	var refuse error
	f.svc.DialHost = func(ctx context.Context, envID, network string, port int) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, fmt.Sprintf("%s %d", envID, port))
		if refuse != nil {
			return nil, refuse
		}
		return (&net.Dialer{}).DialContext(ctx, network, plain.Listener.Addr().String())
	}
	p, err := ParseCustom([]byte(`{"mcpServers":{"here":{"type":"http","url":"http://` + dnsproxy.HostName + `:8765/mcp","headers":{"X-Api-Key":"secret-value-123"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Secrets) != 1 {
		t.Fatalf("secrets %v", m.Secrets)
	}
	for field := range m.Secrets {
		if _, err := f.svc.Update(f.ctx, f.vault, m, Change{Values: map[string]string{field: "secret-value-123"}}); err != nil {
			t.Fatal(err)
		}
	}
	if res := call(t, f.connect("here", ""), "echo", map[string]any{"text": "x"}); res.IsError {
		t.Fatalf("echo: %+v", res)
	}
	mu.Lock()
	dialed := slices.Clone(asked)
	refuse = fmt.Errorf("port 8765 of this computer is not open to sandboxes")
	mu.Unlock()
	if len(dialed) < 2 || slices.ContainsFunc(dialed, func(a string) bool { return a != f.sb.EnvironmentID+" 8765" }) {
		t.Fatalf("dialed %v", dialed)
	}

	_, err = f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "again", AssignAll: true})
	if err == nil || !strings.Contains(err.Error(), "not open to sandboxes") {
		t.Fatalf("a closed port: %v", err)
	}
}

// A server that redirects to its full address names localhost, as it was asked by that name; another
// port is another server.
func TestRedirectOnThisMachine(t *testing.T) {
	to := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			http.Redirect(w, r, cmp.Or(to, "http://"+r.Host+"/mcp/"), http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(srv.Close)
	s := &Service{DialHost: func(ctx context.Context, _, network string, _ int) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	at := "http://" + dnsproxy.HostName + ":8765/mcp"
	c := s.httpClient(endpoint{URL: at}, &statusLog{})
	for _, tc := range []struct{ to, want string }{{"", ""}, {"http://127.0.0.1:8765/mcp/", ""}, {"http://localhost:9999/mcp/", "another host"}, {"http://example.com:8765/mcp/", "another host"}} {
		to = tc.to
		res, err := c.Post(at, "application/json", strings.NewReader("{}"))
		if err == nil {
			res.Body.Close()
		}
		if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("redirected to %q: %v", tc.to, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://mcp.example.com/mcp":                 "",
		"https://" + dnsproxy.HostName + "/mcp":       "",
		"http://" + dnsproxy.HostName + ":8765/mcp":   "",
		"http://HOST.studio.internal:8765/mcp":        "",
		"http://mcp.example.com/mcp":                  "want https://",
		"http://x." + dnsproxy.HostName + ":8765/mcp": "want https://",
		"http://192.168.178.20/mcp":                   "want https://",
		"http://u:p@" + dnsproxy.HostName + ":1/mcp":  "credentials",
		"http://localhost:8765/mcp":                   "want http://" + dnsproxy.HostName + ":8765/mcp",
		"http://[::1]:8765/mcp":                       "want http://" + dnsproxy.HostName + ":8765/mcp",
	} {
		_, err := checkURL(in)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}
