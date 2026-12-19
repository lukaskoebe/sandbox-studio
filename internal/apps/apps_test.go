package apps

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// world is a teammate with a computer whose programs and ports are the test's.
type world struct {
	t   *testing.T
	s   *Service
	sb  store.Sandbox
	dir string

	mu       sync.Mutex
	on       bool
	ports    map[int]bool
	ready    int
	readyErr error
	onStart  func(store.Job) // what a started program does
	started  []store.Job
}

func (w *world) ReadStudioRepo(tm store.Teammate, read func(*git.Repository) error) error {
	repo, err := studiorepo.Init(w.dir, tm.Name, time.Now())
	if err != nil {
		return err
	}
	return read(repo)
}

func (w *world) page(p string) {
	w.t.Helper()
	if err := w.ReadStudioRepo(store.Teammate{Name: "Ada"}, func(repo *git.Repository) error {
		sig := studiorepo.User
		sig.When = time.Now()
		_, err := studiorepo.CommitChecked(repo, studiorepo.CommitRequest{Files: map[string][]byte{p: []byte("<title>x</title>")}, Author: sig, Message: "Add"}, nil)
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) Ready(context.Context, string, string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ready++
	if w.readyErr == nil {
		w.on = true
	}
	return w.readyErr
}

func (w *world) Connected(string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.on
}

func (w *world) Listens(_ context.Context, _ string, port int) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ports[port], nil
}

// Dial is taken by the computer's agent, also when nothing listens.
func (w *world) Dial(context.Context, string, int) (net.Conn, error) {
	a, b := net.Pipe()
	b.Close()
	return a, nil
}

func (w *world) listen(port int, on bool) {
	w.mu.Lock()
	w.ports[port] = on
	w.mu.Unlock()
}

func (w *world) StartApp(ctx context.Context, j store.Job, name string) (store.Job, error) {
	j.ID, j.Name, j.StartedAt, j.State = store.NewID(), name, time.Now(), store.JobRunning
	j.SeriesID = j.ID
	if err := w.s.Store.CreateJob(ctx, j); err != nil {
		return j, err
	}
	w.mu.Lock()
	w.started = append(w.started, j)
	f := w.onStart
	w.mu.Unlock()
	if f != nil {
		f(j)
	}
	return j, nil
}

func (w *world) Stop(ctx context.Context, j store.Job, by string) (store.Job, error) {
	w.listen(j.Port, false)
	if _, err := w.s.Store.EndJob(ctx, j.ID, store.JobEnd{State: store.JobStopped, StoppedBy: by, News: store.JobNewsNone, At: time.Now()}); err != nil {
		return j, err
	}
	return w.s.Store.Job(ctx, j.EnvironmentID, j.ID)
}

func (w *world) Output(context.Context, store.Job, int64, int) (agentproto.JobLog, error) {
	return agentproto.JobLog{}, nil
}

func (w *world) end(j store.Job, e store.JobEnd) {
	e.At, e.News = time.Now(), store.JobNewsNone
	if _, err := w.s.Store.EndJob(context.Background(), j.ID, e); err != nil {
		w.t.Error(err)
	}
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pw, pe := portWait, portEvery
	portWait, portEvery = 300*time.Millisecond, time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	env, err := st.CreateEnvironment(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	tm, err := st.CreateTeammate(ctx, store.Teammate{EnvironmentID: env.ID, Name: "Ada", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetTeammateStudioRepo(ctx, env.ID, tm.ID, true); err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "api", TeammateID: tm.ID})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, sb: sb, dir: filepath.Join(t.TempDir(), "repo.git"), ports: map[int]bool{}}
	w.onStart = func(j store.Job) { w.listen(j.Port, true) }
	w.s = &Service{Store: st, Bus: &events.Bus{}, Repos: w, Programs: w}
	w.s.Run(ctx, w)
	t.Cleanup(func() {
		cancel()
		w.s.Wait()
		st.Close()
		portWait, portEvery = pw, pe
	})
	return w
}

func (w *world) call(h func(context.Context, store.Sandbox, json.RawMessage) (any, error), args map[string]any) (map[string]any, error) {
	w.t.Helper()
	raw, _ := json.Marshal(args)
	out, err := h(context.Background(), w.sb, raw)
	if err != nil {
		if !integrations.IsToolError(err) {
			w.t.Fatalf("the agent can't read %v", err)
		}
		return nil, err
	}
	m, _ := json.Marshal(out)
	var v map[string]any
	_ = json.Unmarshal(m, &v)
	return v, nil
}

func (w *world) decide(id string, d integrations.Decision) (store.Approval, error) {
	w.t.Helper()
	a, err := w.s.Store.Approval(context.Background(), w.sb.EnvironmentID, id)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := w.s.decide(context.Background(), a, d); err != nil {
		return a, err
	}
	a, err = w.s.Store.Approval(context.Background(), w.sb.EnvironmentID, id)
	return a, err
}

func (w *world) apps() []AppState {
	w.t.Helper()
	list, err := w.s.Views(context.Background(), w.sb.EnvironmentID, "")
	if err != nil {
		w.t.Fatal(err)
	}
	return list
}

// add adds a served app on port 8000.
func (w *world) add(change func(*store.AppServe)) AppState {
	w.t.Helper()
	a := store.App{EnvironmentID: w.sb.EnvironmentID, TeammateID: w.sb.TeammateID, Name: "desk", Title: "Desk", SandboxID: w.sb.ID,
		Serve: &store.AppServe{Job: "desk", Command: "serve", Port: 8000, MaxRetries: 5}}
	if change != nil {
		change(a.Serve)
	}
	if err := studiorepo.CheckApp(&a); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.s.Set(context.Background(), a); err != nil {
		w.t.Fatal(err)
	}
	return w.apps()[0]
}

func (w *world) until(state string) AppState {
	w.t.Helper()
	var v AppState
	for range 2000 {
		if v = w.apps()[0]; v.State == state {
			return v
		}
		time.Sleep(time.Millisecond)
	}
	w.t.Fatalf("the app is %s (%s), not %s", v.State, v.Reason, state)
	return v
}

func (w *world) open(again bool) AppState {
	w.t.Helper()
	v, err := w.s.Open(context.Background(), w.sb.EnvironmentID, w.apps()[0].ID, again)
	if err != nil {
		w.t.Fatal(err)
	}
	return v
}

func TestAProposedPageWaitsForTheUser(t *testing.T) {
	w := newWorld(t)
	args := map[string]any{"name": "price-watch", "title": "Price watch", "icon": "chart", "page": "projects/price-watch/index.html", "reason": "You asked for it."}
	if _, err := w.call(w.s.toolPropose, args); err == nil || !strings.Contains(err.Error(), "commit and push it first") {
		t.Fatal(err)
	}
	w.page("projects/price-watch/index.html")
	out, err := w.call(w.s.toolPropose, args)
	if err != nil || len(w.apps()) != 0 {
		t.Fatal(out, err)
	}
	first := out["approval"].(string)
	args["title"] = "Prices"
	if out, err = w.call(w.s.toolPropose, args); err != nil {
		t.Fatal(err)
	}
	if _, err := w.decide(first, integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrApprovalReplaced) {
		t.Fatalf("the replaced card: %v", err)
	}
	a, err := w.s.Store.Approval(context.Background(), w.sb.EnvironmentID, out["approval"].(string))
	if err != nil {
		t.Fatal(err)
	}
	p, err := w.s.proposed(context.Background(), a)
	if err != nil || p.Stale != "" || p.Files[0].App.After.Title != "Prices" || p.Files[0].App.Before != nil {
		t.Fatalf("%+v, %v", p, err)
	}
	a, err = w.decide(a.ID, integrations.Decision{Action: integrations.Allow})
	if err != nil || a.Status != store.StatusApproved {
		t.Fatal(a.Status, err)
	}
	if v, settled, err := w.s.outcome(context.Background(), a); err != nil || !settled || v["status"] != Added {
		t.Fatal(v, settled, err)
	}
	list := w.apps()
	if len(list) != 1 || list[0].Title != "Prices" || list[0].State != StateReady || list[0].TeammateName != "Ada" {
		t.Fatalf("%+v", list)
	}
	// The same app again is no proposal; nothing runs for a page.
	if _, err := w.call(w.s.toolPropose, args); err == nil || !strings.Contains(err.Error(), "as it is") {
		t.Fatal(err)
	}
	if _, err := w.s.Open(context.Background(), w.sb.EnvironmentID, list[0].ID, true); !errors.Is(err, ErrNoServer) {
		t.Fatal(err)
	}
	if _, err := w.call(w.s.toolRemove, map[string]any{"name": "price-watch"}); err != nil || len(w.apps()) != 0 {
		t.Fatal(err)
	}
}

func TestAChangeOfTheProgramNeedsNoApproval(t *testing.T) {
	w := newWorld(t)
	args := map[string]any{"name": "desk", "title": "Desk", "command": "serve", "port": 8000, "reason": "For you."}
	out, err := w.call(w.s.toolPropose, args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.decide(out["approval"].(string), integrations.Decision{Action: integrations.Allow}); err != nil {
		t.Fatal(err)
	}
	if out, err = w.call(w.s.toolPropose, map[string]any{"name": "desk", "command": "serve -v", "port": 8001}); err != nil || out["status"] != "changed" {
		t.Fatal(out, err)
	}
	if v := w.apps()[0]; v.Serve.Command != "serve -v" || v.Serve.Port != 8001 || v.Title != "Desk" {
		t.Fatalf("%+v", v.Serve)
	}
	// To keep it running, and another title, ask; the card is stale once the app changed.
	if _, err := w.call(w.s.toolPropose, map[string]any{"name": "desk", "start": "keep"}); err == nil || !strings.Contains(err.Error(), "--reason") {
		t.Fatal(err)
	}
	out, err = w.call(w.s.toolPropose, map[string]any{"name": "desk", "start": "keep", "reason": "It collects."})
	if err != nil || w.apps()[0].Serve.Start != store.AppOnOpen {
		t.Fatal(out, err)
	}
	if _, err := w.call(w.s.toolRemove, map[string]any{"name": "desk"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.decide(out["approval"].(string), integrations.Decision{Action: integrations.Allow}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a stale card: %v", err)
	}
	a, err := w.decide(out["approval"].(string), integrations.Decision{Action: integrations.Deny, Note: "No."})
	if v, _, _ := w.s.outcome(context.Background(), a); err != nil || v["status"] != Declined || v["note"] != "No." {
		t.Fatal(v, err)
	}
}

func TestProposalsAreChecked(t *testing.T) {
	w := newWorld(t)
	for want, args := range map[string]map[string]any{
		"not both":            {"name": "x", "title": "X", "page": "projects/x/index.html", "port": 80, "reason": "r"},
		"can't name an app":   {"name": "x/y", "title": "X", "command": "a", "port": 80, "reason": "r"},
		"a minute or more":    {"name": "x", "title": "X", "command": "a", "port": 80, "idle_stop": "3s", "reason": "r"},
		"unknown field":       {"name": "x", "sandbox": "other"},
		"doesn't stop when":   {"name": "x", "title": "X", "command": "a", "port": 80, "start": "keep", "idle_stop": "5m", "reason": "r"},
		"command: ":           {"name": "x", "title": "X", "command": "TOKEN=ghp_0123456789abcdefghijABCDEFGHIJ012345 serve", "port": 80, "reason": "r"},
		"what the app is for": {"name": "x", "title": "X", "command": "a", "port": 80},
	} {
		if out, err := w.call(w.s.toolPropose, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %v", want, out, err)
		}
	}
	for i := range studiorepo.MaxApps {
		if _, err := w.s.Set(context.Background(), store.App{EnvironmentID: w.sb.EnvironmentID, TeammateID: w.sb.TeammateID, Name: string(rune('a' + i)), Title: "X", Page: "projects/x/index.html"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.call(w.s.toolPropose, map[string]any{"name": "x", "title": "X", "command": "a", "port": 80, "reason": "r"}); err == nil || !strings.Contains(err.Error(), "the most there may be") {
		t.Fatal(err)
	}
	if v := w.apps()[0]; v.State != StateFailed || !strings.Contains(v.Reason, "isn't on main") {
		t.Fatalf("a page that isn't there: %+v", v)
	}
}

func TestOpeningStartsTheComputerAndTheProgram(t *testing.T) {
	w := newWorld(t)
	if v := w.add(nil); v.State != StateAsleep || v.SandboxName != "api" {
		t.Fatalf("%+v", v)
	}
	if v := w.open(false); v.State != StateStarting {
		t.Fatalf("%+v", v)
	}
	v := w.until(StateRunning)
	w.open(false)
	if w.ready != 1 || len(w.started) != 1 || !w.started[0].OnDemand || w.started[0].Command[0] != "serve" || v.JobID != w.started[0].ID {
		t.Fatalf("%d, %+v", w.ready, w.started)
	}
	// Nobody uses it: it stops, unless something is open on its port.
	key := portKey(w.sb.ID, 8000)
	done := w.s.enter(key)
	w.s.mu.Lock()
	w.s.used[key].last = time.Now().Add(-time.Hour)
	w.s.mu.Unlock()
	if err := w.s.stopIdle(context.Background()); err != nil || w.apps()[0].State != StateRunning {
		t.Fatal("it stopped while in use", err)
	}
	done()
	w.s.mu.Lock()
	w.s.used[key].last = time.Now().Add(-29 * time.Minute)
	w.s.mu.Unlock()
	if err := w.s.stopIdle(context.Background()); err != nil || w.apps()[0].State != StateRunning {
		t.Fatal("it stopped too early", err)
	}
	w.s.mu.Lock()
	w.s.used[key].last = time.Now().Add(-31 * time.Minute)
	w.s.mu.Unlock()
	if err := w.s.stopIdle(context.Background()); err != nil || w.apps()[0].State != StateAsleep {
		t.Fatal("it runs on unused", err)
	}
	j, err := w.s.Store.Job(context.Background(), w.sb.EnvironmentID, v.JobID)
	if err != nil || j.StoppedBy != store.JobByIdle {
		t.Fatalf("%+v %v", j, err)
	}
}

func TestAFailedStartSaysWhy(t *testing.T) {
	w := newWorld(t)
	w.add(nil)
	w.onStart = func(j store.Job) { w.end(j, store.JobEnd{State: store.JobExited, ExitCode: 3}) }
	w.open(false)
	if v := w.until(StateFailed); v.Reason != "It exited with code 3 before it answered on port 8000." || v.JobID == "" {
		t.Fatalf("%+v", v)
	}
	// Opening it again leaves it; Restart tries again.
	if v := w.open(false); v.State != StateFailed || len(w.started) != 1 {
		t.Fatalf("%+v", v)
	}
	w.onStart = nil // it runs, and never listens
	w.open(true)
	if v := w.until(StateFailed); !strings.HasPrefix(v.Reason, "Nothing answers on port 8000 after") || len(w.started) != 2 {
		t.Fatalf("%+v", v)
	}
	w.onStart = func(j store.Job) { w.listen(j.Port, true) }
	if _, err := w.call(w.s.toolStart, map[string]any{"name": "desk"}); err != nil || len(w.started) != 3 {
		t.Fatal(err)
	}
	if v := w.until(StateRunning); v.Reason != "" {
		t.Fatalf("%+v", v)
	}
	out, err := w.call(w.s.toolStop, map[string]any{"name": "desk"})
	if err != nil || out["state"] != StateAsleep {
		t.Fatal(out, err)
	}
	w.readyErr = errors.New("there is no room for another computer")
	if _, err := w.call(w.s.toolStart, map[string]any{"name": "desk"}); err == nil || !strings.Contains(err.Error(), "There is no room") {
		t.Fatal(err)
	}
}

func TestStoppingAStart(t *testing.T) {
	w := newWorld(t)
	portWait = time.Minute
	w.add(nil)
	w.onStart = nil
	v := w.open(false)
	v, err := w.s.Stop(context.Background(), w.sb.EnvironmentID, v.ID, store.JobByUser)
	if err != nil || v.State != StateAsleep {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestKeepStartsWithTheComputer(t *testing.T) {
	w := newWorld(t)
	keep := func(s *store.AppServe) { s.Start = store.AppKeep }
	w.add(keep)
	w.s.Wait()
	if len(w.started) != 0 {
		t.Fatal("it started a computer that is off")
	}
	w.on = true
	w.s.Connected(w.sb.ID)
	w.until(StateRunning)
	if w.started[0].OnDemand || w.ready != 1 {
		t.Fatalf("%+v", w.started)
	}
	w.s.mu.Lock()
	w.s.used[portKey(w.sb.ID, 8000)].last = time.Now().Add(-48 * time.Hour)
	w.s.mu.Unlock()
	if err := w.s.stopIdle(context.Background()); err != nil || w.apps()[0].State != StateRunning {
		t.Fatal("an app that keeps running stopped", err)
	}
	// Another command: it runs the new way.
	w.add(func(s *store.AppServe) { s.Start, s.Command = store.AppKeep, "serve -v" })
	w.s.Wait()
	w.until(StateRunning)
	if len(w.started) != 2 || w.started[1].Command[0] != "serve -v" {
		t.Fatalf("%+v", w.started)
	}
	// The user's stop holds over the computer's next start.
	if _, err := w.s.Stop(context.Background(), w.sb.EnvironmentID, w.apps()[0].ID, store.JobByUser); err != nil {
		t.Fatal(err)
	}
	w.s.Connected(w.sb.ID)
	w.s.Wait()
	if len(w.started) != 2 {
		t.Fatal("it started after the user stopped it")
	}
}

func TestAnAppRunsOnlyInItsTeammatesComputers(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	other, err := w.s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: w.sb.EnvironmentID, Name: "Bo", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	osb, err := w.s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: w.sb.EnvironmentID, Name: "theirs", TeammateID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	a := store.App{EnvironmentID: w.sb.EnvironmentID, TeammateID: w.sb.TeammateID, Name: "desk", Title: "Desk", SandboxID: osb.ID,
		Serve: &store.AppServe{Job: "desk", Computer: "theirs", Command: "serve", Port: 8000, Start: store.AppOnOpen, IdleStop: 30}}
	if _, err := w.s.Set(ctx, a); err != nil {
		t.Fatal(err)
	}
	if v := w.apps()[0]; v.SandboxID != w.sb.ID {
		t.Fatalf("it runs in %s", v.SandboxName)
	}
}

func TestAPreviewAddressStartsItsApp(t *testing.T) {
	w := newWorld(t)
	w.add(nil)
	hits := 0
	h := w.s.Route(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { hits++ }))
	get := func(host, mode string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		r.Header.Set("Sec-Fetch-Mode", mode)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	host := "8000-" + w.sb.ID + ".localhost:7878"
	rec := get(host, "navigate")
	if body := rec.Body.String(); rec.Code != 503 || !strings.Contains(body, "Starting Desk…") || !strings.Contains(body, `http-equiv="refresh"`) || hits != 0 {
		t.Fatal(rec.Code, body)
	}
	w.until(StateRunning)
	if get(host, "navigate"); hits != 1 {
		t.Fatal("the app's page didn't come through")
	}
	// Its other requests, other ports and Studio itself are left alone.
	w.listen(8000, false)
	get(host, "cors")
	get("8001-"+w.sb.ID+".localhost:7878", "navigate")
	get("localhost:7878", "navigate")
	if hits != 4 {
		t.Fatal(hits)
	}
}

func TestTheWaitingPageEscapes(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteWaiting(rec, AppState{App: store.App{Title: "<script>x</script>"}, State: StateFailed, Reason: "<b>"})
	if b := rec.Body.String(); strings.Contains(b, "<script>") || strings.Contains(b, "<b>") || strings.Contains(b, "refresh") {
		t.Fatal(b)
	}
}
