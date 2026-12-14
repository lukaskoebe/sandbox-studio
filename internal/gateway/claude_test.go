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

// A terminal-only teammate's computer reaches Anthropic's hosts, once allowed, through a tunnel
// the gateway never opens, even where a secret bound to the host would have it terminated: its
// Claude Code sign-in passes unseen. Its claude.ai connectors are refused, and it reaches Claude
// Code's install and sign-in hosts without anyone being asked, but not the API.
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

	// Claude Code's install and sign-in hosts need nobody's answer; the API and claude.ai do.
	got := h.gw.preapproved(store.Sandbox{ID: "sb1", TeammateID: "t"}, true)
	if !slices.Contains(got, "platform.claude.com") || !slices.Contains(got, "downloads.claude.ai") ||
		slices.Contains(got, "api.anthropic.com") || slices.Contains(got, "claude.ai") || slices.Contains(got, "registry.npmjs.org") {
		t.Fatalf("terminal-only preapproved: %v", got)
	}
	h.gw.ClaudeInstalling = func(id string) bool { return id == "sb1" }
	if got := h.gw.preapproved(store.Sandbox{ID: "sb1", TeammateID: "t"}, true); !slices.Contains(got, "registry.npmjs.org") {
		t.Fatalf("while installing: %v", got)
	}
	h.gw.ClaudeInstalling = nil
	terminal = false
	if got := h.gw.preapproved(store.Sandbox{ID: "sb1", TeammateID: "t"}, false); !slices.Equal(got, policy.ClaudeCodeHosts(false, false)) {
		t.Fatalf("API-key preapproved: %v", got)
	}
}

// Where the user asked for a tunnelled host's requests to be read, by a rule that names a path,
// a proxy rule or the AI reviewer's allow, a terminal-only computer's connection is refused, not
// passed unread.
func TestTerminalOnlyRefusesUnreadableChecks(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rule       store.Rule
		terminates bool
	}{
		{"checked", store.Rule{ID: "rp", Action: store.ActionAllow}, true},
		{"proxy", store.Rule{ID: "rx", Action: store.ActionProxy}, false},
		{"reviewer", store.Rule{ID: "rr", Action: store.ActionAllow, Origin: store.OriginReviewer}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newInterceptHarness(t)
			h.policy.mu.Lock()
			h.policy.rules["api.anthropic.com"] = tc.rule
			h.policy.terminates = map[string]bool{"api.anthropic.com": tc.terminates}
			h.policy.mu.Unlock()
			h.gw.ClaudeCode = func(context.Context, store.Sandbox) (bool, bool) { return true, true }
			resp, body := get(t, h.client(t, h.envCA), "https://api.anthropic.com/v1/messages")
			if resp.StatusCode != 403 || !strings.Contains(body, "can't look inside") {
				t.Fatalf("%d %q", resp.StatusCode, body)
			}
		})
	}
}
