package configrepo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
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

func (f *fakeRepos) ReadStudioRepo(tm store.Teammate, read func(*git.Repository) error) error {
	return f.WriteStudioRepo(tm, func(repo *git.Repository, _ studiorepo.CommitFunc) error { return read(repo) })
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
	// The user's lasting answer to a card is the file's too (phase 4); the reviewer's and an
	// answer for a time stay grants.
	f.rule(store.Rule{TeammateID: "iris", Host: "granted.example.com", Ports: []int{}, Action: store.ActionAllow, Origin: store.OriginApproval})
	f.rule(store.Rule{TeammateID: "iris", Host: "reviewed.example.com", Ports: []int{}, Action: store.ActionAllow, Origin: store.OriginReviewer})
	hour := time.Now().Add(time.Hour)
	f.rule(store.Rule{TeammateID: "iris", Host: "hour.example.com", Ports: []int{}, Action: store.ActionAllow, Origin: store.OriginApproval, ExpiresAt: &hour})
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
	if !strings.Contains(rules, kept.Host) || !strings.Contains(rules, "granted.example.com") || strings.Contains(rules, "reviewed.example.com") ||
		strings.Contains(rules, "hour.example.com") || strings.Contains(rules, "everyone.example.com") {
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
func TestEdit(t *testing.T) {
	f := newFixture(t)
	f.move()
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser})
	if err := f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		tm := f.teammate()
		tm.Role = "Writer"
		_, err := f.st.SetTeammateRepoSettings(ctx, tm)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	y, tip := f.main(studiorepo.SettingsFile)
	if !strings.Contains(y, "role: Writer") || tip.Author.Email != studiorepo.User.Email || tip.Message != "Edit teammate.yaml\n" {
		t.Errorf("after the edit: %q by %s\n%s", tip.Message, tip.Author.Email, y)
	}
	if a, _ := f.svc.Applied(f.ctx, f.teammate()); a.Commit != tip.Hash.String() {
		t.Errorf("applied %s, main %s", a.Commit, tip.Hash)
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

	// A schedule is gated: the teammate's commit leaves it out, and the row its write changed
	// goes back to main.
	if _, err := f.svc.Tasks.Update(tctx, f.env, "iris", task.ID, tasks.TaskInput{Title: "Tidy notes", Status: store.TaskOpen,
		Schedule: &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"fri"}, Time: "16:00"}}); err != nil {
		t.Fatalf("a teammate's schedule: %v", err)
	}
	if s, _ := f.main("tasks/tidy-notes/schedule"); s != "" {
		t.Errorf("the teammate's commit wrote a schedule:\n%s", s)
	}
	if got, _ := f.st.Task(f.ctx, f.env, task.ID); got.Schedule != nil {
		t.Errorf("the teammate's schedule stayed: %+v", got.Schedule)
	}

	// A file the checks refuse is the user's error, and the rows go back too.
	if err := f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		tm := f.teammate()
		tm.Models = []string{"bad model name with spaces"}
		_, err := f.st.SetTeammateRepoSettings(ctx, tm)
		return err
	}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a refused edit: %v", err)
	}
	if got := f.teammate().Models; len(got) != 0 {
		t.Errorf("the refused models stayed: %v", got)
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

// A teammate's edit commits only what its write changed, and never puts back rows someone
// else changed: a user's tightening that isn't committed yet stays.
func TestTeammateEditLeavesOthersRows(t *testing.T) {
	f := newFixture(t)
	f.rule(store.Rule{TeammateID: "iris", Host: "api.example.com", Ports: []int{443}, Action: store.ActionAllow})
	f.move()
	// The user's write, before its commit: a lower security level, the allow rule deleted.
	if _, err := f.st.SetTeammateSecurityLevel(f.ctx, f.env, "iris", store.LevelLocked); err != nil {
		t.Fatal(err)
	}
	rules, _ := f.st.Rules(f.ctx, f.env)
	if err := f.st.Commit(f.ctx, func(ctx context.Context, tx store.Tx) error { return store.DeleteRuleTx(ctx, tx, f.env, rules[0].ID) }); err != nil {
		t.Fatal(err)
	}
	tctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByTeammate})
	if _, err := f.svc.Tasks.Create(tctx, f.env, "iris", store.TaskByTeammate, tasks.TaskInput{Title: "Tidy notes"}); err != nil {
		t.Fatal(err)
	}
	if lvl := f.teammate().SecurityLevel; lvl != store.LevelLocked {
		t.Errorf("the teammate's edit put the security level back: %q", lvl)
	}
	if rules, _ := f.st.Rules(f.ctx, f.env); len(rules) != 0 {
		t.Errorf("the teammate's edit brought the deleted rule back: %+v", rules)
	}
	if y, tip := f.main(studiorepo.SettingsFile); strings.Contains(y, "security: locked") || tip.Author.Email != "iris@example.com" {
		t.Errorf("the teammate's commit (by %s) holds the user's change:\n%s", tip.Author.Email, y)
	}

	// Edits wait for each other: the teammate's edit comes after the user's has committed.
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser})
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
			close(started)
			<-release
			_, err := f.st.SetTeammateSecurityLevel(ctx, f.env, "iris", store.LevelGuarded)
			return err
		})
	}()
	<-started
	tdone := make(chan error, 1)
	go func() {
		_, err := f.svc.Tasks.Create(tctx, f.env, "iris", store.TaskByTeammate, tasks.TaskInput{Title: "Second"})
		tdone <- err
	}()
	select {
	case err := <-tdone:
		t.Fatalf("the teammate's edit didn't wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-tdone; err != nil {
		t.Fatal(err)
	}
	if y, _ := f.main(studiorepo.SettingsFile); !strings.Contains(y, "security: guarded") {
		t.Errorf("the user's level isn't on main:\n%s", y)
	}
	if lvl := f.teammate().SecurityLevel; lvl != store.LevelGuarded {
		t.Errorf("security level %q", lvl)
	}
}

// A file that doesn't apply is recorded, never committed over by another edit, and applied
// once it can be.
func TestLandFailureRetries(t *testing.T) {
	f := newFixture(t)
	task, err := f.svc.Tasks.Create(f.ctx, f.env, "iris", store.TaskByUser, tasks.TaskInput{Title: "Weekly report"})
	if err != nil {
		t.Fatal(err)
	}
	f.move()
	// The teammate has as many scheduled tasks as it may.
	var full []store.Task
	for i := range tasks.MaxScheduled {
		x, err := f.st.CreateTask(f.ctx, store.Task{ID: store.NewID(), EnvironmentID: f.env, TeammateID: "iris", Title: fmt.Sprintf("Filler %d", i),
			Status: store.TaskOpen, CreatedBy: store.TaskByUser, Schedule: &store.TaskSchedule{Repeat: store.RepeatDays, Days: []string{"mon"}, Time: "09:00"}})
		if err != nil {
			t.Fatal(err)
		}
		full = append(full, x)
	}
	f.edit(map[string]string{"tasks/weekly-report/schedule": "0 9 * * 1\n"})
	if got, _ := f.st.Task(f.ctx, f.env, task.ID); got.Schedule != nil {
		t.Fatalf("a schedule past the limit applied: %+v", got.Schedule)
	}
	a, _ := f.svc.Applied(f.ctx, f.teammate())
	if !slices.Contains(a.Pending, "tasks/weekly-report/schedule") || !strings.Contains(a.Problem, "at most 20 scheduled tasks") {
		t.Fatalf("applied: %+v", a)
	}

	// The user edits something else: the task's stale row is not committed over the file.
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser})
	if err := f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		_, err := f.st.SetTeammateSecurityLevel(ctx, f.env, "iris", store.LevelGuarded)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.main("tasks/weekly-report/schedule"); s != "0 9 * * 1\n" {
		t.Errorf("the edit committed the stale row over the schedule: %q", s)
	}

	// A slot frees, and Studio's start applies the file.
	full[0].Schedule = nil
	if _, err := f.st.UpdateTask(f.ctx, full[0]); err != nil {
		t.Fatal(err)
	}
	f.svc.CatchUp(f.ctx)
	if got, _ := f.st.Task(f.ctx, f.env, task.ID); got.Schedule == nil || got.Schedule.Cron != "0 9 * * 1" && got.Schedule.Repeat != store.RepeatDays {
		t.Errorf("after the catch-up: %+v", got.Schedule)
	}
	if a, _ := f.svc.Applied(f.ctx, f.teammate()); len(a.Pending) != 0 || a.Problem != "" {
		t.Errorf("still pending: %+v", a)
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
		studiorepo.CheckInsFile:        "0 8-17/3 * * *\nmodel=model-b thread=new quiet\n",
		studiorepo.RulesFile:           "rules:\n  - host: api.example.com\n    ports: [443]\n    note: new note\n  - host: new.example.com\n    action: deny\n",
		"tasks/weekly-report/schedule": "30 7 * * 1-5\njitter=0 quiet\n",
		"tasks/weekly-report/task.md":  "---\ntitle: Weekly report\nmodel: model-b\n---\nSum up the week.\n",
		"tasks/standup/task.md":        "---\ntitle: Standup notes\nstatus: in_progress\n---\nWrite them.\n",
	})
	tm := f.teammate()
	if tm.Soul != "Be terse.\n" || tm.Role != "Writer" || len(tm.Models) != 1 || tm.Models[0] != "model-b" {
		t.Errorf("teammate: soul %q role %q models %v", tm.Soul, tm.Role, tm.Models)
	}
	if tm.Heartbeat == nil || *tm.Heartbeat != (store.Heartbeat{EveryHours: 3, FromHour: 8, ToHour: 18, Model: "model-b", Thread: store.ThreadNew, Quiet: true}) {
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
		if _, err := commit(studiorepo.CommitRequest{Files: map[string][]byte{"tasks/weekly-report/schedule": []byte("0 9 * * 1\nruns=4\n"),
			"tasks/standup/task.md": []byte("---\ntitle: Standup\n---\nNotes.\n")},
			Author: sig, Message: "Merge", Settings: true, Gated: true}); err != nil {
			return err
		}
		f.svc.Landed(studiorepo.WithLanding(f.ctx, studiorepo.Landing{By: studiorepo.ByTeammate, SandboxID: sb.ID, Approval: "a1", From: ref.Hash(),
			Proposed: []string{"tasks/weekly-report/schedule"}}), tm, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.Task(f.ctx, f.env, task.ID)
	if got.Schedule == nil || got.Schedule.Runs != 4 || got.SandboxID != sb.ID || got.ScheduleBy != store.TaskByTeammate {
		t.Errorf("task %+v schedule %+v", got, got.Schedule)
	}
	// A task the merge brought without a proposed schedule is not pinned to the computer.
	list, _ := f.st.TeammateTasks(f.ctx, f.env, "iris")
	for _, x := range list {
		if x.RepoName == "standup" && x.SandboxID != "" {
			t.Errorf("the merge pinned another task: %+v", x)
		}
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

// The user's answer to a card commits what it settles as the user, with the card in an
// Approval: trailer and the commit handed back; a teammate's write in the same context is no
// answer.
func TestAnswerCommit(t *testing.T) {
	f := newFixture(t)
	f.move()
	ans := &studiorepo.Answer{Approval: "a1", Title: "Allow api.example.com:443"}
	ctx := studiorepo.WithAnswer(memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser}), ans)
	if err := f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		r := store.NewRule(store.Rule{EnvironmentID: f.env, TeammateID: "iris", Host: "api.example.com", Ports: []int{443}, Action: store.ActionAllow,
			Origin: store.OriginApproval, Note: "Allowed for iris-1"})
		return f.st.Commit(ctx, func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, r) })
	}); err != nil {
		t.Fatal(err)
	}
	rules, tip := f.main(studiorepo.RulesFile)
	if !strings.Contains(rules, "host: api.example.com") || tip.Author.Email != studiorepo.User.Email ||
		tip.Message != "Allow api.example.com:443\n\nnetwork/rules.yaml\n\nApproval: a1\n" || ans.Commit != tip.Hash.String() {
		t.Fatalf("commit %s by %s, answer %+v\n%s", tip.Message, tip.Author.Email, ans, rules)
	}

	// The teammate's write is never an answer's commit.
	other := &studiorepo.Answer{Approval: "a2"}
	tctx := studiorepo.WithAnswer(memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByTeammate}), other)
	if _, err := f.svc.Tasks.Create(tctx, f.env, "iris", store.TaskByTeammate, tasks.TaskInput{Title: "Tidy notes"}); err != nil {
		t.Fatal(err)
	}
	if _, tip := f.main("tasks/tidy-notes/task.md"); strings.Contains(tip.Message, "Approval:") || other.Commit != "" {
		t.Fatalf("a teammate's commit as an answer: %q, %+v", tip.Message, other)
	}
}

// Lasting answers kept as rows only, as before phase 4: a landing of network/rules.yaml that
// doesn't list them (a proposal that adds one harmless rule) leaves them, Studio writes them
// into the file before it lands anything, once, and from then on the file decides about them.
func TestKeptAnswersNotInTheFile(t *testing.T) {
	f := newFixture(t)
	f.svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.move()
	allow := f.rule(store.Rule{TeammateID: "iris", Host: "answered.example.com", Ports: []int{443}, Action: store.ActionAllow, Origin: store.OriginApproval})
	deny := f.rule(store.Rule{TeammateID: "iris", Host: "tracker.example.com", Ports: []int{}, Action: store.ActionDeny, Origin: store.OriginApproval})
	kept := func() []string {
		rules, err := f.st.Rules(f.ctx, f.env)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rules {
			if studiorepo.Kept(r, "iris") {
				out = append(out, r.Host)
			}
		}
		slices.Sort(out)
		return out
	}

	// A merged change that adds one rule: the answers stay.
	f.edit(map[string]string{studiorepo.RulesFile: string(studiorepo.FormatRules([]studiorepo.Rule{{Host: "docs.example.com", Ports: []int{443}}}))})
	if got := kept(); !slices.Equal(got, []string{"answered.example.com", "docs.example.com", "tracker.example.com"}) {
		t.Fatalf("after a landing: %v", got)
	}

	// At start, Studio writes them into the file, as Studio; once.
	f.svc.CatchUp(f.ctx)
	rules, tip := f.main(studiorepo.RulesFile)
	if !strings.Contains(rules, "host: answered.example.com") || !strings.Contains(rules, "host: tracker.example.com") || !strings.Contains(rules, "host: docs.example.com") ||
		tip.Author.Email != studiorepo.Studio.Email || !strings.HasPrefix(tip.Message, "Lasting answers moved into the file") {
		t.Fatalf("after catching up: %q by %s\n%s", tip.Message, tip.Author.Email, rules)
	}
	f.svc.CatchUp(f.ctx)
	if _, again := f.main(studiorepo.RulesFile); again.Hash != tip.Hash {
		t.Fatalf("moved again: %q", again.Message)
	}
	if a, _ := f.svc.Applied(f.ctx, f.teammate()); a.Commit != tip.Hash.String() {
		t.Errorf("applied %s, main %s", a.Commit, tip.Hash)
	}

	// Now the file's: removing the deny there removes it.
	f.edit(map[string]string{studiorepo.RulesFile: string(studiorepo.FormatRules([]studiorepo.Rule{studiorepo.RuleOf(allow), {Host: "docs.example.com", Ports: []int{443}}}))})
	if got := kept(); !slices.Equal(got, []string{"answered.example.com", "docs.example.com"}) {
		t.Fatalf("after removing %s in the file: %v", deny.Host, got)
	}
}

// An edit in Studio first writes the answers the file never had, so its own commit and a
// refused one's put-back don't touch them.
func TestEditAdoptsKeptAnswers(t *testing.T) {
	f := newFixture(t)
	f.svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.move()
	f.rule(store.Rule{TeammateID: "iris", Host: "answered.example.com", Ports: []int{443}, Action: store.ActionAllow, Origin: store.OriginApproval})
	ctx := memrepo.WithCommitter(f.ctx, memrepo.Committer{By: memrepo.ByUser})
	if err := f.svc.Edit(ctx, f.env, "iris", func(ctx context.Context) error {
		tm := f.teammate()
		tm.Role = "Writer"
		_, err := f.st.SetTeammateRepoSettings(ctx, tm)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, tip := f.main(studiorepo.SettingsFile)
	parent, err := tip.Parent(0)
	if err != nil {
		t.Fatal(err)
	}
	if tip.Message != "Edit teammate.yaml\n" || !strings.HasPrefix(parent.Message, "Lasting answers moved into the file") {
		t.Fatalf("commits %q, %q", tip.Message, parent.Message)
	}
}
