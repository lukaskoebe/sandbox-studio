package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/connected"
	"github.com/lukaskoebe/sandbox-studio/internal/nextstep"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// What another Studio of the owner's shows: the teammates with what each does, the requests that
// wait in a line with the page that answers them, and the last threads. A connection nobody holds
// any more isn't answered from there.
func TestSummaryNamesWhatWaits(t *testing.T) {
	h, s := newTestServer(t)
	ctx := t.Context()
	env, err := s.Store.CreateEnvironment(ctx, "Home lab")
	if err != nil {
		t.Fatal(err)
	}
	iris, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "greenhouse", TeammateID: iris.ID})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: iris.ID, Harness: "claude", Title: "Water the tomatoes"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.SetChatState(ctx, env.ID, chat.ID, store.ChatRunning); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: iris.ID, Harness: "claude", Title: "A check-in", Heartbeat: true}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []store.Approval{
		{Kind: policy.KindNetwork, Subject: "seeds.example.org:443", Payload: []byte(`{"host":"seeds.example.org","port":443,"sandboxName":"greenhouse"}`)},
		{Kind: policy.KindNetwork, Subject: "alone.example.org:443", Payload: []byte(`{"host":"alone.example.org","port":443}`), Alone: true},
		{Kind: nextstep.Kind, Subject: "a next step", Payload: []byte(`{}`)},
	} {
		a.EnvironmentID, a.SandboxID = env.ID, sb.ID
		if _, _, err := s.Store.RequestApproval(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	res := do(h, http.MethodGet, "http://127.0.0.1:7878/api/summary", "")
	var sum connected.Summary
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &sum) != nil {
		t.Fatalf("%d %s", res.Code, res.Body)
	}
	var e connected.EnvironmentSummary
	for _, v := range sum.Environments {
		if v.ID == env.ID {
			e = v
		}
	}
	if e.Waiting != 1 || len(e.Teammates) != 1 || e.Teammates[0].Name != "Iris" || e.Teammates[0].Waiting != 1 || e.Teammates[0].Working != 1 {
		t.Errorf("teammates = %+v, %d wait", e.Teammates, e.Waiting)
	}
	if len(e.Requests) != 1 || e.Requests[0].Text != "Iris (greenhouse) wants to reach seeds.example.org:443." || e.Requests[0].Path != "/e/"+env.ID || e.Requests[0].Once {
		t.Errorf("requests = %+v", e.Requests)
	}
	if len(e.Threads) != 1 || e.Threads[0].Title != "Water the tomatoes" || !e.Threads[0].Working || e.Threads[0].Teammate != iris.ID {
		t.Errorf("threads = %+v", e.Threads)
	}
}
