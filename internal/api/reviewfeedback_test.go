package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/acp/acptest"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestReviewFeedbackToANewChat: feedback can start a chat in the push's sandbox, with the
// review as its first prompt.
func TestReviewFeedbackToANewChat(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"On it"}}`)}}},
	}}
	h, s, _, env := newChatServer(t, agent)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir()}
	s.Integrations = integrations.Set{s.Git}
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	ctx := context.Background()
	payload, _ := json.Marshal(gitreview.PushReview{Sandbox: sb.Name, Branch: "main", New: strings.Repeat("b", 40)})
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, SandboxID: sb.ID, Kind: gitreview.KindPush, Subject: "cb/o/r:main", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateGitPush(ctx, store.GitPush{ID: store.NewID(), EnvironmentID: env.ID, SandboxID: sb.ID, ForgeName: "cb",
		Owner: "o", Repo: "r", Ref: "refs/heads/main", NewSHA: strings.Repeat("b", 40), ApprovalID: a.ID}); err != nil {
		t.Fatal(err)
	}
	envBase := testOrigin + "/api/environments/" + env.ID
	url := envBase + "/approvals/" + a.ID + "/feedback"
	for _, body := range []string{`{"newChat":true,"chat":"c1"}`, `{"newChat":true,"terminal":"claude"}`} {
		if rec := do(h, "POST", url, body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	// With no chat or terminal, the comments stay on the waiting push for its agent to read.
	if rec := do(h, "POST", url, `{"note":" rename x "}`); rec.Code != http.StatusOK || !decode[FeedbackOut](t, rec).Left {
		t.Fatalf("leave comments: %d %s", rec.Code, rec.Body)
	}
	if p, err := s.Store.GitPushByApproval(ctx, env.ID, a.ID); err != nil || p.Note != "rename x" || p.State != store.PushPending {
		t.Fatalf("push after leaving comments = %+v, %v", p, err)
	}
	rec := do(h, "POST", url, `{"newChat":true,"note":"Split the migration out."}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("feedback: %d %s", rec.Code, rec.Body)
	}
	out := decode[FeedbackOut](t, rec)
	if out.Chat == "" || out.Queued {
		t.Fatalf("feedback = %+v", out)
	}
	log := waitIdle(t, h, envBase+"/chats/"+out.Chat)
	if log.Chat.SandboxID != sb.ID || len(log.Items) == 0 || log.Items[0].User == nil ||
		!strings.Contains(log.Items[0].User.Text, "Review of your push") || !strings.Contains(log.Items[0].User.Text, "Split the migration out.") {
		t.Fatalf("log: %+v", log)
	}
}

// TestReviewFeedbackPreview: preview returns the message without sending it or leaving the
// note, and a prompt the user sends with feedbackFor marks the push as told.
func TestReviewFeedbackPreview(t *testing.T) {
	agent := &acptest.Agent{SessionID: "ses_1", Turns: []acptest.Turn{
		{Steps: []acptest.Step{{Update: json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"On it"}}`)}}},
	}}
	h, s, _, env := newChatServer(t, agent)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir()}
	s.Integrations = integrations.Set{s.Git}
	prov := createProvider(t, h, env, `{"name":"Anthropic","kind":"anthropic_api","apiKey":"`+providerKey+`"}`)
	sb := newChatSandbox(t, h, s, env, prov.ID, "claude")
	ctx := context.Background()
	other, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev-other", CPUs: 1, TeammateID: sb.TeammateID})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(gitreview.PushReview{Sandbox: sb.Name, Branch: "main", New: strings.Repeat("b", 40)})
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, SandboxID: sb.ID, Kind: gitreview.KindPush, Subject: "cb/o/r:main", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateGitPush(ctx, store.GitPush{ID: store.NewID(), EnvironmentID: env.ID, SandboxID: sb.ID, ForgeName: "cb",
		Owner: "o", Repo: "r", Ref: "refs/heads/main", NewSHA: strings.Repeat("b", 40), ApprovalID: a.ID}); err != nil {
		t.Fatal(err)
	}
	envBase := testOrigin + "/api/environments/" + env.ID
	c := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+sb.ID+"/chats", `{}`))
	elsewhere := decode[store.Chat](t, do(h, "POST", envBase+"/sandboxes/"+other.ID+"/chats", `{}`))

	rec := do(h, "POST", envBase+"/approvals/"+a.ID+"/feedback", `{"chat":"`+c.ID+`","note":"Split the migration out.","preview":true}`)
	out := decode[FeedbackOut](t, rec)
	if rec.Code != http.StatusOK || !strings.HasPrefix(out.Text, "Review of your push") || !strings.Contains(out.Text, "Split the migration out.") || out.Left || out.Queued {
		t.Fatalf("preview: %d %+v", rec.Code, out)
	}
	if p, err := s.Store.GitPushByApproval(ctx, env.ID, a.ID); err != nil || p.Note != "" || p.Delivered {
		t.Fatalf("push after preview = %+v, %v", p, err)
	}
	if log := decode[chat.Log](t, do(h, "GET", envBase+"/chats/"+c.ID, "")); len(log.Items) != 0 {
		t.Fatalf("preview sent: %+v", log.Items)
	}

	// A prompt for another sandbox's chat can't claim the push.
	if rec := do(h, "POST", envBase+"/chats/"+elsewhere.ID+"/queue", `{"text":"x","feedbackFor":"`+a.ID+`"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("other sandbox: %d %s", rec.Code, rec.Body)
	}
	sent, _ := json.Marshal(map[string]string{"text": out.Text + "\n\nAlso rename x.", "feedbackFor": a.ID})
	rec = do(h, "POST", envBase+"/chats/"+c.ID+"/queue", string(sent))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	log := waitIdle(t, h, envBase+"/chats/"+c.ID)
	if len(log.Items) == 0 || log.Items[0].User == nil || !strings.Contains(log.Items[0].User.Text, "Also rename x.") {
		t.Fatalf("log: %+v", log)
	}
	if p, err := s.Store.GitPushByApproval(ctx, env.ID, a.ID); err != nil || !p.Delivered {
		t.Fatalf("push after the prompt = %+v, %v", p, err)
	}
}
