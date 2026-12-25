package sandboxes

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

func TestDescribeTerminals(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	ago := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	sessions := []agentproto.Session{
		{Name: "main", Created: 1, Command: "bash", Path: "/workspace/webshop", Activity: ago(time.Second)},
		{Name: "2", Created: 2, Command: "node", Foreground: []string{"node", "/usr/local/bin/opencode"}, Path: "/workspace/webshop", Activity: ago(4 * time.Second)},
		{Name: "3", Created: 3, Command: "npm", Foreground: []string{"npm run dev"}, Path: "/workspace/webshop/web", Activity: ago(time.Second)},
		{Name: "4", Created: 4, Command: "bash", Path: "/workspace/webshop/api"},
		{Name: "5", Created: 5, Command: "bash", Path: "/workspace/other/webshop"},
		{Name: "claude-2", Created: 6, Harness: "claude", Command: "claude", Foreground: []string{"claude", "--mcp-config", "x"}, Activity: ago(time.Minute), Path: "/workspace"},
		{Name: "6", Created: 7, Title: "tests", Command: "make", Foreground: []string{"/usr/bin/make", "test", "-j8", "WHAT=./internal/everything/..."}, Path: "/workspace"},
		{Name: "7", Created: 8, Command: "bash", Path: "/home/agent"},
		{Name: "old", Created: 9}, // a guest before the pane fields
		{Name: "8", Created: 10, Command: "vim", Foreground: []string{"vim", "a-very-long-file-name-indeed.tsx"}, Path: "/workspace"},
	}
	want := []struct {
		label, program string
		state          TerminalState
	}{
		{"webshop", "", TerminalIdle},
		{"opencode", "opencode", TerminalWorking},
		{"npm run dev", "npm run dev", TerminalBusy},
		{"api", "", TerminalIdle},
		{"webshop 2", "", TerminalIdle},
		{"claude", "claude", TerminalIdle}, // a harness at its prompt
		{"tests", "make test -j8 WHAT=./in…", TerminalBusy},
		{"~", "", TerminalIdle},
		{"old", "", TerminalIdle},
		{"vim a-very-long-file-na…", "vim a-very-long-file-na…", TerminalBusy},
	}
	got := describeTerminals(sessions, now)
	for i, w := range want {
		if got[i].Label != w.label || got[i].Program != w.program || got[i].State != w.state {
			t.Errorf("%s: got %q, %q, %s; want %q, %q, %s", sessions[i].Name, got[i].Label, got[i].Program, got[i].State, w.label, w.program, w.state)
		}
		// An agent runs where a harness does, started by Studio or, as opencode, by hand.
		if agent := w.program == "opencode" || w.program == "claude"; got[i].Agent != agent {
			t.Errorf("%s: agent %v, want %v", sessions[i].Name, got[i].Agent, agent)
		}
	}
}

// Someone is at a terminal while an agent runs in one, or a program in one that is open now; a
// shell at its prompt, or a server left in a closed terminal, says nothing.
func TestClaudeNamesItsTerminal(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	claude := func(title string) agentproto.Session {
		return agentproto.Session{Name: "main", Created: 1, Harness: "claude", Command: "claude", Foreground: []string{"claude"}, PaneTitle: title}
	}
	named := claude("✳ Fix voucher total")
	named.Title = "checkout"
	shell := claude("✳ Fix voucher total")
	shell.Harness, shell.Command, shell.Foreground, shell.Path = "", "bash", nil, "/workspace/webshop"
	for _, c := range []struct {
		s    agentproto.Session
		want string
	}{
		{claude("✳ Fix voucher total"), "Fix voucher total"},
		{claude("◐ Fix voucher total"), "Fix voucher total"},
		{claude("⠂ Größe | Preis"), "Größe | Preis"},
		{claude("✳ Claude Code"), "claude"},
		{claude("Claude Code"), "claude"},
		{claude("shop"), "claude"},                       // tmux's own: the computer's name
		{claude("agent@shop: /workspace/app"), "claude"}, // a shell's
		{claude("É clair"), "claude"},
		{claude("✳ a\tb"), "claude"},
		{claude(""), "claude"},
		{claude("✳ " + strings.Repeat("a", 80)), strings.Repeat("a", 59) + "…"},
		{named, "checkout"},
		{shell, "webshop"}, // Claude Code ended and left its title
	} {
		if got := describeTerminal(c.s, now).Label; got != c.want {
			t.Errorf("%q: label %q, want %q", c.s.PaneTitle, got, c.want)
		}
	}
}

func TestAttended(t *testing.T) {
	agent := []string{"node", "/usr/local/bin/opencode"}
	for _, c := range []struct {
		name string
		s    agentproto.Session
		want bool
	}{
		{"a shell", agentproto.Session{Name: "a", Command: "bash", Attached: 1}, false},
		{"a server in a closed terminal", agentproto.Session{Name: "a", Command: "npm", Foreground: []string{"npm run dev"}}, false},
		{"a program in an open one", agentproto.Session{Name: "a", Command: "vim", Foreground: []string{"vim"}, Attached: 1}, true},
		{"an agent", agentproto.Session{Name: "a", Command: "node", Foreground: agent}, true},
		{"a harness session", agentproto.Session{Name: "claude", Harness: "claude", Command: "claude"}, true},
	} {
		if got := attended(describeTerminals([]agentproto.Session{c.s}, time.Now())); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if attended(nil) {
		t.Error("no terminals")
	}
}

func TestDescribeTerminalsNumbersInCreationOrder(t *testing.T) {
	// tmux lists sessions by name; the older one keeps the plain label.
	got := describeTerminals([]agentproto.Session{
		{Name: "a", Created: 20, Path: "/workspace"},
		{Name: "b", Created: 10, Path: "/workspace"},
	}, time.Now())
	if got[0].Label != "workspace 2" || got[1].Label != "workspace" {
		t.Fatalf("labels %q, %q", got[0].Label, got[1].Label)
	}
}

func TestDescribeTerminalsNumbersShellsOpenedInOneSecondInTheirOrder(t *testing.T) {
	// tmux lists 10 and 2 before main; all three were opened in the same second.
	got := describeTerminals([]agentproto.Session{
		{Name: "10", Created: 10, Path: "/workspace"},
		{Name: "2", Created: 10, Path: "/workspace"},
		{Name: "main", Created: 10, Path: "/workspace"},
		{Name: "dev", Created: 10, Path: "/workspace"},
	}, time.Now())
	labels := []string{got[0].Label, got[1].Label, got[2].Label, got[3].Label}
	if want := []string{"workspace 3", "workspace 2", "workspace", "workspace 4"}; !slices.Equal(labels, want) {
		t.Fatalf("labels %q, want %q", labels, want)
	}
}

func TestInHostClock(t *testing.T) {
	// The guest's clock is 100 s behind the host's.
	s := agentproto.Session{Created: 700, Activity: 900, Started: 800, Clock: 1000}.InHostClock(1100)
	if s.Created != 800 || s.Activity != 1000 || s.Started != 900 || s.Clock != 0 || s.GuestCreated != 700 || s.GuestStarted != 800 {
		t.Fatalf("got %+v", s)
	}
	if s := (agentproto.Session{Created: 700, Activity: 900}).InHostClock(1100); s.Activity != 900 || s.GuestCreated != 700 {
		t.Fatalf("a guest without a clock: %+v", s)
	}
}

// The shift into Studio's clock is whole seconds read on two clocks, so it comes out a
// second apart now and then. The spans keep their keys, and Home one lane per terminal.
func TestTerminalSpansKeepTheirKeysAsTheClockShiftMoves(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	env, err := s.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Store: s}
	at := time.Unix(1_800_000_000, 0)
	guest := agentproto.Session{Name: "main", Created: 1_799_996_000, Foreground: []string{"npm", "run", "dev"}, Started: 1_799_999_000}
	for i, shift := range []int64{100, 101, 100, 101, 5000} { // the last after the host slept
		now := at.Add(time.Duration(i) * 10 * time.Second)
		guest.Clock = now.Unix() - shift
		list := describeTerminals([]agentproto.Session{guest.InHostClock(now.Unix())}, now)
		m.recordTerminals(ctx, env.ID, "sb", list, now)
	}
	spans, err := s.SessionSpans(ctx, env.ID, at.Add(-48*time.Hour), at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 2 {
		t.Fatalf("spans = %+v, want the terminal and its program once each", spans)
	}
	for _, sp := range spans {
		if sp.ClosedAt != nil {
			t.Errorf("%s %s closed at %v", sp.Kind, sp.Key, sp.ClosedAt)
		}
	}
}

func TestNoteTerminalsPublishesChanges(t *testing.T) {
	bus := &events.Bus{}
	ch, stop := bus.Subscribe()
	defer stop()
	m := &Manager{Bus: bus}
	count := func() int {
		n := 0
		for {
			select {
			case <-ch:
				n++
			default:
				return n
			}
		}
	}
	at := time.Now()
	busy := []Terminal{{Session: agentproto.Session{Name: "main", Activity: 1}, Label: "npm run dev", Program: "npm run dev", State: TerminalBusy}}
	m.noteTerminals("env", "sb", busy, at)
	if n := count(); n != 1 {
		t.Fatalf("first look: %d events", n)
	}
	printed := []Terminal{busy[0]}
	printed[0].Activity = 2
	m.noteTerminals("env", "sb", printed, at)
	if n := count(); n != 0 {
		t.Fatalf("new output alone: %d events", n)
	}
	idle := []Terminal{{Session: agentproto.Session{Name: "main"}, Label: "webshop", State: TerminalIdle}}
	m.noteTerminals("env", "sb", idle, at)
	if n := count(); n != 1 {
		t.Fatalf("the program ended: %d events", n)
	}
	m.forgetTerminals("sb")
	if n := count(); n != 1 {
		t.Fatalf("the guest left: %d events", n)
	}
}

func TestTerminalsAreRecordedAsSpans(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	env, err := s.CreateEnvironment(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{Store: s}
	at := time.Unix(1_800_000_000, 0)
	main := Terminal{Session: agentproto.Session{Name: "main", Created: at.Add(-time.Hour).Unix(), Foreground: []string{"go", "test", "./..."}, Started: at.Add(-time.Minute).Unix()}, Label: "go test ./...", Program: "go test ./...", State: TerminalBusy}
	agent := Terminal{Session: agentproto.Session{Name: "chat-c1", Chat: "c1", Created: at.Unix()}, Label: "claude", Program: "claude", State: TerminalIdle}
	m.recordTerminals(ctx, env.ID, "sb", []Terminal{main, agent}, at)
	main.Foreground, main.Started, main.State, main.Program, main.Label = nil, 0, TerminalIdle, "", "webshop"
	m.recordTerminals(ctx, env.ID, "sb", []Terminal{main}, at.Add(time.Minute))
	m.closeSpansExcept(ctx, map[string]bool{}, at.Add(2*time.Minute))
	spans, err := s.SessionSpans(ctx, env.ID, at.Add(-2*time.Hour), at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.SessionSpan{}
	for _, sp := range spans {
		got[sp.Kind+" "+sp.Label] = sp
	}
	run, ok := got["run go test ./..."]
	if !ok || run.Parent != terminalKey(Terminal{Session: agentproto.Session{Name: "main", Created: at.Add(-time.Hour).Unix()}}) ||
		!run.OpenedAt.Equal(at.Add(-time.Minute)) || run.ClosedAt == nil || !run.ClosedAt.Equal(at.Add(time.Minute)) {
		t.Errorf("run = %+v, want go test from a minute before to a minute after", run)
	}
	if c, ok := got["terminal claude"]; !ok || c.ChatID != "c1" || c.Harness != "claude" || !c.ClosedAt.Equal(at.Add(time.Minute)) {
		t.Errorf("chat terminal = %+v", c)
	}
	if w, ok := got["terminal webshop"]; !ok || !w.OpenedAt.Equal(at.Add(-time.Hour)) || !w.ClosedAt.Equal(at.Add(2*time.Minute)) {
		t.Errorf("main = %+v, want open an hour before until its sandbox stopped", w)
	}
}
