package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/apps"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Apps are listed by environment and teammate, with how they stand; a page has nothing to
// start or stop; removing one takes its row.
func TestApps(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	env, err := s.Store.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	base := "http://localhost:7878/api/environments/" + env.ID + "/apps"
	if rec := do(h, http.MethodGet, base, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without the service: %d", rec.Code)
	}
	s.Apps = &apps.Service{Store: s.Store, Bus: s.Bus}
	page, err := s.Store.SetApp(ctx, store.App{EnvironmentID: env.ID, TeammateID: tm.ID, Name: "prices", Title: "Prices", Page: "projects/prices/index.html"})
	if err != nil {
		t.Fatal(err)
	}
	served, err := s.Store.SetApp(ctx, store.App{EnvironmentID: env.ID, TeammateID: tm.ID, Name: "desk", Title: "Desk",
		Serve: &store.AppServe{Job: "desk", Command: "serve", Port: 8000, Restart: store.RestartOnFailure, MaxRetries: 5, Start: store.AppOnOpen, IdleStop: 30}})
	if err != nil {
		t.Fatal(err)
	}
	var list []apps.AppState
	rec := do(h, http.MethodGet, base+"?teammateId="+tm.ID, "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list) != 2 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	for _, a := range list {
		if a.State != apps.StateFailed || a.Reason == "" || a.TeammateName != "Ada" {
			t.Errorf("%s: %+v", a.Name, a)
		}
	}
	rec = do(h, http.MethodGet, base+"?teammateId=nobody", "")
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("a stranger's: %s", rec.Body)
	}
	if rec := do(h, http.MethodPost, base+"/"+page.ID+"/open", ""); rec.Code != http.StatusOK {
		t.Errorf("open a page: %d %s", rec.Code, rec.Body)
	}
	for _, what := range []string{"stop", "restart"} {
		if rec := do(h, http.MethodPost, base+"/"+page.ID+"/"+what, ""); rec.Code != http.StatusConflict {
			t.Errorf("%s a page: %d %s", what, rec.Code, rec.Body)
		}
	}
	for _, id := range []string{"nope", served.ID + "x"} {
		if rec := do(h, http.MethodGet, base+"/"+id, ""); rec.Code != http.StatusNotFound {
			t.Errorf("a stranger: %d", rec.Code)
		}
	}
	if rec := do(h, http.MethodDelete, base+"/"+served.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodGet, base+"/"+served.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("after removing it: %d", rec.Code)
	}
	if left, err := s.Store.Apps(ctx, env.ID); err != nil || len(left) != 1 {
		t.Errorf("left %v, %v", left, err)
	}
}
