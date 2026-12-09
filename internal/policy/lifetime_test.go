package policy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A decision's lifetime is spelled out in the engine's own terms: the action that answers
// once or for the browser's session, or the time the rule expires.
func TestDecisionLifetime(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	approval := func(kind string, req NetworkRequest) store.Approval {
		raw, _ := json.Marshal(req)
		return store.Approval{Kind: kind, Payload: raw}
	}
	connection := approval(KindNetwork, NetworkRequest{Host: "api.example.com", Port: 443})
	request := approval(KindRequest, NetworkRequest{Host: "cdn.example.com", Port: 443, HTTPRequest: HTTPRequest{Method: "GET", Path: "/app.js", Site: "example.com"}})
	navigation := approval(KindRequest, NetworkRequest{Host: "news.example", Port: 443, HTTPRequest: HTTPRequest{Method: "GET", Path: "/", Navigation: true, Site: "news.example"}})
	once, session := approvals.Lifetime{Kind: approvals.Once}, approvals.Lifetime{Kind: approvals.Session}
	always, hour := approvals.Lifetime{Kind: approvals.Always}, approvals.Lifetime{For: time.Hour}

	if want := []string{"once", "time", "always"}; !slices.Equal(Lifetimes(connection), want) {
		t.Errorf("a connection's lifetimes: %v", Lifetimes(connection))
	}
	if want := []string{"once", "session", "time", "always"}; !slices.Equal(Lifetimes(request), want) {
		t.Errorf("a browser request's lifetimes: %v", Lifetimes(request))
	}

	for _, c := range []struct {
		name    string
		a       store.Approval
		d       Decision
		action  string
		expires time.Time
	}{
		{"none given", connection, Decision{Action: "allow"}, "allow", time.Time{}},
		{"always", connection, Decision{Action: "deny", Lifetime: always}, "deny", time.Time{}},
		{"an hour", connection, Decision{Action: "allow", Lifetime: hour}, "allow", now.Add(time.Hour)},
		{"once", connection, Decision{Action: "allow", Lifetime: once}, ActionAllowOnce, time.Time{}},
		{"deny once", request, Decision{Action: "deny", Lifetime: once}, ActionDenyOnce, time.Time{}},
		{"a request for the session", request, Decision{Action: "allow", Lifetime: session, Host: "*.example.com"}, ActionAllowSession, time.Time{}},
		{"a navigation for the session", navigation, Decision{Action: "allow", Lifetime: session}, ActionAllowSite, time.Time{}},
		{"a navigation with a pattern of its own", navigation, Decision{Action: "allow", Lifetime: session, Host: "*.news.example"}, ActionAllowSession, time.Time{}},
		{"dismissed", connection, Decision{Action: "dismiss", Lifetime: hour}, "dismiss", time.Time{}},
	} {
		got, err := c.d.lifetimed(c.a, now)
		if err != nil || got.Action != c.action || !got.ExpiresAt.Equal(c.expires) {
			t.Errorf("%s: %s until %v, %v; want %s until %v", c.name, got.Action, got.ExpiresAt, err, c.action, c.expires)
		}
	}
	for name, d := range map[string]Decision{
		"an older action with a lifetime": {Action: ActionAllowOnce, Lifetime: hour},
		"a lifetime and an expiry":        {Action: "allow", Lifetime: hour, ExpiresAt: now.Add(time.Minute)},
		"a denial for the session":        {Action: "deny", Lifetime: session},
	} {
		if _, err := d.lifetimed(request, now); !errors.Is(err, approvals.ErrLifetime) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Resolve counts a time from the engine's clock, so every client's hour is the same one.
func TestResolveForATime(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	now := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	e.Now = func() time.Time { return now }
	go func() {
		_, _ = e.Decide(ctx, Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: "hour.example.org", Port: 443})
	}()
	a := waitPending(t, e, env.ID, 1)["hour.example.org:443"]
	// Only a browser has a session to allow it for.
	if _, err := e.Resolve(ctx, env.ID, a.ID, Decision{Action: "allow", Lifetime: approvals.Lifetime{Kind: approvals.Session}}); !errors.Is(err, ErrNotBrowser) {
		t.Fatalf("a connection for the session: %v", err)
	}
	if _, err := e.Resolve(ctx, env.ID, a.ID, Decision{Action: "allow", Scope: "environment", Lifetime: approvals.Lifetime{For: 30 * time.Minute}}); err != nil {
		t.Fatal(err)
	}
	rules, _ := e.Store.Rules(ctx, env.ID)
	if len(rules) != 1 || rules[0].ExpiresAt == nil || !rules[0].ExpiresAt.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("rules: %+v", rules)
	}
}
