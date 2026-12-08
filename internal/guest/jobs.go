//go:build linux

package guest

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Jobs (docs/agent-cli.md#jobs) are programs an agent starts with `studio job start`: the
// guest agent runs each as the agent user in a session and process group of its own, apart
// from the chat's agent, which may come and go meanwhile. Its output goes through a pipe to
// the guest agent, which keeps the tail in memory and the whole in a log file the agent can
// read. A job ends with its process group: when its program exits, what it left running goes
// too. Nothing starts a job again; it lives as long as the guest agent does, which kills the
// jobs of an earlier run of itself as it starts (jobPIDDir).

var (
	// jobGrace is how long a job has to exit after SIGTERM, before SIGKILL.
	jobGrace = 5 * time.Second
	// jobSettle is how long a start waits to see a job that exits at once, such as a command
	// not found, so that the agent hears of it in the reply.
	jobSettle = 500 * time.Millisecond
)

// jobPIDDir holds a record of each running job's process, so that the guest agent's next run
// ends the jobs of this one: their output had nowhere to go anymore.
const jobPIDDir = "/run/studio-agent/jobs"

// jobCommand builds a job's command; tests run it as themselves.
type jobCommand func(spec agentproto.JobStart) (*exec.Cmd, error)

// jobs supervises the computer's jobs.
type jobs struct {
	command jobCommand
	logDir  string
	pidDir  string

	mu      sync.Mutex
	changed *sync.Cond // broadcast on each change of a state
	list    []*job     // in start order: running ones, and the MaxJobsKept that ended last
}

// job is one job. The fields below spec are guarded by jobs.mu.
type job struct {
	spec agentproto.JobStart

	pid     int
	reaped  bool // its process was reaped: its PID may be another's now
	state   string
	code    int
	signal  string
	stopped bool
	err     string
	started time.Time
	ended   time.Time
	ring    []byte // the tail of its output
	total   int64  // how much it wrote in all
	done    chan struct{}
}

func newJobs(command jobCommand, logDir, pidDir string) *jobs {
	s := &jobs{command: command, logDir: logDir, pidDir: pidDir}
	s.changed = sync.NewCond(&s.mu)
	return s
}

// jobRecord is a running job's process, in pidDir.
type jobRecord struct {
	PID   int    `json:"pid"`
	Start string `json:"start"` // its start time in /proc/<pid>/stat, so a PID used again isn't taken for it
}

// endOrphans kills the process groups of the jobs an earlier run of the guest agent left.
func (s *jobs) endOrphans() {
	entries, err := os.ReadDir(s.pidDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		path := filepath.Join(s.pidDir, e.Name())
		var rec jobRecord
		if readJSONFile(path, &rec) == nil && rec.PID > 1 {
			if f, ok := procStat("/proc", rec.PID); ok && f[19] == rec.Start {
				_ = syscall.Kill(-rec.PID, syscall.SIGKILL)
			}
		}
		_ = os.Remove(path)
	}
}

func (s *jobs) record(j *job) {
	f, ok := procStat("/proc", j.pid)
	if !ok {
		return
	}
	b, _ := json.Marshal(jobRecord{PID: j.pid, Start: f[19]})
	if err := os.MkdirAll(s.pidDir, 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(s.pidDir, j.spec.ID+".json"), b, 0o600)
	}
}

// start starts spec's job. It replies once the job runs, or ended within jobSettle.
func (s *jobs) start(spec agentproto.JobStart) (agentproto.JobState, error) {
	if err := spec.Check(); err != nil {
		return agentproto.JobState{}, err
	}
	s.mu.Lock()
	running := 0
	for _, j := range s.list {
		if j.spec.ID == spec.ID {
			s.mu.Unlock()
			return agentproto.JobState{}, fmt.Errorf("job %s exists", spec.ID)
		}
		if j.state == agentproto.JobRunning {
			running++
			if j.spec.Name == spec.Name {
				s.mu.Unlock()
				return agentproto.JobState{}, fmt.Errorf("a job named %s runs already", spec.Name)
			}
		}
	}
	if running >= agentproto.MaxJobs {
		s.mu.Unlock()
		return agentproto.JobState{}, fmt.Errorf("this computer runs %d jobs, as many as it may: stop one first", agentproto.MaxJobs)
	}
	// The job holds its name while it starts.
	j := &job{spec: spec, state: agentproto.JobRunning, started: time.Now(), done: make(chan struct{})}
	s.list = append(s.list, j)
	s.mu.Unlock()

	if err := s.launch(j); err != nil {
		s.mu.Lock()
		s.list = removeJob(s.list, j)
		s.changed.Broadcast()
		s.mu.Unlock()
		return agentproto.JobState{}, err
	}
	select {
	case <-j.done:
	case <-time.After(jobSettle):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.stateLocked(), nil
}

func removeJob(list []*job, j *job) []*job {
	for i, x := range list {
		if x == j {
			return append(list[:i:i], list[i+1:]...)
		}
	}
	return list
}

// launch starts j's process and the goroutines that carry its output and wait for its exit.
func (s *jobs) launch(j *job) error {
	cmd, err := s.command(j.spec)
	if err != nil {
		return err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.Env = append(cmd.Env, "STUDIO_JOB="+j.spec.Name)
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = w, w
	var log io.WriteCloser = nopCloser{}
	if err := os.MkdirAll(s.logDir, 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(s.logDir, j.spec.Name+".log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
			log = &cappedLog{f: f, max: agentproto.JobLogMax}
		}
	}
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		log.Close()
		return fmt.Errorf("can't start it: %w", err)
	}
	w.Close()
	pid := cmd.Process.Pid
	s.mu.Lock()
	j.pid = pid
	s.mu.Unlock()
	s.record(j)

	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 32<<10)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				_, _ = log.Write(buf[:n])
				s.mu.Lock()
				j.ring = appendTail(j.ring, buf[:n], agentproto.JobRing)
				j.total += int64(n)
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		waitLeader(pid)
		s.mu.Lock()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		j.reaped = true
		s.mu.Unlock()
		code, signal := 0, ""
		if err := cmd.Wait(); err != nil {
			code = -1
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					signal = unix.SignalName(ws.Signal())
				}
			}
		}
		select {
		case <-read:
		case <-time.After(2 * time.Second): // a program that left the group holds the pipe
		}
		r.Close()
		log.Close()
		_ = os.Remove(filepath.Join(s.pidDir, j.spec.ID+".json"))
		s.mu.Lock()
		j.state, j.code, j.signal, j.ended = agentproto.JobExited, code, signal, time.Now()
		s.pruneLocked()
		s.changed.Broadcast()
		s.mu.Unlock()
		close(j.done)
	}()
	s.mu.Lock()
	s.changed.Broadcast()
	s.mu.Unlock()
	return nil
}

type nopCloser struct{}

func (nopCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopCloser) Close() error                { return nil }

// waitLeader returns once the process pid exited, without reaping it: its process group can
// still be signalled while its PID is its own.
func waitLeader(pid int) {
	var info unix.Siginfo
	for unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
	}
}

// appendTail is buf with p appended, cut to its last max bytes.
func appendTail(buf, p []byte, max int) []byte {
	buf = append(buf, p...)
	if over := len(buf) - max; over > 0 {
		buf = append(buf[:0], buf[over:]...)
	}
	return buf
}

// pruneLocked drops the jobs that ended longest ago, past MaxJobsKept.
func (s *jobs) pruneLocked() {
	ended := 0
	for _, j := range s.list {
		if j.state == agentproto.JobExited {
			ended++
		}
	}
	for i := 0; ended > agentproto.MaxJobsKept && i < len(s.list); {
		if s.list[i].state == agentproto.JobExited {
			s.list = append(s.list[:i], s.list[i+1:]...)
			ended--
			continue
		}
		i++
	}
}

func (s *jobs) findLocked(id string) *job {
	for _, j := range s.list {
		if j.spec.ID == id {
			return j
		}
	}
	return nil
}

// stop ends the job id's process group: SIGTERM, and SIGKILL after jobGrace. It returns
// once the job ended, or a while after the SIGKILL.
func (s *jobs) stop(id string) (agentproto.JobState, error) {
	s.mu.Lock()
	j := s.findLocked(id)
	if j == nil {
		s.mu.Unlock()
		return agentproto.JobState{}, fmt.Errorf("no job %s in this computer", id)
	}
	if j.state == agentproto.JobRunning && j.pid != 0 && !j.reaped {
		j.stopped = true
		pid := j.pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(jobGrace, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !j.reaped {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		})
	}
	done := j.done
	s.mu.Unlock()
	select {
	case <-done:
	case <-time.After(jobGrace + 3*time.Second):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return j.stateLocked(), nil
}

func (j *job) stateLocked() agentproto.JobState {
	st := agentproto.JobState{ID: j.spec.ID, Name: j.spec.Name, State: j.state, Code: j.code, Signal: j.signal, Stopped: j.stopped,
		Error: j.err, Started: j.started.Unix()}
	if !j.ended.IsZero() {
		st.Ended = j.ended.Unix()
	}
	return st
}

func (s *jobs) statesLocked() agentproto.JobStates {
	out := agentproto.JobStates{Jobs: []agentproto.JobState{}}
	for _, j := range s.list {
		out.Jobs = append(out.Jobs, j.stateLocked())
	}
	return out
}

func (s *jobs) states() agentproto.JobStates {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statesLocked()
}

// log is the output of the job id from byte from on, at most max bytes, as plain text.
func (s *jobs) log(id string, from int64, max int) (agentproto.JobLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.findLocked(id)
	if j == nil {
		return agentproto.JobLog{}, fmt.Errorf("no job %s in this computer", id)
	}
	if max <= 0 || max > agentproto.MaxJobLog {
		max = agentproto.MaxJobLog
	}
	first := j.total - int64(len(j.ring))
	if from < 0 {
		from = j.total - int64(max)
	}
	from = min(max64(from, first), j.total)
	to := min(j.total, from+int64(max))
	text := ansi.ReplaceAll(j.ring[from-first:to-first], nil)
	text = crlf.ReplaceAll(text, []byte("\n"))
	return agentproto.JobLog{Output: strings.ToValidUTF8(string(text), "�"), From: from, To: to, Running: j.state == agentproto.JobRunning}, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// watch writes the jobs' states to st now and on each change, until st fails or closed is
// closed.
func (s *jobs) watch(st net.Conn, closed <-chan struct{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	var last []byte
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
			continue
		}
		select {
		case <-closed:
			return nil
		default:
		}
		s.changed.Wait()
	}
}

// The streams of jobs, in the guest agent.

// jobs returns the agent's supervisor of jobs, which ends an earlier run's jobs first.
func (a *Agent) jobs() *jobs {
	a.jobOnce.Do(func() {
		a.jobSet = newJobs(a.jobCommand, agentproto.JobLogDir, jobPIDDir)
		a.jobSet.endOrphans()
	})
	return a.jobSet
}

// jobCommand runs a job as the agent user, through a login shell: a single word as a shell
// command line, more as a program and its arguments.
func (a *Agent) jobCommand(spec agentproto.JobStart) (*exec.Cmd, error) {
	var cmd *exec.Cmd
	if len(spec.Command) == 1 {
		cmd = a.command("/bin/bash", "-lc", spec.Command[0])
	} else {
		cmd = a.command("/bin/bash", append([]string{"-lc", `exec "$@"`, "bash"}, spec.Command...)...)
	}
	if spec.Dir != "" {
		if fi, err := os.Stat(spec.Dir); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("%s is no directory", spec.Dir)
		}
		cmd.Dir = spec.Dir
	}
	return cmd, nil
}

// startJob answers KindJobStart.
func (a *Agent) startJob(st net.Conn, br *bufio.Reader) error {
	var req agentproto.JobStart
	if err := readBody(br, agentproto.MaxJobCommand+(4<<10), &req); err != nil {
		return replyError(st, err)
	}
	state, err := a.jobs().start(req)
	if err != nil {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, state)
}

// stopJob answers KindJobStop.
func (a *Agent) stopJob(st net.Conn, br *bufio.Reader) error {
	var req agentproto.JobRef
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	state, err := a.jobs().stop(req.ID)
	if err != nil {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, state)
}

// jobLog answers KindJobLog.
func (a *Agent) jobLog(st net.Conn, br *bufio.Reader) error {
	var req agentproto.JobLogRequest
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	out, err := a.jobs().log(req.ID, req.From, req.Max)
	if err != nil {
		return replyError(st, err)
	}
	return agentproto.WriteJSONLine(st, out)
}

// watchJobs answers KindJobWatch.
func (a *Agent) watchJobs(st net.Conn, br *bufio.Reader) error {
	var req struct{}
	if err := readBody(br, 4<<10, &req); err != nil {
		return replyError(st, err)
	}
	closed := make(chan struct{})
	go func() {
		_, _ = br.ReadByte() // the host writes nothing more: this returns when it closes
		close(closed)
	}()
	return a.jobs().watch(st, closed)
}
