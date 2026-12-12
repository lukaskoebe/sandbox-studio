package api

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/lukaskoebe/sandbox-studio/internal/gitreview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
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

func TestTeammateRepositoryFiles(t *testing.T) {
	h, s := newTestServer(t)
	repos := t.TempDir()
	s.Git = &gitreview.Service{Store: s.Store, Secrets: s.Vault, Bus: s.Bus, Dir: t.TempDir(), RepoDir: repos, Log: s.Log}
	env := newEnvironment(t, s, "work")
	tm, err := s.Store.CreateTeammate(context.Background(), store.Teammate{EnvironmentID: env.ID, Name: "Iris", Harness: "claude",
		GitName: "Iris", GitEmail: "iris@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	base := testOrigin + "/api/environments/" + env.ID + "/teammates/" + tm.ID + "/repository"
	if rec := do(h, "GET", base, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("before it is on: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "PUT", base, `{"on":true}`); rec.Code != http.StatusOK {
		t.Fatalf("on: %d %s", rec.Code, rec.Body)
	}
	// The teammate pushes a report with a picture, and a chat's turn leaves a wip branch.
	repo, err := git.PlainOpen(filepath.Join(repos, env.ID, tm.ID+".git"))
	if err != nil {
		t.Fatal(err)
	}
	main, _ := repo.Reference(plumbing.NewBranchReferenceName("main"), false)
	iris := object.Signature{Name: "Iris", Email: "iris@example.com", When: time.Now()}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	report, err := studiorepo.CommitFiles(repo.Storer, main.Hash(), map[string][]byte{
		"one-time/2026-12-12/report.md": []byte("# Report\n\n![chart](chart.png)\n"),
		"one-time/2026-12-12/chart.png": png,
	}, iris, "Report\n\nChat: c-1")
	if err != nil {
		t.Fatal(err)
	}
	wip, err := studiorepo.CommitFiles(repo.Storer, report, map[string][]byte{"one-time/2026-12-12/draft.md": []byte("draft\n")}, iris, "Work in progress")
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]plumbing.Hash{"main": report, "wip/c-1": wip} {
		if err := repo.Storer.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(name), h)); err != nil {
			t.Fatal(err)
		}
	}
	if c, ok := repo.Storer.(io.Closer); ok {
		_ = c.Close()
	}

	rec := do(h, "GET", base, "")
	tree := decode[RepoTree](t, rec)
	if rec.Code != http.StatusOK || tree.Commit != report.String() || len(tree.Branches) != 2 || tree.Branches[1].Chat != "c-1" ||
		tree.Branches[1].Ahead != 1 {
		t.Fatalf("tree: %d %+v", rec.Code, tree)
	}
	if rec := do(h, "GET", base+"?ref=wip/c-1", ""); !strings.Contains(rec.Body.String(), "draft.md") {
		t.Errorf("tree at wip/c-1: %s", rec.Body)
	}
	if rec := do(h, "GET", base+"?ref=nope", ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown branch: %d", rec.Code)
	}
	rec = do(h, "GET", base+"/file?path=one-time/2026-12-12/report.md", "")
	if f := decode[RepoFile](t, rec); f.Text != "# Report\n\n![chart](chart.png)\n" || f.Binary {
		t.Errorf("file: %+v", f)
	}
	if f := decode[RepoFile](t, do(h, "GET", base+"/file?path=one-time/2026-12-12/chart.png", "")); !f.Binary || f.Text != "" {
		t.Errorf("picture: %+v", f)
	}
	if rec := do(h, "GET", base+"/file?path=../x", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a path out of the repository: %d", rec.Code)
	}
	rec = do(h, "GET", base+"/raw?path=one-time/2026-12-12/chart.png", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Content-Security-Policy") != "default-src 'none'" {
		t.Errorf("raw: %d %v", rec.Code, rec.Header())
	}
	if rec := do(h, "GET", base+"/raw?path=one-time/2026-12-12/report.md", ""); rec.Header().Get("Content-Disposition") != `attachment; filename=report.md` {
		t.Errorf("raw markdown: %v", rec.Header())
	}
	rec = do(h, "GET", base+"/log?path=one-time/2026-12-12/report.md", "")
	log := decode[RepoLog](t, rec)
	if len(log.Commits) != 1 || log.Commits[0].By != "teammate" || log.Commits[0].Chat != "c-1" || log.More {
		t.Errorf("log: %+v", log)
	}
	log = decode[RepoLog](t, do(h, "GET", base+"/log?limit=1", ""))
	if len(log.Commits) != 1 || !log.More || log.Commits[0].Subject != "Report" {
		t.Errorf("log of everything: %+v", log)
	}
	if log := decode[RepoLog](t, do(h, "GET", base+"/log?skip=1", "")); len(log.Commits) != 1 || log.Commits[0].By != "studio" {
		t.Errorf("the first commit: %+v", log)
	}

	// Deleting the teammate removes its repository.
	if rec := do(h, "DELETE", testOrigin+"/api/environments/"+env.ID+"/teammates/"+tm.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(repos, env.ID, tm.ID+".git")); !os.IsNotExist(err) {
		t.Errorf("the repository stays: %v", err)
	}
}
