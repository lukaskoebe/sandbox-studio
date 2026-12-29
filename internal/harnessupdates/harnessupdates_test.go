package harnessupdates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/npmrelease"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// What Studio runs with (cmd/studio).
var (
	_ Computers = (*sandboxes.Manager)(nil)
	_ Chats     = (*chat.Service)(nil)
	_ Releases  = (*npmrelease.Finder)(nil)
)

// world is a fake of the computers, their chats and the releases, over a real store.
type world struct {
	t     *testing.T
	s     *Service
	env   store.Environment
	now   time.Time
	boxes map[string]*box
	order []string
	// releases are Codex's, with how long ago each came out.
	releases map[string]time.Duration
	looks    int
	lookErr  error
	broken   map[string]string // versions that don't run
	mute     map[string]bool   // versions whose chat agent doesn't start
	install  error
	log      []string
}

type box struct {
	sb       store.Sandbox
	version  string
	kept     string
	busy     string
	running  bool
	old      bool // its guest agent is from before Keep
	updating bool
	stuck    bool // putting the kept version back fails
}

func newWorld(t *testing.T) *world {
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
	w := &world{t: t, env: env, now: time.Now(), boxes: map[string]*box{},
		releases: map[string]time.Duration{"0.170.0": 48 * time.Hour}, broken: map[string]string{}, mute: map[string]bool{}}
	w.restart(st)
	return w
}

// restart is a new process on the same database.
func (w *world) restart(st *store.Store) {
	w.s = &Service{Store: st, Releases: w, Computers: w, Chats: w, Bus: &events.Bus{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return w.now }, Pace: Pace{Every: time.Minute, Delay: 30 * time.Minute}, Rand: func(d time.Duration) time.Duration { return d / 2 },
		Launch: func(_ context.Context, _ store.Sandbox, name string) (chat.Launch, error) {
			h, _ := harness.Lookup(name)
			return chat.Launch{Harness: h}, nil
		}}
}

func (w *world) add(name string) *box {
	w.t.Helper()
	ctx := context.Background()
	tm, err := w.s.Store.CreateTeammate(ctx, store.Teammate{EnvironmentID: w.env.ID, Name: name, Harness: "codex"})
	if err != nil {
		w.t.Fatal(err)
	}
	sb, err := w.s.Store.CreateSandbox(ctx, store.Sandbox{EnvironmentID: w.env.ID, Name: name, CPUs: 1, TeammateID: tm.ID})
	if err != nil {
		w.t.Fatal(err)
	}
	b := &box{sb: sb, version: "0.162.1", running: true}
	w.boxes[sb.ID] = b
	w.order = append(w.order, sb.ID)
	return b
}

func (w *world) mode(mode string) {
	w.t.Helper()
	if _, err := w.s.SetMode(context.Background(), mode); err != nil {
		w.t.Fatal(err)
	}
}

// pass lets d go by and has the service look.
func (w *world) pass(d time.Duration) {
	w.t.Helper()
	w.now = w.now.Add(d)
	if err := w.s.Pass(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) state() State {
	w.t.Helper()
	st, err := w.s.State(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return st
}

func (w *world) want(name string, log ...string) {
	w.t.Helper()
	if !slices.Equal(w.log, log) {
		w.t.Fatalf("%s: did %q, want %q", name, w.log, log)
	}
	w.log = nil
}

func (w *world) Aged(_ context.Context, h string, by time.Time) (npmrelease.Release, error) {
	w.looks++
	if w.lookErr != nil {
		return npmrelease.Release{}, w.lookErr
	}
	best := npmrelease.Release{}
	for v, ago := range w.releases {
		if at := w.now.Add(-ago); h == "codex" && !at.After(by) && npmrelease.Compare(v, best.Version) > 0 {
			best = npmrelease.Release{Version: v, Published: at}
		}
	}
	if best.Version == "" {
		return best, npmrelease.ErrNoneAged
	}
	return best, nil
}

func (w *world) HarnessComputers(context.Context) ([]store.Sandbox, error) {
	var out []store.Sandbox
	for _, id := range w.order {
		if b := w.boxes[id]; b.running {
			out = append(out, b.sb)
		}
	}
	return out, nil
}

func (w *world) Running(id string) bool { return w.boxes[id].running }

func (b *box) tools() sandboxes.Tools {
	return sandboxes.Tools{Keeps: !b.old, Harnesses: []agentproto.HarnessVersion{{Harness: "codex", Version: b.version}}}
}

func (w *world) Tools(_ context.Context, _, id string) (sandboxes.Tools, error) {
	if !w.boxes[id].running {
		return sandboxes.Tools{}, errors.New("it doesn't run")
	}
	return w.boxes[id].tools(), nil
}

func (w *world) HarnessBusy(_ context.Context, sb store.Sandbox, _ string) (string, error) {
	return w.boxes[sb.ID].busy, nil
}

func (w *world) BeginHarnessUpdate(id, _ string) (func(), bool) {
	for _, b := range w.boxes {
		if b.updating {
			w.t.Error("two computers are updated at once")
		}
	}
	w.boxes[id].updating = true
	return func() { w.boxes[id].updating = false }, true
}

func (w *world) InstallHarness(_ context.Context, sb store.Sandbox, _, version string) (sandboxes.Tools, error) {
	b := w.boxes[sb.ID]
	if !b.updating {
		w.t.Error("installed outside BeginHarnessUpdate")
	}
	w.log = append(w.log, sb.Name+" "+version)
	if w.install != nil {
		return sandboxes.Tools{}, w.install
	}
	b.kept, b.version = b.version, version
	t := b.tools()
	t.Broken = w.broken[version]
	return t, nil
}

func (w *world) SettleHarness(_ context.Context, id, _ string, restore bool) (sandboxes.Tools, error) {
	b := w.boxes[id]
	if restore {
		if b.kept == "" {
			return sandboxes.Tools{}, errors.New("no version is kept")
		}
		if b.stuck {
			return sandboxes.Tools{}, errors.New("the disk is full")
		}
		w.log = append(w.log, b.sb.Name+" back to "+b.kept)
		b.version = b.kept
	}
	b.kept = ""
	return b.tools(), nil
}

func (w *world) Working(_ context.Context, sb store.Sandbox, _ time.Duration) (string, error) {
	return "", nil
}

func (w *world) CheckAgent(_ context.Context, sb store.Sandbox, _ chat.Launch) error {
	b := w.boxes[sb.ID]
	if !b.updating {
		w.t.Error("tried a chat outside BeginHarnessUpdate")
	}
	if w.mute[b.version] {
		return fmt.Errorf("the agent of %s stopped", b.version)
	}
	return nil
}

func (w *world) HarnessUpdated(string, string) bool { return false }

func TestInstallWhenIdle(t *testing.T) {
	w := newWorld(t)
	a, b, c := w.add("ada"), w.add("bob"), w.add("cleo")
	w.mode(ModeInstall)
	b.busy, c.running = "an agent works in a terminal", false
	w.pass(0)
	w.want("before the wait is over")
	w.pass(14 * time.Minute)
	w.want("still before")
	w.pass(time.Minute)
	w.want("the idle one", "ada 0.170.0")
	if a.version != "0.170.0" || a.kept != "" {
		t.Fatalf("ada has %s, keeps %q", a.version, a.kept)
	}
	w.pass(20 * time.Minute)
	w.want("a busy one waits, a stopped one stays stopped")
	st := w.state()
	if got := []string{st.Computers[0].State, st.Computers[1].State, st.Computers[2].State}; !slices.Equal(got, []string{StateCurrent, StateAvailable, StateOff}) {
		t.Fatalf("states: %v", got)
	}
	if !strings.Contains(st.Computers[1].Note, "terminal") {
		t.Fatalf("bob's note: %q", st.Computers[1].Note)
	}
	b.busy, c.running = "", true
	w.pass(time.Minute)
	if len(w.log) != 1 {
		t.Fatalf("not one at a time: %q", w.log)
	}
	w.pass(time.Minute)
	if len(w.log) != 1 {
		t.Fatalf("no wait between two: %q", w.log)
	}
	w.pass(15 * time.Minute)
	if len(w.log) != 2 || b.version != "0.170.0" || c.version != "0.170.0" {
		t.Fatalf("both in the end: %q", w.log)
	}
}

func TestTellAndOffInstallNothing(t *testing.T) {
	w := newWorld(t)
	w.add("ada")
	w.pass(0)
	w.pass(24 * time.Hour)
	w.want("by default")
	if st := w.state(); st.Mode != ModeTell || st.Computers[0].State != StateAvailable || len(st.Releases) != 1 || st.Releases[0].Version != "0.170.0" {
		t.Fatalf("tell: %+v", st)
	}
	looks := w.looks
	w.mode(ModeOff)
	w.pass(48 * time.Hour)
	w.want("off")
	if st := w.state(); w.looks != looks || len(st.Computers) != 0 || len(st.Releases) != 0 {
		t.Fatalf("off looked %d times: %+v", w.looks-looks, st)
	}
	if _, err := w.s.SetMode(context.Background(), "always"); !errors.Is(err, ErrMode) {
		t.Fatalf("another mode: %v", err)
	}
}

func TestLooksOnceADay(t *testing.T) {
	w := newWorld(t)
	w.lookErr = errors.New("no network")
	w.pass(0)
	if w.looks != 0 {
		t.Fatal("looked for agents nobody runs")
	}
	w.add("ada")
	w.pass(0)
	w.pass(30 * time.Minute)
	if st := w.state(); w.looks != 1 || !strings.Contains(st.Error, "no network") {
		t.Fatalf("%d looks: %+v", w.looks, st)
	}
	w.lookErr = nil
	w.pass(30 * time.Minute)
	w.pass(23 * time.Hour)
	if st := w.state(); w.looks != 2 || st.Error != "" {
		t.Fatalf("%d looks: %+v", w.looks, st)
	}
	w.pass(time.Hour)
	if w.looks != 3 {
		t.Fatalf("%d looks after a day", w.looks)
	}
}

// A teammate that runs on several agents has each of them looked after, once per agent.
func TestEveryAgentOfATeammate(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	ctx := context.Background()
	tm, err := w.s.Store.Teammate(ctx, w.env.ID, b.sb.TeammateID)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.s.agents(ctx, b.sb); !slices.Equal(got, []string{"codex"}) {
		t.Fatalf("one agent: %v", got)
	}
	p, err := w.s.Store.CreateProvider(ctx, store.Provider{ID: store.NewID(), EnvironmentID: w.env.ID, Name: "p", Kind: "anthropic_api"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tm.Harnesses = []store.TeammateHarness{{ID: "a", Harness: "opencode", ProviderID: p.ID, Models: []string{}},
		{ID: "b", Harness: "claude", ProviderID: p.ID, Models: []string{}}, {ID: "c", Harness: "opencode", ProviderID: p.ID, Model: "m", Models: []string{}}}
	if _, err := w.s.Store.UpdateTeammate(ctx, tm); err != nil {
		t.Fatal(err)
	}
	if got := w.s.agents(ctx, b.sb); !slices.Equal(got, []string{"claude", "codex", "opencode"}) {
		t.Fatalf("several agents: %v", got)
	}
	w.pass(0)
	if st := w.state(); w.looks != 3 || len(st.Computers) != 3 {
		t.Fatalf("%d looks: %+v", w.looks, st.Computers)
	}
}

func TestYoungReleaseWaits(t *testing.T) {
	w := newWorld(t)
	w.releases = map[string]time.Duration{"0.162.1": 90 * time.Hour, "0.170.0": 23 * time.Hour}
	w.add("ada")
	w.mode(ModeInstall)
	w.pass(0)
	w.pass(time.Hour)
	w.want("a young release")
	w.releases["0.170.0"] = 47 * time.Hour
	w.pass(23 * time.Hour)
	w.pass(time.Hour)
	w.want("a day later", "ada 0.170.0")
}

func TestKeptVersionStays(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	w.mode(ModeInstall)
	ctx := context.Background()
	if _, err := w.s.SetKeep(ctx, b.sb, "codex", true); err != nil {
		t.Fatal(err)
	}
	w.pass(0)
	w.pass(time.Hour)
	w.want("kept")
	if st := w.state(); st.Computers[0].State != StateKept || !w.s.Of(ctx, b.sb.ID, "codex", "0.162.1").Keep {
		t.Fatalf("kept: %+v", st.Computers)
	}
	// A rebase brought another version, newer even: the kept one comes back.
	b.sb.Generation, b.version = 2, "0.165.0"
	w.pass(time.Minute)
	w.want("kept through a rebase", "ada 0.162.1")
	if _, err := w.s.SetKeep(ctx, b.sb, "codex", false); err != nil {
		t.Fatal(err)
	}
	w.pass(0)
	w.pass(time.Hour)
	w.want("no longer kept", "ada 0.170.0")
	if _, err := w.s.SetKeep(ctx, b.sb, "claude", true); !errors.Is(err, sandboxes.ErrInvalidHarnessUpdate) {
		t.Fatalf("keeping what it hasn't: %v", err)
	}
}

func TestVersionThatDoesNotWork(t *testing.T) {
	for name, set := range map[string]func(*world){
		"it doesn't run": func(w *world) { w.broken["0.170.0"] = "no such module" },
		"no chat opens":  func(w *world) { w.mute["0.170.0"] = true },
	} {
		w := newWorld(t)
		a := w.add("ada")
		w.add("bob")
		set(w)
		w.mode(ModeInstall)
		w.pass(0)
		w.boxes[w.order[1]].busy = "a chat is running"
		w.pass(time.Hour)
		w.want(name, "ada 0.170.0", "ada back to 0.162.1")
		w.boxes[w.order[1]].busy = ""
		w.pass(time.Hour)
		w.pass(24 * time.Hour)
		w.want(name + ", skipped everywhere")
		st := w.state()
		if len(st.Failures) != 1 || !st.Releases[0].Skipped || st.Computers[0].State != StateCurrent {
			t.Fatalf("%s: %+v", name, st)
		}
		if f := st.Failures[0]; f.Version != "0.170.0" || f.Previous != "0.162.1" || f.Name != "ada" || f.Why == "" || f.Stuck != "" || a.version != "0.162.1" {
			t.Fatalf("%s: %+v, has %s", name, f, a.version)
		}
		// The next release is tried again, and ends the news of the last.
		w.releases["0.171.0"] = 30 * time.Hour
		w.pass(24 * time.Hour)
		w.pass(time.Hour)
		if len(w.log) != 1 || !strings.HasSuffix(w.log[0], " 0.171.0") || len(w.state().Failures) != 0 {
			t.Fatalf("%s: then %q, %+v", name, w.log, w.state().Failures)
		}
	}
}

// What says nothing about the new version doesn't condemn it.
func TestFailuresThatAreNotTheVersions(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	w.mode(ModeInstall)
	w.mute["0.162.1"] = true // as with an expired login
	w.pass(0)
	w.pass(time.Hour)
	w.want("no chat starts with the old one")
	w.mute = map[string]bool{}
	w.install = errors.New("npm error code ECONNRESET")
	w.pass(6 * time.Hour)
	w.want("a download fails", "ada 0.170.0")
	w.pass(time.Hour)
	w.want("not again at once")
	if st := w.state(); len(st.Failures) != 0 || st.Releases[0].Skipped || !strings.Contains(st.Computers[0].Note, "ECONNRESET") || b.version != "0.162.1" {
		t.Fatalf("after a failed download: %+v", st)
	}
	w.install = nil
	w.pass(24 * time.Hour)
	w.pass(time.Hour)
	w.want("a day later", "ada 0.170.0")
}

func TestVersionSurvivesARebase(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	w.mode(ModeOff)
	w.pass(0)
	// The user's own update, with Studio looking for nothing.
	b.version = "0.170.0"
	w.s.Chosen(context.Background(), b.sb, "codex", "0.170.0")
	w.pass(time.Minute)
	b.sb.Generation, b.version = 2, "0.162.1"
	b.busy = "the computer is being changed"
	w.pass(time.Minute)
	w.want("busy after the rebase")
	b.busy = ""
	w.pass(time.Minute)
	w.want("installed again", "ada 0.170.0")
	w.pass(time.Minute)
	w.want("once")
	// A base image with a newer one wins.
	b.sb.Generation, b.version = 3, "0.175.0"
	w.pass(time.Minute)
	w.pass(time.Hour)
	w.want("the base image has a newer one")
	if c := mustRead(t, w.s).choice(b.sb.ID, "codex"); c.Version != "0.175.0" || c.Generation != 3 {
		t.Fatalf("chosen: %+v", c)
	}
	// A computer nobody chose a version for has its base image's.
	n := w.add("bob")
	w.pass(0)
	n.sb.Generation, n.version = 2, "0.160.0"
	w.pass(time.Hour)
	w.want("nothing was chosen")
}

func TestForkHasItsSourcesVersion(t *testing.T) {
	w := newWorld(t)
	a, f := w.add("ada"), w.add("fork")
	f.running = false
	a.version = "0.170.0"
	w.s.Chosen(context.Background(), a.sb, "codex", "0.170.0")
	w.pass(0)
	f.running, f.sb.ForkedFromID = true, a.sb.ID
	w.pass(time.Minute)
	w.want("the fork", "fork 0.170.0")
}

func TestOldGuestIsLeftAlone(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	b.old = true
	w.mode(ModeInstall)
	w.pass(0)
	w.pass(time.Hour)
	w.want("an old guest agent")
	if st := w.state(); st.Computers[0].State != StateRestart {
		t.Fatalf("%+v", st.Computers)
	}
	b.old = false
	w.s.Connected(b.sb.ID)
	w.pass(time.Minute)
	w.pass(time.Hour)
	w.want("after its restart", "ada 0.170.0")
}

// An update cut off by Studio's stop is tried or forgotten by the next Studio.
func TestGoesOnAfterAStop(t *testing.T) {
	for _, tc := range []struct {
		name    string
		has     string
		mute    bool
		want    []string
		version string
	}{
		{"installed", "0.170.0", false, nil, "0.170.0"},
		{"installed and broken", "0.170.0", true, []string{"ada back to 0.162.1"}, "0.162.1"},
		{"not installed", "0.162.1", false, nil, "0.162.1"},
		{"neither in place", "", false, []string{"ada back to 0.162.1"}, "0.162.1"},
	} {
		w := newWorld(t)
		b := w.add("ada")
		w.pass(0)
		if err := w.s.edit(context.Background(), func(d *saved) {
			c := d.choose(b.sb.ID, "codex")
			c.Trying, c.From, c.Disk = "0.170.0", "0.162.1", b.sb.Generation
		}); err != nil {
			t.Fatal(err)
		}
		b.kept, b.version = "0.162.1", tc.has
		w.mute["0.170.0"] = tc.mute
		w.restart(w.s.Store)
		w.pass(time.Minute)
		w.want(tc.name, tc.want...)
		if c := mustRead(t, w.s).choice(b.sb.ID, "codex"); b.version != tc.version || b.kept != "" || c.Trying != "" {
			t.Fatalf("%s: has %s, keeps %q, %+v", tc.name, b.version, b.kept, c)
		}
	}
}

// The version somebody installed since the last look stays.
func TestUpdateLooksAgainFirst(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	b.version = "0.171.0"
	if done, err := w.s.update(context.Background(), b.sb, "codex", "0.162.1", "0.170.0", false); done || err != nil || b.version != "0.171.0" {
		t.Fatalf("%v, %v, has %s", done, err, b.version)
	}
}

// A kept version that couldn't be put back isn't forgotten.
func TestKeptVersionOutlivesAFailedRestore(t *testing.T) {
	w := newWorld(t)
	b := w.add("ada")
	w.pass(0)
	if err := w.s.edit(context.Background(), func(d *saved) {
		c := d.choose(b.sb.ID, "codex")
		c.Trying, c.From, c.Disk = "0.170.0", "0.162.1", b.sb.Generation
	}); err != nil {
		t.Fatal(err)
	}
	b.kept, b.version, b.stuck = "0.162.1", "", true
	w.restart(w.s.Store)
	w.pass(time.Minute)
	if b.kept != "0.162.1" {
		t.Fatal("the last copy is gone")
	}
	b.stuck = false
	w.pass(time.Minute)
	if b.version != "0.162.1" || b.kept != "" {
		t.Fatalf("has %q, keeps %q", b.version, b.kept)
	}
}

func mustRead(t *testing.T, s *Service) saved {
	t.Helper()
	d, err := s.read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return d
}
