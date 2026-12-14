package gateway

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/secrets"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A terminal-only teammate's computer reaches Anthropic's hosts through a tunnel the gateway
// never opens, even where a secret bound to the host would have it terminated: its Claude Code
// sign-in passes unseen. Its claude.ai connectors are refused, and it reaches Claude Code's
// hosts without anyone being asked.
func TestTerminalOnlyTunnelsAnthropic(t *testing.T) {
	h := newInterceptHarness(t)
	h.policy.mu.Lock()
	h.policy.rules["api.anthropic.com"] = store.Rule{ID: "ra", Action: store.ActionAllow}
	h.policy.mu.Unlock()
	h.gw.Secrets = append(slices.Clone(testBindings), secrets.Binding{Name: "ANTHROPIC_KEY", Placeholder: "studio-anthropic-placeholder-0001", Hosts: []string{"api.anthropic.com"}, Value: []byte("sk-ant-api-value")})

	terminal := false
	h.gw.ClaudeCode = func(context.Context, store.Sandbox) (bool, bool) { return true, terminal }
	resp, body := get(t, h.client(t, h.envCA), "https://api.anthropic.com/v1/messages")
	if resp.StatusCode != 200 {
		t.Fatalf("an API-key teammate's computer: %d %q", resp.StatusCode, body)
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 1 || !log[0].Intercepted {
		t.Fatalf("not intercepted for an API-key teammate: %+v", log)
	}

	terminal = true
	// Spliced, the computer talks TLS with the upstream itself.
	resp, body = get(t, h.client(t, h.upCA), "https://api.anthropic.com/v1/messages")
	if resp.StatusCode != 200 {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if log := h.gw.Conns.List("sb1"); len(log) != 2 || log[0].Intercepted {
		t.Fatalf("a terminal-only computer's connection was intercepted: %+v", log)
	}

	resp, body = get(t, h.client(t, h.envCA), "https://mcp-proxy.anthropic.com/")
	if resp.StatusCode != 403 || !strings.Contains(body, "connectors off") {
		t.Fatalf("connectors: %d %q", resp.StatusCode, body)
	}

	// Claude Code's install and sign-in hosts need nobody's answer.
	if got := h.gw.preapproved(store.Sandbox{ID: "sb1", TeammateID: "t"}, true); !slices.Contains(got, "platform.claude.com") || !slices.Contains(got, "downloads.claude.ai") {
		t.Fatalf("terminal-only preapproved: %v", got)
	}
	terminal = false
	if got := h.gw.preapproved(store.Sandbox{ID: "sb1", TeammateID: "t"}, false); !slices.Equal(got, policy.ClaudeCodeHosts(false)) {
		t.Fatalf("API-key preapproved: %v", got)
	}
}
