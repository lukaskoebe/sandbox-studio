package mcp

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/dnsproxy"
)

// TestServerOnThisMachine: a server at host.studio.internal is reached over plain http through
// DialHost, for its environment and on its port, and addressed as localhost, or the fake's own
// check for DNS rebinding refuses it; what DialHost refuses is the error.
func TestServerOnThisMachine(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	plain := httptest.NewServer(up.srv.Config.Handler)
	t.Cleanup(plain.Close)
	var asked []string
	var refuse error
	f.svc.DialHost = func(ctx context.Context, envID, network string, port int) (net.Conn, error) {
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
	if _, err := f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, AssignAll: true}); err != nil {
		t.Fatal(err)
	}
	if res := call(t, f.connect("here", ""), "echo", map[string]any{"text": "x"}); res.IsError {
		t.Fatalf("echo: %+v", res)
	}
	if len(asked) == 0 || asked[0] != f.sb.EnvironmentID+" 8765" {
		t.Fatalf("dialed %v", asked)
	}

	refuse = fmt.Errorf("port 8765 of this computer is not open to sandboxes")
	_, err = f.svc.Create(f.ctx, f.vault, Setup{EnvironmentID: f.sb.EnvironmentID, Parsed: p, Slug: "again", AssignAll: true})
	if err == nil || !strings.Contains(err.Error(), "not open to sandboxes") {
		t.Fatalf("a closed port: %v", err)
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
