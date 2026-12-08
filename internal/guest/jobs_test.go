//go:build linux

package guest

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// testJobs supervises jobs that run as the test does, with a short grace.
func testJobs(t *testing.T) *jobs {
	t.Helper()
	oldGrace, oldSettle := jobGrace, jobSettle
	jobGrace, jobSettle = 300*time.Millisecond, 200*time.Millisecond
	dir := t.TempDir()
	s := newJobs(func(spec agentproto.JobStart) (*exec.Cmd, error) {
		if len(spec.Command) == 1 {
			return exec.Command("/bin/sh", "-c", spec.Command[0]), nil
		}
		return exec.Command(spec.Command[0], spec.Command[1:]...), nil
	}, filepath.Join(dir, "log"), filepath.Join(dir, "pid"))
	t.Cleanup(func() {
		for _, st := range s.states().Jobs {
			if st.State == agentproto.JobRunning {
				_, _ = s.stop(st.ID)
			}
		}
		jobGrace, jobSettle = oldGrace, oldSettle
	})
	return s
}

func shJob(id, name, script string) agentproto.JobStart {
	return agentproto.JobStart{ID: id, Name: name, Command: []string{script}}
}

// waitJob waits for the job's state to pass ok.
func waitJob(t *testing.T, s *jobs, id string, ok func(agentproto.JobState) bool) agentproto.JobState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last agentproto.JobState
	for time.Now().Before(deadline) {
		for _, st := range s.states().Jobs {
			if st.ID == id {
				last = st
				if ok(st) {
					return st
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s stays %+v", id, last)
	return last
}

func exited(st agentproto.JobState) bool { return st.State == agentproto.JobExited }

func TestJobOutputAndExitCode(t *testing.T) {
	s := testJobs(t)
	st, err := s.start(shJob("j1", "build", "echo one; echo two >&2; printf '\\033[31mred\\033[0m\\r\\n'; sleep 0.3; exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	if st.State != agentproto.JobRunning || st.Started == 0 {
		t.Fatalf("start = %+v", st)
	}
	st = waitJob(t, s, "j1", exited)
	if st.Code != 3 || st.Stopped || st.Ended == 0 {
		t.Fatalf("ended = %+v", st)
	}
	log, err := s.log("j1", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if log.Output != "one\ntwo\nred\n" || log.From != 0 || log.Running {
		t.Fatalf("log = %+v", log)
	}
	file, err := os.ReadFile(filepath.Join(s.logDir, "build.log"))
	if err != nil || !strings.Contains(string(file), "one\ntwo\n") {
		t.Fatalf("log file = %q, %v", file, err)
	}
	if entries, _ := os.ReadDir(s.pidDir); len(entries) != 0 {
		t.Fatalf("an ended job keeps its PID record: %v", entries)
	}
}

func TestJobExitsAtOnce(t *testing.T) {
	s := testJobs(t)
	st, err := s.start(agentproto.JobStart{ID: "j1", Name: "nope", Command: []string{"/bin/sh", "-c", "exit 127"}})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != agentproto.JobExited || st.Code != 127 {
		t.Fatalf("a job that exits at once replies %+v", st)
	}
	if _, err := s.start(agentproto.JobStart{ID: "j2", Name: "missing", Command: []string{"/no/such/program", "x"}}); err == nil {
		t.Fatal("a program that can't start is no error")
	}
	for _, st := range s.states().Jobs {
		if st.ID == "j2" {
			t.Fatalf("a job that didn't start stays listed: %+v", st)
		}
	}
}

func TestJobLogOffsets(t *testing.T) {
	s := testJobs(t)
	if _, err := s.start(shJob("j1", "count", "for i in 1 2 3 4 5; do echo line$i; done; sleep 5")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var all agentproto.JobLog
	for time.Now().Before(deadline) {
		all, _ = s.log("j1", 0, 0)
		if strings.Count(all.Output, "\n") == 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !all.Running || all.To != int64(len(all.Output)) {
		t.Fatalf("log = %+v", all)
	}
	next, _ := s.log("j1", 12, 6)
	if next.Output != "line3\n" || next.From != 12 || next.To != 18 {
		t.Fatalf("a piece of the log = %+v", next)
	}
	tail, _ := s.log("j1", -1, 6)
	if tail.Output != "line5\n" {
		t.Fatalf("the tail = %+v", tail)
	}
	none, _ := s.log("j1", all.To, 0)
	if none.Output != "" || none.From != all.To {
		t.Fatalf("past the end = %+v", none)
	}
}

func TestJobRingKeepsTheTail(t *testing.T) {
	s := testJobs(t)
	// Twice the ring, in 1 KB lines.
	n := 2 * agentproto.JobRing / 1024
	script := "i=0; while [ $i -lt " + strconv.Itoa(n) + " ]; do printf '%01023d\\n' $i; i=$((i+1)); done"
	if _, err := s.start(shJob("j1", "loud", script)); err != nil {
		t.Fatal(err)
	}
	waitJob(t, s, "j1", exited)
	log, _ := s.log("j1", 0, agentproto.MaxJobLog)
	if log.From != int64(agentproto.JobRing) {
		t.Fatalf("the log starts at %d, not at what the ring keeps", log.From)
	}
	tail, _ := s.log("j1", -1, 0)
	if tail.To != int64(2*agentproto.JobRing) || !strings.HasSuffix(tail.Output, strconv.Itoa(n-1)+"\n") {
		t.Fatalf("tail ends at %d: %q", tail.To, tail.Output[len(tail.Output)-20:])
	}
}

func TestJobStopEndsItsGroup(t *testing.T) {
	s := testJobs(t)
	// The job leaves a child behind that ignores SIGTERM: the group's SIGKILL ends it too.
	pidFile := filepath.Join(t.TempDir(), "child")
	script := "sh -c 'trap \"\" TERM; echo $$ > " + pidFile + "; while :; do sleep 0.05; done' & wait"
	if _, err := s.start(shJob("j1", "dev", script)); err != nil {
		t.Fatal(err)
	}
	var child int
	deadline := time.Now().Add(5 * time.Second)
	for child == 0 && time.Now().Before(deadline) {
		b, _ := os.ReadFile(pidFile)
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the job's child never started")
	}
	st, err := s.stop("j1")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != agentproto.JobExited || !st.Stopped {
		t.Fatalf("stopped = %+v", st)
	}
	deadline = time.Now().Add(5 * time.Second)
	for syscall.Kill(child, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if syscall.Kill(child, 0) == nil {
		t.Fatalf("the job's child %d outlived the job", child)
	}
	// Stopping an ended job is no error.
	if st, err := s.stop("j1"); err != nil || st.State != agentproto.JobExited {
		t.Fatalf("stop again = %+v, %v", st, err)
	}
	if _, err := s.stop("nope"); err == nil {
		t.Fatal("stopping an unknown job is no error")
	}
}

func TestJobExitEndsWhatItLeft(t *testing.T) {
	s := testJobs(t)
	pidFile := filepath.Join(t.TempDir(), "child")
	script := "sh -c 'echo $$ > " + pidFile + "; exec sleep 60' & sleep 0.3; exit 0"
	if _, err := s.start(shJob("j1", "leaver", script)); err != nil {
		t.Fatal(err)
	}
	st := waitJob(t, s, "j1", exited)
	if st.Code != 0 || st.Stopped {
		t.Fatalf("ended = %+v", st)
	}
	b, _ := os.ReadFile(pidFile)
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(5 * time.Second)
	for child != 0 && syscall.Kill(child, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 || syscall.Kill(child, 0) == nil {
		t.Fatalf("what the job left running (%d) outlived it", child)
	}
}

func TestJobNames(t *testing.T) {
	s := testJobs(t)
	if _, err := s.start(shJob("j1", "dev", "sleep 5")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.start(shJob("j2", "dev", "sleep 5")); err == nil {
		t.Fatal("two running jobs share a name")
	}
	if _, err := s.start(shJob("j1", "other", "sleep 5")); err == nil {
		t.Fatal("two jobs share an ID")
	}
	if _, err := s.start(shJob("j3", "../x", "true")); err == nil {
		t.Fatal("a name with a slash starts")
	}
	if _, err := s.stop("j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.start(shJob("j4", "dev", "sleep 5")); err != nil {
		t.Fatalf("an ended job's name can't be used again: %v", err)
	}
}

func TestJobsKeepTheLastEnded(t *testing.T) {
	s := testJobs(t)
	for i := range agentproto.MaxJobsKept + 3 {
		id := "j" + strconv.Itoa(i)
		if _, err := s.start(shJob(id, id, "true")); err != nil {
			t.Fatal(err)
		}
		waitJob(t, s, id, exited)
	}
	list := s.states().Jobs
	if len(list) != agentproto.MaxJobsKept || list[0].ID != "j3" {
		t.Fatalf("kept %d jobs, from %s", len(list), list[0].ID)
	}
}

func TestJobOrphansEnd(t *testing.T) {
	s := testJobs(t)
	if _, err := s.start(shJob("j1", "orphan", "sleep 60")); err != nil {
		t.Fatal(err)
	}
	st := waitJob(t, s, "j1", func(st agentproto.JobState) bool { return st.State == agentproto.JobRunning })
	_ = st
	s.mu.Lock()
	pid := s.list[0].pid
	s.mu.Unlock()
	if _, err := os.Stat(filepath.Join(s.pidDir, "j1.json")); err != nil {
		t.Fatalf("a running job has no PID record: %v", err)
	}
	// A record whose PID now names another process is left alone.
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer other.Process.Kill()
	b, _ := json.Marshal(jobRecord{PID: other.Process.Pid, Start: "1"})
	if err := os.WriteFile(filepath.Join(s.pidDir, "j2.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}

	// The guest agent's next run.
	next := newJobs(s.command, s.logDir, s.pidDir)
	next.endOrphans()
	st = waitJob(t, s, "j1", exited)
	if st.Code != -1 || st.Signal != "SIGKILL" {
		t.Fatalf("the orphan ended %+v", st)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatal("the orphan still runs")
	}
	if syscall.Kill(other.Process.Pid, 0) != nil {
		t.Fatal("a process whose PID a record names was killed")
	}
	if entries, _ := os.ReadDir(s.pidDir); len(entries) != 0 {
		t.Fatalf("records stay: %v", entries)
	}
}

func TestJobWatch(t *testing.T) {
	s := testJobs(t)
	host, guest := net.Pipe()
	closed := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.watch(guest, closed) }()
	br := bufio.NewReader(host)
	next := func() agentproto.JobStates {
		t.Helper()
		host.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var out agentproto.JobStates
		if err := json.Unmarshal(line, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if first := next(); len(first.Jobs) != 0 || first.Clock == 0 {
		t.Fatalf("first line = %+v", first)
	}
	go func() { _, _ = s.start(shJob("j1", "short", "sleep 0.2; exit 4")) }()
	var last agentproto.JobStates
	for range 5 {
		last = next()
		if len(last.Jobs) == 1 && last.Jobs[0].State == agentproto.JobExited {
			break
		}
	}
	if len(last.Jobs) != 1 || last.Jobs[0].Code != 4 {
		t.Fatalf("watch saw %+v", last)
	}
	close(closed)
	host.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch didn't end")
	}
}

func TestJobName(t *testing.T) {
	for _, c := range []struct {
		command []string
		want    string
	}{
		{[]string{"npm", "run", "dev"}, "npm"},
		{[]string{"/usr/bin/python3", "-m", "http.server"}, "python3"},
		{[]string{"pnpm dev --port 3000"}, "pnpm"},
		{[]string{"./.hidden"}, "hidden"},
		{[]string{"$(echo)"}, "echo"},
		{[]string{"!!"}, "job"},
	} {
		if got := agentproto.JobName(c.command); got != c.want {
			t.Errorf("JobName(%q) = %q, want %q", c.command, got, c.want)
		}
	}
}
