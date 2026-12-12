package gitreview

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// envHost is the user's clone of the environment's repository, served as Studio serves it on
// its own address, and the landings it caused.
type envHost struct {
	url    string
	mu     sync.Mutex
	landed int
}

func newEnvHost(t *testing.T, h *harness) *envHost {
	t.Helper()
	e := &envHost{}
	h.svc.EnvLanded = func(_ context.Context, _ store.Environment, repo *git.Repository) (store.SettingsApplied, error) {
		if _, err := repo.Reference("refs/heads/main", true); err != nil {
			t.Errorf("landed without main: %v", err)
		}
		e.mu.Lock()
		e.landed++
		e.mu.Unlock()
		return store.SettingsApplied{Pending: []string{}}, nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/env.git/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		h.svc.ServeEnvironmentGit(w, r, h.env.ID, rest)
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL + "/env.git"
	return e
}

func envOn(t *testing.T, h *harness, storage string) {
	t.Helper()
	env, err := h.st.SetEnvironmentSettingsStorage(h.ctx, h.env.ID, storage)
	if err != nil {
		t.Fatal(err)
	}
	h.env = env
}

// The user's clone pushes the environment's files: checked, answered with the plan, and
// applied; a secret's value, a branch other than main and a switch that is off are refused.
func TestEnvironmentRepositoryHostPush(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	studioGuest(t, h, true)
	host := newEnvHost(t, h)
	work := filepath.Join(t.TempDir(), "env")
	if out, err := run(filepath.Dir(work), "clone", "-q", host.url, work); err == nil {
		t.Fatalf("cloned with the switch off:\n%s", out)
	}
	envOn(t, h, store.SettingsInRepository)
	if err := h.svc.EnsureEnvRepo(h.env); err != nil {
		t.Fatal(err)
	}
	c := &studioClone{t: t, run: run, work: work}
	c.must(run(filepath.Dir(work), "clone", "-q", host.url, work))
	c.commit("Allow the API", map[string]string{studiorepo.EnvRulesFile: "rules:\n  - host: api.example.com\n    ports: [443]\n"})
	out, err := c.git("push", "origin", "main")
	if err != nil {
		t.Fatalf("push: %v\n%s", err, out)
	}
	wants(t, out, "the plan:", "api.example.com", "lets more through", "applied")
	if host.landed != 1 {
		t.Errorf("landed %d times, want 1", host.landed)
	}

	// A secret's value never goes in.
	c.commit("Add a secret", map[string]string{studiorepo.EnvSecretsFile: "secrets:\n  - name: API_TOKEN\n    value: hunter2\n"})
	out, err = c.git("push", "origin", "main")
	if err == nil {
		t.Fatalf("a secret's value was taken:\n%s", out)
	}
	wants(t, out, "never goes in a repository")
	c.must(c.git("reset", "-q", "--hard", "HEAD~1"))

	// main alone.
	c.must(c.git("checkout", "-q", "-b", "other"))
	c.commit("Elsewhere", map[string]string{studiorepo.EnvNotifyFile: "what: needs\n"})
	out, err = c.git("push", "origin", "other")
	if err == nil {
		t.Fatalf("a branch other than main was taken:\n%s", out)
	}
	wants(t, out, "main alone")
	if host.landed != 1 {
		t.Errorf("landed %d times after refusals, want 1", host.landed)
	}

	// Moved back to the database, the repository isn't served.
	envOn(t, h, store.SettingsInDatabase)
	if out, err := c.git("fetch", "origin"); err == nil {
		t.Fatalf("fetched with the switch off:\n%s", out)
	}
}

// No computer reaches the environment's repository: the virtual remote routes a computer to its
// own teammate's repository alone, and a local forge whose folder holds Studio's repositories is
// refused.
func TestEnvironmentRepositoryNotForComputers(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	g, _ := studioGuest(t, h, true)
	envOn(t, h, store.SettingsInRepository)
	if err := h.svc.EnsureEnvRepo(h.env); err != nil {
		t.Fatal(err)
	}
	local, err := h.st.CreateForge(h.ctx, store.Forge{ID: store.NewID(), EnvironmentID: h.env.ID, Name: "disk", Kind: KindLocal,
		BaseURL: h.svc.RepoDir, Auth: store.ForgeAuthNone}, store.Secret{})
	if err != nil {
		t.Fatal(err)
	}
	_ = local
	parent := t.TempDir()
	for i, path := range []string{
		"/studio/environment.git",
		"/studio/" + h.env.ID + "/environment.git",
		"/" + h.env.ID + "/environment.git",
		"/disk/" + h.env.ID + "/environment.git",
		"/disk/" + h.env.ID + "/environment",
	} {
		dir := filepath.Join(parent, string(rune('a'+i)))
		if out, err := run(parent, "clone", "-q", g.srv.URL+path, dir); err == nil {
			t.Errorf("a computer cloned %s:\n%s", path, out)
		}
		if out, err := run(parent, "ls-remote", g.srv.URL+path); err == nil {
			t.Errorf("a computer listed %s:\n%s", path, out)
		}
	}
}

// A local forge's folder that a computer can write to, through a host folder mount, can't link
// a repository name to Studio's own repositories: localRepo opens where the link leads, and
// refuses Studio's folders.
func TestLocalForgeSymlinkToStudioRepos(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	g, tm := studioGuest(t, h, true)
	envOn(t, h, store.SettingsInRepository)
	if err := h.svc.EnsureEnvRepo(h.env); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.EnsureStudioRepo(tm); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	if _, err := h.st.CreateForge(h.ctx, store.Forge{ID: store.NewID(), EnvironmentID: h.env.ID, Name: "disk", Kind: KindLocal,
		BaseURL: folder, Auth: store.ForgeAuthNone}, store.Secret{}); err != nil {
		t.Fatal(err)
	}
	// A real repository beside the links is served: the guard isn't refusing everything.
	if out, err := run(folder, "init", "-q", "--bare", "real.git"); err != nil {
		t.Fatal(out)
	}
	links := map[string]string{
		"x.git": h.svc.envRepoPath(h.env.ID),            // a repository name
		"link":  filepath.Join(h.svc.RepoDir, h.env.ID), // a folder
		"mate":  h.svc.studioRepoPath(h.env.ID, tm.ID),  // another teammate's
		"all":   h.svc.RepoDir,                          // all of them
	}
	for name, to := range links {
		if err := os.Symlink(to, filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := run(folder, "ls-remote", g.srv.URL+"/disk/real"); err != nil {
		t.Fatalf("a real repository of the folder: %v\n%s", err, out)
	}
	for _, path := range []string{"/disk/x", "/disk/link/environment", "/disk/mate", "/disk/all/" + h.env.ID + "/environment"} {
		if out, err := run(folder, "ls-remote", g.srv.URL+path); err == nil {
			t.Errorf("a computer listed %s through a symlink:\n%s", path, out)
		}
	}
}

// A push that waited for the repository's lock while the settings moved back to the database
// doesn't land: the switch is read again under the lock.
func TestEnvironmentPushAfterMoveBack(t *testing.T) {
	run := gitRunner(t)
	h := newHarness(t)
	studioGuest(t, h, true)
	envOn(t, h, store.SettingsInRepository)
	if err := h.svc.EnsureEnvRepo(h.env); err != nil {
		t.Fatal(err)
	}
	landed := 0
	h.svc.EnvLanded = func(context.Context, store.Environment, *git.Repository) (store.SettingsApplied, error) {
		landed++
		return store.SettingsApplied{Pending: []string{}}, nil
	}
	dir := h.svc.envRepoPath(h.env.ID)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/env.git/")
		if r.Method != http.MethodPost || rest != "git-receive-pack" {
			h.svc.ServeEnvironmentGit(w, r, h.env.ID, rest)
			return
		}
		// The push passes the switch, then waits for the lock, which a move back holds.
		unlock := h.svc.lock(dir)
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.svc.ServeEnvironmentGit(w, r, h.env.ID, rest)
		}()
		time.Sleep(300 * time.Millisecond)
		envOn(t, h, store.SettingsInDatabase)
		unlock()
		<-done
	}))
	t.Cleanup(srv.Close)
	work := filepath.Join(t.TempDir(), "env")
	c := &studioClone{t: t, run: run, work: work}
	c.must(run(filepath.Dir(work), "clone", "-q", srv.URL+"/env.git", work))
	c.commit("Allow the API", map[string]string{studiorepo.EnvRulesFile: "rules:\n  - host: api.example.com\n    ports: [443]\n"})
	if out, err := c.git("push", "origin", "main"); err == nil {
		t.Fatalf("a push landed after the move back:\n%s", out)
	}
	if landed != 0 {
		t.Errorf("landed %d times", landed)
	}
}
