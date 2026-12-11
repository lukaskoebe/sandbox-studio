package browser

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// An action allowed for a time is a pattern that expires, and with what was allowed for the
// browser's session it is listed as a kept answer that can be taken back.
func TestActionAllowedForATimeIsAGrant(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	sources := approvals.Sources(f.svc.GrantSources())
	if list, err := sources.List(f.ctx, f.env); err != nil || len(list) != 0 {
		t.Fatalf("grants before any answer: %+v %v", list, err)
	}

	before := time.Now()
	decided := make(chan struct{})
	go func() {
		defer close(decided)
		a := f.pending(KindAction)
		for _, k := range f.svc.ApprovalKinds() {
			if k.Kind == a.Kind {
				if !k.Takes(approvals.Lifetime{For: time.Hour}) {
					t.Error("a browser action doesn't take a time")
				}
				if err := k.Decide(f.ctx, a, integrations.Decision{Action: integrations.Allow, Lifetime: approvals.Lifetime{For: time.Hour}}); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	f.mustCall(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	// The click goes on as soon as the approval reads allowed; the answer's own work (the
	// pattern, the retry's grant) may still be under way.
	<-decided
	pats, _ := f.st.BrowserPatterns(f.ctx, f.env, f.ada.ID)
	if len(pats) != 1 || pats[0].Source != store.PatternApproval || pats[0].ExpiresAt == nil || pats[0].ExpiresAt.Before(before.Add(59*time.Minute)) {
		t.Fatalf("the hour's pattern: %+v", pats)
	}
	// What the user allows for the session, as the network policy records it.
	f.svc.Approve(f.ctx, f.env, f.ada.ID, "example.com")
	f.svc.ApproveHost(f.ctx, f.env, f.ada.ID, "*.cdn.example.net")

	list, err := sources.List(f.ctx, f.env)
	if err != nil || len(list) != 3 {
		t.Fatalf("grants: %+v %v", list, err)
	}
	bySource := map[string][]approvals.Grant{}
	for _, g := range list {
		if g.Scope != "teammate" || g.TeammateID != f.ada.ID || g.Effect != "allow" {
			t.Errorf("grant %+v", g)
		}
		bySource[g.Source] = append(bySource[g.Source], g)
	}
	pattern := bySource["browser-pattern"]
	if len(pattern) != 1 || pattern[0].Kind != KindAction || pattern[0].Lifetime != approvals.Timed || pattern[0].What != "click on https://example.com" ||
		pattern[0].Origin != store.PatternApproval {
		t.Fatalf("the pattern's grant: %+v", pattern)
	}
	session := bySource["browser-session"]
	if len(session) != 2 || session[0].Kind != policy.KindRequest || session[0].Lifetime != approvals.Session {
		t.Fatalf("the session's grants: %+v", session)
	}

	// Taken back: the hosts and the site are no longer covered, and the click asks again.
	for _, g := range list {
		if err := sources.Revoke(f.ctx, "another-environment", g.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("revoked %s from another environment: %v", g.ID, err)
		}
		if err := sources.Revoke(f.ctx, f.env, g.ID); err != nil {
			t.Fatalf("revoke %s: %v", g.ID, err)
		}
	}
	if list, _ := sources.List(f.ctx, f.env); len(list) != 0 {
		t.Fatalf("grants after revoking all: %+v", list)
	}
	if f.svc.Allows(f.ctx, f.env, f.ada.ID, "img.cdn.example.net", policy.HTTPRequest{Method: "GET"}) {
		t.Error("a revoked host is still allowed for the session")
	}
	f.svc.Hold = 100 * time.Millisecond
	// The answer also lets the agent's retry through for five minutes; a new session has none.
	f.svc.mu.Lock()
	f.svc.states[f.ada.ID].grants = nil
	f.svc.mu.Unlock()
	if _, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`); err == nil || !strings.HasPrefix(err.Error(), "waiting for approval:") {
		t.Fatalf("a click after its pattern was revoked: %v", err)
	}
}

// In an environment that asks nobody, a click nothing allows is recorded and refused at once.
func TestActionInAnEnvironmentThatAsksNobody(t *testing.T) {
	f := newFixture(t)
	f.mustCall(f.sbAda, agentproto.MethodBrowserSnapshot, `{}`)
	if err := f.st.SetUnknown(f.ctx, f.env, store.UnknownDeny); err != nil {
		t.Fatal(err)
	}
	f.svc.Hold = time.Minute // a held call would outlast the test
	start := time.Now()
	_, err := f.call(f.sbAda, agentproto.MethodBrowserClick, `{"ref":"e4"}`)
	if err == nil || !strings.Contains(err.Error(), "To click on https://example.com isn't allowed ahead, and this environment asks nobody") {
		t.Fatalf("the click: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the click was held for %s", took)
	}
	if a := f.pending(KindAction); a.ID == "" {
		t.Fatal("the request isn't recorded")
	}
	for _, c := range f.fb.allCommands() {
		if c.Args[0] == "click" {
			t.Fatal("the click ran")
		}
	}
}
