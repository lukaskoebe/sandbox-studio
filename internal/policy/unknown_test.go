package policy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// An environment that asks nobody records a request no rule covers and fails the connection
// at once instead of holding it. What was allowed ahead goes through, and an answer to the
// recorded request covers the next try.
func TestUnknownDenyDoesNotHold(t *testing.T) {
	ctx := context.Background()
	e, env, sb := newEngine(t)
	e.Hold = time.Minute // a held connection would outlast the test
	for _, set := range []func() error{
		func() error { return e.Store.SetSecurityLevel(ctx, env.ID, store.LevelLocked) },
		func() error { return e.Store.SetUnknown(ctx, env.ID, store.UnknownDeny) },
	} {
		if err := set(); err != nil {
			t.Fatal(err)
		}
	}
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: "api.example.com", Port: 443}

	start := time.Now()
	_, err := e.Decide(ctx, req)
	if !errors.Is(err, ErrNotAsked) || !errors.Is(err, ErrUndecided) {
		t.Fatalf("an unknown host: %v, want ErrNotAsked", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the connection was held for %s", took)
	}
	pending, err := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10)
	if err != nil || len(pending) != 1 || pending[0].Subject != "api.example.com:443" {
		t.Fatalf("the recorded request: %+v %v", pending, err)
	}
	if _, held := e.HeldUntil(pending[0].ID); held {
		t.Error("the request reads as held")
	}
	// Asked again, it is the same request, counted.
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrNotAsked) {
		t.Fatalf("the second try: %v", err)
	}
	if pending, _ = e.Store.Approvals(ctx, env.ID, store.StatusPending, 10); len(pending) != 1 || pending[0].Attempts != 2 {
		t.Fatalf("after the second try: %+v", pending)
	}

	// Allowed ahead, another host goes through; answered, the recorded one does on its next try.
	if _, err := e.Store.CreateRule(ctx, store.Rule{EnvironmentID: env.ID, Host: "ahead.example.com", Ports: []int{443}, Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	if err := e.Settle(ctx, env.ID); err != nil {
		t.Fatal(err)
	}
	ahead := req
	ahead.Host = "ahead.example.com"
	if r, err := e.Decide(ctx, ahead); err != nil || r.Action != store.ActionAllow {
		t.Fatalf("a host allowed ahead: %+v %v", r, err)
	}
	if _, err := e.Resolve(ctx, env.ID, pending[0].ID, Decision{Action: store.ActionAllow}); err != nil {
		t.Fatal(err)
	}
	if r, err := e.Decide(ctx, req); err != nil || r.Action != store.ActionAllow {
		t.Fatalf("after the recorded request was allowed: %+v %v", r, err)
	}

	// Set back to ask, an unknown host is held again.
	if err := e.Store.SetUnknown(ctx, env.ID, store.UnknownAsk); err != nil {
		t.Fatal(err)
	}
	e.Hold = 50 * time.Millisecond
	other := req
	other.Host = "other.example.com"
	if _, err := e.Decide(ctx, other); !errors.Is(err, ErrUndecided) || errors.Is(err, ErrNotAsked) {
		t.Fatalf("an unknown host once the environment asks again: %v", err)
	}
}

// A teammate that acts on its own gets its refusal at once while nobody is there, recorded as
// such; tried again with the user there, the same request waits for them as any other.
func TestAloneDoesNotHold(t *testing.T) {
	ctx := context.Background()
	e, env, _ := newEngine(t)
	e.Hold = time.Minute // a held connection would outlast the test
	e.Presence = &approvals.Presence{
		Agent:  func(context.Context, string) (bool, error) { return false, nil },
		Drives: func(string, string) bool { return false },
	}
	if err := e.Store.SetSecurityLevel(ctx, env.ID, store.LevelLocked); err != nil {
		t.Fatal(err)
	}
	tm, err := e.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", OnItsOwn: store.OwnActs})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := e.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "iris-1", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: tm.ID, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.SetChatState(ctx, env.ID, c.ID, store.ChatRunning, store.ChatIdle); err != nil {
		t.Fatal(err)
	}
	turn, err := e.Store.StartChatTurnAlone(ctx, c.ID, store.OriginChat, "", "")
	if err != nil {
		t.Fatal(err)
	}
	req := Request{EnvironmentID: env.ID, SandboxID: sb.ID, SandboxName: sb.Name, Host: "api.example.com", Port: 443}
	start := time.Now()
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrAlone) || !errors.Is(err, ErrNotAsked) {
		t.Fatalf("alone: %v, want ErrAlone", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the connection was held for %s", took)
	}
	pending, err := e.Store.Approvals(ctx, env.ID, store.StatusPending, 10)
	if err != nil || len(pending) != 1 || !pending[0].Alone {
		t.Fatalf("the recorded request: %+v %v", pending, err)
	}

	// The user wrote into the turn.
	if err := e.Store.JoinChatTurn(ctx, c.ID, turn.ID); err != nil {
		t.Fatal(err)
	}
	e.Hold = 50 * time.Millisecond
	if _, err := e.Decide(ctx, req); !errors.Is(err, ErrUndecided) || errors.Is(err, ErrNotAsked) {
		t.Fatalf("with the user there: %v", err)
	}
	if pending, _ = e.Store.Approvals(ctx, env.ID, store.StatusPending, 10); len(pending) != 1 || pending[0].Alone || pending[0].Attempts != 2 {
		t.Fatalf("asked with the user there: %+v", pending)
	}
}
