package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/reminders"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The reminders list by chat and computer, pending ones first, and the user cancels one.
func TestReminders(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Store.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, Harness: "claude", Title: "Deploy"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r, _, err := s.Store.AddReminder(ctx, store.Reminder{ID: store.NewID(), EnvironmentID: env.ID, SandboxID: sb.ID, ChatID: c.ID,
		Note: "check the deploy", CreatedAt: now, DueAt: now.Add(20 * time.Minute)}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID + "/reminders"
	var list []store.Reminder
	rec := do(h, http.MethodGet, base+"?chatId="+c.ID+"&live=true", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].Chat != "Deploy" {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, base+"/"+r.ID+"/cancel", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without the service: %d", rec.Code)
	}
	s.Reminders = &reminders.Service{Store: s.Store, Bus: s.Bus}
	var got store.Reminder
	rec = do(h, http.MethodPost, base+"/"+r.ID+"/cancel", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.State != store.ReminderCancelled {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPost, base+"/nope/cancel", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cancel a stranger: %d", rec.Code)
	}
	rec = do(h, http.MethodGet, base+"?sandboxId="+sb.ID+"&live=true", "")
	if json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 0 {
		t.Fatalf("live after cancel: %s", rec.Body)
	}
	rec = do(h, http.MethodGet, base+"?sandboxId="+sb.ID, "")
	if json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].State != store.ReminderCancelled {
		t.Fatalf("all after cancel: %s", rec.Body)
	}
}
