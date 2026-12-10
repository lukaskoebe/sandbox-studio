package api

import (
	"context"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TestApprovalSaysWhatWaitsOnIt: a pending approval of any kind says whether an action is held
// for its answer now, and until when if the hold has an end.
func TestApprovalSaysWhatWaitsOnIt(t *testing.T) {
	ctx := context.Background()
	h, s := newTestServer(t)
	if s.Waiters == nil {
		s.Waiters = &approvals.Waiters{}
	}
	env := newEnvironment(t, s, "work")
	a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, Kind: "credential.issue", Subject: "Ada asks for credentials from AWS_JOB"})
	if err != nil {
		t.Fatal(err)
	}
	view := func() ApprovalView {
		t.Helper()
		for _, v := range decode[[]ApprovalView](t, do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/approvals?status=pending", "")) {
			if v.ID == a.ID {
				return v
			}
		}
		t.Fatal("the approval isn't listed")
		return ApprovalView{}
	}
	if v := view(); v.Held || v.HeldUntil != nil {
		t.Fatalf("nothing waits: %+v %v", v.Held, v.HeldUntil)
	}
	until := time.Now().Add(time.Minute)
	timed := s.Waiters.Hold(a.ID, until)
	if v := view(); !v.Held || v.HeldUntil == nil || !v.HeldUntil.Equal(until) {
		t.Fatalf("a held call: %+v %v", v.Held, v.HeldUntil)
	}
	open := s.Waiters.Hold(a.ID, time.Time{})
	if v := view(); !v.Held || v.HeldUntil != nil {
		t.Fatalf("one that waits as long as it takes: %+v %v", v.Held, v.HeldUntil)
	}
	open()
	timed()
	if v := view(); v.Held || v.HeldUntil != nil {
		t.Fatalf("after the holds ended: %+v %v", v.Held, v.HeldUntil)
	}
	// A decided approval holds nothing, whatever still runs for it.
	defer s.Waiters.Hold(a.ID, until)()
	if err := s.Store.DecideApproval(ctx, env.ID, a.ID, store.StatusDenied, ""); err != nil {
		t.Fatal(err)
	}
	got := decode[ApprovalView](t, do(h, "GET", testOrigin+"/api/environments/"+env.ID+"/approvals/"+a.ID, ""))
	if got.Held || got.HeldUntil != nil {
		t.Fatalf("a decided approval: %+v %v", got.Held, got.HeldUntil)
	}
}
