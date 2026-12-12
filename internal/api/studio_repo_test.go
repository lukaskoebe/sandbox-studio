package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestTeammateRepositorySwitch(t *testing.T) {
	h, s := newTestServer(t)
	repos := t.TempDir()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: repos}
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(context.Background(), store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if tm.StudioRepo {
		t.Fatal("a new teammate has the Studio repository on")
	}
	url := testOrigin + "/api/environments/" + env.ID + "/teammates/" + tm.ID + "/repository"
	rec := do(h, "PUT", url, `{"on":true}`)
	if rec.Code != http.StatusOK || !decode[store.Teammate](t, rec).StudioRepo {
		t.Fatalf("on: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(repos, env.ID, tm.ID+".git", "HEAD")); err != nil {
		t.Fatalf("turning it on made no repository: %v", err)
	}
	rec = do(h, "PUT", url, `{"on":false}`)
	if rec.Code != http.StatusOK || decode[store.Teammate](t, rec).StudioRepo {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(repos, env.ID, tm.ID+".git", "HEAD")); err != nil {
		t.Fatal("turning it off removed the repository")
	}
	if rec := do(h, "PUT", testOrigin+"/api/environments/"+env.ID+"/teammates/nobody/repository", `{"on":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("an unknown teammate: %d %s", rec.Code, rec.Body)
	}
}
