//go:build linux

package guest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// acpKillGrace is how long an ACP process group gets to drain after its leader exits or
// receives SIGTERM before remaining group members receive SIGKILL.
var acpKillGrace = 5 * time.Second

// acpEnvValue admits the fixed paths of the ACP environment (CLAUDE_CODE_EXECUTABLE,
// CODEX_PATH) besides placeholders. The values travel as env(1) arguments, never through
// a shell or the profile, so "/" is harmless here.
var acpEnvValue = regexp.MustCompile(`^[A-Za-z0-9._/-]*$`)

// checkStartACP validates an ACP request like checkStartSession.
func checkStartACP(req agentproto.StartACP) error {
	if !validSessionName(req.Chat) {
		return errors.New("invalid chat ID")
	}
	if !harnessName.MatchString(req.Harness) {
		return errors.New("invalid harness name")
	}
	if err := checkStartSession(agentproto.StartSession{Name: req.Chat, Harness: req.Harness, Command: req.Command}); err != nil {
		return err
	}
	if len(req.Env) > 32 {
		return errors.New("too many environment variables")
	}
	for name, value := range req.Env {
		if !envName.MatchString(name) || !acpEnvValue.MatchString(value) {
			return fmt.Errorf("invalid environment variable %q", name)
		}
	}
	return nil
}

// acpArgs is the command line of req: a login shell in the workspace that execs env(1)
// with the chat's variables, so they win over the profile's like a tmux session's.
func acpArgs(req agentproto.StartACP) []string {
	args := []string{"-lc", `exec env "$@"`, "studio-acp"}
	names := make([]string, 0, len(req.Env))
	for name := range req.Env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		args = append(args, name+"="+req.Env[name])
	}
	return append(args, req.Command...)
}

// acpSlots admits at most MaxACPProcesses agents, one per chat, and knows each one's
// process, so that a call can be told apart by the chat whose agent made it (callerChat).
// An MCP broker's server processes take slots of their own, keyed by server and computer, with
// max and what set.
type acpSlots struct {
	mu    sync.Mutex
	chats map[string]*acpSlot
	max   int    // 0 is MaxACPProcesses
	what  string // what the slots run, for errFull; "" is chats
}

// acpSlot is the slot of one chat's agent.
type acpSlot struct {
	pid    int           // the agent's PID, 0 until it started
	reaped chan struct{} // closed when the agent is reaped and the slot released
}

// acpReapSlack is how much longer than acpKillGrace a start waits for the agent the chat runs
// already to be reaped: one that was asked to stop takes up to acpKillGrace.
var acpReapSlack = 3 * time.Second

func acpRestartWait() time.Duration { return acpKillGrace + acpReapSlack }

// acquire takes chat's slot. An agent of chat that holds one already is waiting to be reaped
// when the host starts the chat again, which it does right after closing the old stream: the
// start waits up to wait for it, then says the agent runs.
func (s *acpSlots) acquire(chat string, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.chats == nil {
			s.chats = map[string]*acpSlot{}
		}
		old, held := s.chats[chat]
		if !held {
			if full := (errFull{max: s.max, what: s.what}); len(s.chats) >= full.limit() {
				s.mu.Unlock()
				return full
			}
			s.chats[chat] = &acpSlot{reaped: make(chan struct{})}
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		select {
		case <-old.reaped:
		case <-timer.C:
			return fmt.Errorf("the agent of chat %s is already running", chat)
		}
	}
}

// started records the PID of chat's agent, the leader of its own session and process group.
func (s *acpSlots) started(chat string, pid int) {
	s.mu.Lock()
	if slot, ok := s.chats[chat]; ok {
		slot.pid = pid
	}
	s.mu.Unlock()
}

// leaders maps the PID of each running agent to its chat. A PID stays the agent's until its
// slot is released, after the process was reaped.
func (s *acpSlots) leaders() map[int]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int]string, len(s.chats))
	for chat, slot := range s.chats {
		if slot.pid > 0 {
			out[slot.pid] = chat
		}
	}
	return out
}

// errFull says every slot is taken.
type errFull struct {
	max  int
	what string
}

func (e errFull) limit() int {
	if e.max > 0 {
		return e.max
	}
	return agentproto.MaxACPProcesses
}

func (e errFull) Error() string {
	what := e.what
	if what == "" {
		what = "chats"
	}
	return fmt.Sprintf("at most %d %s can run at once in a sandbox", e.limit(), what)
}

func (s *acpSlots) release(chat string) {
	s.mu.Lock()
	if slot, ok := s.chats[chat]; ok {
		close(slot.reaped)
		delete(s.chats, chat)
	}
	s.mu.Unlock()
}

// serveACP runs the ACP agent of one chat on st.
func (a *Agent) serveACP(st net.Conn, br *bufio.Reader) error {
	var req agentproto.StartACP
	if err := readBody(br, 64<<10, &req); err != nil {
		return replyError(st, err)
	}
	if err := checkStartACP(req); err != nil {
		return replyError(st, err)
	}
	if _, err := a.run("bash", "-lc", `command -v -- "$1"`, "studio-acp", req.Command[0]); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Code: agentproto.CodeHarness,
			Error: fmt.Sprintf("%s's chat adapter is not installed in this sandbox: its image predates chats. "+
				"Rebase it onto the current base: Rebase in the computer menu keeps /workspace and the home.", req.Harness)})
	}
	cmd := a.command("bash", acpArgs(req)...)
	cmd.Dir = Workdir
	// The chat's pushes say which chat they come from (checkStartACP keeps req.Chat plain).
	cmd.Env = append(cmd.Env, "GIT_CONFIG_PARAMETERS="+agentproto.GitChatConfig(req.Chat), agentproto.ChatEnv+"="+req.Chat)
	return runACP(&a.acp, st, br, cmd, req.Chat, "/run/studio-agent/acp-"+req.Chat+".log")
}

// runACP starts cmd for chat, replies {} and then pipes the stream to its stdin and its
// stdout to the stream. When the host closes the stream the agent's stdin is closed and
// its process group gets SIGTERM, then SIGKILL after acpKillGrace. Leader exit is monitored
// from startup so descendants that keep stdout or stderr open are also stopped. cmd must
// start a new process group (Setsid or Setpgid).
func runACP(slots *acpSlots, st net.Conn, br *bufio.Reader, cmd *exec.Cmd, chat, logPath string) error {
	if err := slots.acquire(chat, acpRestartWait()); err != nil {
		var full errFull
		if errors.As(err, &full) {
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error(), Code: agentproto.CodeFull})
		}
		return replyError(st, err)
	}
	defer slots.release(chat)

	log, left, err := openACPLog(logPath, time.Now())
	if err != nil {
		return replyError(st, err)
	}
	defer log.Close()
	cmd.Stderr = &cappedWriter{w: log, left: left}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return replyError(st, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return replyError(st, err)
	}
	if err := cmd.Start(); err != nil {
		return replyError(st, err)
	}
	slots.started(chat, cmd.Process.Pid)
	outputDrained := make(chan struct{})
	p := &acpProcess{
		cmd: cmd, grace: acpKillGrace, done: make(chan struct{}),
		leaderDone: make(chan struct{}), stopRequested: make(chan struct{}),
	}
	// Observe the leader from startup. A descendant can keep stdout open after the
	// leader exits, which would otherwise leave the output copy waiting forever.
	go p.monitor(outputDrained)
	if err := replyError(st, nil); err != nil {
		close(outputDrained)
		_ = st.Close()
		_ = stdin.Close()
		_ = stopAndWait(p) // the failed reply is the error to return
		return err
	}

	// Host → agent. The stream ending (host closed it, or the channel died) stops the agent.
	hostToAgentDone := make(chan struct{})
	go func() {
		defer close(hostToAgentDone)
		_, _ = io.Copy(stdin, br)
		_ = stdin.Close()
		p.stop()
	}()
	// Agent → host until the agent closes its stdout, normally by exiting.
	_, streamErr := io.Copy(st, stdout)
	close(outputDrained)
	// A closed stdout is the end of this ACP stream even if the process or one of its
	// children is still alive. Close the other direction, then stop and reap the group.
	_ = st.Close()
	err = stopAndWait(p)
	<-hostToAgentDone
	if streamErr != nil {
		return fmt.Errorf("chat %s: forwarding ACP output: %w", chat, streamErr)
	}
	if err != nil {
		return fmt.Errorf("chat %s: the ACP agent exited: %w", chat, err)
	}
	return nil
}

// stopAndWait asks the leader to stop, waits for the startup monitor to kill any remaining
// group members, and then performs the sole cmd.Wait after stream copying has finished.
func stopAndWait(p *acpProcess) error {
	p.stop()
	return p.wait()
}

// acpProcess signals an agent's process group only while its leader is unreaped, so its
// PID can't have been reused.
type acpProcess struct {
	cmd           *exec.Cmd
	grace         time.Duration
	mu            sync.Mutex
	leaderExited  bool
	exited        bool
	done          chan struct{}
	leaderDone    chan struct{}
	stopRequested chan struct{}
	stopOnce      sync.Once
}

func (p *acpProcess) signal(sig syscall.Signal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.exited && !p.leaderExited {
		syscall.Kill(-p.cmd.Process.Pid, sig)
	}
}

// stop requests shutdown, sends SIGTERM while the leader is still running, and escalates
// only if the leader has not exited within the grace period. The monitor handles remaining
// descendants once it has observed leader exit.
func (p *acpProcess) stop() {
	p.stopOnce.Do(func() { close(p.stopRequested) })
	p.signal(syscall.SIGTERM)
	timer := time.NewTimer(p.grace)
	defer timer.Stop()
	select {
	case <-p.leaderDone:
	case <-timer.C:
		select {
		case <-p.leaderDone:
		default:
			p.signal(syscall.SIGKILL)
		}
	}
}

// monitor observes leader exit from startup without reaping it. It lets the stdout copy
// drain normally, but kills the group after the grace period if a descendant still holds
// stdout or stderr. Once output is drained or shutdown was requested, it kills immediately.
func (p *acpProcess) monitor(outputDrained <-chan struct{}) {
	var info unix.Siginfo
	var waitErr error
	for {
		waitErr = unix.Waitid(unix.P_PID, p.cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if waitErr != unix.EINTR {
			break
		}
	}
	if waitErr != nil {
		// Without Waitid confirmation, the process-group ID is not safe to signal.
		// Wake the sole waiter so cmd.Wait can report the underlying failure.
		p.mu.Lock()
		p.leaderExited = true
		close(p.leaderDone)
		p.exited = true
		close(p.done)
		p.mu.Unlock()
		return
	}

	p.mu.Lock()
	p.leaderExited = true
	close(p.leaderDone)
	p.mu.Unlock()

	timer := time.NewTimer(p.grace)
	defer timer.Stop()
	select {
	case <-outputDrained:
	case <-p.stopRequested:
	case <-timer.C:
	}

	// Waitid(WNOWAIT) leaves the exited leader as a zombie, pinning its PID and
	// process-group ID until the sole cmd.Wait below reaps it.
	p.mu.Lock()
	syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	p.exited = true
	close(p.done)
	p.mu.Unlock()
}

func (p *acpProcess) wait() error {
	<-p.done
	return p.cmd.Wait()
}

// cappedWriter writes up to left bytes and drops the rest, so a chatty agent can't fill
// /run.
// openACPLog opens a chat's agent stderr log for a start at now, and returns how much it may
// still take. The log keeps the starts before, each after a line with its time, so an agent
// that was stopped can still be looked into after the chat started it again; once it holds
// MaxACPLog it moves to path.1, replacing the one there, and a new log begins.
func openACPLog(path string, now time.Time) (*os.File, int, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Size() >= agentproto.MaxACPLog {
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, 0, err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	head := fmt.Sprintf("--- agent started %s ---\n", now.UTC().Format(time.RFC3339))
	n, err := f.WriteString(head)
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, max(agentproto.MaxACPLog-int(fi.Size())-n, 0), nil
}

type cappedWriter struct {
	w    io.Writer
	left int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if c.left <= 0 {
		return n, nil
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	m, err := c.w.Write(p)
	c.left -= m
	if err != nil {
		c.left = 0
	}
	return n, nil
}
