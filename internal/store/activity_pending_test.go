package store

import (
	"context"
	"testing"
)

// A decision on a request of a teammate with a Studio repository takes a row the moment it is
// made, whichever way it is made; the user's answer adds who and how; other teammates' and
// pending requests take none.
func TestActivityRows(t *testing.T) {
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
	iris, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	ada, err := s.CreateTeammate(ctx, Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTeammateStudioRepo(ctx, env.ID, iris.ID, true); err != nil {
		t.Fatal(err)
	}
	mine, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: env.ID, Name: "iris-1", TeammateID: iris.ID})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := s.CreateSandbox(ctx, Sandbox{EnvironmentID: env.ID, Name: "ada-1", TeammateID: ada.ID})
	if err != nil {
		t.Fatal(err)
	}

	ask := func(sb Sandbox, subject string) Approval {
		a, _, err := s.RequestApproval(ctx, Approval{EnvironmentID: env.ID, SandboxID: sb.ID, Kind: "network", Subject: subject, Payload: []byte(`{"host":"x"}`)})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := ask(mine, "api.example.com:443")
	ask(mine, "waits.example.com:443")
	b := ask(theirs, "other.example.com:443")
	if err := s.DecideApproval(ctx, env.ID, a.ID, StatusApproved, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideApproval(ctx, env.ID, b.ID, StatusDenied, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.NoteActivityDecision(ctx, a.ID, ActivityDecision{Lifetime: "always", Scope: "teammate", By: "user", Note: "builds", Commit: "c0ffee"}); err != nil {
		t.Fatal(err)
	}
	c := ask(mine, "once.example.com:443")
	if err := s.DecideApprovalOnce(ctx, env.ID, c.ID, StatusDenied); err != nil {
		t.Fatal(err)
	}
	// Decided without asking, as the security level does.
	if _, err := s.RecordDecided(ctx, Approval{EnvironmentID: env.ID, SandboxID: mine.ID, Kind: "network", Subject: "open.example.com:443",
		Payload: []byte(`{"decided":"open"}`)}, StatusApproved, ""); err != nil {
		t.Fatal(err)
	}

	owners, err := s.ActivityOwners(ctx)
	if err != nil || len(owners) != 1 || owners[0].TeammateID != iris.ID {
		t.Fatalf("owners %+v, %v", owners, err)
	}
	rows, err := s.PendingActivity(ctx, env.ID, iris.ID, 10)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows %+v, %v", rows, err)
	}
	r := rows[0]
	if r.ApprovalID != a.ID || r.Kind != "network" || r.Subject != "api.example.com:443" || r.Computer != "iris-1" || r.Decision != StatusApproved ||
		r.Lifetime != "always" || r.Scope != "teammate" || r.By != "user" || r.Note != "builds" || r.Commit != "c0ffee" || r.DecidedAt.IsZero() || !r.Noted {
		t.Fatalf("row: %+v", r)
	}
	if rows[1].Decision != "denied once" || rows[1].By != "" || rows[1].Noted {
		t.Fatalf("once: %+v", rows[1])
	}
	if rows[2].By != "open" || rows[2].Decision != StatusApproved {
		t.Fatalf("level: %+v", rows[2])
	}

	// The rows outlive their computer, and go once committed.
	if err := s.DeleteSandbox(ctx, env.ID, mine.ID); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.PendingActivity(ctx, env.ID, iris.ID, 10); len(rows) != 3 {
		t.Fatalf("after the computer went: %d rows", len(rows))
	}
	if err := s.ClearActivity(ctx, env.ID, iris.ID, rows[1].Seq); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.PendingActivity(ctx, env.ID, iris.ID, 10); len(rows) != 1 || rows[0].By != "open" {
		t.Fatalf("after clearing: %+v", rows)
	}
}
