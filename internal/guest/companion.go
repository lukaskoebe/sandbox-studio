//go:build linux

package guest

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// A broker VM's companions (docs/mcp.md#companion-programs) are long-running programs next to
// its server's processes. The guest agent holds each one's terminal itself, without tmux or a
// shell: the user sees the program's screen and types into it, and nothing else. A companion
// that exits starts again after a pause that doubles up to companionBackoffMax. A server's
// process starts only once the ready port of each companion answers.

var (
	companionBackoffMin = time.Second
	companionBackoffMax = time.Minute
	// companionSteady is how long a run must last for the next pause to be the shortest again.
	companionSteady = time.Minute
	// companionGrace is how long a companion has to exit after SIGTERM, before SIGKILL.
	companionGrace = 5 * time.Second
	// companionProbe is how often the ready port is tried.
	companionProbe = 250 * time.Millisecond
)

const (
	// companionScreen is how much of a companion's output the guest keeps: replayed to a
	// terminal that attaches, and the log's tail. It stays within one stream window, which a
	// longer write waits seconds past on msb's vsock (docs/guest-agent.md), and holds a QR
	// code a program draws many times over.
	companionScreen = 64 << 10
	// companionViewerQueue is how many outputs a slow terminal may lag before it is dropped,
	// to attach again.
	companionViewerQueue = 256
)

var defaultCompanionSize = pty.Winsize{Cols: 100, Rows: 32}

// companionCommand builds the command of a server's companion; tests run it as themselves.
type companionCommand func(server string, spec agentproto.StartCompanion) (*exec.Cmd, error)

// companions supervises the companions of the broker's server.
type companions struct {
	command companionCommand

	mu      sync.Mutex
	changed *sync.Cond // broadcast on each change of a state
	server  string
	procs   map[string]*companion
	order   []string
}

func newCompanions(command companionCommand) *companions {
	s := &companions{command: command, procs: map[string]*companion{}}
	s.changed = sync.NewCond(&s.mu)
	return s
}

// companion is one supervised program. The fields below spec are guarded by companions.mu.
type companion struct {
	server string
	spec   agentproto.StartCompanion
	key    string // spec as JSON: a change starts it again

	state    string
	code     int
	err      string
	restarts int
	started  time.Time
	next     time.Time
	ready    bool
	run      int // counts the program's starts

	pid    int
	reaped bool // the current run's process was reaped: its PID may be another's now
	tty    *os.File
	size   pty.Winsize
	screen []byte
	views  map[*companionView]struct{}

	restart bool          // stopped to start again at once
	kick    chan struct{} // ends a pause before the next start
	stop    chan struct{} // closed to end the supervision
	done    chan struct{} // closed once it ended and the program was reaped
}

// companionView is a terminal attached to a companion.
type companionView struct {
	out  chan []byte
	gone bool
}

// set replaces the server's companions with list: new ones start, changed ones start again,
// and those not in list stop. It returns once those stopped.
func (s *companions) set(server string, list []agentproto.StartCompanion) {
	s.mu.Lock()
	var stopping []*companion
	if s.server != server {
		for _, c := range s.procs {
			stopping = append(stopping, c)
		}
		s.procs, s.order = map[string]*companion{}, nil
		s.server = server
	}
	keep := map[string]bool{}
	for _, spec := range list {
		key, _ := json.Marshal(spec)
		keep[spec.Name] = true
		if old := s.procs[spec.Name]; old != nil {
			if old.key == string(key) {
				continue
			}
			stopping = append(stopping, old)
		}
		c := &companion{server: server, spec: spec, key: string(key), state: agentproto.CompanionStarting, size: defaultCompanionSize,
			views: map[*companionView]struct{}{}, kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
		s.procs[spec.Name] = c
		go s.supervise(c)
	}
	for name, c := range s.procs {
		if !keep[name] {
			stopping = append(stopping, c)
			delete(s.procs, name)
		}
	}
	s.order = s.order[:0]
	for _, spec := range list {
		s.order = append(s.order, spec.Name)
	}
	for _, c := range stopping {
		s.endLocked(c)
	}
	s.changed.Broadcast()
	s.mu.Unlock()
	for _, c := range stopping {
		<-c.done
	}
}

// endLocked ends c's supervision and stops its program. Its terminals get FrameExit.
func (s *companions) endLocked(c *companion) {
	select {
	case <-c.stop:
		return
	default:
	}
	close(c.stop)
	s.terminateLocked(c)
}

// terminateLocked asks the running program of c to exit, and kills it after companionGrace.
func (s *companions) terminateLocked(c *companion) {
	if c.pid == 0 || c.reaped {
		return
	}
	pid, run := c.pid, c.run
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	time.AfterFunc(companionGrace, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if c.run == run && !c.reaped {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	})
}

// restartNow stops the program of the server's companion name and starts it again at once, or
// ends its pause.
func (s *companions) restartNow(server, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.procs[name]
	if c == nil || s.server != server {
		return fmt.Errorf("companion %s doesn't run in this VM", name)
	}
	if c.pid != 0 && !c.reaped {
		c.restart = true
		s.terminateLocked(c)
		return nil
	}
	select {
	case c.kick <- struct{}{}:
	default:
	}
	return nil
}

// backoff is the pause before start n+1 after n failed ones.
func companionBackoff(n int) time.Duration {
	d := companionBackoffMin
	for range n {
		d *= 2
		if d >= companionBackoffMax {
			return companionBackoffMax
		}
	}
	return d
}

// supervise runs c's program until c.stop is closed, starting it again after each exit.
func (s *companions) supervise(c *companion) {
	defer close(c.done)
	fails := 0
	for {
		code, ran, err := s.runOnce(c)
		s.mu.Lock()
		if ran >= companionSteady {
			fails = 0
		}
		select {
		case <-c.stop:
			c.state, c.code, c.err, c.next = agentproto.CompanionExited, code, errText(err), time.Time{}
			for v := range c.views {
				close(v.out)
				delete(c.views, v)
			}
			s.changed.Broadcast()
			s.mu.Unlock()
			return
		default:
		}
		delay := companionBackoff(fails)
		fails++
		if c.restart {
			c.restart, delay, fails = false, 0, 0
		}
		c.state, c.code, c.err, c.next = agentproto.CompanionExited, code, errText(err), time.Now().Add(delay)
		s.outputLocked(c, []byte(exitNote(c.spec.Name, code, err, delay)))
		s.changed.Broadcast()
		s.mu.Unlock()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-c.stop:
				timer.Stop()
				continue // the next round records the stop
			case <-c.kick:
				timer.Stop()
				fails = 0
			case <-timer.C:
			}
		}
		s.mu.Lock()
		select {
		case <-c.stop:
		default:
			c.restarts++
			c.state, c.next = agentproto.CompanionStarting, time.Time{}
			s.changed.Broadcast()
		}
		s.mu.Unlock()
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// exitNote is what a companion's terminal shows when its program exits: it isn't a shell
// that took over.
func exitNote(name string, code int, err error, delay time.Duration) string {
	var why string
	switch {
	case err != nil:
		why = fmt.Sprintf("couldn't start: %v", err)
	case code < 0:
		why = "was stopped by a signal"
	default:
		why = fmt.Sprintf("exited with code %d", code)
	}
	next := "Studio starts it again now"
	if delay > 0 {
		next = fmt.Sprintf("Studio starts it again in %s", delay.Round(time.Second))
	}
	return fmt.Sprintf("\r\n\x1b[2m[%s %s. %s.]\x1b[0m\r\n", name, why, next)
}

// runOnce starts c's program on a terminal of its own, carries its output, and returns once it
// exited and was reaped: its exit code and how long it ran, or the reason it didn't start.
func (s *companions) runOnce(c *companion) (int, time.Duration, error) {
	select {
	case <-c.stop:
		return 0, 0, nil
	default:
	}
	cmd, err := s.command(c.server, c.spec)
	if err != nil {
		return -1, 0, err
	}
	s.mu.Lock()
	size := c.size
	s.mu.Unlock()
	tty, err := pty.StartWithSize(cmd, &size)
	if err != nil {
		return -1, 0, err
	}
	start := time.Now()
	pid := cmd.Process.Pid
	s.mu.Lock()
	c.run++
	run := c.run
	c.pid, c.reaped, c.tty, c.started = pid, false, tty, time.Now()
	c.ready = c.spec.ReadyPort == 0
	c.state, c.code, c.err = agentproto.CompanionRunning, 0, ""
	if !c.ready {
		c.state = agentproto.CompanionWaiting
	}
	select {
	case <-c.stop: // ended while it started
		s.terminateLocked(c)
	default:
	}
	s.changed.Broadcast()
	s.mu.Unlock()

	exited := make(chan struct{})
	if c.spec.ReadyPort > 0 {
		go s.probe(c, run, exited, companionProbe)
	}
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 32<<10)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				s.mu.Lock()
				s.outputLocked(c, buf[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	// The leader's exit is seen without reaping it, so that its group can be killed while
	// its PID is still its own: what it left running goes with it.
	waitLeader(pid)
	close(exited)
	s.mu.Lock()
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	c.reaped = true
	s.mu.Unlock()
	code := 0
	if err := cmd.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	select {
	case <-read:
	case <-time.After(2 * time.Second): // a program that left its own session holds the terminal
	}
	s.mu.Lock()
	c.tty, c.ready = nil, false
	s.mu.Unlock()
	tty.Close()
	return code, time.Since(start), nil
}

// answers is whether something listens on addr. Nothing listening on a port in the ephemeral
// range can still connect: Linux may pick that port as the dial's own source, and the socket
// opens to itself.
func answers(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	return conn.LocalAddr().String() != conn.RemoteAddr().String()
}

// probe tries c's ready port until it answers or the run ends.
func (s *companions) probe(c *companion, run int, exited <-chan struct{}, every time.Duration) {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(c.spec.ReadyPort))
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if answers(addr) {
			s.mu.Lock()
			if c.run == run && !c.reaped {
				c.ready, c.state = true, agentproto.CompanionRunning
				s.changed.Broadcast()
			}
			s.mu.Unlock()
			return
		}
		select {
		case <-exited:
			return
		case <-tick.C:
		}
	}
}

// outputLocked keeps p in c's screen and hands it to its terminals. A terminal that lags too
// far is dropped; it attaches again and gets the screen.
func (s *companions) outputLocked(c *companion, p []byte) {
	c.screen = appendTail(c.screen, p, companionScreen)
	for v := range c.views {
		select {
		case v.out <- slices.Clone(p):
		default:
			v.gone = true
			close(v.out)
			delete(c.views, v)
		}
	}
}

// attach adds a terminal to the server's companion name, and returns the screen so far.
func (s *companions) attach(server, name string, cols, rows uint16) (*companion, *companionView, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.procs[name]
	if c == nil || s.server != server {
		return nil, nil, nil, fmt.Errorf("companion %s doesn't run in this VM", name)
	}
	v := &companionView{out: make(chan []byte, companionViewerQueue)}
	c.views[v] = struct{}{}
	s.resizeLocked(c, cols, rows)
	return c, v, slices.Clone(c.screen), nil
}

func (s *companions) detach(c *companion, v *companionView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := c.views[v]; ok {
		close(v.out)
		delete(c.views, v)
	}
}

func (s *companions) resizeLocked(c *companion, cols, rows uint16) {
	if cols == 0 || rows == 0 {
		return
	}
	c.size = pty.Winsize{Cols: max(cols, 20), Rows: max(rows, 5)}
	if c.tty != nil {
		_ = pty.Setsize(c.tty, &c.size)
	}
}

// input types p into c's program, while one runs.
func (s *companions) input(c *companion, p []byte) {
	s.mu.Lock()
	tty := c.tty
	s.mu.Unlock()
	if tty != nil {
		_, _ = tty.Write(p)
	}
}

// states lists the companions in the order the host gave them.
func (s *companions) statesLocked() agentproto.MCPCompanionStates {
	out := agentproto.MCPCompanionStates{Companions: []agentproto.MCPCompanionState{}}
	for _, name := range s.order {
		c := s.procs[name]
		if c == nil {
			continue
		}
		st := agentproto.MCPCompanionState{Name: name, State: c.state, Code: c.code, Error: c.err, Restarts: c.restarts}
		if !c.started.IsZero() {
			st.Started = c.started.Unix()
		}
		if !c.next.IsZero() {
			st.Next = c.next.Unix()
		}
		out.Companions = append(out.Companions, st)
	}
	return out
}

func (s *companions) states() agentproto.MCPCompanionStates {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statesLocked()
}

// running lists the PIDs of the companions' programs, by "server/companion:<name>", which
// open-url names as the caller.
func (s *companions) leaders() map[int]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[int]string{}
	for name, c := range s.procs {
		if c.pid != 0 && !c.reaped {
			out[c.pid] = s.server + "/" + agentproto.CompanionCaller(name)
		}
	}
	return out
}

// awaitReady waits until each of the server's companions with a ready port answers on it, for
// as long as its ReadyWait. A companion that doesn't is the error, by name.
func (s *companions) awaitReady(server string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != server {
		return nil
	}
	for _, name := range s.order {
		c := s.procs[name]
		if c == nil || c.spec.ReadyPort == 0 {
			continue
		}
		wait := time.Duration(c.spec.ReadyWait()) * time.Second
		deadline := time.Now().Add(wait)
		timer := time.AfterFunc(wait, func() {
			s.mu.Lock()
			s.changed.Broadcast()
			s.mu.Unlock()
		})
		for !c.ready && time.Now().Before(deadline) && s.procs[name] == c {
			s.changed.Wait()
		}
		timer.Stop()
		if s.procs[name] != c {
			return fmt.Errorf("companion %s stopped", name)
		}
		if !c.ready {
			why := fmt.Sprintf("nothing answers on 127.0.0.1:%d", c.spec.ReadyPort)
			if c.state == agentproto.CompanionExited {
				why = "it exited"
				if c.err != "" {
					why = "it couldn't start: " + c.err
				} else if c.code > 0 {
					why = fmt.Sprintf("it exited with code %d", c.code)
				}
			}
			return fmt.Errorf("companion %s isn't ready after %d seconds: %s. Its terminal on the server's page in Studio shows what it does",
				name, c.spec.ReadyWait(), why)
		}
	}
	return nil
}

// watch writes the companions' states to st now and on each change, until st fails.
func (s *companions) watch(st net.Conn, closed <-chan struct{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var last []byte
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-closed:
		case <-stop:
			return
		}
		s.mu.Lock()
		s.changed.Broadcast()
		s.mu.Unlock()
	}()
	for {
		states := s.statesLocked()
		b, _ := json.Marshal(states)
		if string(b) != string(last) {
			last = b
			states.Clock = time.Now().Unix()
			out, _ := json.Marshal(states)
			s.mu.Unlock()
			_, err := st.Write(append(out, '\n'))
			s.mu.Lock()
			if err != nil {
				return err
			}
			continue // what changed during the write
		}
		select {
		case <-closed:
			return nil
		default:
		}
		s.changed.Wait()
	}
}

// crlf is a terminal's line end, which a log makes plain.
var crlf = regexp.MustCompile(`\r+\n`)

// ansi matches the escape sequences of a terminal, which a log leaves out.
var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[()][0-9A-Za-z]|\x1b[=>78DEHMc]`)

// log is the tail of c's output as plain text.
func (s *companions) log(server, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.procs[name]
	if c == nil || s.server != server {
		return "", fmt.Errorf("companion %s doesn't run in this VM", name)
	}
	text := ansi.ReplaceAll(c.screen, nil)
	text = crlf.ReplaceAll(text, []byte("\n"))
	if len(text) > agentproto.MaxCompanionLog {
		text = text[len(text)-agentproto.MaxCompanionLog:]
	}
	return string(text), nil
}

// The streams of companions, in the guest agent.

// companions returns the agent's supervisor.
func (a *Agent) companions() *companions {
	a.companionOnce.Do(func() { a.companionSet = newCompanions(a.companionCommand) })
	return a.companionSet
}

// companionCommand runs a companion as the agent user in ~/companions/<name>, with the open
// commands first on its PATH. Its program must be the one the install recorded.
func (a *Agent) companionCommand(server string, spec agentproto.StartCompanion) (*exec.Cmd, error) {
	if err := checkCompanionProgram(agentproto.MCPPrefix, server, spec); err != nil {
		return nil, err
	}
	work := filepath.Join(a.user.home, agentproto.CompanionsDir, spec.Name)
	if out, err := a.run("mkdir", "-p", work); err != nil {
		return nil, fmt.Errorf("its directory: %v: %s", err, tail(string(out), 512))
	}
	cmd := a.command(spec.Command[0], spec.Command[1:]...)
	cmd.Dir = work
	cmd.Env = append(cmd.Env, mcpEnv(spec.Env)...)
	if self, err := os.Executable(); err == nil && linkOpenCommands(agentproto.MCPOpenBin, self) == nil {
		cmd.Env = openEnv(cmd.Env, agentproto.MCPOpenBin)
	}
	return cmd, nil
}

// checkCompanionProgram tells whether spec runs the program the install of server recorded for
// the companion, which still resolves below the server's directory.
func checkCompanionProgram(prefix, server string, spec agentproto.StartCompanion) error {
	dir := filepath.Join(prefix, server)
	var rec agentproto.MCPRecord
	if err := readJSONFile(filepath.Join(dir, agentproto.MCPInstallFile), &rec); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("MCP server %s isn't installed in this VM", server)
		}
		return fmt.Errorf("the install record of %s: %w", server, err)
	}
	program, ok := recordedCompanion(rec, spec.Name)
	if !ok {
		return fmt.Errorf("the install of %s made no companion %s: reinstall the server", server, spec.Name)
	}
	if spec.Command[0] != program {
		return fmt.Errorf("%s isn't the program the install recorded for companion %s", spec.Command[0], spec.Name)
	}
	return checkProgram(dir, program)
}

// setCompanions answers KindMCPCompanions.
func (a *Agent) setCompanions(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanions
	if err := readBody(br, 1<<20, &req); err != nil {
		return replyError(st, err)
	}
	if err := req.Check(); err != nil {
		return replyError(st, err)
	}
	for _, spec := range req.Companions {
		if err := checkCompanionProgram(agentproto.MCPPrefix, req.Server, spec); err != nil {
			return replyError(st, err)
		}
	}
	s := a.companions()
	s.set(req.Server, req.Companions)
	states := s.states()
	states.Clock = time.Now().Unix()
	return agentproto.WriteJSONLine(st, states)
}

// watchCompanions answers KindMCPCompanionWatch.
func (a *Agent) watchCompanions(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := req.Check(false); err != nil {
		return replyError(st, err)
	}
	closed := make(chan struct{})
	go func() {
		_, _ = br.ReadByte() // the host writes nothing more: this returns when it closes
		close(closed)
	}()
	return a.companions().watch(st, closed)
}

// restartCompanion answers KindMCPCompanionRestart.
func (a *Agent) restartCompanion(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := req.Check(true); err != nil {
		return replyError(st, err)
	}
	return replyError(st, a.companions().restartNow(req.Server, req.Name))
}

// companionLog answers KindMCPCompanionLog.
func (a *Agent) companionLog(st net.Conn, br *bufio.Reader) error {
	var req agentproto.MCPCompanionRef
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := req.Check(true); err != nil {
		return replyError(st, err)
	}
	out, err := a.companions().log(req.Server, req.Name)
	if err != nil {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, agentproto.MCPCompanionLog{Output: out})
}

// companionTerm answers KindMCPCompanionTerm.
func (a *Agent) companionTerm(st net.Conn, br *bufio.Reader, h agentproto.Header) error {
	return serveCompanionTerm(a.companions(), st, br, h)
}

func serveCompanionTerm(s *companions, st net.Conn, br *bufio.Reader, h agentproto.Header) error {
	var wmu sync.Mutex
	write := func(typ byte, p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		for len(p) > agentproto.MaxFrame {
			if err := agentproto.WriteFrame(st, typ, p[:agentproto.MaxFrame]); err != nil {
				return err
			}
			p = p[agentproto.MaxFrame:]
		}
		return agentproto.WriteFrame(st, typ, p)
	}
	var req agentproto.MCPCompanionRef
	err := readBody(br, 4<<10, &req)
	if err == nil {
		err = req.Check(true)
	}
	var c *companion
	var v *companionView
	var screen []byte
	if err == nil {
		c, v, screen, err = s.attach(req.Server, req.Name, h.Cols, h.Rows)
	}
	if err != nil {
		_ = write(agentproto.FrameData, []byte("\x1b[2m["+err.Error()+"]\x1b[0m\r\n"))
		return write(agentproto.FrameExit, []byte("0"))
	}
	defer s.detach(c, v)
	go func() {
		for {
			typ, p, err := agentproto.ReadFrame(br)
			if err != nil {
				s.detach(c, v) // ends the loop below
				return
			}
			switch typ {
			case agentproto.FrameData:
				s.input(c, p)
			case agentproto.FrameResize:
				var r agentproto.Resize
				if json.Unmarshal(p, &r) == nil {
					s.mu.Lock()
					s.resizeLocked(c, r.Cols, r.Rows)
					s.mu.Unlock()
				}
			}
		}
	}()
	if len(screen) > 0 {
		if err := write(agentproto.FrameData, screen); err != nil {
			return err
		}
	}
	for p := range v.out {
		if err := write(agentproto.FrameData, p); err != nil {
			return err
		}
	}
	s.mu.Lock()
	gone, ended := v.gone, false
	select {
	case <-c.stop:
		ended = true
	default:
	}
	s.mu.Unlock()
	switch {
	case ended:
		_ = write(agentproto.FrameData, []byte("\r\n\x1b[2m["+c.spec.Name+" no longer runs: its broker VM stops, or its setup changed.]\x1b[0m\r\n"))
		return write(agentproto.FrameExit, []byte("0"))
	case gone:
		return st.Close() // it lagged: the host attaches again, and gets the screen
	}
	return nil
}
