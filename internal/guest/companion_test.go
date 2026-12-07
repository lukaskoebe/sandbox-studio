//go:build linux

package guest

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// TestCompanionHelper is a companion that listens on COMPANION_LISTEN after COMPANION_DELAY.
func TestCompanionHelper(t *testing.T) {
	addr := os.Getenv("COMPANION_LISTEN")
	if addr == "" {
		t.Skip("a helper process")
	}
	if d, err := time.ParseDuration(os.Getenv("COMPANION_DELAY")); err == nil {
		time.Sleep(d)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		os.Exit(2)
	}
	os.Stdout.WriteString("listening\n")
	for {
		c, err := l.Accept()
		if err != nil {
			os.Exit(3)
		}
		c.Close()
	}
}

// testCompanions supervises companions that run as the test does, with short pauses.
func testCompanions(t *testing.T) *companions {
	t.Helper()
	oldMin, oldMax, oldGrace, oldProbe := companionBackoffMin, companionBackoffMax, companionGrace, companionProbe
	companionBackoffMin, companionBackoffMax, companionGrace, companionProbe = 50*time.Millisecond, 200*time.Millisecond, 300*time.Millisecond, 20*time.Millisecond
	s := newCompanions(func(server string, spec agentproto.StartCompanion) (*exec.Cmd, error) {
		cmd := exec.Command(spec.Command[0], spec.Command[1:]...)
		cmd.Env = append(os.Environ(), mcpEnv(spec.Env)...)
		return cmd, nil
	})
	t.Cleanup(func() {
		s.set("srv", nil)
		companionBackoffMin, companionBackoffMax, companionGrace, companionProbe = oldMin, oldMax, oldGrace, oldProbe
	})
	return s
}

func sh(name, script string) agentproto.StartCompanion {
	return agentproto.StartCompanion{Name: name, Command: []string{"/bin/sh", "-c", script}}
}

// waitState waits for the companion's state to pass ok.
func waitState(t *testing.T, s *companions, name string, ok func(agentproto.MCPCompanionState) bool) agentproto.MCPCompanionState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last agentproto.MCPCompanionState
	for time.Now().Before(deadline) {
		for _, st := range s.states().Companions {
			if st.Name == name {
				last = st
				if ok(st) {
					return st
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("companion %s stays %+v", name, last)
	return last
}

// term attaches to a companion's terminal as the host does.
type term struct {
	t    *testing.T
	conn net.Conn
	seen strings.Builder
	exit chan string
	data chan string
}

func attachTerm(t *testing.T, s *companions, name string) *term {
	t.Helper()
	host, guest := net.Pipe()
	go func() {
		_ = serveCompanionTerm(s, guest, bufio.NewReader(guest), agentproto.Header{Kind: agentproto.KindMCPCompanionTerm, Cols: 80, Rows: 24})
	}()
	if err := agentproto.WriteJSONLine(host, agentproto.MCPCompanionRef{Server: "srv", Name: name}); err != nil {
		t.Fatal(err)
	}
	tm := &term{t: t, conn: host, exit: make(chan string, 1), data: make(chan string, 1024)}
	go func() {
		for {
			typ, p, err := agentproto.ReadFrame(host)
			if err != nil {
				close(tm.data)
				return
			}
			switch typ {
			case agentproto.FrameData:
				tm.data <- string(p)
			case agentproto.FrameExit:
				tm.exit <- string(p)
			}
		}
	}()
	t.Cleanup(func() { host.Close() })
	return tm
}

// waitFor reads the terminal until its output holds want.
func (tm *term) waitFor(want string) {
	tm.t.Helper()
	timeout := time.After(10 * time.Second)
	for !strings.Contains(tm.seen.String(), want) {
		select {
		case p, ok := <-tm.data:
			if !ok {
				tm.t.Fatalf("the terminal ended before %q; it showed %q", want, tm.seen.String())
			}
			tm.seen.WriteString(p)
		case <-timeout:
			tm.t.Fatalf("no %q on the terminal; it showed %q", want, tm.seen.String())
		}
	}
}

func (tm *term) send(p string) {
	tm.t.Helper()
	if err := agentproto.WriteFrame(tm.conn, agentproto.FrameData, []byte(p)); err != nil {
		tm.t.Fatal(err)
	}
}

// A companion runs on a terminal of its own: it shows the program's screen and takes keys,
// says so when it exits, and starts it again.
func TestCompanionTerminal(t *testing.T) {
	s := testCompanions(t)
	spec := sh("bridge", `echo "pair with code $CODE"; read line; echo "got $line"; exit 3`)
	spec.Env = map[string]string{"CODE": "ABCD-1234"}
	s.set("srv", []agentproto.StartCompanion{spec})
	waitState(t, s, "bridge", func(st agentproto.MCPCompanionState) bool { return st.State == agentproto.CompanionRunning })

	tm := attachTerm(t, s, "bridge")
	tm.waitFor("pair with code ABCD-1234") // replayed if it came before the attach
	tm.send("hello\r")
	tm.waitFor("got hello")
	tm.waitFor("bridge exited with code 3. Studio starts it again in")
	st := waitState(t, s, "bridge", func(st agentproto.MCPCompanionState) bool { return st.Restarts >= 1 })
	if st.Started == 0 {
		t.Errorf("state %+v", st)
	}
	if strings.Contains(tm.seen.String(), "$ ") {
		t.Errorf("a shell prompt: %q", tm.seen.String())
	}

	// Unknown companions can't be shown; one that stops ends its terminal.
	other := attachTerm(t, s, "nope")
	other.waitFor("companion nope doesn't run in this VM")
	s.set("srv", nil)
	select {
	case <-tm.exit:
	case <-time.After(5 * time.Second):
		t.Fatal("no exit frame after the companion stopped")
	}
	if len(s.leaders()) != 0 {
		t.Error("a stopped companion still leads")
	}
}

func TestCompanionBackoff(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute}
	for n, w := range want {
		if got := companionBackoff(n); got != w {
			t.Errorf("pause %d: %s, want %s", n, got, w)
		}
	}
	if companionBackoff(1000) != time.Minute {
		t.Error("the pause grows past a minute")
	}
}

// A companion that keeps failing waits longer each time, up to the most.
func TestCompanionRestartsWithBackoff(t *testing.T) {
	s := testCompanions(t)
	s.set("srv", []agentproto.StartCompanion{sh("crash", "exit 1")})
	var pauses []int64
	last := -1
	deadline := time.Now().Add(5 * time.Second)
	for len(pauses) < 4 && time.Now().Before(deadline) {
		for _, st := range s.states().Companions {
			if st.State == agentproto.CompanionExited && st.Restarts != last && st.Next != 0 {
				last = st.Restarts
				if st.Code != 1 {
					t.Fatalf("state %+v", st)
				}
				pauses = append(pauses, st.Next)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(pauses) < 4 {
		t.Fatalf("restarts seen: %d", len(pauses))
	}
}

// Restart stops a running companion and starts it again at once; a changed command starts the
// new one.
func TestCompanionRestartAndChange(t *testing.T) {
	s := testCompanions(t)
	s.set("srv", []agentproto.StartCompanion{sh("daemon", "echo up; sleep 30")})
	first := waitState(t, s, "daemon", func(st agentproto.MCPCompanionState) bool { return st.State == agentproto.CompanionRunning })
	if len(s.leaders()) != 1 {
		t.Fatalf("leaders %v", s.leaders())
	}
	for _, who := range s.leaders() {
		if who != "srv/companion:daemon" {
			t.Errorf("leader %q", who)
		}
	}
	if err := s.restartNow("srv", "daemon"); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, "daemon", func(st agentproto.MCPCompanionState) bool {
		return st.Restarts == first.Restarts+1 && st.State == agentproto.CompanionRunning
	})
	if err := s.restartNow("srv", "other"); err == nil {
		t.Error("restarted a companion that doesn't run")
	}

	s.set("srv", []agentproto.StartCompanion{sh("daemon", "echo changed; sleep 30")})
	st := waitState(t, s, "daemon", func(st agentproto.MCPCompanionState) bool { return st.State == agentproto.CompanionRunning })
	if st.Restarts != 0 {
		t.Errorf("a changed companion is a new one: %+v", st)
	}
	waitLog(t, s, "daemon", "changed")
}

func waitLog(t *testing.T, s *companions, name, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := s.log("srv", name)
		if err == nil && strings.Contains(out, want) {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %q, %v", out, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A server's process waits for its companions' ready ports, and fails naming the one that
// doesn't answer.
func TestCompanionReady(t *testing.T) {
	s := testCompanions(t)
	port := freePort(t)
	t.Setenv("COMPANION_LISTEN", "127.0.0.1:"+strconv.Itoa(port))
	t.Setenv("COMPANION_DELAY", "400ms")
	helper := agentproto.StartCompanion{Name: "bridge", Command: []string{os.Args[0], "-test.run=^TestCompanionHelper$"}, ReadyPort: port, ReadyTimeout: 20}
	s.set("srv", []agentproto.StartCompanion{helper})
	waitState(t, s, "bridge", func(st agentproto.MCPCompanionState) bool { return st.State == agentproto.CompanionWaiting })
	start := time.Now()
	if err := s.awaitReady("srv"); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("the wait took too long")
	}
	waitState(t, s, "bridge", func(st agentproto.MCPCompanionState) bool { return st.State == agentproto.CompanionRunning })
	if err := s.awaitReady("other"); err != nil {
		t.Errorf("another server's process waits: %v", err)
	}

	silent := sh("silent", "sleep 30")
	silent.ReadyPort, silent.ReadyTimeout = freePort(t), 1
	s.set("srv", []agentproto.StartCompanion{helper, silent})
	err := s.awaitReady("srv")
	if err == nil || !strings.Contains(err.Error(), "companion silent isn't ready after 1 seconds") || !strings.Contains(err.Error(), "nothing answers on 127.0.0.1:") {
		t.Fatalf("a silent companion: %v", err)
	}

	crash := sh("crash", "exit 7")
	crash.ReadyPort, crash.ReadyTimeout = freePort(t), 1
	s.set("srv", []agentproto.StartCompanion{crash})
	waitState(t, s, "crash", func(st agentproto.MCPCompanionState) bool { return st.State == agentproto.CompanionExited })
	if err := s.awaitReady("srv"); err == nil || !strings.Contains(err.Error(), "it exited with code 7") {
		t.Fatalf("a crashing companion: %v", err)
	}
}

// The log is the output as plain text; the watch writes the states on each change.
func TestCompanionLogAndWatch(t *testing.T) {
	s := testCompanions(t)
	host, guest := net.Pipe()
	defer host.Close()
	closed := make(chan struct{})
	go func() { _ = s.watch(guest, closed) }()
	br := bufio.NewReader(host)
	next := func() agentproto.MCPCompanionStates {
		t.Helper()
		var st agentproto.MCPCompanionStates
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(line, &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := next(); len(st.Companions) != 0 {
		t.Fatalf("first states %+v", st)
	}
	go s.set("srv", []agentproto.StartCompanion{sh("color", `printf '\033[31mred\033[0m and \033]0;title\007plain\n'; sleep 30`)})
	for {
		st := next()
		if len(st.Companions) == 1 && st.Companions[0].State == agentproto.CompanionRunning {
			break
		}
	}
	out := waitLog(t, s, "color", "plain")
	if out != "red and plain\n" {
		t.Errorf("log %q", out)
	}
	close(closed)
}
