package gateway

import (
	"context"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// An MCP broker VM's connections are decided without a security level, under its server's name,
// with the registry hosts of a running install and nothing else preapproved.
func TestBrokerConnectionsAreDecidedWithoutLevel(t *testing.T) {
	h := newHarness(t, "")
	broker := store.Sandbox{ID: "sb1", EnvironmentID: "env", Name: "mcp-broker-m1", Kind: store.SandboxKindMCPBroker}
	h.gw.Sandbox = func(context.Context, string) (store.Sandbox, error) { return broker, nil }
	install := []string{"registry.npmjs.org"}
	h.gw.Broker = func(_ context.Context, sb store.Sandbox) (string, []string) {
		if sb.ID != broker.ID {
			t.Errorf("asked about %s", sb.ID)
		}
		return "MCP server GitHub", install
	}
	ask := func() policy.Request {
		c, err := h.dial(t, Password([]byte("key"), "sb1"), "192.0.2.1:80")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: unknown.example\r\n\r\n")); err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(c)
		c.Close()
		h.policy.mu.Lock()
		defer h.policy.mu.Unlock()
		return h.policy.asked[len(h.policy.asked)-1]
	}
	if req := ask(); !req.NoLevel || req.SandboxName != "MCP server GitHub" || !slices.Equal(req.Preapproved, install) {
		t.Fatalf("decided as %+v", req)
	}
	install = nil
	if req := ask(); !req.NoLevel || len(req.Preapproved) != 0 {
		t.Fatalf("after the install: %+v", req)
	}

	// Without the hook, a broker still gets no level and nothing preapproved.
	h.gw.Broker = nil
	if req := ask(); !req.NoLevel || req.Preapproved != nil {
		t.Fatalf("without the hook: %+v", req)
	}
	// Any other sandbox is decided as before.
	plain := policy.Request{Preapproved: []string{"x"}}
	if got := h.gw.brokerRequest(store.Sandbox{}, plain); got.NoLevel || len(got.Preapproved) != 1 {
		t.Fatalf("a computer's request changed: %+v", got)
	}
}

// A broker reaches no Studio service, such as mcp.studio.internal itself.
func TestBrokerReachesNoStudioService(t *testing.T) {
	h := newHarness(t, "")
	h.gw.Sandbox = func(context.Context, string) (store.Sandbox, error) {
		return store.Sandbox{ID: "sb1", EnvironmentID: "env", Kind: store.SandboxKindMCPBroker}, nil
	}
	served := false
	h.gw.Virtual = []VirtualHost{{Name: "mcp.studio.internal", Serve: func(store.Sandbox) http.Handler {
		served = true
		return http.NotFoundHandler()
	}}}
	c, err := h.dial(t, Password([]byte("key"), "sb1"), "mcp.studio.internal:80")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: mcp.studio.internal\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(c)
	c.Close()
	if served {
		t.Fatal("the service was served to a broker")
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 1 || log[0].Verdict != VerdictDenied {
		t.Fatalf("log %+v, reply %q", log, body)
	}
}

// A broker's placeholder goes only to the hosts named for its field; the environment's secrets
// are foreign to it, so their placeholders are refused everywhere.
func TestBrokerPlaceholderScope(t *testing.T) {
	all := []secrets.Binding{
		{Name: "API_KEY", Placeholder: "studio-shared", Foreign: true},
		{Name: "MCP_GH_TOKEN", Placeholder: "studio-token", Hosts: []string{"api.github.com"}, Value: []byte("ghp")},
	}
	bound, unbound := boundTo(all, "api.github.com")
	if len(bound) != 1 || bound[0].Name != "MCP_GH_TOKEN" || len(unbound) != 1 {
		t.Fatalf("api.github.com: bound %+v, unbound %+v", bound, unbound)
	}
	if bound, _ := boundTo(all, "evil.example"); len(bound) != 0 {
		t.Fatalf("evil.example: bound %+v", bound)
	}
	r, err := http.NewRequest(http.MethodGet, "https://evil.example/", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer studio-token")
	if !carriesPlaceholder(r, all, "evil.example") {
		t.Fatal("the token's placeholder to another host isn't caught")
	}
	if carriesPlaceholder(r, all, "api.github.com") {
		t.Fatal("the token's placeholder to its own host is caught")
	}
}
