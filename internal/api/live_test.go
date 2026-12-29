package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// liveMsg is any message of the UI's socket.
type liveMsg struct {
	Type   string          `json:"type"`
	Change events.Event    `json:"change"`
	Sub    int64           `json:"sub"`
	Event  string          `json:"event"`
	Rev    int64           `json:"rev"`
	Data   json.RawMessage `json:"data"`
	Status int             `json:"status"`
}

// dialLive opens the UI's socket on srv and returns its messages, and a function that sends one.
func dialLive(t *testing.T, srv *httptest.Server) (<-chan liveMsg, func(liveIn)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	ch := make(chan liveMsg, 256)
	go func() {
		defer close(ch)
		for {
			var m liveMsg
			if wsjson.Read(ctx, c, &m) != nil {
				return
			}
			ch <- m
		}
	}()
	return ch, func(in liveIn) {
		if err := wsjson.Write(ctx, c, in); err != nil {
			t.Fatal(err)
		}
	}
}

// nextLive returns the next message that matches, skipping the others.
func nextLive(t *testing.T, ch <-chan liveMsg, what string, match func(liveMsg) bool) liveMsg {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-ch:
			if !ok {
				t.Fatalf("the socket closed waiting for %s", what)
			}
			if match(m) {
				return m
			}
		case <-timeout:
			t.Fatalf("no %s", what)
		}
	}
}

// TestLiveSocket: one socket carries the change notices and the chats its tab follows, each
// with the events of its stream, from the rev it asks for; a chat that is deleted, or never
// was, ends its follow with a 404.
func TestLiveSocket(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"One"}}`)}}},
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Two"}}`)}}},
	}}
	h, s, _, env := newChatServer(t, agent)
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	srv := httptest.NewServer(h)
	defer srv.Close()
	envBase := testOrigin + "/api/environments/" + env.ID
	a := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{"text":"First"}`))
	waitIdle(t, h, envBase+"/chats/"+a.ID)
	b := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{}`))

	// Another site's page can't open it.
	_, resp, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live",
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://example.com"}}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("another origin: %v %v", resp, err)
	}

	ch, send := dialLive(t, srv)

	// A page that was away asks whether the socket still works.
	send(liveIn{Type: "ping"})
	nextLive(t, ch, "pong", func(m liveMsg) bool { return m.Type == "pong" })

	// The socket listens for changes from its open on.
	s.Bus.Publish(events.Event{Topic: events.TopicRules, EnvironmentID: env.ID})
	nextLive(t, ch, "the change", func(m liveMsg) bool {
		return m.Type == "change" && m.Change.Topic == events.TopicRules && m.Change.EnvironmentID == env.ID
	})

	// Two chats on the one socket, each under the tab's name for it.
	send(liveIn{Type: "follow", Sub: 1, Env: env.ID, Chat: a.ID})
	one := nextLive(t, ch, "the first turn's message", func(m liveMsg) bool {
		return m.Sub == 1 && m.Event == "item" && strings.Contains(string(m.Data), `"One"`)
	})
	idle := nextLive(t, ch, "the chat", func(m liveMsg) bool { return m.Sub == 1 && m.Event == "chat" })
	if idle.Rev < one.Rev || !strings.Contains(string(idle.Data), `"state":"idle"`) {
		t.Fatalf("chat %d %s after item %d", idle.Rev, idle.Data, one.Rev)
	}
	send(liveIn{Type: "follow", Sub: 2, Env: env.ID, Chat: b.ID})
	nextLive(t, ch, "the other chat", func(m liveMsg) bool {
		return m.Sub == 2 && m.Event == "chat" && strings.Contains(string(m.Data), b.ID)
	})
	nextLive(t, ch, "its queue", func(m liveMsg) bool { return m.Sub == 2 && m.Event == "queue" && string(m.Data) == "[]" })
	// Not in this environment, or not at all: 404.
	send(liveIn{Type: "follow", Sub: 3, Env: "elsewhere", Chat: a.ID})
	if m := nextLive(t, ch, "the end", func(m liveMsg) bool { return m.Sub == 3 }); m.Type != "end" || m.Status != http.StatusNotFound {
		t.Fatalf("a chat of another environment: %+v", m)
	}

	// Followed again from the last rev, the chat sends only what changed since: the second turn.
	send(liveIn{Type: "unfollow", Sub: 1})
	send(liveIn{Type: "follow", Sub: 4, Env: env.ID, Chat: a.ID, After: idle.Rev})
	nextLive(t, ch, "the chat again", func(m liveMsg) bool { return m.Sub == 4 && m.Event == "chat" })
	if rec := do(h, "POST", envBase+"/chats/"+a.ID+"/prompt", `{"text":"Second"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("prompt: %d %s", rec.Code, rec.Body)
	}
	nextLive(t, ch, "the second turn", func(m liveMsg) bool {
		switch {
		case m.Sub == 1:
			t.Fatalf("an unfollowed chat sent %+v", m)
		case m.Sub == 4 && (m.Event == "item" || m.Event == "turn") && m.Rev <= idle.Rev:
			t.Fatalf("resent %s %d", m.Data, m.Rev)
		}
		return m.Sub == 4 && m.Event == "item" && strings.Contains(string(m.Data), `"Two"`)
	})

	// Deleting the chat ends its follow; the other goes on.
	if rec := do(h, "DELETE", envBase+"/chats/"+a.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if m := nextLive(t, ch, "the end", func(m liveMsg) bool { return m.Sub == 4 && m.Type == "end" }); m.Status != http.StatusNotFound {
		t.Fatalf("deleted: %+v", m)
	}
	if rec := do(h, "PUT", envBase+"/chats/"+b.ID+"/title", `{"title":"Renamed"}`); rec.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	nextLive(t, ch, "the rename", func(m liveMsg) bool {
		return m.Sub == 2 && m.Event == "chat" && strings.Contains(string(m.Data), `"Renamed"`)
	})
}
