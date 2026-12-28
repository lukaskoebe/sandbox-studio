package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A teammate's turn budget shows today's turns, and sets within its range.
func TestTeammateTurns(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Atlas", Harness: "claude", GitName: "Atlas", GitEmail: "atlas@agents.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	url := "http://localhost:7878/api/environments/" + env.ID + "/teammates/" + tm.ID + "/turns"
	if rec := do(h, http.MethodGet, url, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without budgets: %d", rec.Code)
	}
	s.Budget = &budget.Service{Store: s.Store, Bus: s.Bus}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Budget.Spend(ctx, sb, "", budget.Watch); err != nil {
		t.Fatal(err)
	}

	rec := do(h, http.MethodGet, url, "")
	var u budget.TurnBudget
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &u) != nil || u.PerDay != 48 || u.Used != 1 || u.Kinds[budget.Watch] != 1 {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPut, url, `{"perDay":1001}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("past the most: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodPut, url, `{"perDay":0}`)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &u) != nil || u.PerDay != 0 {
		t.Fatalf("no limit: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodPut, url, `{"perDay":0,"weekShare":25}`)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &u) != nil || u.WeekShare != 25 || u.Subscription {
		t.Fatalf("a share of the week: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, http.MethodPut, url, `{"perDay":5}`)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &u) != nil || u.WeekShare != 25 || u.PerDay != 5 {
		t.Fatalf("a share left out: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodGet, "http://localhost:7878/api/environments/"+env.ID+"/teammates/nope/turns", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("no teammate: %d", rec.Code)
	}
}
