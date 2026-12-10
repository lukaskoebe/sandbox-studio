package mcp

import (
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A tool allowed for a time from a call's card is a kept answer: it is listed until the time
// is up, and taking it back puts the tool at review again. A tool the server marks read-only
// is allowed by nobody's answer, and isn't listed.
func TestToolAllowedForATimeIsAGrant(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	m := f.create(up)
	cs := f.connect("fake", "")
	sources := approvals.Sources(f.svc.GrantSources())
	env := f.sb.EnvironmentID

	if list, err := sources.List(f.ctx, env); err != nil || len(list) != 0 {
		t.Fatalf("grants of a fresh server: %+v %v", list, err)
	}

	f.svc.Hold = 5 * time.Second
	done := make(chan *sdk.CallToolResult)
	go func() {
		res, _ := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "create_issue", Arguments: map[string]any{"text": "now"}})
		done <- res
	}()
	before := time.Now()
	f.decide(KindCall, f.pending(KindCall), Decision{Action: Allow, Lifetime: approvals.Lifetime{For: time.Hour}})
	if res := <-done; res == nil || res.IsError {
		t.Fatalf("the allowed call: %+v", res)
	}
	tool, err := f.st.MCPTool(f.ctx, m.ID, "create_issue")
	if err != nil || tool.Policy != store.MCPAllow || tool.PolicyUntil == nil || tool.PolicyUntil.Before(before.Add(59*time.Minute)) {
		t.Fatalf("the tool after an hour's allow: %+v %v", tool, err)
	}
	// The next call goes through without a card.
	if got := text(call(t, cs, "create_issue", map[string]any{"text": "again"})); got != "created: again" {
		t.Fatalf("a call within the hour answered %q", got)
	}

	list, err := sources.List(f.ctx, env)
	if err != nil || len(list) != 1 {
		t.Fatalf("grants: %+v %v", list, err)
	}
	g := list[0]
	if g.Source != "mcp-tool" || g.Kind != KindCall || g.Lifetime != approvals.Timed || g.ExpiresAt == nil || g.Origin != store.MCPPolicyApproval ||
		g.Refs["mcp"] != m.ID || g.Refs["tool"] != "create_issue" || g.Scope != "environment" {
		t.Fatalf("the grant: %+v", g)
	}
	if list, _ := sources.List(f.ctx, "another-environment"); len(list) != 0 {
		t.Fatalf("another environment's grants: %+v", list)
	}
	if err := sources.Revoke(f.ctx, "another-environment", g.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked from another environment: %v", err)
	}
	if err := sources.Revoke(f.ctx, env, g.ID); err != nil {
		t.Fatal(err)
	}
	if tool, _ := f.st.MCPTool(f.ctx, m.ID, "create_issue"); tool.Policy != store.MCPReview || tool.PolicyUntil != nil {
		t.Fatalf("the tool after the grant was revoked: %+v", tool)
	}
	if err := sources.Revoke(f.ctx, env, g.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked twice: %v", err)
	}
}

// In an environment that asks nobody, a call at review is recorded and answered at once: the
// agent hears that nobody is asked, and where the answer is if one comes.
func TestCallInAnEnvironmentThatAsksNobody(t *testing.T) {
	up := newFakeUpstream(t, "new")
	f := newFixture(t, up)
	f.create(up)
	cs := f.connect("fake", "")
	if err := f.st.SetUnknown(f.ctx, f.sb.EnvironmentID, store.UnknownDeny); err != nil {
		t.Fatal(err)
	}
	f.svc.Hold = time.Minute // a held call would outlast the test
	start := time.Now()
	res := call(t, cs, "create_issue", map[string]any{"text": "now"})
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the call was held for %s", took)
	}
	a := f.pending(KindCall)
	got := text(res)
	for _, want := range []string{"A call of create_issue on fake isn't allowed ahead, and this environment asks nobody", "studio wait " + a.ID} {
		if !strings.Contains(got, want) {
			t.Fatalf("the call answered %q, without %q", got, want)
		}
	}
	// Allowed later, exactly that call runs, as a queued one does.
	f.decide(KindCall, a, Decision{Action: Allow})
	if out := f.outcome(a.ID); out["status"] != CallDone {
		t.Fatalf("outcome %v", out)
	}
}
