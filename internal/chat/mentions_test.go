package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A message that mentions another chat of the environment sends the agent that chat's
// conversation, condensed, after the message; a chat can't mention itself, a deleted one or
// another environment's.
func TestSendMentionsAChat(t *testing.T) {
	f := newFixture(t, &acptest.Agent{Turns: []acptest.Turn{{
		Steps: steps(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Rounded the discount down."}}`,
			`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"secret thinking"}}`,
			`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"go   test ./...","kind":"execute","status":"in_progress"}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"failed","content":[{"type":"content","content":{"type":"text","text":"tool output"}}]}`),
	}}})
	ctx := context.Background()
	env := f.sb.EnvironmentID
	f.wait(t, f.send(t, "Fix the coupon\nrounding").ID)
	if _, err := f.s.Rename(ctx, env, f.chat.ID, "Coupon fix"); err != nil {
		t.Fatal(err)
	}
	other, err := f.s.Create(ctx, f.sb, "opencode")
	if err != nil {
		t.Fatal(err)
	}
	mention := Mention{Chat: f.chat.ID, Title: "Coupon fix"}
	for _, bad := range [][]Mention{
		{{Chat: other.ID, Title: "itself"}},
		{{Chat: "nope", Title: "gone"}},
		{{Chat: f.chat.ID, Path: "a.go"}},
		{{Chat: "1"}, {Chat: "2"}, {Chat: "3"}, {Chat: "4"}, {Chat: "5"}, {Chat: "6"}},
	} {
		if _, err := f.s.Send(ctx, env, other.ID, f.launch(), Prompt{Text: "see", Mentions: bad}); !errors.Is(err, ErrInvalid) {
			t.Errorf("mentions %+v: err = %v", bad, err)
		}
	}
	elsewhere, err := f.s.Store.CreateEnvironment(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.chatMentions(ctx, store.Chat{ID: "x", EnvironmentID: elsewhere.ID}, []Mention{mention}); !errors.Is(err, ErrInvalid) {
		t.Errorf("another environment's chat: err = %v", err)
	}

	text := `What did @"Coupon fix" change?`
	turn := mustSend(t, f, other.ID, Prompt{Text: text, Mentions: []Mention{mention, mention}})
	f.chat = other // f.wait waits for f.chat
	f.wait(t, turn.ID)
	var blocks []struct{ Type, Text string }
	if err := json.Unmarshal(f.agent.Prompts[len(f.agent.Prompts)-1], &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[0].Text != text || blocks[1].Type != "text" {
		t.Fatalf("blocks = %+v", blocks)
	}
	got := blocks[1].Text
	for _, want := range []string{
		"<studio-chat>\nThe message's @\"Coupon fix\" is this other chat of Sandbox Studio:\nTitle: Coupon fix\n",
		"Agent: opencode, Ada's, on the computer ada-dev\n",
		"user: Fix the coupon\n  rounding\n",
		"assistant: Rounded the discount down.\n",
		"assistant: [tool] go test ./... (failed)\n",
		"</studio-chat>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the chat's text lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"secret thinking", "tool output", "another computer"} {
		if strings.Contains(got, not) {
			t.Errorf("the chat's text has %q:\n%s", not, got)
		}
	}
	// The message keeps its mentions as sent.
	log, err := f.s.Get(ctx, env, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u := log.Items[0].User; u == nil || len(u.Mentions) != 2 || u.Mentions[0].Chat != mention.Chat {
		t.Fatalf("user item %+v", log.Items[0])
	}
}

// A long conversation keeps its end, from a line's start.
func TestChatDigestKeepsTheEnd(t *testing.T) {
	var items []store.ChatItem
	for i := range 300 {
		body, _ := json.Marshal(UserBody{Text: strings.Repeat("x", 100) + string(rune('a'+i%26))})
		items = append(items, store.ChatItem{Seq: i + 1, Kind: KindUser, Body: body})
	}
	digest, cut := chatDigest(items)
	if !cut || len(digest) > maxChatDigest || !strings.HasPrefix(digest, "user: ") || !strings.HasSuffix(digest, "x"+string(rune('a'+299%26))+"\n") {
		t.Fatalf("cut %v, %d bytes, starts %q", cut, len(digest), digest[:20])
	}
	if d, cut := chatDigest(items[:3]); cut || strings.Count(d, "\n") != 3 {
		t.Fatalf("short: cut %v %q", cut, d)
	}
}

func mustSend(t *testing.T, f *fixture, chatID string, p Prompt) store.ChatTurn {
	t.Helper()
	turn, err := f.s.Send(context.Background(), f.sb.EnvironmentID, chatID, f.launch(), p)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

// The chats one message mentions share maxChatDigests: a short digest stays whole and leaves
// the rest to the long ones, each of which keeps its end.
func TestShareDigests(t *testing.T) {
	long := func(c byte) string { return strings.Repeat(strings.Repeat(string(c), 99)+"\n", maxChatDigest/100) }
	digests := []string{long('a'), "user: short\n", long('b'), long('c')}
	cuts := make([]bool, len(digests))
	shareDigests(digests, cuts, maxChatDigests)
	total := 0
	for _, d := range digests {
		total += len(d)
	}
	if total > maxChatDigests || digests[1] != "user: short\n" || cuts[1] {
		t.Fatalf("%d bytes, short %q cut %v", total, digests[1], cuts[1])
	}
	for _, i := range []int{0, 2, 3} {
		if !cuts[i] || len(digests[i]) < maxChatDigests/3-200 || !strings.HasSuffix(digests[i], "\n") || digests[i][0] == '\n' {
			t.Fatalf("digest %d: cut %v, %d bytes", i, cuts[i], len(digests[i]))
		}
	}
}
