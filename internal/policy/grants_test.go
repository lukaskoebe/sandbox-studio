package policy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The rules that allow or deny are the network's kept answers; revoking one deletes the rule,
// so what it covered asks again.
func TestRulesAreGrants(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	soon, past := time.Now().Add(time.Hour), time.Now().Add(-time.Minute)
	add := func(r store.Rule) store.Rule {
		t.Helper()
		r.EnvironmentID = env.ID
		got, err := e.Store.CreateRule(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	allow := add(store.Rule{Host: "api.example.com", Ports: []int{443}, Action: store.ActionAllow, Method: "GET", PathPrefix: "/repos/*", Origin: store.OriginApproval, ExpiresAt: &soon})
	deny := add(store.Rule{Host: "*.tracker.example", Action: store.ActionDeny, SandboxID: sb.ID, BrowserOnly: true})
	add(store.Rule{Host: "old.example.com", Ports: []int{443}, Action: store.ActionAllow, ExpiresAt: &past})

	list, err := approvals.Sources{e}.List(ctx, env.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("grants: %+v %v", list, err)
	}
	by := map[string]approvals.Grant{}
	for _, g := range list {
		by[g.Refs["rule"]] = g
	}
	if g := by[allow.ID]; g.ID != "rule:"+allow.ID || g.Kind != KindNetwork || g.Effect != "allow" || g.What != "GET api.example.com:443 /repos/*" ||
		g.Scope != "environment" || g.Lifetime != approvals.Timed || g.ExpiresAt == nil || g.Origin != store.OriginApproval || g.Hits == nil {
		t.Errorf("the allow rule's grant: %+v", g)
	}
	if g := by[deny.ID]; g.Effect != "deny" || g.What != "*.tracker.example, in browsers" || g.Scope != "sandbox" || g.SandboxID != sb.ID ||
		g.Lifetime != approvals.Always || g.Origin != store.OriginManual {
		t.Errorf("the deny rule's grant: %+v", g)
	}

	if err := (approvals.Sources{e}).Revoke(ctx, env.ID, "rule:"+allow.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.Rule(ctx, env.ID, allow.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the rule after its grant was revoked: %v", err)
	}
	if err := (approvals.Sources{e}).Revoke(ctx, env.ID, "rule:"+allow.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked twice: %v", err)
	}
}
