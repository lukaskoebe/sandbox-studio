package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// TestLastingAnswerCommits: for a teammate whose settings live in its repository, the user's
// lasting answer to a network request for the teammate is their commit to network/rules.yaml,
// naming the card; an answer for a time stays a grant. Every answer is a row of the activity
// log, with who answered and the commit, which Settings → Activity downloads before Studio
// commits the day's rows.
func TestLastingAnswerCommits(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Memory = memory.New(s.Store.DB(), nil, s.Log)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log}
	s.Memory.SetRepoHook(s.MemRepo)
	s.SettingsRepo = &configrepo.Service{Store: s.Store, Repos: s.Git, Tasks: s.tasks(), Sign: s.MemRepo.Signature, Settle: s.Policy.Settle, Log: s.Log}
	s.Git.Signature = s.MemRepo.Signature
	s.Integrations = append(s.Integrations, s.Git)
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "iris-1", TeammateID: tm.ID})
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
	ask := func(host string) store.Approval {
		payload, _ := json.Marshal(map[string]any{"host": host, "port": 443, "sandboxName": sb.Name})
		a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, SandboxID: sb.ID, Kind: "network", Subject: host + ":443", Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	file := func(p string) string {
		return decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path="+p, "")).Text
	}
	tip := func() *object.Commit {
		var c *object.Commit
		if err := s.Git.ReadStudioRepo(tm, func(repo *git.Repository) error {
			var err error
			c, err = studiorepo.Resolve(repo, "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// For good, for the teammate: the user's commit.
	a := ask("api.example.com")
	if rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", `{"action":"allow","scope":"teammate","note":"the build needs it"}`); rec.Code != http.StatusOK {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.RulesFile); !strings.Contains(got, "host: api.example.com") || !strings.Contains(got, "note: the build needs it") {
		t.Fatalf("rules.yaml:\n%s", got)
	}
	c := tip()
	if c.Author.Email == studiorepo.Studio.Email || !strings.HasPrefix(c.Message, "Allow api.example.com:443\n") ||
		studiorepo.Trailer(c.Message, "Approval") != a.ID {
		t.Fatalf("the answer's commit: %s <%s>\n%s", c.Author.Name, c.Author.Email, c.Message)
	}
	lasting := c.Hash.String()
	// Its rule is the file's: a land of main keeps it, with its origin.
	rules, _ := s.Store.Rules(ctx, env.ID)
	if len(rules) != 1 || rules[0].Origin != store.OriginApproval || rules[0].TeammateID != tm.ID {
		t.Fatalf("rules: %+v", rules)
	}

	// For a time it stays a grant: no commit.
	b := ask("cdn.example.com")
	if rec := do(h, "POST", base+"/approvals/"+b.ID+"/decide", `{"action":"allow","scope":"teammate","lifetime":"1h"}`); rec.Code != http.StatusOK {
		t.Fatalf("allow for an hour: %d %s", rec.Code, rec.Body)
	}
	if tip().Hash.String() != lasting || strings.Contains(file(studiorepo.RulesFile), "cdn.example.com") {
		t.Fatalf("an answer for a time was committed:\n%s", file(studiorepo.RulesFile))
	}
	d := ask("ads.example.com")
	if rec := do(h, "POST", base+"/approvals/"+d.ID+"/decide", `{"action":"dismiss"}`); rec.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", rec.Code, rec.Body)
	}

	// The activity log: a row per answer, with who and how, downloadable before the day's commit.
	rec := do(h, "GET", teammate+"/activity?month="+time.Now().Format("2006-01"), "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "activity-"+time.Now().Format("2006-01")+".csv") {
		t.Fatalf("download: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil || len(rows) != 4 || strings.Join(rows[0], ",") != strings.Join(studiorepo.ActivityColumns, ",") {
		t.Fatalf("csv: %v\n%s", err, rec.Body)
	}
	byID := map[string][]string{}
	for _, r := range rows[1:] {
		byID[r[9]] = r
	}
	if r := byID[a.ID]; r == nil || r[1] != "network" || r[2] != "api.example.com:443" || r[3] != "iris-1" || r[4] != "approved" ||
		r[5] != "always" || r[6] != "teammate" || r[7] != "user" || r[8] != "the build needs it" || r[10] != lasting {
		t.Fatalf("the lasting answer's row: %q", r)
	}
	if r := byID[b.ID]; r == nil || r[5] != "1h0m0s" || r[10] != "" {
		t.Fatalf("the hour's row: %q", r)
	}
	if r := byID[d.ID]; r == nil || r[4] != "dismissed" || r[5] != "" || r[7] != "user" {
		t.Fatalf("the dismissal's row: %q", r)
	}

	// The day's commit, by Studio: the download reads the same rows from the file.
	s.Git.FlushActivity(ctx, time.Time{})
	if left, _ := s.Store.PendingActivity(ctx, env.ID, tm.ID, 10); len(left) != 0 {
		t.Fatalf("rows left: %+v", left)
	}
	c = tip()
	if c.Author.Email != studiorepo.Studio.Email || !strings.HasPrefix(c.Message, "Activity of ") {
		t.Fatalf("the day's commit: %s\n%s", c.Author.Email, c.Message)
	}
	path := studiorepo.ActivityPath(time.Now(), 1)
	if got := file(path); !strings.Contains(got, lasting) {
		t.Fatalf("%s:\n%s", path, got)
	}
	if again := do(h, "GET", teammate+"/activity", "").Body.String(); again != rec.Body.String() {
		t.Fatalf("after the commit:\n%s\nbefore:\n%s", again, rec.Body)
	}
	if rec := do(h, "GET", teammate+"/activity?month=12-2026", ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a bad month: %d", rec.Code)
	}

	// Revoked under Standing answers: the file loses it in a commit of its own, and nothing
	// brings it back.
	rules, _ = s.Store.Rules(ctx, env.ID)
	var answer string
	for _, r := range rules {
		if r.Host == "api.example.com" {
			answer = r.ID
		}
	}
	if rec := do(h, "DELETE", base+"/grants?id=rule:"+answer, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.RulesFile); strings.Contains(got, "api.example.com") {
		t.Fatalf("rules.yaml after the revoke:\n%s", got)
	}
	if c := tip(); c.Author.Email == studiorepo.Studio.Email || !strings.HasPrefix(c.Message, "Revoke allow api.example.com\n") ||
		studiorepo.Trailer(c.Message, "Approval") != "" {
		t.Fatalf("the revoke's commit: %s\n%s", c.Author.Email, c.Message)
	}
	s.SettingsRepo.CatchUp(ctx)
	if _, err := s.Store.Rule(ctx, env.ID, answer); err == nil {
		t.Fatal("the revoked answer came back")
	}
	for _, r := range mustRules(t, s, env.ID) {
		if r.Host == "api.example.com" {
			t.Fatalf("the revoked answer came back: %+v", r)
		}
	}
}

func mustRules(t *testing.T, s *Server, env string) []store.Rule {
	t.Helper()
	rules, err := s.Store.Rules(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

// A lasting answer the teammate's file doesn't take is no answer: refused by the checks (a
// secret in its note) or failing to commit, the card still waits, no rule stays, and the API
// says so.
func TestLastingAnswerNotTaken(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Memory = memory.New(s.Store.DB(), nil, s.Log)
	repoDir := t.TempDir()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: repoDir, Log: s.Log}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log}
	s.Memory.SetRepoHook(s.MemRepo)
	s.SettingsRepo = &configrepo.Service{Store: s.Store, Repos: s.Git, Tasks: s.tasks(), Sign: s.MemRepo.Signature, Settle: s.Policy.Settle, Log: s.Log}
	s.Git.Signature = s.MemRepo.Signature
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "iris-1", TeammateID: tm.ID})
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
	ask := func(host string) store.Approval {
		payload, _ := json.Marshal(map[string]any{"host": host, "port": 443, "sandboxName": sb.Name})
		a, _, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env.ID, SandboxID: sb.ID, Kind: "network", Subject: host + ":443", Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	waits := func(a store.Approval) {
		t.Helper()
		got, err := s.Store.Approval(ctx, env.ID, a.ID)
		if err != nil || got.Status != store.StatusPending {
			t.Fatalf("the card: %s %v", got.Status, err)
		}
		rules, _ := s.Store.Rules(ctx, env.ID)
		if len(rules) != 0 {
			t.Fatalf("rules left: %+v", rules)
		}
	}

	// Refused: a credential in the note.
	a := ask("api.example.com")
	body := `{"action":"allow","scope":"teammate","note":"token ghp_` + strings.Repeat("aB3d", 9) + `"}`
	if rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", body); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "still waits") {
		t.Fatalf("a refused answer: %d %s", rec.Code, rec.Body)
	}
	waits(a)

	// The commit fails: main can't move.
	if runtime.GOOS == "windows" {
		t.Skip("folder modes")
	}
	heads := filepath.Join(repoDir, env.ID, tm.ID+".git", "refs", "heads")
	if err := os.Chmod(heads, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(heads, 0o700) })
	if rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", `{"action":"deny","scope":"teammate"}`); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "still waits") {
		t.Fatalf("an answer whose commit failed: %d %s", rec.Code, rec.Body)
	}
	waits(a)

	// Once main can move, the same answer goes through.
	if err := os.Chmod(heads, 0o700); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, "POST", base+"/approvals/"+a.ID+"/decide", `{"action":"deny","scope":"teammate"}`); rec.Code != http.StatusOK {
		t.Fatalf("the answer again: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Approval(ctx, env.ID, a.ID); got.Status != store.StatusDenied {
		t.Fatalf("the card: %s", got.Status)
	}
}
