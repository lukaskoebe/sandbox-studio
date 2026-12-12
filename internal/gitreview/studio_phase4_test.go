package gitreview

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/version"
)

// liveGuest is a computer that records each write of home files, and can be off.
type liveGuest struct {
	mu     sync.Mutex
	off    bool
	writes [][]agentproto.HomeFile
}

func (g *liveGuest) Connected(string) (agentproto.Hello, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return agentproto.Hello{Version: version.Version}, !g.off
}

func (g *liveGuest) Run(context.Context, string, agentproto.RunRequest) (agentproto.RunResult, error) {
	return agentproto.RunResult{}, nil
}

func (g *liveGuest) WriteHomeFiles(_ context.Context, _ string, files []agentproto.HomeFile) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.writes = append(g.writes, files)
	return nil
}

// live is the last write of live/approvals: the files by path below ~/studio, and how many
// such writes there were.
func (g *liveGuest) live() (map[string]string, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	var last []agentproto.HomeFile
	for _, w := range g.writes {
		if len(w) > 0 && strings.HasPrefix(w[0].Path, "studio/live/") {
			n++
			last = w
		}
	}
	out := map[string]string{}
	for _, f := range last {
		out[strings.TrimPrefix(f.Path, "studio/")] = f.Content
	}
	return out, n
}

// live/approvals: written when the clone is there, a request of the teammate's listed with how
// long it is held and gone once decided, not written again when nothing changed, and not
// written to a computer that is off, which gets it when it connects again.
func TestLiveApprovals(t *testing.T) {
	h := newHarness(t)
	h.svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	g, tm := studioGuest(t, h, true)
	lg := &liveGuest{}
	h.svc.Studio = lg
	h.svc.Waiters = &approvals.Waiters{}
	// Another teammate's request, which isn't Iris's to see.
	other, err := h.st.CreateTeammate(h.ctx, store.Teammate{EnvironmentID: h.env.ID, Name: "Ada", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	adas, err := h.st.CreateSandbox(h.ctx, store.Sandbox{EnvironmentID: h.env.ID, Name: "ada-1", TeammateID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(sb store.Sandbox, host string) store.Approval {
		payload, _ := json.Marshal(map[string]any{"host": host, "port": 443})
		a, _, err := h.st.RequestApproval(h.ctx, store.Approval{EnvironmentID: h.env.ID, SandboxID: sb.ID, Kind: "network", Subject: host + ":443", Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := ask(g.sb, "api.example.com")
	ask(adas, "secret-project.example.com")
	until := time.Now().Add(time.Minute)
	release := h.svc.Waiters.Hold(a.ID, until)

	if err := h.svc.CloneStudioRepo(h.ctx, g.sb); err != nil {
		t.Fatal(err)
	}
	files, n := lg.live()
	if n != 1 || len(files) != len(studiorepo.LiveKinds) {
		t.Fatalf("%d writes, files %v", n, files)
	}
	net := files["live/approvals/network/open.md"]
	if !strings.Contains(net, "## network `api.example.com:443`") || !strings.Contains(net, "- Computer: `iris-1`") ||
		!strings.Contains(net, "- Held until: "+until.Local().Format("2006-01-02 15:04:05")) || strings.Contains(net, "secret-project") {
		t.Fatalf("network/open.md:\n%s", net)
	}
	if !strings.Contains(files["live/approvals/mcp/open.md"], "Nothing waits.") {
		t.Fatalf("mcp/open.md:\n%s", files["live/approvals/mcp/open.md"])
	}

	// Nothing changed: nothing is written.
	if err := h.svc.writeLive(h.ctx, h.env.ID, []string{g.sb.ID}); err != nil {
		t.Fatal(err)
	}
	if _, n := lg.live(); n != 1 {
		t.Fatalf("written again without a change: %d", n)
	}
	// No longer held, then decided.
	release()
	if err := h.svc.writeLive(h.ctx, h.env.ID, []string{g.sb.ID}); err != nil {
		t.Fatal(err)
	}
	if files, n := lg.live(); n != 2 || !strings.Contains(files["live/approvals/network/open.md"], "- Held: nothing waits for the answer now") {
		t.Fatalf("%d writes:\n%s", n, files["live/approvals/network/open.md"])
	}
	if err := h.st.DecideApproval(h.ctx, h.env.ID, a.ID, store.StatusApproved, ""); err != nil {
		t.Fatal(err)
	}
	// Off: skipped. Back on: the clone is there already, and it gets the files again.
	lg.mu.Lock()
	lg.off = true
	lg.mu.Unlock()
	if err := h.svc.writeLive(h.ctx, h.env.ID, []string{g.sb.ID}); err != nil {
		t.Fatal(err)
	}
	if _, n := lg.live(); n != 2 {
		t.Fatalf("written to a computer that is off: %d", n)
	}
	lg.mu.Lock()
	lg.off = false
	lg.mu.Unlock()

	// Events: a new request shows a moment later, through RunStudioLive.
	bus := &events.Bus{}
	h.svc.Bus = bus
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); h.svc.RunStudioLive(ctx) }()
	time.Sleep(100 * time.Millisecond) // subscribed
	b := ask(g.sb, "cdn.example.com")
	bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: h.env.ID, ID: b.ID})
	deadline := time.Now().Add(10 * time.Second)
	for {
		files, _ := lg.live()
		net := files["live/approvals/network/open.md"]
		if strings.Contains(net, "cdn.example.com") && !strings.Contains(net, "api.example.com") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not written after the event:\n%s", net)
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done

	// A teammate whose repository is off gets nothing more.
	if _, err := h.st.SetTeammateStudioRepo(h.ctx, h.env.ID, tm.ID, false); err != nil {
		t.Fatal(err)
	}
	ask(g.sb, "late.example.com")
	_, before := lg.live()
	if err := h.svc.writeLive(h.ctx, h.env.ID, []string{g.sb.ID}); err != nil {
		t.Fatal(err)
	}
	if _, n := lg.live(); n != before {
		t.Fatal("written for a teammate whose repository is off")
	}
}

// The activity log: rows of an earlier day are committed once, by Studio, appended to the
// month's file; today's wait for tomorrow; a teammate whose repository went off loses its rows.
func TestActivityCommits(t *testing.T) {
	h := newHarness(t)
	h.svc.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	g, tm := studioGuest(t, h, true)
	if _, err := h.svc.EnsureStudioRepo(tm); err != nil {
		t.Fatal(err)
	}
	decide := func(host string) store.Approval {
		a, _, err := h.st.RequestApproval(h.ctx, store.Approval{EnvironmentID: h.env.ID, SandboxID: g.sb.ID, Kind: "network", Subject: host + ":443", Payload: []byte(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.st.DecideApproval(h.ctx, h.env.ID, a.ID, store.StatusDenied, ""); err != nil {
			t.Fatal(err)
		}
		return a
	}
	commits := func() (int, string) {
		n, csv := 0, ""
		if err := h.svc.ReadStudioRepo(tm, func(repo *git.Repository) error {
			c, err := studiorepo.Resolve(repo, "")
			if err != nil {
				return err
			}
			if b, _, err := studiorepo.ReadFile(c, studiorepo.ActivityPath(time.Now(), 1), studiorepo.MaxFileSize); err == nil {
				csv = string(b)
			}
			for c != nil {
				if c.Author.Email == studiorepo.Studio.Email && strings.HasPrefix(c.Message, "Activity of ") {
					n++
				}
				if c.NumParents() == 0 {
					break
				}
				if c, err = c.Parent(0); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return n, csv
	}

	a := decide("one.example.com")
	h.svc.FlushActivity(h.ctx, startOfDay(time.Now()))
	if n, _ := commits(); n != 0 {
		t.Fatal("today's rows were committed today")
	}
	// The next day.
	h.svc.FlushActivity(h.ctx, startOfDay(time.Now()).Add(24*time.Hour))
	n, file := commits()
	if n != 1 || !strings.HasPrefix(file, "time,kind,subject") || !strings.Contains(file, ",network,one.example.com:443,iris-1,denied,,,studio,,"+a.ID+",") {
		t.Fatalf("%d commits, file:\n%s", n, file)
	}
	h.svc.FlushActivity(h.ctx, time.Time{})
	if n, _ := commits(); n != 1 {
		t.Fatal("committed again without rows")
	}
	b := decide("two.example.com")
	h.svc.FlushActivity(h.ctx, time.Time{}) // as Studio stops
	n, file = commits()
	if n != 2 || strings.Count(file, "\n") != 3 || !strings.Contains(file, b.ID) {
		t.Fatalf("%d commits, file:\n%s", n, file)
	}

	// Off: the rows waiting go, uncommitted.
	decide("three.example.com")
	if _, err := h.st.SetTeammateStudioRepo(h.ctx, h.env.ID, tm.ID, false); err != nil {
		t.Fatal(err)
	}
	h.svc.FlushActivity(h.ctx, time.Time{})
	if rows, _ := h.st.PendingActivity(h.ctx, h.env.ID, tm.ID, 10); len(rows) != 0 {
		t.Fatalf("rows of a teammate without a repository: %+v", rows)
	}
}

// A teammate's push can't write the activity log or live/, with real git: Studio says why.
func TestPushRefusesActivityAndLive(t *testing.T) {
	h := newHarness(t)
	c := newStudioClone(t, h, "")
	c.commit("Forge a decision", map[string]string{"activity/2026-12.csv": "time,kind\n2026-12-12T09:00:00Z,network\n"})
	out, err := c.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("a push of activity/ went through:\n%s", out)
	}
	wants(t, out, "activity/2026-12.csv: error[generated]")
	c.must(c.git("reset", "-q", "--hard", "origin/main"))

	c.write(map[string]string{"live/approvals/network/open.md": "# Nothing waits\n"})
	c.must(c.git("add", "-f", "live/approvals/network/open.md"))
	c.must(c.git("commit", "-q", "-m", "Keep the open requests"))
	out, err = c.git("push", "origin", "HEAD:main")
	if err == nil {
		t.Fatalf("a push of live/ went through:\n%s", out)
	}
	wants(t, out, "live/approvals/network/open.md: error[layout]: live/ is written by Studio")
}
