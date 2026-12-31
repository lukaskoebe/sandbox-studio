package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/browser"
	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Where the teammate's settings live in its repository, a browser rule for good is the user's
// commit to browser/rules.yaml: from a card, from the browser's settings, and a revoke.
func TestBrowserRulesCommit(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Memory = memory.New(s.Store.DB(), nil, s.Log)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log}
	s.Memory.SetRepoHook(s.MemRepo)
	s.SettingsRepo = &configrepo.Service{Store: s.Store, Repos: s.Git, Tasks: s.tasks(), Sign: s.MemRepo.Signature, Settle: s.Policy.Settle, Log: s.Log}
	s.Git.Signature = s.MemRepo.Signature
	s.Browser = &browser.Service{Store: s.Store, VMs: browserVMs{s.Store}, Runner: noRunner{}, Dir: t.TempDir()}
	s.Integrations = append(s.Integrations, s.Git, s.Browser)
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	base := testOrigin + "/api/environments/" + env.ID
	teammate := base + "/teammates/" + tm.ID
	if rec := do(h, "PUT", teammate+"/repository", `{"on":true}`); rec.Code != http.StatusOK {
		t.Fatalf("repository on: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", teammate+"/settings/storage", `{"storage":"repository"}`); rec.Code != http.StatusOK {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	file := func() string {
		rec := do(h, "GET", teammate+"/repository/file?path="+studiorepo.BrowserRulesFile, "")
		if rec.Code != http.StatusOK {
			return ""
		}
		return decode[RepoFile](t, rec).Text
	}
	decide := func(origin, body string) {
		t.Helper()
		payload, _ := json.Marshal(browser.ActionPayload{TeammateID: tm.ID, TeammateName: "Iris", Action: "click", Origin: origin, Label: "Buy"})
		a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, Kind: browser.KindAction, Subject: "Iris: click on " + origin, Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		if rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", body); rec.Code != http.StatusOK {
			t.Fatalf("decide %s: %d %s", origin, rec.Code, rec.Body)
		}
	}

	decide("https://shop.example", `{"action":"allow","lifetime":"always"}`)
	if y := file(); !strings.Contains(y, "site: https://shop.example\n    action: click\n    answer: allow") {
		t.Fatalf("after an answer for good:\n%s", y)
	}
	decide("https://hour.example", `{"action":"allow","lifetime":"1h"}`)
	if y := file(); strings.Contains(y, "hour.example") {
		t.Fatalf("an answer for an hour is in the file:\n%s", y)
	}
	rec := do(h, "POST", teammate+"/browser/patterns", `{"verdict":"deny","action":"*","origin":"https://ads.example"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(file(), "site: https://ads.example\n    answer: deny") {
		t.Fatalf("a rule from the settings: %d %s\n%s", rec.Code, rec.Body, file())
	}
	if rec := do(h, "DELETE", teammate+"/browser/patterns/"+decode[store.BrowserPattern](t, rec).ID, ""); rec.Code != http.StatusNoContent || strings.Contains(file(), "ads.example") {
		t.Fatalf("removing it: %d %s\n%s", rec.Code, rec.Body, file())
	}

	// Revoking both kept answers: the lasting one leaves the file.
	for _, g := range decode[[]approvals.Grant](t, do(h, "GET", base+"/grants", "")) {
		if rec := do(h, "DELETE", base+"/grants?id="+g.ID, ""); rec.Code != http.StatusNoContent {
			t.Fatalf("revoke %s: %d %s", g.What, rec.Code, rec.Body)
		}
	}
	if pats, _ := s.Store.BrowserPatterns(ctx, env.ID, tm.ID); len(pats) != 0 || file() != "" {
		t.Fatalf("after revoking: %+v\n%s", pats, file())
	}
}
