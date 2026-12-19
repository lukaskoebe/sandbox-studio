package configrepo

import (
	"context"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// appRows keeps apps as rows only.
type appRows struct{ *store.Store }

func (a appRows) Set(ctx context.Context, x store.App) (store.App, error) { return a.SetApp(ctx, x) }
func (a appRows) Drop(ctx context.Context, x store.App) error {
	return a.DeleteApp(ctx, x.EnvironmentID, x.ID)
}

func (f *fixture) apps() map[string]store.App {
	f.t.Helper()
	list, err := f.st.TeammateApps(f.ctx, f.env, "iris")
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]store.App{}
	for _, a := range list {
		out[a.Name] = a
	}
	return out
}

// Apps move to their files with the other settings, follow them on main, and leave them when
// the user removes one.
func TestApps(t *testing.T) {
	f := newFixture(t)
	f.svc.Apps = appRows{f.st}
	sb, err := f.st.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.env, Name: "iris-1", TeammateID: "iris"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetApp(f.ctx, store.App{EnvironmentID: f.env, TeammateID: "iris", Name: "desk", Title: "Desk", SandboxID: sb.ID, Serve: &store.AppServe{Job: "desk",
		Command: "serve", Dir: "/home/agent/desk", Port: 8000, Restart: store.RestartOnFailure, MaxRetries: 5, Start: store.AppOnOpen, IdleStop: 30}}); err != nil {
		t.Fatal(err)
	}
	f.move()
	if b, _ := f.main("apps/desk/app.yaml"); !strings.Contains(b, "title: Desk") || !strings.Contains(b, "job: desk") {
		t.Fatal(b)
	}
	if b, _ := f.main("jobs/desk.yaml"); !strings.Contains(b, "dir: ~/desk") {
		t.Fatal(b)
	}

	// The program's file lands by itself, and one that doesn't read changes nothing.
	f.edit(map[string]string{"jobs/desk.yaml": "command: serve -v\nport: 8001\n"})
	a := f.apps()["desk"]
	if a.Serve.Command != "serve -v" || a.Serve.Port != 8001 || a.SandboxID != sb.ID {
		t.Fatalf("%+v", a.Serve)
	}

	// A merged proposal's app runs where it was proposed.
	tm := f.teammate()
	err = f.svc.Repos.WriteStudioRepo(tm, func(r *git.Repository, commit studiorepo.CommitFunc) error {
		ref, _ := r.Reference(plumbing.NewBranchReferenceName(studiorepo.Branch), true)
		sig := studiorepo.User
		sig.When = time.Now()
		if _, err := commit(studiorepo.CommitRequest{Files: map[string][]byte{"projects/p/index.html": []byte("<title>P</title>"),
			"apps/p/app.yaml": []byte("title: P\npage: projects/p/index.html\n")}, Author: sig, Message: "Merge", Settings: true, Gated: true}); err != nil {
			return err
		}
		f.svc.Landed(studiorepo.WithLanding(f.ctx, studiorepo.Landing{By: studiorepo.ByTeammate, SandboxID: sb.ID, Approval: "a1", From: ref.Hash()}), tm, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if p := f.apps()["p"]; p.Page != "projects/p/index.html" || p.SandboxID != sb.ID || len(f.apps()) != 2 {
		t.Fatalf("%+v", f.apps())
	}

	// The user removes one in Studio: its file goes with a commit of theirs.
	if err := f.svc.Edit(f.ctx, f.env, "iris", func(ctx context.Context) error {
		return f.svc.Apps.Drop(ctx, f.apps()["p"])
	}); err != nil {
		t.Fatal(err)
	}
	if b, c := f.main("apps/p/app.yaml"); b != "" || c.Author.Email != studiorepo.User.Email {
		t.Fatalf("%q by %s", b, c.Author.Email)
	}
	// And a file removed on main takes its app along.
	f.edit(map[string]string{"apps/desk/app.yaml": "<deleted>", "jobs/desk.yaml": "<deleted>"})
	if len(f.apps()) != 0 {
		t.Fatalf("%+v", f.apps())
	}
}
