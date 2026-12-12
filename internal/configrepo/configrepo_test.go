package configrepo

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

// fakeRepos keeps one repository per teammate on disk, as gitreview does.
type fakeRepos struct {
	dir string
	mu  sync.Mutex
}

func (f *fakeRepos) WriteStudioRepo(tm store.Teammate, write func(*git.Repository, studiorepo.CommitFunc) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	repo, err := studiorepo.Init(filepath.Join(f.dir, tm.ID+".git"), tm.Name, time.Now())
	if err != nil {
		return err
	}
	return write(repo, func(req studiorepo.CommitRequest) (plumbing.Hash, error) {
		return studiorepo.CommitChecked(repo, req, nil)
	})
}

type fixture struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	svc *Service
	env string
	tm  store.Teammate
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	db := st.DB()
	if _, err := db.Exec(`INSERT INTO providers (id, environment_id, name, kind, created_at, updated_at)
		VALUES ('prov', ?, 'prov', 'claude_subscription', 0, 0)`, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO teammates (id, environment_id, name, harness, provider_id, git_name, git_email, studio_repo, soul, role, model, created_at, updated_at)
		VALUES ('iris', ?, 'Iris', 'claude', 'prov', 'Iris', 'iris@example.com', 1, 'Be kind.', 'Reviewer', 'model-a', 0, 0)`, e.ID); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: st, Repos: &fakeRepos{dir: t.TempDir()}, Tasks: &tasks.Service{Store: st},
		Sign: func(_ context.Context, tm store.Teammate, by string) object.Signature {
			if by == memrepo.ByTeammate {
				return object.Signature{Name: tm.Name, Email: tm.GitEmail}
			}
			return studiorepo.User
		}}
	svc.Tasks.Repo = svc
	f := &fixture{t: t, ctx: ctx, st: st, svc: svc, env: e.ID}
	f.tm = f.teammate()
	return f
}

func (f *fixture) teammate() store.Teammate {
	f.t.Helper()
	tm, err := f.st.Teammate(f.ctx, f.env, "iris")
	if err != nil {
		f.t.Fatal(err)
	}
	return tm
}

func (f *fixture) rule(r store.Rule) store.Rule {
	f.t.Helper()
	r.EnvironmentID = f.env
	r = store.NewRule(r)
	if err := f.st.Commit(f.ctx, func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, r) }); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// main reads main of the teammate's repository: its tip and a file, "" when there is none.
func (f *fixture) main(p string) (string, *object.Commit) {
	f.t.Helper()
	var out string
	var tip *object.Commit
	err := f.svc.Repos.WriteStudioRepo(f.tm, func(r *git.Repository, _ studiorepo.CommitFunc) error {
		ref, err := r.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
		if err != nil {
			return err
		}
		if tip, err = r.CommitObject(ref.Hash()); err != nil {
			return err
		}
		if file, err := tip.File(p); err == nil {
			out, _ = file.Contents()
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return out, tip
}

// edit commits files on main as the user would in the Files view, and lands them.
func (f *fixture) edit(files map[string]string) {
	f.t.Helper()
	tm := f.teammate()
	err := f.svc.Repos.WriteStudioRepo(tm, func(r *git.Repository, commit studiorepo.CommitFunc) error {
		ref, err := r.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
		if err != nil {
			return err
		}
		content := map[string][]byte{}
		for p, c := range files {
			content[p] = []byte(c)
			if c == "<deleted>" {
				content[p] = nil
			}
		}
		sig := studiorepo.User
		sig.When = time.Now()
		if _, err := commit(studiorepo.CommitRequest{Files: content, Author: sig, Message: "Edit", Settings: true, Gated: true}); err != nil {
			return err
		}
		ctx := studiorepo.WithLanding(f.ctx, studiorepo.Landing{By: studiorepo.ByUser, From: ref.Hash()})
		f.svc.Landed(ctx, tm, r)
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) move() {
	f.t.Helper()
	tm, err := f.svc.Move(f.ctx, f.teammate())
	if err != nil {
		f.t.Fatal(err)
	}
	if tm.SettingsStorage != store.SettingsInRepository {
		f.t.Fatalf("storage %q", tm.SettingsStorage)
	}
	f.tm = tm
}

func TestExportAndMove(t *testing.T) {
	f := newFixture(t)
	if _, err := f.st.SetHeartbeat(f.ctx, f.env, "iris", &store.Heartbeat{EveryHours: 2, FromHour: 9, ToHour: 17}); err != nil {
		t.Fatal(err)
	}
	kept := f.rule(store.Rule{TeammateID: "iris", Host: "api.example.com", Ports: []int{443}, Action: store.ActionAllow, Note: "the API"})
	f.rule(store.Rule{TeammateID: "iris", Host: "granted.example.com", Ports: []int{}, Action: store.ActionAllow, Origin: store.OriginApproval})
	f.rule(store.Rule{Host: "everyone.example.com", Ports: []int{}, Action: store.ActionAllow})
	until := "2027-01-31"
	for _, title := range []string{"Weekly report", "Weekly report!"} {
		if _, err := f.svc.Tasks.Create(f.ctx, f.env, "iris", store.TaskByUser, tasks.TaskInput{Title: title, Details: "Sum up the week.",
			Schedule: &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00", Until: until}}); err != nil {
			t.Fatal(err)
		}
	}
	f.move()

	soul, tip := f.main(studiorepo.SoulFile)
	if soul != "Be kind." || !strings.Contains(tip.Message, "settings into the repository") {
		t.Errorf("soul %q, commit %q", soul, tip.Message)
	}
	if y, _ := f.main(studiorepo.SettingsFile); !strings.Contains(y, "role: Reviewer") || !strings.Contains(y, "model: model-a") {
		t.Errorf("teammate.yaml:\n%s", y)
	}
	if s, _ := f.main(studiorepo.CheckInsFile); !strings.HasPrefix(strings.TrimLeft(stripComments(s), "\n"), "0 9-16/2 * * *") {
		t.Errorf("check-ins:\n%s", s)
	}
	rules, _ := f.main(studiorepo.RulesFile)
	if !strings.Contains(rules, kept.Host) || strings.Contains(rules, "granted.example.com") || strings.Contains(rules, "everyone.example.com") {
		t.Errorf("rules.yaml:\n%s", rules)
	}
	for _, name := range []string{"weekly-report", "weekly-report-2"} {
		if s, _ := f.main("tasks/" + name + "/schedule"); !strings.Contains(s, "0 9 * * 1") || !strings.Contains(s, "until="+until) {
			t.Errorf("%s schedule:\n%s", name, s)
		}
	}
	if md, _ := f.main("tasks/weekly-report/task.md"); !strings.Contains(md, "title: Weekly report") || !strings.Contains(md, "Sum up the week.") {
		t.Errorf("task.md:\n%s", md)
	}

	// Moving back flips the switch; the files stay.
	tm, err := f.svc.MoveBack(f.ctx, f.teammate())
	if err != nil || tm.SettingsStorage != store.SettingsInDatabase {
		t.Fatal(tm.SettingsStorage, err)
	}
	if soul, _ := f.main(studiorepo.SoulFile); soul != "Be kind." {
		t.Error("moving back took the files")
	}
}

func stripComments(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// An edit in Studio is a commit by whoever made it; the teammate's tools can't change a gated
// file, and the rows go back to what main says.
func TestTouched(t *testing.T) {
	f := newFixture(t)
	f.move()
	tm := f.teammate()
	tm.Role = "Writer"
	if _, err := f.st.SetTeammateRepoSettings(f.ctx, tm); err != nil {
		t.Fatal(err)
	}
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser})
	if err := f.svc.Touched(ctx, f.env, "iris"); err != nil {
		t.Fatal(err)
	}
	y, tip := f.main(studiorepo.SettingsFile)
	if !strings.Contains(y, "role: Writer") || tip.Author.Email != studiorepo.User.Email || tip.Message != "Edit teammate.yaml\n" {
		t.Errorf("after the edit: %q by %s\n%s", tip.Message, tip.Author.Email, y)
	}

	// The teammate's task tool: a task.md is its own, a commit by it.
	tctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByTeammate})
	task, err := f.svc.Tasks.Create(tctx, f.env, "iris", store.TaskByTeammate, tasks.TaskInput{Title: "Tidy notes"})
	if err != nil {
		t.Fatal(err)
	}
	if task.RepoName != "tidy-notes" {
		t.Errorf("repo name %q", task.RepoName)
	}
	if md, tip := f.main("tasks/tidy-notes/task.md"); !strings.Contains(md, "Tidy notes") || tip.Author.Email != "iris@example.com" {
		t.Errorf("task.md by %s:\n%s", tip.Author.Email, md)
	}

	// A schedule is gated: the teammate's commit leaves it out, and its row goes back to main.
	if _, err := f.svc.Tasks.Update(tctx, f.env, "iris", task.ID, tasks.TaskInput{Title: "Tidy notes", Status: store.TaskOpen,
		Schedule: &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"fri"}, Time: "16:00"}}); err != nil {
		t.Fatalf("a teammate's schedule: %v", err)
	}
	if s, _ := f.main("tasks/tidy-notes/schedule"); s != "" {
		t.Errorf("the teammate's commit wrote a schedule:\n%s", s)
	}

	// A file the checks refuse is the user's error, and the rows go back too.
	tm = f.teammate()
	tm.Models = []string{"bad model name with spaces"}
	if _, err := f.st.SetTeammateRepoSettings(f.ctx, tm); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Touched(ctx, f.env, "iris"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a refused edit: %v", err)
	}
	if got := f.teammate().Models; len(got) != 0 {
		t.Errorf("the refused models stayed: %v", got)
	}
	if got, _ := f.st.Task(f.ctx, f.env, task.ID); got.Schedule != nil {
		t.Errorf("the refused schedule stayed: %+v", got.Schedule)
	}
	if role := f.teammate().Role; role != "Writer" {
		t.Errorf("putting the rows back changed the role: %q", role)
	}

	// A teammate whose settings live in the database is left alone.
	if _, err := f.svc.MoveBack(f.ctx, f.teammate()); err != nil {
		t.Fatal(err)
	}
	_, before := f.main(studiorepo.SettingsFile)
	if _, err := f.svc.Tasks.Create(tctx, f.env, "iris", store.TaskByTeammate, tasks.TaskInput{Title: "Another"}); err != nil {
		t.Fatal(err)
	}
	if _, after := f.main(studiorepo.SettingsFile); after.Hash != before.Hash {
		t.Error("a database teammate's write was committed")
	}
}

// What lands on main becomes the rows.
func TestLand(t *testing.T) {
	f := newFixture(t)
	old := f.rule(store.Rule{TeammateID: "iris", Host: "old.example.com", Ports: []int{}, Action: store.ActionAllow})
	same := f.rule(store.Rule{TeammateID: "iris", Host: "api.example.com", Ports: []int{443}, Action: store.ActionAllow, Note: "old note"})
	task, err := f.svc.Tasks.Create(f.ctx, f.env, "iris", store.TaskByUser, tasks.TaskInput{Title: "Weekly report"})
	if err != nil {
		t.Fatal(err)
	}
	f.move()
	set := studiorepo.SettingsOf(f.teammate())
	set.Role, set.Models = "Writer", []string{"model-b"}
	f.edit(map[string]string{
		studiorepo.SoulFile:            "Be terse.\n",
		studiorepo.SettingsFile:        string(studiorepo.FormatSettings(set)),
		studiorepo.CheckInsFile:        "0 8-17/3 * * *\nmodel=model-b\n",
		studiorepo.RulesFile:           "rules:\n  - host: api.example.com\n    ports: [443]\n    note: new note\n  - host: new.example.com\n    action: deny\n",
		"tasks/weekly-report/schedule": "30 7 * * 1-5\njitter=0 quiet\n",
		"tasks/weekly-report/task.md":  "---\ntitle: Weekly report\nmodel: model-b\n---\nSum up the week.\n",
		"tasks/standup/task.md":        "---\ntitle: Standup notes\nstatus: in_progress\n---\nWrite them.\n",
	})
	tm := f.teammate()
	if tm.Soul != "Be terse.\n" || tm.Role != "Writer" || len(tm.Models) != 1 || tm.Models[0] != "model-b" {
		t.Errorf("teammate: soul %q role %q models %v", tm.Soul, tm.Role, tm.Models)
	}
	if tm.Heartbeat == nil || *tm.Heartbeat != (store.Heartbeat{EveryHours: 3, FromHour: 8, ToHour: 18, Model: "model-b"}) {
		t.Errorf("heartbeat %+v", tm.Heartbeat)
	}
	rules, _ := f.st.Rules(f.ctx, f.env)
	hosts := map[string]store.Rule{}
	for _, r := range rules {
		hosts[r.Host] = r
	}
	if _, ok := hosts[old.Host]; ok {
		t.Error("the removed rule stayed")
	}
	if r := hosts["api.example.com"]; r.ID != same.ID || r.Note != "new note" {
		t.Errorf("the kept rule: %+v", r)
	}
	if r := hosts["new.example.com"]; r.Action != store.ActionDeny || r.TeammateID != "iris" {
		t.Errorf("the new rule: %+v", r)
	}
	got, _ := f.st.Task(f.ctx, f.env, task.ID)
	if got.Schedule == nil || got.Schedule.Repeat != store.RepeatCron || got.Schedule.Cron != "30 7 * * 1-5" || !got.Schedule.Quiet ||
		got.Schedule.JitterMinutes == nil || *got.Schedule.JitterMinutes != 0 || got.Schedule.Model != "model-b" || got.NextRunAt == nil {
		t.Errorf("the task's schedule: %+v next %v", got.Schedule, got.NextRunAt)
	}
	if got.Details != "Sum up the week." {
		t.Errorf("details %q", got.Details)
	}
	list, _ := f.st.TeammateTasks(f.ctx, f.env, "iris")
	var standup store.Task
	for _, x := range list {
		if x.RepoName == "standup" {
			standup = x
		}
	}
	if standup.Title != "Standup notes" || standup.Status != store.TaskInProgress {
		t.Errorf("the new task: %+v", standup)
	}

	// A run starts the task; a later landing that doesn't change its files leaves it so.
	if err := f.st.StartTask(f.ctx, f.env, task.ID); err != nil {
		t.Fatal(err)
	}
	f.edit(map[string]string{"one-time/2026-12-12/notes.md": "x\n"})
	if got, _ := f.st.Task(f.ctx, f.env, task.ID); got.Status != store.TaskInProgress {
		t.Errorf("an unrelated landing set the status %q", got.Status)
	}
	// Removing the check-ins' file turns them off.
	f.edit(map[string]string{studiorepo.CheckInsFile: "<deleted>"})
	if f.teammate().Heartbeat != nil {
		t.Error("the check-ins stayed on")
	}
}

// A merged proposal's schedule is the teammate's, pinned to the computer it came from.
func TestLandProposal(t *testing.T) {
	f := newFixture(t)
	sb, err := f.st.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.env, Name: "iris-1", TeammateID: "iris"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.svc.Tasks.Create(f.ctx, f.env, "iris", store.TaskByTeammate, tasks.TaskInput{Title: "Weekly report"})
	if err != nil {
		t.Fatal(err)
	}
	f.move()
	tm := f.teammate()
	err = f.svc.Repos.WriteStudioRepo(tm, func(r *git.Repository, commit studiorepo.CommitFunc) error {
		ref, _ := r.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
		sig := studiorepo.User
		sig.When = time.Now()
		if _, err := commit(studiorepo.CommitRequest{Files: map[string][]byte{"tasks/weekly-report/schedule": []byte("0 9 * * 1\nruns=4\n")},
			Author: sig, Message: "Merge", Settings: true, Gated: true}); err != nil {
			return err
		}
		f.svc.Landed(studiorepo.WithLanding(f.ctx, studiorepo.Landing{By: studiorepo.ByTeammate, SandboxID: sb.ID, Approval: "a1", From: ref.Hash()}), tm, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.Task(f.ctx, f.env, task.ID)
	if got.Schedule == nil || got.Schedule.Runs != 4 || got.SandboxID != sb.ID || got.ScheduleBy != store.TaskByTeammate {
		t.Errorf("task %+v schedule %+v", got, got.Schedule)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Weekly report": "weekly-report", "  Ünïcode — only ": "n-code-only", "!!!": "task",
		strings.Repeat("abc ", 30): "abc-abc-abc-abc-abc-abc-abc-abc-abc-abc-abc", strings.Repeat("x", 60): strings.Repeat("x", 48)} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}
