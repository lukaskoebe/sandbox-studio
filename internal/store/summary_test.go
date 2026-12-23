package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSummary(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "studio.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	work, err := s.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := s.CreateEnvironment(ctx, "quiet")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: work.ID, Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	for i, state := range []string{ChatRunning, ChatRunning, ""} {
		c, err := s.CreateChat(ctx, Chat{EnvironmentID: work.ID, SandboxID: sb.ID, TeammateID: "tm", Harness: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		if state != "" {
			if _, err := s.SetChatState(ctx, work.ID, c.ID, state); err != nil {
				t.Fatal(i, err)
			}
		}
	}
	for _, a := range []Approval{
		{Kind: "network.connect", Subject: "a.example:443"},
		{Kind: "git.push", Subject: "main"},
		{Kind: "network.connect", Subject: "alone.example:443", Alone: true},
		{Kind: "suggest.rule", Subject: "a rule"},
		{Kind: "chat.next", Subject: "a next step"},
		{Kind: "git.push", Subject: "decided"},
	} {
		a.EnvironmentID, a.SandboxID, a.Payload = work.ID, sb.ID, []byte(`{}`)
		got, _, err := s.RequestApproval(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if a.Subject == "decided" {
			if err := s.DecideApproval(ctx, work.ID, got.ID, StatusDenied, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE approvals SET created_at = 1000 WHERE subject = 'main'"); err != nil {
		t.Fatal(err)
	}
	list, err := s.Summary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]EnvironmentSummary{}
	for _, e := range list {
		by[e.ID] = e
	}
	w := by[work.ID]
	if w.Name != "work" || w.Waiting != 2 || w.Working != 2 || time.Since(w.Newest) > time.Minute {
		t.Errorf("work = %+v", w)
	}
	if q := by[quiet.ID]; q != (EnvironmentSummary{ID: quiet.ID, Name: "quiet"}) {
		t.Errorf("quiet = %+v", q)
	}
}
