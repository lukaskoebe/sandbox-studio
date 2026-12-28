package chat

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
)

// A check opens a session and sends no prompt, and leaves no chat behind.
func TestCheckAgent(t *testing.T) {
	f := newFixture(t, &acptest.Agent{})
	ctx := context.Background()
	if err := f.s.CheckAgent(ctx, f.sb, f.launch()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.agent.Calls, "session/new") || len(f.agent.Prompts) != 0 {
		t.Fatalf("calls: %v, prompts: %d", f.agent.Calls, len(f.agent.Prompts))
	}
	if chats, err := f.s.Store.Chats(ctx, f.sb.EnvironmentID, f.sb.ID); err != nil || len(chats) != 1 {
		t.Fatalf("chats: %+v, %v", chats, err)
	}
	if err := f.s.CheckAgent(ctx, f.sb, Launch{}); err == nil {
		t.Fatal("checked no agent")
	}

	f = newFixture(t, &acptest.Agent{AuthRequired: true})
	if err := f.s.CheckAgent(ctx, f.sb, f.launch()); err == nil || !strings.Contains(err.Error(), "new session") {
		t.Fatalf("an agent that opens no session: %v", err)
	}
}

func TestWorking(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{Steps: []acptest.Step{{Hang: true}}}}})
	ctx := context.Background()
	if why, err := f.s.Working(ctx, f.sb, 0); err != nil || why != "" {
		t.Fatalf("an idle chat: %q, %v", why, err)
	}
	if why, err := f.s.Working(ctx, f.sb, time.Hour); err != nil || why == "" {
		t.Fatalf("a chat used just now: %q, %v", why, err)
	}
	f.send(t, "work")
	if why, err := f.s.Working(ctx, f.sb, 0); err != nil || why == "" {
		t.Fatalf("a running chat: %q, %v", why, err)
	}
}
