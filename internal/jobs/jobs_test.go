package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// fakeGuest runs jobs in its head: they run until a test ends them.
type fakeGuest struct {
	mu         sync.Mutex
	jobs       map[string]*agentproto.JobState
	order      []string
	output     map[string]string
	watchers   map[int]chan agentproto.JobStates
	nextWatch  int
	down       bool // not connected
	exitAtOnce map[string]int
	refuse     map[string]string // the jobs whose start fails, and why
}

func newGuest() *fakeGuest {
	return &fakeGuest{jobs: map[string]*agentproto.JobState{}, output: map[string]string{}, watchers: map[int]chan agentproto.JobStates{},
		exitAtOnce: map[string]int{}}
}

func (g *fakeGuest) listLocked() agentproto.JobStates {
	out := agentproto.JobStates{Clock: time.Now().Unix()}
	for _, id := range g.order {
		out.Jobs = append(out.Jobs, *g.jobs[id])
	}
	return out
}

func (g *fakeGuest) broadcastLocked() {
	l := g.listLocked()
	for _, ch := range g.watchers {
		ch <- l
	}
}

func (g *fakeGuest) StartJob(_ context.Context, _ string, req agentproto.JobStart) (agentproto.JobState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.down {
		return agentproto.JobState{}, agentchan.ErrNotConnected
	}
	if err := req.Check(); err != nil {
		return agentproto.JobState{}, err
	}
	if why := g.refuse[req.Name]; why != "" {
		return agentproto.JobState{}, errors.New(why)
	}
	st := &agentproto.JobState{ID: req.ID, Name: req.Name, State: agentproto.JobRunning, Started: time.Now().Unix()}
	if code, ok := g.exitAtOnce[req.Name]; ok {
		st.State, st.Code, st.Ended = agentproto.JobExited, code, time.Now().Unix()
	}
	g.jobs[req.ID] = st
	g.order = append(g.order, req.ID)
	g.broadcastLocked()
	return *st, nil
}

func (g *fakeGuest) StopJob(_ context.Context, _ string, id string) (agentproto.JobState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.down {
		return agentproto.JobState{}, agentchan.ErrNotConnected
	}
	st, ok := g.jobs[id]
	if !ok {
		return agentproto.JobState{}, fmt.Errorf("no job %s", id)
	}
	if st.State == agentproto.JobRunning {
		st.State, st.Code, st.Signal, st.Stopped, st.Ended = agentproto.JobExited, -1, "SIGTERM", true, time.Now().Unix()
		g.broadcastLocked()
	}
	return *st, nil
}

// exit ends a job by itself.
func (g *fakeGuest) exit(id string, code int, output string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.jobs[id]
	st.State, st.Code, st.Ended = agentproto.JobExited, code, time.Now().Unix()
	g.output[id] = output
	g.broadcastLocked()
}

// restart forgets every job, as a new guest agent does.
func (g *fakeGuest) restart() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.jobs, g.order, g.down = map[string]*agentproto.JobState{}, nil, false
}

// drop ends the connection, as a computer that stops does, until restart.
func (g *fakeGuest) drop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.down = true
	for n, ch := range g.watchers {
		close(ch)
		delete(g.watchers, n)
	}
}

func (g *fakeGuest) JobLog(_ context.Context, _ string, req agentproto.JobLogRequest) (agentproto.JobLog, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st, ok := g.jobs[req.ID]
	if !ok {
		return agentproto.JobLog{}, fmt.Errorf("no job %s", req.ID)
	}
	out := g.output[req.ID]
	return agentproto.JobLog{Output: out, To: int64(len(out)), Running: st.State == agentproto.JobRunning}, nil
}

func (g *fakeGuest) WatchJobs(ctx context.Context, _ string, each func(agentproto.JobStates)) error {
	g.mu.Lock()
	if g.down {
		g.mu.Unlock()
		return agentchan.ErrNotConnected
	}
	ch := make(chan agentproto.JobStates, 64)
	n := g.nextWatch
	g.nextWatch++
	g.watchers[n] = ch
	ch <- g.listLocked()
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.watchers, n)
		g.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case l, ok := <-ch:
			if !ok {
				return agentchan.ErrNotConnected
			}
			each(l)
		}
	}
}

type news struct {
	chat, text string
	from       chat.FromJob
}

type fakeMessenger struct {
	mu   sync.Mutex
	sent []news
	// steered are the jobs whose news asked for the running turn.
	steered []string
	fail    error
}

func (m *fakeMessenger) SendJobNews(_ context.Context, _, chatID, text string, from chat.FromJob, steer bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.sent = append(m.sent, news{chatID, text, from})
	if steer {
		m.steered = append(m.steered, from.Name)
	}
	return nil
}

func (m *fakeMessenger) all() []news {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]news(nil), m.sent...)
}

type fakeMarkers struct {
	mu   sync.Mutex
	list []chat.JobMarker
}

func (f *fakeMarkers) AddJobMarker(_ context.Context, _, _ string, m chat.JobMarker) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = append(f.list, m)
	return nil
}

func (f *fakeMarkers) all() []chat.JobMarker {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]chat.JobMarker(nil), f.list...)
}

type fixture struct {
	s       *Service
	g       *fakeGuest
	m       *fakeMessenger
	marks   *fakeMarkers
	sb      store.Sandbox
	chat    store.Chat
	stopped map[string]bool
	smu     sync.Mutex
	cancel  context.CancelFunc
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	env, err := st.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := st.CreateSandbox(ctx, store.Sandbox{EnvironmentID: env.ID, Name: "dev", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.CreateChat(ctx, store.Chat{EnvironmentID: env.ID, SandboxID: sb.ID, TeammateID: "t1", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{g: newGuest(), m: &fakeMessenger{}, marks: &fakeMarkers{}, sb: sb, chat: c, stopped: map[string]bool{}}
	f.s = &Service{Store: st, Guest: f.g, Bus: &events.Bus{}, Chats: f.marks, Stopped: func(_ context.Context, _, id string) (bool, error) {
		f.smu.Lock()
		defer f.smu.Unlock()
		return f.stopped[id], nil
	}}
	f.s.SetMessenger(f.m)
	runCtx, cancel := context.WithCancel(ctx)
	f.cancel = cancel
	f.s.Start(runCtx)
	t.Cleanup(func() { cancel(); f.s.Wait() })
	return f
}

// start starts a job as the chat's agent does.
func (f *fixture) start(t *testing.T, p agentproto.JobStartParams) (agentproto.JobInfo, error) {
	t.Helper()
	raw, _ := json.Marshal(p)
	ctx := agentproto.WithCallerChat(context.Background(), f.chat.ID)
	out, err := f.s.toolStart(ctx, f.sb, raw)
	if err != nil {
		return agentproto.JobInfo{}, err
	}
	return out.(agentproto.JobInfo), nil
}

func (f *fixture) job(t *testing.T, id string) store.Job {
	t.Helper()
	j, err := f.s.Store.Job(context.Background(), f.sb.EnvironmentID, id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// eventually waits for ok.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("waited for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartNamesAndRecords(t *testing.T) {
	f := newFixture(t)
	j, err := f.start(t, agentproto.JobStartParams{Command: []string{"npm", "run", "dev"}, Dir: "/workspace", Port: 3000})
	if err != nil {
		t.Fatal(err)
	}
	if j.Name != "npm" || j.State != "running" || j.Chat != f.chat.ID || j.Log != "/var/log/studio/jobs/npm.log" {
		t.Fatalf("job %+v", j)
	}
	row := f.job(t, j.ID)
	if row.ChatID != f.chat.ID || row.TeammateID != "t1" || row.Port != 3000 || row.Dir != "/workspace" {
		t.Fatalf("row %+v", row)
	}
	// A second from the same program gets a name of its own; an asked-for name that runs is
	// refused.
	j2, err := f.start(t, agentproto.JobStartParams{Command: []string{"npm run test -- --watch"}})
	if err != nil || j2.Name != "npm-2" {
		t.Fatalf("second: %+v, %v", j2, err)
	}
	if _, err := f.start(t, agentproto.JobStartParams{Name: "npm", Command: []string{"x"}}); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "runs already") {
		t.Fatalf("a taken name: %v", err)
	}
	if _, err := f.start(t, agentproto.JobStartParams{Name: "a b", Command: []string{"x"}}); !integrations.IsToolError(err) {
		t.Fatalf("a bad name: %v", err)
	}
	if _, err := f.start(t, agentproto.JobStartParams{Command: []string{"x"}, Dir: "rel"}); !integrations.IsToolError(err) {
		t.Fatalf("a relative directory: %v", err)
	}
	// A computer whose agent isn't there: nothing recorded.
	f.g.mu.Lock()
	f.g.down = true
	f.g.mu.Unlock()
	if _, err := f.start(t, agentproto.JobStartParams{Name: "web", Command: []string{"x"}}); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "isn't connected") {
		t.Fatalf("no guest: %v", err)
	}
	list, _ := f.s.Store.Jobs(context.Background(), f.sb.EnvironmentID, store.JobFilter{SandboxID: f.sb.ID}, 10)
	if len(list) != 2 {
		t.Fatalf("%d jobs recorded", len(list))
	}
	// The list the agent reads.
	out, err := f.s.toolList(context.Background(), f.sb, nil)
	if err != nil || len(out.(map[string]any)["jobs"].([]agentproto.JobInfo)) != 2 {
		t.Fatalf("list %v, %v", out, err)
	}
}

func TestExitedJobTellsItsChat(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	j, err := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"npm", "run", "dev"}})
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := f.start(t, agentproto.JobStartParams{Name: "watch", Command: []string{"tsc -w"}, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	b.WriteString("Error: listen EADDRINUSE :3000\n")
	f.g.exit(j.ID, 1, b.String())
	f.g.exit(quiet.ID, 2, "")
	eventually(t, "the news", func() bool { return len(f.m.all()) == 1 })
	n := f.m.all()[0]
	if n.chat != f.chat.ID || n.from.ID != j.ID || n.from.Event != "exited" || n.from.Code != 1 {
		t.Fatalf("news %+v", n)
	}
	if !strings.Contains(n.text, "Job `dev` exited with code 1") || !strings.Contains(n.text, "EADDRINUSE") || strings.Contains(n.text, "line 5\n") ||
		!strings.Contains(n.text, "`studio job logs dev`") {
		t.Fatalf("text %s", n.text)
	}
	eventually(t, "the news recorded", func() bool { return f.job(t, j.ID).News == store.JobNewsChat })
	row := f.job(t, j.ID)
	if row.State != store.JobExited || row.ExitCode != 1 || row.EndedAt.IsZero() {
		t.Fatalf("row %+v", row)
	}
	// The quiet one leaves a line only.
	eventually(t, "the quiet one's line", func() bool { return len(f.marks.all()) == 1 })
	if m := f.marks.all()[0]; m.Name != "watch" || m.State != store.JobExited || m.Code != 2 {
		t.Fatalf("marker %+v", m)
	}
	if row := f.job(t, quiet.ID); row.News != store.JobNewsNone {
		t.Fatalf("quiet row %+v", row)
	}
}

// A job asks for the running turn, also once it was started again, unless it was started with
// --after-turn; a quiet one asks for nothing.
func TestSteeringJob(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	build, err := f.start(t, agentproto.JobStartParams{Name: "build", Command: []string{"make"}})
	if err != nil || !build.Steer {
		t.Fatalf("start = %+v, %v", build, err)
	}
	again, err := f.s.Restart(context.Background(), f.job(t, build.ID), store.JobByAgent, "")
	if err != nil || !again.Steer {
		t.Fatalf("restart = %+v, %v; want it to steer still", again, err)
	}
	plain, err := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"make dev"}, AfterTurn: true})
	if err != nil {
		t.Fatal(err)
	}
	f.g.exit(again.ID, 0, "ok\n")
	f.g.exit(plain.ID, 0, "ok\n")
	eventually(t, "the news", func() bool { return len(f.m.all()) == 2 })
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if len(f.m.steered) != 1 || f.m.steered[0] != "build" {
		t.Fatalf("steered %v; want build only", f.m.steered)
	}
	if _, err := f.start(t, agentproto.JobStartParams{Name: "x", Command: []string{"make"}, AfterTurn: true, Quiet: true}); err == nil || !strings.Contains(err.Error(), "--quiet or --after-turn") {
		t.Fatalf("quiet and after the turn = %v; want it refused", err)
	}
}

func TestStopAndRestart(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	j, err := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"npm", "run", "dev"}, Port: 3000})
	if err != nil {
		t.Fatal(err)
	}
	row := f.job(t, j.ID)
	stopped, err := f.s.Stop(context.Background(), row, store.JobByUser)
	if err != nil || stopped.State != store.JobStopped || stopped.StoppedBy != store.JobByUser {
		t.Fatalf("stopped %+v, %v", stopped, err)
	}
	eventually(t, "the line", func() bool { return len(f.marks.all()) == 1 })
	if m := f.marks.all()[0]; m.State != store.JobStopped || m.StoppedBy != store.JobByUser {
		t.Fatalf("marker %+v", m)
	}
	// The agent restarts it: a new job, under the same name, with the same command.
	raw, _ := json.Marshal(agentproto.JobNameParams{Name: "dev"})
	out, err := f.s.toolRestart(context.Background(), f.sb, raw)
	if err != nil {
		t.Fatal(err)
	}
	next := out.(agentproto.JobInfo)
	if next.ID == j.ID || next.Name != "dev" || next.State != "running" || next.Port != 3000 || next.Chat != f.chat.ID {
		t.Fatalf("restarted %+v", next)
	}
	// The agent stops it: no news.
	out, err = f.s.toolStop(context.Background(), f.sb, raw)
	if err != nil || out.(agentproto.JobInfo).State != store.JobStopped || out.(agentproto.JobInfo).StoppedBy != store.JobByAgent {
		t.Fatalf("stop %+v, %v", out, err)
	}
	// Stopping one that ended says how it ended.
	out, err = f.s.toolStop(context.Background(), f.sb, raw)
	if err != nil || out.(agentproto.JobInfo).State != store.JobStopped {
		t.Fatalf("stop again %+v, %v", out, err)
	}
	raw, _ = json.Marshal(agentproto.JobNameParams{Name: "web"})
	if _, err := f.s.toolStop(context.Background(), f.sb, raw); !integrations.IsToolError(err) {
		t.Fatalf("an unknown job: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := f.m.all(); len(n) != 0 {
		t.Fatalf("stops told the chat: %+v", n)
	}
}

// A chat sees the jobs of the computer's other chats, and stops or restarts one only on purpose.
func TestAnotherChatsJob(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	if _, err := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"npm", "run", "dev"}}); err != nil {
		t.Fatal(err)
	}
	other, err := f.s.Store.CreateChat(context.Background(), store.Chat{EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Harness: "claude", Title: "Fix the login", State: store.ChatIdle})
	if err != nil {
		t.Fatal(err)
	}
	owner := func(chat string) string {
		out, err := f.s.toolList(agentproto.WithCallerChat(context.Background(), chat), f.sb, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)["jobs"].([]agentproto.JobInfo)[0].Owner
	}
	if got := owner(f.chat.ID); got != "this chat" {
		t.Errorf("its own chat reads %q", got)
	}
	if got := owner(other.ID); !strings.Contains(got, f.chat.Title) {
		t.Errorf("another chat reads %q", got)
	}
	ctx := agentproto.WithCallerChat(context.Background(), other.ID)
	raw, _ := json.Marshal(agentproto.JobNameParams{Name: "dev"})
	if _, err := f.s.toolStop(ctx, f.sb, raw); !integrations.IsToolError(err) || !strings.Contains(err.Error(), "studio job stop dev --force") {
		t.Fatalf("stop: %v", err)
	}
	if _, err := f.s.toolRestart(ctx, f.sb, raw); !integrations.IsToolError(err) {
		t.Fatalf("restart: %v", err)
	}
	raw, _ = json.Marshal(agentproto.JobNameParams{Name: "dev", Force: true})
	if _, err := f.s.toolRestart(ctx, f.sb, raw); err != nil {
		t.Fatalf("forced restart: %v", err)
	}
	if got := owner(f.chat.ID); got != "this chat" {
		t.Errorf("after the forced restart its own chat reads %q", got)
	}
	if out, err := f.s.toolStop(ctx, f.sb, raw); err != nil || out.(agentproto.JobInfo).State != store.JobStopped {
		t.Fatalf("forced stop: %+v, %v", out, err)
	}
}

func TestExitAtOnce(t *testing.T) {
	f := newFixture(t)
	f.g.exitAtOnce["dev"] = 127
	j, err := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"nope"}})
	if err != nil {
		t.Fatal(err)
	}
	if j.State != store.JobExited || j.Code == nil || *j.Code != 127 {
		t.Fatalf("job %+v", j)
	}
	// Its agent read it in the reply: a line, no news.
	eventually(t, "the line", func() bool { return len(f.marks.all()) == 1 })
	if f.job(t, j.ID).News != store.JobNewsNone {
		t.Fatal("news for a job that exited at once")
	}
}

func TestReconcile(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}})
	b, _ := f.start(t, agentproto.JobStartParams{Name: "b", Command: []string{"b"}})
	// Studio goes; meanwhile a exits.
	f.cancel()
	f.s.Wait()
	f.g.exit(a.ID, 0, "done\n")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.s.Start(ctx)
	f.s.Connected(f.sb.ID)
	eventually(t, "a's end", func() bool { return f.job(t, a.ID).State == store.JobExited })
	eventually(t, "a's news", func() bool { return len(f.m.all()) == 1 })
	if f.job(t, b.ID).State != store.JobRunning {
		t.Fatal("b ended")
	}
	// The guest agent starts again, without its jobs: b is gone.
	f.g.restart()
	f.s.Connected(f.sb.ID)
	eventually(t, "b gone", func() bool { return f.job(t, b.ID).State == store.JobEnded })
	if row := f.job(t, b.ID); row.EndReason != store.JobEndGone {
		t.Fatalf("b %+v", row)
	}
	eventually(t, "b's news", func() bool { return len(f.m.all()) == 2 })
	if n := f.m.all()[1]; n.from.Event != "gone" || !strings.Contains(n.text, "no longer knew it") {
		t.Fatalf("news %+v", n)
	}
	// A job the guest runs that Studio doesn't show stops.
	f.g.mu.Lock()
	f.g.jobs["stray"] = &agentproto.JobState{ID: "stray", Name: "stray", State: agentproto.JobRunning}
	f.g.order = append(f.g.order, "stray")
	f.g.broadcastLocked()
	f.g.mu.Unlock()
	eventually(t, "the stray job stopped", func() bool {
		f.g.mu.Lock()
		defer f.g.mu.Unlock()
		return f.g.jobs["stray"].State == agentproto.JobExited
	})
}

func TestComputerStops(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	j, _ := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"npm run dev"}})
	f.smu.Lock()
	f.stopped[f.sb.ID] = true
	f.smu.Unlock()
	f.s.Bus.Publish(events.Event{Topic: events.TopicSandboxes, EnvironmentID: f.sb.EnvironmentID, ID: f.sb.ID})
	eventually(t, "the job's end", func() bool { return f.job(t, j.ID).State == store.JobEnded })
	if row := f.job(t, j.ID); row.EndReason != store.JobEndComputer || row.News != store.JobNewsLater {
		t.Fatalf("row %+v", row)
	}
	eventually(t, "the line", func() bool { return len(f.marks.all()) == 1 })
	if len(f.m.all()) != 0 {
		t.Fatal("a computer's stop told the chat while it is off")
	}
}

// A computer that runs again tells each chat once which of its jobs ended with it.
func TestComputerBackTellsTheChat(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	dev, _ := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"npm run dev"}, Dir: "/workspace/app"})
	watch, _ := f.start(t, agentproto.JobStartParams{Name: "watch", Command: []string{"watch"}})
	quiet, _ := f.start(t, agentproto.JobStartParams{Name: "quiet", Command: []string{"quiet"}, Quiet: true})
	mine, _ := f.start(t, agentproto.JobStartParams{Name: "mine", Command: []string{"mine"}})
	f.stopComputer(t, dev.ID)
	eventually(t, "all to end", func() bool {
		return !f.job(t, watch.ID).Running() && !f.job(t, quiet.ID).Running() && !f.job(t, mine.ID).Running()
	})
	if _, err := f.start(t, agentproto.JobStartParams{Name: "mine", Command: []string{"mine"}}); err != nil {
		t.Fatal(err)
	}
	f.setStopped(false)
	f.s.Connected(f.sb.ID)
	eventually(t, "the message", func() bool {
		return f.job(t, watch.ID).News == store.JobNewsChat && f.job(t, dev.ID).News == store.JobNewsChat
	})
	all := f.m.all()
	if len(all) != 1 || !strings.Contains(all[0].text, "- `dev`, after") || !strings.Contains(all[0].text, "`npm run dev`, in /workspace/app") ||
		!strings.Contains(all[0].text, "- `watch`") || strings.Contains(all[0].text, "`quiet`") || strings.Contains(all[0].text, "`mine`") {
		t.Fatalf("news %+v", all)
	}
	if f.running(t, "dev").ID != "" {
		t.Fatal("Studio started a job without a restart policy")
	}
	f.s.Connected(f.sb.ID)
	time.Sleep(50 * time.Millisecond)
	if n := len(f.m.all()); n != 1 {
		t.Fatalf("told %d times", n)
	}
}

// A computer that stopped without a stop from Studio ends its jobs saying so.
func TestComputerStopsUnexpectedly(t *testing.T) {
	for cause, want := range map[string]string{"unexpected": store.JobEndUnexpected, "memory": store.JobEndMemory} {
		t.Run(cause, func(t *testing.T) { testComputerStops(t, cause, want) })
	}
}

func testComputerStops(t *testing.T, cause, want string) {
	f := newFixture(t)
	f.s.StopCause = func(_ context.Context, id string, _ time.Duration) string {
		if id == f.sb.ID {
			return cause
		}
		return ""
	}
	f.s.Connected(f.sb.ID)
	j, _ := f.start(t, agentproto.JobStartParams{Name: "listener", Command: []string{"serve"}})
	f.smu.Lock()
	f.stopped[f.sb.ID] = true
	f.smu.Unlock()
	f.s.Bus.Publish(events.Event{Topic: events.TopicSandboxes, EnvironmentID: f.sb.EnvironmentID, ID: f.sb.ID})
	eventually(t, "the job's end", func() bool { return f.job(t, j.ID).State == store.JobEnded })
	if row := f.job(t, j.ID); row.EndReason != want {
		t.Fatalf("row %+v", row)
	}
}

// stopComputer stops the fixture's computer, and waits for j to end with it.
func (f *fixture) stopComputer(t *testing.T, id string) {
	t.Helper()
	f.setStopped(true)
	f.g.drop()
	eventually(t, "the connection's end", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return f.s.watches[f.sb.ID] == nil
	})
	f.s.Bus.Publish(events.Event{Topic: events.TopicSandboxes, EnvironmentID: f.sb.EnvironmentID, ID: f.sb.ID})
	eventually(t, "the job's end", func() bool { return f.job(t, id).State == store.JobEnded })
	f.g.restart()
}

func (f *fixture) setStopped(stopped bool) {
	f.smu.Lock()
	defer f.smu.Unlock()
	f.stopped[f.sb.ID] = stopped
}

// running is the computer's running job called name, or a zero job.
func (f *fixture) running(t *testing.T, name string) store.Job {
	t.Helper()
	list, err := f.s.Store.RunningJobs(context.Background(), f.sb.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range list {
		if j.Name == name {
			return j
		}
	}
	return store.Job{}
}

// A kept job starts again with its computer, as often as that does, and tells its chat nothing.
func TestKeptJobStartsAgain(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	kept, err := f.start(t, agentproto.JobStartParams{Name: "listen", Command: []string{"listen --all"}, Port: 8080, Keep: true})
	if err != nil || kept.Restart != store.RestartOnFailure || kept.Retries != DefaultRetries {
		t.Fatalf("started %+v, %v", kept, err)
	}
	plain, _ := f.start(t, agentproto.JobStartParams{Name: "dev", Command: []string{"npm run dev"}, Quiet: true})
	last := kept.ID
	for range 2 {
		f.stopComputer(t, last)
		if j := f.job(t, last); !j.Waiting() {
			t.Fatalf("stopped %+v", j)
		}
		f.setStopped(false)
		f.s.Connected(f.sb.ID)
		eventually(t, "the job to start again", func() bool { return f.running(t, "listen").ID != "" && !f.job(t, last).Waiting() })
		again := f.running(t, "listen")
		if again.ID == last || again.Restart != store.RestartOnFailure || again.Port != 8080 || again.ChatID != f.chat.ID || again.Command[0] != "listen --all" {
			t.Fatalf("again %+v", again)
		}
		last = again.ID
	}
	// The guest agent alone restarts: the same.
	f.g.restart()
	f.s.Connected(f.sb.ID)
	eventually(t, "the job to start after its guest agent", func() bool {
		id := f.running(t, "listen").ID
		return id != "" && id != last
	})
	if j := f.job(t, plain.ID); j.Running() || f.running(t, "dev").ID != "" {
		t.Fatalf("a job that isn't kept started again: %+v", j)
	}
	if n := f.m.all(); len(n) != 0 {
		t.Fatalf("news %+v", n)
	}
	// It exits by itself without failing: that's its end, with news.
	f.g.exit(f.running(t, "listen").ID, 0, "bye\n")
	eventually(t, "its news", func() bool { return len(f.m.all()) == 1 })
	f.g.restart()
	f.s.Connected(f.sb.ID)
	time.Sleep(50 * time.Millisecond)
	if j := f.running(t, "listen"); j.ID != "" {
		t.Fatalf("an exited job started again: %+v", j)
	}
}

// Stopping a kept job ends that, also while its computer is off.
func TestKeptJobStopped(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	ctx := context.Background()
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}, Keep: true})
	b, _ := f.start(t, agentproto.JobStartParams{Name: "b", Command: []string{"b"}, Keep: true})
	if _, err := f.s.Stop(ctx, f.job(t, a.ID), store.JobByAgent); err != nil {
		t.Fatal(err)
	}
	f.stopComputer(t, b.ID)
	if j, err := f.s.Stop(ctx, f.job(t, b.ID), store.JobByUser); err != nil || j.Waiting() || f.job(t, b.ID).Waiting() {
		t.Fatalf("stopped %+v, %v", j, err)
	}
	f.setStopped(false)
	f.s.Connected(f.sb.ID)
	time.Sleep(50 * time.Millisecond)
	if f.running(t, "a").ID != "" || f.running(t, "b").ID != "" {
		t.Fatal("a stopped job started again")
	}
}

// A kept job that can't start again tells its chat why; one whose agent started it meanwhile
// says nothing, and neither runs twice.
func TestKeptJobCantStart(t *testing.T) {
	old := startRetry
	startRetry = time.Millisecond
	t.Cleanup(func() { startRetry = old })
	fastRetries(t)
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	bad, _ := f.start(t, agentproto.JobStartParams{Name: "bad", Command: []string{"bad"}, Keep: true})
	ends, _ := f.start(t, agentproto.JobStartParams{Name: "ends", Command: []string{"ends"}, Keep: true})
	taken, _ := f.start(t, agentproto.JobStartParams{Name: "taken", Command: []string{"taken"}, Keep: true})
	f.stopComputer(t, bad.ID)
	eventually(t, "all to end", func() bool { return f.job(t, ends.ID).Waiting() && f.job(t, taken.ID).Waiting() })
	mine, err := f.start(t, agentproto.JobStartParams{Name: "taken", Command: []string{"taken"}})
	if err != nil {
		t.Fatal(err)
	}
	f.g.mu.Lock()
	f.g.refuse = map[string]string{"bad": "no such directory"}
	f.g.exitAtOnce["ends"] = 127
	f.g.mu.Unlock()
	f.setStopped(false)
	f.s.Connected(f.sb.ID)
	eventually(t, "the news", func() bool { return len(f.m.all()) == 2 })
	text := f.m.all()[0].text + f.m.all()[1].text
	if !strings.Contains(text, "couldn't start again with it: No such directory.") || !strings.Contains(text, "exited with code 127") ||
		!strings.Contains(text, "Studio had started it again 5 times in a row and now leaves it off.") {
		t.Fatalf("news %s", text)
	}
	eventually(t, "none to wait", func() bool {
		list, _ := f.s.Store.WaitingJobs(context.Background(), f.sb.ID)
		return len(list) == 0
	})
	if f.running(t, "taken").ID != mine.ID {
		t.Fatal("a job runs twice")
	}
}

func TestNewsOnHome(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	f.m.fail = errors.New("the chat is gone")
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}})
	f.g.exit(a.ID, 3, "boom\n")
	ctx := context.Background()
	eventually(t, "a card", func() bool { return f.job(t, a.ID).News == store.JobNewsHome })
	// A job a terminal started has no chat: Home too, on the same card.
	raw, _ := json.Marshal(agentproto.JobStartParams{Name: "b", Command: []string{"b"}})
	out, err := f.s.toolStart(ctx, f.sb, raw)
	if err != nil {
		t.Fatal(err)
	}
	b := out.(agentproto.JobInfo)
	if b.Chat != "" {
		t.Fatalf("a terminal's job has chat %s", b.Chat)
	}
	f.g.exit(b.ID, 0, "")
	eventually(t, "b on the card", func() bool { return f.job(t, b.ID).News == store.JobNewsHome })
	cards, err := f.s.Store.Approvals(ctx, f.sb.EnvironmentID, store.StatusPending, 10)
	if err != nil || len(cards) != 1 || cards[0].Kind != KindEnded {
		t.Fatalf("cards %+v, %v", cards, err)
	}
	n, err := ReadEnded(cards[0])
	if err != nil || n.Name != "b" || n.Reason != "No chat started it." || len(n.Earlier) != 1 || n.Earlier[0].Name != "a" || n.Earlier[0].Tail != "boom" ||
		!strings.Contains(n.Earlier[0].Reason, "the chat is gone") || n.Computer != "dev" {
		t.Fatalf("news %+v", n)
	}
	// Seen.
	if err := f.s.decideEnded(ctx, cards[0], integrations.Decision{Action: integrations.Dismiss}); err != nil {
		t.Fatal(err)
	}
	if cards, _ := f.s.Store.Approvals(ctx, f.sb.EnvironmentID, store.StatusPending, 10); len(cards) != 0 {
		t.Fatalf("cards after seen %+v", cards)
	}
}

func TestNewsAfterRestart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	j := store.Job{ID: "j1", EnvironmentID: f.sb.EnvironmentID, SandboxID: f.sb.ID, Name: "dev", Command: []string{"x"}, ChatID: f.chat.ID,
		StartedAt: time.Now().Add(-time.Minute)}
	if err := f.s.Store.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.s.Store.EndJob(ctx, "j1", store.JobEnd{State: store.JobExited, ExitCode: 1, At: time.Now()}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// The news of a job that ended before Studio stopped goes when it starts.
	ctx2, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	f.s.Start(ctx2)
	eventually(t, "the news", func() bool { return len(f.m.all()) == 1 })
}

func TestChatWork(t *testing.T) {
	f := newFixture(t)
	f.s.Connected(f.sb.ID)
	a, _ := f.start(t, agentproto.JobStartParams{Name: "a", Command: []string{"a"}})
	w, err := f.s.ChatWork(context.Background(), f.chat, tasks{{ID: "b1", Harness: "claude", Name: "npm test"}})
	if err != nil || len(w.Jobs) != 1 || w.Jobs[0].ID != a.ID || len(w.Tasks) != 1 {
		t.Fatalf("work %+v, %v", w, err)
	}
	f.g.mu.Lock()
	f.g.output[a.ID] = "hello\n"
	f.g.mu.Unlock()
	l, err := f.s.Output(context.Background(), f.job(t, a.ID), -1, 0)
	if err != nil || l.Output != "hello\n" || !l.Running {
		t.Fatalf("log %+v, %v", l, err)
	}
}

type tasks []chat.HarnessTask

func (t tasks) BackgroundTasks(string) []chat.HarnessTask { return t }

// Waiting to hear why one computer stopped holds up neither the others nor the events: at
// start-up as each stops.
func TestStopCausesDontQueue(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	f.s.StopCause = func(ctx context.Context, id string, _ time.Duration) string {
		if id == f.sb.ID {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return ""
	}
	f.s.Connected(f.sb.ID)
	slow, _ := f.start(t, agentproto.JobStartParams{Name: "slow", Command: []string{"serve"}})
	ctx := context.Background()
	other, err := f.s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: f.sb.EnvironmentID, Name: "other", CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	quick := store.Job{ID: "quick1", EnvironmentID: other.EnvironmentID, SandboxID: other.ID, Name: "quick", Command: []string{"serve"},
		State: store.JobRunning, Quiet: true, StartedAt: time.Now()}
	if err := f.s.Store.CreateJob(ctx, quick); err != nil {
		t.Fatal(err)
	}
	f.smu.Lock()
	f.stopped[f.sb.ID], f.stopped[other.ID] = true, true
	f.smu.Unlock()
	f.s.Bus.Publish(events.Event{Topic: events.TopicSandboxes, EnvironmentID: f.sb.EnvironmentID, ID: f.sb.ID})
	f.s.Bus.Publish(events.Event{Topic: events.TopicSandboxes, EnvironmentID: other.EnvironmentID, ID: other.ID})
	eventually(t, "the other computer's job's end", func() bool { return f.job(t, quick.ID).State == store.JobEnded })
	if f.job(t, slow.ID).State == store.JobEnded {
		t.Fatal("the slow computer's job ended before it heard why")
	}
	close(release)
	eventually(t, "the slow computer's job's end", func() bool { return f.job(t, slow.ID).State == store.JobEnded })
}
