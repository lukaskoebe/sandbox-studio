package policy

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A system VM reaches its kind's hosts without anyone being asked, and nothing else.
func TestSystemSandboxReachesOnlyItsHosts(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Port: 443,
		Allowed: SystemHosts(store.SandboxKindClaudeUtility)}

	req.Host = "API.anthropic.com."
	if rule, err := e.Decide(ctx, req); err != nil || rule.Action != store.ActionAllow {
		t.Fatalf("api.anthropic.com: rule %+v, err %v", rule, err)
	}
	req.Host = "example.com"
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUndecided) {
		t.Fatalf("example.com: err %v, want ErrUndecided", err)
	}
	if pending, _ := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10); len(pending) != 0 {
		t.Fatalf("a system VM asked about a host: %d approvals pending", len(pending))
	}
}

// A rule still decides first: a fence the user set holds for a system VM too.
func TestSystemSandboxKeepsRules(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	if _, err := e.Store.CreateRule(ctx, store.Rule{EnvironmentID: env.ID, Host: "api.anthropic.com", Action: store.ActionDeny, Origin: "manual"}); err != nil {
		t.Fatal(err)
	}
	e.changed(env.ID, true)
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, Host: "api.anthropic.com", Port: 443,
		Allowed: SystemHosts(store.SandboxKindClaudeUtility)}
	if rule, err := e.Decide(ctx, req); err != nil || rule.Action != store.ActionDeny {
		t.Fatalf("rule %+v, err %v; want the deny rule", rule, err)
	}
}

func TestSystemHostsOnlyForSystemKinds(t *testing.T) {
	if SystemHosts("") != nil || SystemHosts(store.SandboxKindBrowser) != nil {
		t.Fatal("an ordinary or browser sandbox has no system hosts")
	}
	for _, kind := range []string{store.SandboxKindClaudeLogin, store.SandboxKindCodexLogin, store.SandboxKindClaudeUtility, store.SandboxKindCodexUtility} {
		if len(SystemHosts(kind)) == 0 || !store.IsSystemKind(kind) {
			t.Fatalf("%s: no hosts or not a system kind", kind)
		}
	}
}

// A template build's VM reaches what its own steps download on 80 and 443 without asking, even at
// the level locked; another port or host is asked as for any sandbox.
func TestBuildSandboxReachesBuildHosts(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	e.Hold = 50 * time.Millisecond
	if err := e.Store.SetSecurityLevel(ctx, env.ID, store.LevelLocked); err != nil {
		t.Fatal(err)
	}
	sb.BuildJobID = "job"
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Preapproved: BuildHosts(sb)}
	for _, hp := range []struct {
		host string
		port int
	}{{"nodejs.org", 443}, {"Deb.Debian.org.", 80}, {"mise-versions.jdx.dev", 443}} {
		req.Host, req.Port = hp.host, hp.port
		if rule, err := e.Decide(ctx, req); err != nil || rule.Action != store.ActionAllow {
			t.Fatalf("%s:%d: rule %+v, err %v", hp.host, hp.port, rule, err)
		}
	}
	if pending, _ := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10); len(pending) != 0 {
		t.Fatalf("a build host was asked about: %d approvals pending", len(pending))
	}
	for _, hp := range []struct {
		host string
		port int
	}{{"github.com", 22}, {"example.com", 443}} {
		req.Host, req.Port = hp.host, hp.port
		if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUndecided) {
			t.Fatalf("%s:%d: err %v, want ErrUndecided", hp.host, hp.port, err)
		}
	}
	if BuildHosts(store.Sandbox{}) != nil {
		t.Fatal("an ordinary sandbox has build hosts")
	}
}

// A deny rule the user set still holds for a build's VM.
func TestBuildSandboxKeepsDenyRules(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	if _, err := e.Store.CreateRule(ctx, store.Rule{EnvironmentID: env.ID, Host: "github.com", Action: store.ActionDeny, Origin: "manual"}); err != nil {
		t.Fatal(err)
	}
	e.changed(env.ID, true)
	sb.BuildJobID = "job"
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, Host: "github.com", Port: 443, Preapproved: BuildHosts(sb)}
	if rule, err := e.Decide(ctx, req); err != nil || rule.Action != store.ActionDeny {
		t.Fatalf("rule %+v, err %v; want the deny rule", rule, err)
	}
}

// An MCP broker VM gets nothing from a security level, the curated list or the reviewer: at the
// level open, and for a host on the curated list, it is asked. Its install hosts go through
// while the install runs, and a rule the user made for it decides.
func TestBrokerGetsNoLevel(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	e.Hold = 50 * time.Millisecond
	if err := e.Store.SetSecurityLevel(ctx, env.ID, store.LevelOpen); err != nil {
		t.Fatal(err)
	}
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: "the Jira MCP server", Port: 443, NoLevel: true}
	for _, host := range []string{"api.example.com", "registry.npmjs.org"} {
		req.Host = host
		if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUndecided) {
			t.Fatalf("%s: err %v, want ErrUndecided", host, err)
		}
		if ok, err := e.Resolvable(ctx, req); err != nil || ok {
			t.Fatalf("%s resolvable: %v, %v", host, ok, err)
		}
	}
	pending, err := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("the broker's hosts weren't asked: %d pending, %v", len(pending), err)
	}
	// The same request from a computer goes through at the level open.
	plain := req
	plain.NoLevel = false
	if rule, err := e.Decide(ctx, plain); err != nil || rule.Action != store.ActionAllow {
		t.Fatalf("a computer at the level open: rule %+v, err %v", rule, err)
	}

	install := req
	install.Host, install.Preapproved = "registry.npmjs.org", []string{"registry.npmjs.org"}
	if rule, err := e.Decide(ctx, install); err != nil || rule.Action != store.ActionAllow {
		t.Fatalf("an install host: rule %+v, err %v", rule, err)
	}
	if _, err := e.Store.CreateRule(ctx, store.Rule{EnvironmentID: env.ID, SandboxID: sb.ID, Host: "api.example.com", Action: store.ActionAllow, Origin: "manual"}); err != nil {
		t.Fatal(err)
	}
	e.changed(env.ID, true)
	req.Host = "api.example.com"
	if rule, err := e.Decide(ctx, req); err != nil || rule.Action != store.ActionAllow {
		t.Fatalf("the broker's own rule: rule %+v, err %v", rule, err)
	}
}

// An answer to a broker VM's card makes a rule for the broker alone, whatever scope it names:
// one for the environment would let every computer reach the host its server needs.
func TestBrokerCardRuleIsItsOwn(t *testing.T) {
	ctx := context.Background()
	e, env, _ := newEngine(t)
	e.Hold = 50 * time.Millisecond
	m, err := e.Store.CreateMCPServer(ctx, store.MCPServer{EnvironmentID: env.ID, Slug: "jira", Title: "Jira", Source: "custom", ServerJSON: json.RawMessage(`{}`),
		Target: "package:0", Auth: "none", AssignAll: true, Status: "installing", Install: &store.MCPInstall{Registry: "npm", Package: "jira-mcp", Version: "1.0.0"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := e.Store.CreateBrokerSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "mcp-jira", CPUs: 1, MemoryMiB: 1024}, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{EnvironmentID: env.ID, SandboxID: broker.ID, SandboxName: "the Jira MCP server", Host: "jira.example.com", Port: 443, NoLevel: true}
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUndecided) {
		t.Fatalf("err %v, want ErrUndecided", err)
	}
	pending, err := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending %d, %v", len(pending), err)
	}
	if _, err := e.Resolve(ctx, env.ID, pending[0].ID, Decision{Action: store.ActionAllow, Scope: "environment"}); err != nil {
		t.Fatal(err)
	}
	rules, err := e.Store.Rules(ctx, env.ID)
	if err != nil || len(rules) != 1 || rules[0].SandboxID != broker.ID {
		t.Fatalf("rules %+v, %v", rules, err)
	}
}

// A broker VM is decided by its own rules and the denies: a rule that allows a host for the
// environment or a teammate allows computers, not the broker, and doesn't settle its card.
func TestBrokerIgnoresWiderAllows(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	e.Hold = 50 * time.Millisecond
	m, err := e.Store.CreateMCPServer(ctx, store.MCPServer{EnvironmentID: env.ID, Slug: "jira", Title: "Jira", Source: "custom", ServerJSON: json.RawMessage(`{}`),
		Target: "package:0", Auth: "none", AssignAll: true, Status: "ready", Install: &store.MCPInstall{Registry: "npm", Package: "jira-mcp", Version: "1.0.0"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := e.Store.CreateBrokerSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "mcp-jira", CPUs: 1, MemoryMiB: 1024}, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.Rule{
		{EnvironmentID: env.ID, Host: "gist.example.com", Action: store.ActionAllow, Origin: "manual"},
		{EnvironmentID: env.ID, Host: "*", Action: store.ActionDeny, Origin: "manual", Ports: []int{25}},
	} {
		if _, err := e.Store.CreateRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	e.changed(env.ID, true)

	computer := Request{EnvironmentID: env.ID, SandboxID: sb.ID, Host: "gist.example.com", Port: 443}
	if rule, err := e.Decide(ctx, computer); err != nil || rule.Action != store.ActionAllow {
		t.Fatalf("a computer: rule %+v, err %v", rule, err)
	}
	req := Request{EnvironmentID: env.ID, SandboxID: broker.ID, SandboxName: "the Jira MCP server", Host: "gist.example.com", Port: 443, NoLevel: true}
	// Its lookups go by the same rules: a name under an environment allow stays withheld, so
	// a secret can't leave as a lookup either.
	if ok, err := e.Resolvable(ctx, computer); err != nil || !ok {
		t.Fatalf("a computer's lookup: %v, %v", ok, err)
	}
	if ok, err := e.Resolvable(ctx, req); err != nil || ok {
		t.Fatalf("the broker's lookup under an environment allow: %v, %v", ok, err)
	}
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUndecided) {
		t.Fatalf("the broker under an environment allow: err %v, want ErrUndecided", err)
	}
	if err := e.Settle(ctx, env.ID); err != nil {
		t.Fatal(err)
	}
	if pending, err := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10); err != nil || len(pending) != 1 {
		t.Fatalf("the broker's card was settled by the environment's rule: %d pending, %v", len(pending), err)
	}
	mail := req
	mail.Host, mail.Port = "smtp.example.com", 25
	if rule, err := e.Decide(ctx, mail); err != nil || rule.Action != store.ActionDeny {
		t.Fatalf("the environment's deny: rule %+v, err %v", rule, err)
	}
}
