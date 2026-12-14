package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// TestSettingsStorage: a teammate's settings move into its repository, an edit on a settings
// page is then a commit by the user, an edit of a file applies it, and a proposal merges.
func TestSettingsStorage(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Memory = memory.New(s.Store.DB(), nil, s.Log)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log}
	s.Memory.SetRepoHook(s.MemRepo)
	s.SettingsRepo = &configrepo.Service{Store: s.Store, Repos: s.Git, Tasks: s.tasks(), Sign: s.MemRepo.Signature, Settle: s.Policy.Settle, Log: s.Log}
	s.Git.Signature = s.MemRepo.Signature
	s.Git.Landed = func(ctx context.Context, tm store.Teammate, repo *git.Repository) {
		s.MemRepo.Landed(ctx, tm, repo)
		s.SettingsRepo.Landed(ctx, tm, repo)
	}
	s.MemRepo.SettingsLanded = s.SettingsRepo.Landed
	s.Integrations = append(s.Integrations, s.Git)
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", Soul: "Be kind.",
		GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "iris-1", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	base := testOrigin + "/api/environments/" + env.ID
	teammate := base + "/teammates/" + tm.ID
	storage := teammate + "/settings/storage"
	file := func(p string) string {
		return decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path="+p, "")).Text
	}

	// Without the repository, nothing moves; with a teammate in the database, a page writes
	// no files.
	if rec := do(h, "PUT", storage, `{"storage":"repository"}`); rec.Code != http.StatusConflict {
		t.Fatalf("move without a repository: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", teammate+"/repository", `{"on":true}`); rec.Code != http.StatusOK {
		t.Fatalf("repository on: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", teammate+"/security-level", `{"level":"guarded"}`); rec.Code != http.StatusOK {
		t.Fatalf("level: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.SettingsFile); got != "" {
		t.Fatalf("a database teammate's page wrote teammate.yaml:\n%s", got)
	}

	rec := do(h, "PUT", storage, `{"storage":"repository"}`)
	if rec.Code != http.StatusOK || decode[store.Teammate](t, rec).SettingsStorage != store.SettingsInRepository {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.SoulFile); got != "Be kind." {
		t.Fatalf("soul.md: %q", got)
	}

	// A settings page writes the row, then commits the file, by the user.
	if rec := do(h, "PUT", teammate+"/security-level", `{"level":"assisted"}`); rec.Code != http.StatusOK {
		t.Fatalf("level: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.SettingsFile); !strings.Contains(got, "security: assisted") {
		t.Fatalf("teammate.yaml:\n%s", got)
	}
	log := decode[RepoLog](t, do(h, "GET", teammate+"/repository/log?path=teammate.yaml", ""))
	if len(log.Commits) < 2 || log.Commits[0].By != "you" || log.Commits[1].By != "studio" {
		t.Fatalf("log: %+v", log.Commits)
	}
	// Studio applied main as the edit committed it, and nothing waits.
	if a := decode[store.SettingsApplied](t, do(h, "GET", teammate+"/settings/applied", "")); a.Commit != log.Commits[0].Hash || len(a.Pending) != 0 {
		t.Fatalf("applied: %+v, main %s", a, log.Commits[0].Hash)
	}
	if rec := do(h, "POST", base+"/rules", `{"host":"api.example.com","ports":[443],"action":"allow","teammateId":"`+tm.ID+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("rule: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.RulesFile); !strings.Contains(got, "host: api.example.com") {
		t.Fatalf("rules.yaml:\n%s", got)
	}
	if rec := do(h, "PUT", teammate+"/heartbeat", `{"everyHours":2,"fromHour":9,"toHour":17}`); rec.Code != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", rec.Code, rec.Body)
	}
	if got := file(studiorepo.CheckInsFile); !strings.Contains(got, "0 9-16/2 * * *") {
		t.Fatalf("check-ins:\n%s", got)
	}
	if rec := do(h, "POST", teammate+"/tasks", `{"title":"Weekly report","schedule":{"repeat":"days","days":["mon"],"time":"09:00"}}`); rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("task: %d %s", rec.Code, rec.Body)
	}
	if got := file("tasks/weekly-report/schedule"); !strings.Contains(got, "0 9 * * 1") {
		t.Fatalf("schedule:\n%s", got)
	}

	// The user's edit of a file applies it.
	cur := decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path=soul.md", ""))
	if rec := do(h, "PUT", teammate+"/repository/file", `{"path":"soul.md","text":"Be terse.\n","base":"`+cur.Blob+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("edit soul.md: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Teammate(ctx, env.ID, tm.ID); got.Soul != "Be terse.\n" {
		t.Fatalf("soul after the edit: %q", got.Soul)
	}
	cur = decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path=tasks/weekly-report/schedule", ""))
	if rec := do(h, "PUT", teammate+"/repository/file", `{"path":"tasks/weekly-report/schedule","text":"0 61 * * *\n","base":"`+cur.Blob+`"}`); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "cron") {
		t.Fatalf("a bad schedule: %d %s", rec.Code, rec.Body)
	}

	// A proposal shows its files, and Allow merges it.
	res, err := s.Git.Propose(ctx, sb, studiorepo.ProposalRequest{Name: "soul", Title: "Be brief", Reason: "Shorter answers.",
		Edit: func(func(string) ([]byte, bool)) (map[string][]byte, error) {
			return map[string][]byte{studiorepo.SoulFile: []byte("Be brief.\n")}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	view := decode[ApprovalView](t, do(h, "GET", base+"/approvals/"+res.Approval, ""))
	if view.RepoProposal == nil || view.RepoProposal.Branch != "propose/soul" || view.Proposed == nil || len(view.Proposed.Files) != 1 ||
		view.Proposed.Files[0].Before != "Be terse.\n" {
		t.Fatalf("view: %+v %+v", view.RepoProposal, view.Proposed)
	}
	if rec := do(h, "POST", base+"/approvals/"+res.Approval+"/decide", `{"action":"allow"}`); rec.Code != http.StatusOK {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Teammate(ctx, env.ID, tm.ID); got.Soul != "Be brief.\n" {
		t.Fatalf("soul after the merge: %q", got.Soul)
	}
	log = decode[RepoLog](t, do(h, "GET", teammate+"/repository/log", ""))
	merged := false
	for _, c := range log.Commits {
		merged = merged || (strings.HasPrefix(c.Subject, "Merge propose/soul") && c.By == "you" && strings.Contains(c.Body, "Approval: "+res.Approval))
	}
	if !merged {
		t.Fatalf("log after the merge: %+v", log.Commits)
	}

	// The way back: the rows stay what the files said.
	rec = do(h, "PUT", storage, `{"storage":"database"}`)
	if rec.Code != http.StatusOK || decode[store.Teammate](t, rec).SettingsStorage != store.SettingsInDatabase {
		t.Fatalf("back: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Teammate(ctx, env.ID, tm.ID); got.Soul != "Be brief.\n" || got.SecurityLevel != "assisted" {
		t.Fatalf("after the way back: %+v", got)
	}
}

// TestAlwaysApproveTasks: a proposal that changes a task the user made, approved with Always
// approve, turns the setting on, which teammate.yaml then carries as the user's change; the
// settings page turns it off again.
func TestAlwaysApproveTasks(t *testing.T) {
	h, s := newTestServer(t)
	ctx := context.Background()
	s.Memory = memory.New(s.Store.DB(), nil, s.Log)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log}
	s.Memory.SetRepoHook(s.MemRepo)
	s.SettingsRepo = &configrepo.Service{Store: s.Store, Repos: s.Git, Tasks: s.tasks(), Sign: s.MemRepo.Signature, Settle: s.Policy.Settle, Log: s.Log}
	s.Git.Signature = s.MemRepo.Signature
	s.Git.Landed = func(ctx context.Context, tm store.Teammate, repo *git.Repository) {
		s.MemRepo.Landed(ctx, tm, repo)
		s.SettingsRepo.Landed(ctx, tm, repo)
	}
	s.MemRepo.SettingsLanded = s.SettingsRepo.Landed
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
	settings := func() string {
		return decode[RepoFile](t, do(h, "GET", teammate+"/repository/file?path="+studiorepo.SettingsFile, "")).Text
	}
	for _, step := range []struct{ path, body string }{{"/repository", `{"on":true}`}, {"/settings/storage", `{"storage":"repository"}`}} {
		if rec := do(h, "PUT", teammate+step.path, step.body); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", step.path, rec.Code, rec.Body)
		}
	}
	if rec := do(h, "POST", teammate+"/tasks", `{"title":"Weekly report","details":"Sum up the week."}`); rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("task: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(settings(), "always-approve") {
		t.Fatalf("teammate.yaml names Always approve while it is off:\n%s", settings())
	}
	res, err := s.Git.Propose(ctx, sb, studiorepo.ProposalRequest{Name: "brief", Title: "A sharper brief",
		Edit: func(func(string) ([]byte, bool)) (map[string][]byte, error) {
			return map[string][]byte{"tasks/weekly-report/task.md": studiorepo.FormatTask(studiorepo.Task{Title: "Weekly report", Status: store.TaskOpen,
				Brief: "Sum up the week's merges."})}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	view := decode[ApprovalView](t, do(h, "GET", base+"/approvals/"+res.Approval, ""))
	if view.RepoProposal == nil || len(view.RepoProposal.UserTasks) != 1 {
		t.Fatalf("view: %+v", view.RepoProposal)
	}
	if rec := do(h, "POST", base+"/approvals/"+res.Approval+"/decide", `{"action":"allow","options":{"alwaysApproveTasks":true}}`); rec.Code != http.StatusOK {
		t.Fatalf("allow: %d %s", rec.Code, rec.Body)
	}
	if got, _ := s.Store.Teammate(ctx, env.ID, tm.ID); !got.AlwaysApproveTasks {
		t.Fatal("Always approve stayed off")
	}
	if got := settings(); !strings.Contains(got, "tasks:\n  always-approve: true") {
		t.Fatalf("teammate.yaml:\n%s", got)
	}
	tasks, _ := s.Store.TeammateTasks(ctx, env.ID, tm.ID)
	if len(tasks) != 1 || tasks[0].Details != "Sum up the week's merges." {
		t.Fatalf("tasks %+v", tasks)
	}
	rec := do(h, "PUT", teammate+"/tasks/always-approve", `{"on":false}`)
	if rec.Code != http.StatusOK || decode[store.Teammate](t, rec).AlwaysApproveTasks || strings.Contains(settings(), "always-approve") {
		t.Fatalf("off: %d %s\n%s", rec.Code, rec.Body, settings())
	}
}
