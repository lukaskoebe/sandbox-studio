package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/configrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/envrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/memory"
	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// copyStudio is a Studio that keeps repositories, with a folder of the test's as its forge.
func copyStudio(t *testing.T, folder string) (http.Handler, *Server, store.Environment, string) {
	t.Helper()
	h, s := newTestServer(t)
	s.Memory = memory.New(s.Store.DB(), nil, nil)
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: t.TempDir(), Log: s.Log, CopySetup: s.CopySetup}
	s.EnvRepo = &envrepo.Service{Store: s.Store, Repos: s.Git, Files: EnvFiles{S: s}, Log: s.Log,
		User: func(context.Context) object.Signature { return studiorepo.User }}
	s.MemRepo = &memrepo.Service{Store: s.Store, Mem: s.Memory, Repos: s.Git, Log: s.Log,
		HostIdentity: func(context.Context) (string, string) { return "Pat Example", "pat@example.com" }}
	s.Memory.SetRepoHook(s.MemRepo)
	tsk := &tasks.Service{Store: s.Store}
	s.SettingsRepo = &configrepo.Service{Store: s.Store, Repos: s.Git, Tasks: tsk, Sign: s.MemRepo.Signature, Log: s.Log}
	tsk.Repo = s.SettingsRepo
	env := newEnvironment(t, s, "work")
	f, err := s.Store.CreateForge(context.Background(), store.Forge{ID: store.NewID(), EnvironmentID: env.ID, Name: "disk", Kind: gitreview.KindLocal, BaseURL: folder, Auth: store.ForgeAuthNone}, store.Secret{})
	if err != nil {
		t.Fatal(err)
	}
	return h, s, env, f.ID
}

// TestSetUpFromCopy: what one Studio copies to a forge sets the same environment up in another
// one, with its history, and says what a copy never holds.
func TestSetUpFromCopy(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	bare, err := git.PlainInit(filepath.Join(folder, "copy.git"), true)
	if err != nil {
		t.Fatal(err)
	}
	h, s, env, forge := copyStudio(t, folder)
	base := testOrigin + "/api/environments/" + env.ID
	want := func(rec interface{ Result() *http.Response }, what string, code int) {
		t.Helper()
		if c := rec.Result().StatusCode; c != code {
			t.Fatalf("%s: %d, want %d", what, c, code)
		}
	}
	iris, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Role: "Operations", Avatar: "🌱", Harness: "codex", Soul: "Be kind.",
		GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Juno", Harness: "claude", GitName: "Juno", GitEmail: "juno@example.com"}); err != nil {
		t.Fatal(err)
	}
	want(do(h, "POST", base+"/rules", `{"host":"env.example.com","ports":[443],"action":"allow"}`), "rule", http.StatusCreated)
	want(do(h, "POST", base+"/rules", `{"host":"iris.example.com","ports":[443],"action":"allow","teammateId":"`+iris.ID+`"}`), "rule", http.StatusCreated)
	want(do(h, "POST", base+"/secrets", `{"name":"FIRST_TOKEN","value":"hunter2","hosts":["api.example.com"]}`), "secret", http.StatusCreated)
	want(do(h, "POST", base+"/secrets", `{"name":"SECOND_TOKEN","value":"hunter3","hosts":["api.example.com"]}`), "secret", http.StatusCreated)
	// A provider with a key, and one signed in to: each is listed once, as itself.
	want(do(h, "POST", base+"/providers", `{"name":"Work","kind":"anthropic_api","apiKey":"sk-ant-test"}`), "provider", http.StatusCreated)
	id := store.NewID()
	login, err := s.Vault.Prepare(env.ID, teammates.SecretName("Plan", id), "a-login", []string{"chatgpt.com"}, "Login of provider Plan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.CreateProvider(ctx, store.Provider{ID: id, EnvironmentID: env.ID, Name: "Plan", Kind: teammates.KindChatGPTSubscription}, &login); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Memory.CreateFact(ctx, env.ID, memory.FactInput{Scope: memory.TeammateScope(iris.ID), Kind: "fact", Text: "The staging database listens on port 6432"},
		memory.Origin{Tier: memory.TierInferred}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Git.EnsureStudioRepo(iris); err != nil {
		t.Fatal(err)
	}
	if iris, err = s.Store.SetTeammateStudioRepo(ctx, env.ID, iris.ID, true); err != nil {
		t.Fatal(err)
	}
	if iris, err = s.SettingsRepo.Move(ctx, iris); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MemRepo.Move(ctx, iris); err != nil {
		t.Fatal(err)
	}
	if env, err = s.EnvRepo.Move(ctx, env); err != nil {
		t.Fatal(err)
	}
	// A schedule and check-ins, as a push of the user's would bring them.
	iris, _ = s.Store.Teammate(ctx, env.ID, iris.ID)
	if err := s.Git.WriteStudioRepo(iris, func(repo *git.Repository, commit studiorepo.CommitFunc) error {
		_, err := commit(studiorepo.CommitRequest{Author: studiorepo.User, Message: "A task", Settings: true, Gated: true, Files: map[string][]byte{
			"tasks/report/task.md":    []byte("---\ntitle: Weekly report\nstatus: open\n---\n\nWrite it.\n"),
			"tasks/report/schedule":   []byte("0 9 * * 1\n"),
			studiorepo.CheckInsFile:   []byte("0 9-16/2 * * *\n"),
			"projects/plan/README.md": []byte("# The plan\n"),
		}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SettingsRepo.Adopt(ctx, iris); err != nil {
		t.Fatal(err)
	}

	if err := s.Git.SetRepositoryCopy(ctx, env.ID, forge, "copy", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Git.CopyRepositoriesNow(ctx, env.ID); err != nil {
		t.Fatal(err)
	}
	st, err := s.Git.RepositoryCopy(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Repositories {
		if r.Error != "" || r.Commit == "" {
			t.Fatalf("not copied: %+v", r)
		}
	}
	setupTip := func() plumbing.Hash {
		ref, err := bare.Reference("refs/heads/setup", true)
		if err != nil {
			t.Fatal(err)
		}
		return ref.Hash()
	}
	first := setupTip()
	if err := s.Git.CopyRepositoriesNow(ctx, env.ID); err != nil {
		t.Fatal(err)
	}
	if setupTip() != first {
		t.Error("the setup branch got a commit though nothing changed")
	}

	// The other computer.
	h2, s2, env2, forge2 := copyStudio(t, folder)
	base2 := testOrigin + "/api/environments/" + env2.ID + "/settings/repository/setup"
	where := `"forgeId":"` + forge2 + `","repository":"copy"`
	rec := do(h2, "POST", base2+"/look", `{`+where+`}`)
	want(rec, "look", http.StatusOK)
	look := decode[CopyLook](t, rec)
	if look.Name != "work" || !look.Whole || !look.Settings || look.Schedules != 2 || len(look.Teammates) != 2 || !look.Teammates[0].Memory || look.Teammates[1].Repository {
		t.Fatalf("look: %+v", look)
	}
	if envs, _ := s2.Store.Environments(ctx); len(envs) != 1 && !slices.ContainsFunc(envs, func(e store.Environment) bool { return e.ID == env2.ID }) {
		t.Fatalf("looking made something: %+v", envs)
	}
	rec = do(h2, "POST", base2, `{`+where+`,"pauseSchedules":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("set up: %d %s", rec.Code, rec.Body)
	}
	got := decode[SetUpEnvironment](t, rec)
	if got.Environment.Name != "work 2" || got.Environment.SettingsStorage != store.SettingsInRepository || len(got.Problems) != 0 {
		t.Fatalf("set up: %+v", got)
	}
	var add []string
	for _, a := range got.ToAdd {
		add = append(add, a.Kind+" "+a.Name)
	}
	slices.Sort(add)
	if !slices.Equal(add, []string{"providerKey Work", "providerLogin Plan", "secret FIRST_TOKEN", "secret SECOND_TOKEN"}) {
		t.Errorf("to add: %q", add)
	}
	id = got.Environment.ID
	tms, err := s2.Store.Teammates(ctx, id)
	if err != nil || len(tms) != 2 {
		t.Fatalf("teammates: %+v, %v", tms, err)
	}
	i := slices.IndexFunc(tms, func(tm store.Teammate) bool { return tm.Name == "Iris" })
	tm := tms[i]
	if !tm.StudioRepo || tm.SettingsStorage != store.SettingsInRepository || tm.MemoryStorage != store.MemoryInRepository ||
		tm.Harness != "codex" || tm.Avatar != "🌱" || strings.TrimSpace(tm.Soul) != "Be kind." || tm.Heartbeat != nil {
		t.Errorf("Iris: %+v", tm)
	}
	if tms[1-i].StudioRepo {
		t.Error("Juno, who had no repository, has one")
	}
	list, err := s2.Store.TeammateTasks(ctx, id, tm.ID)
	if err != nil || len(list) != 1 || list[0].Title != "Weekly report" || list[0].Schedule == nil || !list[0].Schedule.Paused {
		t.Errorf("tasks: %+v, %v", list, err)
	}
	rules, err := s2.Store.Rules(ctx, id)
	if err != nil || len(rules) != 2 {
		t.Errorf("%d rules, %v", len(rules), err)
	}
	hits, err := s2.Memory.Search(ctx, id, memory.SearchRequest{Query: "staging database port", Teammate: tm.ID})
	if err != nil || len(hits) == 0 {
		t.Errorf("memory: %v, %v", hits, err)
	}
	if err := s2.Git.ReadStudioRepo(tm, func(repo *git.Repository) error {
		tree, err := mainTreeOf(repo)
		if err != nil {
			return err
		}
		_, err = tree.File("projects/plan/README.md")
		return err
	}); err != nil {
		t.Errorf("the teammate's work: %v", err)
	}

	// Adding one secret leaves the other on the list, in the file and in Studio.
	want(do(h2, "POST", testOrigin+"/api/environments/"+id+"/secrets", `{"name":"FIRST_TOKEN","value":"hunter2","hosts":["api.example.com"]}`), "secret", http.StatusCreated)
	secrets := decode[RepoFile](t, do(h2, "GET", testOrigin+"/api/environments/"+id+"/settings/repository/file?path="+studiorepo.EnvSecretsFile, ""))
	if !strings.Contains(secrets.Text, "FIRST_TOKEN") || !strings.Contains(secrets.Text, "SECOND_TOKEN") {
		t.Errorf("secrets.yaml after one was added:\n%s", secrets.Text)
	}
	a, err := s2.EnvRepo.Applied(ctx, id)
	if err != nil || !slices.Equal(a.Pending, []string{studiorepo.EnvSecretsFile}) || strings.Contains(a.Problem, "FIRST_TOKEN") {
		t.Errorf("waiting: %+v, %v", a, err)
	}
	want(do(h2, "POST", testOrigin+"/api/environments/"+id+"/secrets", `{"name":"SECOND_TOKEN","value":"hunter3","hosts":["api.example.com"]}`), "secret", http.StatusCreated)
	for _, x := range got.ToAdd {
		if x.Kind == "providerKey" {
			want(do(h2, "PUT", testOrigin+"/api/environments/"+id+"/providers/"+x.ProviderID, `{"apiKey":"sk-ant-test"}`), "provider key", http.StatusOK)
		}
	}
	if a, err := s2.EnvRepo.Applied(ctx, id); err != nil || strings.Contains(a.Problem, "_TOKEN") || strings.Contains(a.Problem, "PROVIDER_WORK_KEY") || !strings.Contains(a.Problem, "PROVIDER_PLAN_KEY") {
		t.Errorf("only the provider's login should still wait: %+v, %v", a, err)
	}

	// The new Studio can go on with the copy: its history is the copy's.
	var there struct{ ID string }
	rec = do(h2, "POST", testOrigin+"/api/environments/"+id+"/forges", `{"name":"disk","kind":"local","baseUrl":`+jsonString(folder)+`}`)
	if rec.Code >= 300 { // the forge came with the settings
		f, err := s2.Store.ForgeByName(ctx, id, "disk")
		if err != nil {
			t.Fatal(err)
		}
		there.ID = f.ID
	} else {
		there = decode[struct{ ID string }](t, rec)
	}
	if err := s2.Git.SetRepositoryCopy(ctx, id, there.ID, "copy", false); err != nil {
		t.Fatal(err)
	}
	if err := s2.Git.CopyRepositoriesNow(ctx, id); err != nil {
		t.Fatal(err)
	}
	st, err = s2.Git.RepositoryCopy(ctx, id)
	if err != nil || len(st.Repositories) != 3 {
		t.Fatalf("going on with the copy: %+v, %v", st, err)
	}
	for _, r := range st.Repositories {
		if r.Error != "" {
			t.Errorf("going on with the copy: %+v", r)
		}
	}
}

// TestSetUpFromAnOlderCopy: a copy without the setup branch still sets the teammates up, by the
// names their repositories say.
func TestSetUpFromAnOlderCopy(t *testing.T) {
	ctx := context.Background()
	folder := t.TempDir()
	if _, err := git.PlainInit(filepath.Join(folder, "copy.git"), true); err != nil {
		t.Fatal(err)
	}
	h2, s2, env2, forge2 := copyStudio(t, folder)
	base2 := testOrigin + "/api/environments/" + env2.ID + "/settings/repository/setup"
	where := `{"forgeId":"` + forge2 + `","repository":"copy"}`
	if rec := do(h2, "POST", base2+"/look", where); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("an empty repository: %d %s", rec.Code, rec.Body)
	}

	_, s, env, forge := copyStudio(t, folder)
	s.Git.CopySetup = nil
	tm, err := s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "codex", GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if tm, err = s.Store.SetTeammateStudioRepo(ctx, env.ID, tm.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Git.EnsureStudioRepo(tm); err != nil {
		t.Fatal(err)
	}
	if err := s.Git.SetRepositoryCopy(ctx, env.ID, forge, "copy", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Git.CopyRepositoriesNow(ctx, env.ID); err != nil {
		t.Fatal(err)
	}
	look := decode[CopyLook](t, do(h2, "POST", base2+"/look", where))
	if look.Whole || look.Settings || len(look.Teammates) != 1 || look.Teammates[0].Name != "Iris" || look.Teammates[0].Memory {
		t.Fatalf("look: %+v", look)
	}
	rec := do(h2, "POST", base2, where)
	if rec.Code != http.StatusCreated {
		t.Fatalf("set up: %d %s", rec.Code, rec.Body)
	}
	got := decode[SetUpEnvironment](t, rec)
	tms, err := s2.Store.Teammates(ctx, got.Environment.ID)
	if err != nil || len(tms) != 1 || tms[0].Name != "Iris" || !tms[0].StudioRepo {
		t.Fatalf("teammates: %+v, %v", tms, err)
	}
}

func mainTreeOf(repo *git.Repository) (*object.Tree, error) {
	ref, err := repo.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
	if err != nil {
		return nil, err
	}
	c, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return nil, err
	}
	return c.Tree()
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
