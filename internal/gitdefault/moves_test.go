package gitdefault_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/api"
	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitdefault"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

// The moves themselves, on an environment with a teammate, its memory, a task and rules, all in
// the database as before.
func TestMovesAnOlderStudio(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	env, err := st.CreateEnvironment(ctx, "Work")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude", Soul: "Be kind.",
		GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.Rule{
		{EnvironmentID: env.ID, Host: "env.example.com", Ports: []int{443}, Action: store.ActionAllow, Origin: "manual"},
		{EnvironmentID: env.ID, Host: "iris.example.com", Ports: []int{443}, Action: store.ActionAllow, Origin: "manual", TeammateID: tm.ID},
	} {
		if err := st.Commit(ctx, func(ctx context.Context, tx store.Tx) error { return store.InsertRuleTx(ctx, tx, store.NewRule(r)) }); err != nil {
			t.Fatal(err)
		}
	}
	mem := memory.New(st.DB(), nil, nil)
	for _, text := range []string{"The staging database listens on port 6432", "Deployments happen on Thursday afternoons", "Invoices are kept in the finance folder"} {
		if _, err := mem.CreateFact(ctx, env.ID, memory.FactInput{Scope: memory.TeammateScope(tm.ID), Kind: "fact", Text: text}, memory.Origin{Tier: memory.TierInferred}); err != nil {
			t.Fatal(err)
		}
	}

	repos := &gitreview.Service{Store: st, Log: log, RepoDir: t.TempDir(), Dir: t.TempDir()}
	memRepo := &memrepo.Service{Store: st, Mem: mem, Repos: repos, Log: log,
		HostIdentity: func(context.Context) (string, string) { return "Pat Example", "pat@example.com" }}
	mem.SetRepoHook(memRepo)
	tsk := &tasks.Service{Store: st}
	settings := &configrepo.Service{Store: st, Repos: repos, Tasks: tsk, Sign: memRepo.Signature, Log: log}
	tsk.Repo = settings
	environment := &envrepo.Service{Store: st, Repos: repos, Files: api.EnvFiles{S: &api.Server{Store: st, Log: log}}, Log: log,
		User: func(context.Context) object.Signature { return studiorepo.User }}
	svc := gitdefault.New(gitdefault.Service{Store: st, TurnOn: repos.StudioTurnedOn, Settings: settings.Move, Memory: memRepo.Move,
		LastCheck: memRepo.LastCheck, Environment: environment.Move, Log: log})

	svc.Pass(ctx)
	if tm, err = st.Teammate(ctx, env.ID, tm.ID); err != nil {
		t.Fatal(err)
	}
	if env, err = st.Environment(ctx, env.ID); err != nil {
		t.Fatal(err)
	}
	if !tm.StudioRepo || tm.SettingsStorage != store.SettingsInRepository || tm.MemoryStorage != store.MemoryInRepository || env.SettingsStorage != store.SettingsInRepository {
		t.Fatalf("not moved: repository %v, settings %s, memory %s, environment %s; stayed: %q",
			tm.StudioRepo, tm.SettingsStorage, tm.MemoryStorage, env.SettingsStorage, svc.Stayed(ctx, env.ID, tm.ID))
	}
	commits := 0
	files := map[string]string{}
	if err := repos.WriteStudioRepo(tm, func(r *git.Repository, _ studiorepo.CommitFunc) error {
		ref, err := r.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
		if err != nil {
			return err
		}
		tip, err := r.CommitObject(ref.Hash())
		if err != nil {
			return err
		}
		for _, p := range []string{"soul.md", "network/rules.yaml", "memory/inbox.md"} {
			if f, err := tip.File(p); err == nil {
				files[p], _ = f.Contents()
			}
		}
		return object.NewCommitPreorderIter(tip, nil, nil).ForEach(func(*object.Commit) error { commits++; return nil })
	}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"soul.md": "Be kind.", "network/rules.yaml": "iris.example.com", "memory/inbox.md": "port 6432"} {
		if !strings.Contains(files[p], want) {
			t.Errorf("%s lacks %q:\n%s", p, want, files[p])
		}
	}
	// Nothing was lost on the way: the rules still stand and the memory is found.
	rules, err := st.Rules(ctx, env.ID)
	if err != nil || len(rules) != 2 {
		t.Errorf("%d rules after the move, %v", len(rules), err)
	}
	hits, err := mem.Search(ctx, env.ID, memory.SearchRequest{Query: "staging database port", Teammate: tm.ID})
	if err != nil || len(hits) == 0 {
		t.Errorf("search after the move: %v, %v", hits, err)
	}

	// Back by hand, and a restart later: everything stays where the user put it.
	if err := memRepo.MoveBack(ctx, tm); err != nil {
		t.Fatal(err)
	}
	if tm, err = settings.MoveBack(ctx, tm); err != nil {
		t.Fatal(err)
	}
	if _, err := environment.MoveBack(ctx, env); err != nil {
		t.Fatal(err)
	}
	svc.Pass(ctx)
	tm, _ = st.Teammate(ctx, env.ID, tm.ID)
	env, _ = st.Environment(ctx, env.ID)
	if tm.SettingsStorage != store.SettingsInDatabase || tm.MemoryStorage != store.MemoryInDatabase || env.SettingsStorage != store.SettingsInDatabase {
		t.Errorf("moved again: settings %s, memory %s, environment %s", tm.SettingsStorage, tm.MemoryStorage, env.SettingsStorage)
	}
}
