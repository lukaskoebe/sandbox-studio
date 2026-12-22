package store

import (
	"context"
	"testing"
)

// What isn't news leaves a chat its place in the list, and still goes to the chat's tabs with a
// rev of its own.
func TestQuietChangesKeepTheChatsPlace(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	env, err := s.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: env.ID, Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateChat(ctx, Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: "tm", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.StartChatTurn(ctx, c.ID, OriginChat, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE chats SET updated_at = 1000 WHERE id = ?", c.ID); err != nil {
		t.Fatal(err)
	}
	rev := c.Rev
	check := func(what string, moved bool) {
		t.Helper()
		got, err := s.Chat(ctx, env.ID, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Rev <= rev || (got.UpdatedAt.Unix() != 1000) != moved {
			t.Fatalf("%s: rev %d after %d, updated %v; want moved %v", what, got.Rev, rev, got.UpdatedAt, moved)
		}
		rev = got.Rev
	}
	item := ChatItem{ChatID: c.ID, TurnID: turn.ID, Kind: "marker", Body: []byte(`{}`)}
	if _, err := s.AddQuietChatItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	check("a quiet item", false)
	for _, state := range []string{ChatRunning, ChatIdle} {
		if _, err := s.HoldChatState(ctx, env.ID, c.ID, state); err != nil {
			t.Fatal(err)
		}
		check("held "+state, false)
	}
	if _, err := s.AddChatItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	check("an item", true)
}
