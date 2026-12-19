package studiorepo

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	pageApp   = "title: Price watch\nicon: chart\npage: projects/price-watch/index.html\n"
	servedApp = "title: Desk\nserve:\n  job: desk\n"
	deskJob   = "command: python3 serve.py\ndir: ~/studio/projects/desk\nport: 8000\n"
)

func TestAppChecks(t *testing.T) {
	tr := newRepo(t)
	page := tr.commit(tr.tip, map[string]string{"projects/price-watch/index.html": "<title>Prices</title>"})
	tr.land(page)

	good := tr.commit(page, map[string]string{"apps/price-watch/app.yaml": pageApp, "apps/desk/app.yaml": servedApp, "jobs/desk.yaml": deskJob})
	expect(t, tr.pushSettings("propose/apps", good, true))
	expect(t, tr.pushSettings(Branch, good, true),
		"apps/desk/app.yaml: error[gated]: this file changes on main only with the user's approval",
		"apps/price-watch/app.yaml: error[gated]: this file changes on main only with the user's approval")

	bad := tr.commit(page, map[string]string{
		"apps/a/app.yaml":       "title: A\npage: projects/none/index.html\n",
		"apps/b/app.yaml":       "title: B\npage: soul.md\n",
		"apps/c/app.yaml":       "title: C\nserve:\n  job: c\n",
		"apps/d/app.yaml":       "title: D\ncolour: red\npage: projects/price-watch/index.html\n",
		"apps/e/app.yaml":       "title: E\nserve:\n  job: e\n  start: always\n",
		"apps/f/app.yaml":       "title: F\nicon: skull\npage: projects/price-watch/index.html\n",
		"apps/g/app.yaml":       "title: G\nserve:\n  job: g\n",
		"apps/h/app.yaml":       "title: H\n",
		"jobs/e.yaml":           deskJob,
		"jobs/g.yaml":           "command: serve\ndir: here\nport: 8000\n",
		"apps/price-watch/x.js": "1",
	})
	expect(t, tr.pushSettings("propose/bad", bad, true),
		"apps/a/app.yaml:2: error[yaml]: page: projects/none/index.html isn't in the repository",
		`apps/b/app.yaml:2: error[yaml]: page: "soul.md" is no page Studio shows`,
		"apps/c/app.yaml:3: error[yaml]: job: write jobs/c.yaml too, with its command and port",
		"apps/d/app.yaml:2: error[yaml]: field colour is not a key of an app: title, icon, page, serve",
		`apps/e/app.yaml:4: error[yaml]: start: "always" is neither on-open nor keep`,
		`apps/f/app.yaml:2: error[yaml]: icon: "skull" is not one of app, book`,
		`jobs/g.yaml:2: error[yaml]: dir: "here" is neither absolute nor starts with ~/`,
		"apps/h/app.yaml: error[yaml]: an app shows a page of your Studio repository or serves a port",
		"apps/price-watch/x.js: error[layout]: an app is one file, apps/<name>/app.yaml",
	)
	// Notes, until the settings live here.
	tr.land(good)
	gone := tr.commit(good, map[string]string{"projects/price-watch/index.html": "<deleted>"})
	expect(t, tr.pushSettings(Branch, gone, true), "apps/price-watch/app.yaml:3: error[yaml]: the app shows projects/price-watch/index.html, which this push removes")
	expect(t, tr.pushSettings(Branch, gone, false))
	// The program is the teammate's to change, as long as it reads.
	job := tr.commit(good, map[string]string{"jobs/desk.yaml": strings.Replace(deskJob, "8000", "8001", 1)})
	expect(t, tr.pushSettings(Branch, job, true))
	job = tr.commit(good, map[string]string{"jobs/desk.yaml": "command: serve\n"})
	expect(t, tr.pushSettings(Branch, job, true), "jobs/desk.yaml: error[yaml]: port: an app needs the port it serves on")

	many := map[string]string{}
	for i := range MaxApps - 1 {
		many[fmt.Sprintf("apps/more-%d/app.yaml", i)] = pageApp
	}
	expect(t, tr.pushSettings("propose/many", tr.commit(good, many), true), fmt.Sprintf("error[yaml]: these are %d apps; a teammate keeps at most %d", MaxApps+1, MaxApps))
}

func TestAppRoundTrip(t *testing.T) {
	for _, a := range []store.App{
		{Name: "price-watch", Title: "Price watch", Icon: "chart", Page: "projects/price-watch/index.html"},
		{Name: "desk", Title: "Desk: the “front”", Serve: &store.AppServe{Job: "desk", Computer: "api", Command: "cd x && python3 serve.py # go", Dir: "/home/agent/studio/projects/desk",
			Port: 8000, Restart: store.RestartOnFailure, MaxRetries: 0, Start: store.AppOnOpen, IdleStop: 90}},
		{Name: "board", Title: "Board", Serve: &store.AppServe{Job: "board", Command: "serve", Port: 1, Restart: store.RestartNever, Start: store.AppKeep}},
	} {
		files := FormatApp(a)
		got, ds := ParseApp(a.Name, files[AppFile(a.Name)], func(p string) ([]byte, bool) { b, ok := files[p]; return b, ok })
		if len(ds) > 0 || !got.Same(a) {
			t.Errorf("%s: %v\n%s\ngot %+v", a.Name, ds, files[AppFile(a.Name)], got)
		}
	}
}

func TestCheckApp(t *testing.T) {
	a := store.App{Name: "desk", Title: "  Desk \n one ", Serve: &store.AppServe{Job: "desk", Command: "serve", Port: 8000, MaxRetries: 5}}
	if err := CheckApp(&a); err != nil || a.Title != "Desk one" || a.Serve.Start != store.AppOnOpen || a.Serve.IdleStop != 30 || a.Serve.Restart != store.RestartOnFailure {
		t.Fatalf("%v: %+v %+v", err, a, a.Serve)
	}
	for want, change := range map[string]func(*store.App){
		"can't name an app":       func(a *store.App) { a.Name = "../x" },
		"plain text":              func(a *store.App) { a.Title = "Desk\u202e" },
		"at most 60":              func(a *store.App) { a.Title = strings.Repeat("x", 61) },
		"not both":                func(a *store.App) { a.Page = "projects/x/index.html" },
		"port: an app needs":      func(a *store.App) { a.Serve.Port = 70000 },
		"idle-stop: from 1m":      func(a *store.App) { a.Serve.IdleStop = 100000 },
		"max-retries: 0 to 20":    func(a *store.App) { a.Serve.MaxRetries = 21 },
		"neither absolute nor":    func(a *store.App) { a.Serve.Dir = "x" },
		"no job's name":           func(a *store.App) { a.Serve.Job = "a b" },
		"command: an app needs":   func(a *store.App) { a.Serve.Command = " " },
		"one of your computers":   func(a *store.App) { a.Serve.Computer = "a\nb" },
		"command is longer than ": func(a *store.App) { a.Serve.Command = strings.Repeat("x", 9000) },
	} {
		b, s := a, *a.Serve
		b.Serve = &s
		change(&b)
		if err := CheckApp(&b); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestRenderApp(t *testing.T) {
	tr := newRepo(t)
	h := tr.commit(tr.tip, map[string]string{"apps/desk/app.yaml": servedApp, "jobs/desk.yaml": deskJob})
	c, err := tr.r.CommitObject(h)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := c.Tree()
	if err != nil {
		t.Fatal(err)
	}
	in := RenderInput{Path: "apps/desk/app.yaml", New: []byte(servedApp), Tree: TreeOf(tree)}
	f := renderApp(in)
	if f == nil || f.Renderer != approvals.RenderApp || f.App.Before != nil || f.App.After.Command != "python3 serve.py" || f.App.After.Port != 8000 || f.App.After.IdleStop != 30 {
		t.Fatalf("%+v", f)
	}
	in.Old, in.New = []byte(servedApp), []byte("title: [")
	if f := renderApp(in); f != nil {
		t.Fatalf("a file that doesn't read shows as its lines, not %+v", f)
	}
}
