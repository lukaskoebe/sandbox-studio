//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// Jobs (docs/agent-cli.md#jobs) in the fake guest run nowhere: a started job writes a line or
// two and runs until Studio stops it or a test ends it (ExitJob). A command whose first word is
// "false" exits at once with code 1, as a program that doesn't start does. A boot starts with
// none, as a real VM does.

type fakeJob struct {
	agentproto.JobState
	output string
}

// JobStarts says what a started job writes first.
func jobStartOutput(req agentproto.JobStart) string {
	return fmt.Sprintf("> %s\nStarting %s\nReady in 412 ms\n", strings.Join(req.Command, " "), req.Name)
}

func (g *Guest) serveJobStart(st net.Conn, br *bufio.Reader) error {
	var req agentproto.JobStart
	if err := agentproto.ReadJSONLineLimit(br, &req, 64<<10); err != nil {
		return err
	}
	if err := req.Check(); err != nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: err.Error()})
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	running := 0
	for _, j := range g.jobs {
		if j.ID == req.ID {
			return agentproto.WriteJSONLine(st, agentproto.Error{Error: "job " + req.ID + " exists"})
		}
		if j.State == agentproto.JobRunning {
			running++
			if j.Name == req.Name {
				return agentproto.WriteJSONLine(st, agentproto.Error{Error: "a job named " + req.Name + " runs"})
			}
		}
	}
	if running >= agentproto.MaxJobs {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: "too many jobs"})
	}
	now := time.Now().Unix()
	j := &fakeJob{JobState: agentproto.JobState{ID: req.ID, Name: req.Name, State: agentproto.JobRunning, Started: now}, output: jobStartOutput(req)}
	if f := strings.Fields(req.Command[0]); len(f) > 0 && f[0] == "false" {
		j.State, j.Code, j.Ended = agentproto.JobExited, 1, now
		j.output += "Error: it didn't start\n"
	}
	g.jobs = append(g.jobs, j)
	g.jobsChangedLocked()
	return agentproto.WriteJSONLine(st, j.JobState)
}

func (g *Guest) serveJobStop(st net.Conn, br *bufio.Reader) error {
	var req agentproto.JobRef
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	j := g.jobLocked(req.ID)
	if j == nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: fmt.Sprintf("no job %s in this computer", req.ID)})
	}
	if j.State == agentproto.JobRunning {
		j.State, j.Code, j.Signal, j.Stopped, j.Ended = agentproto.JobExited, -1, "SIGTERM", true, time.Now().Unix()
		j.output += "Stopping\n"
		g.jobsChangedLocked()
	}
	return agentproto.WriteJSONLine(st, j.JobState)
}

func (g *Guest) serveJobLog(st net.Conn, br *bufio.Reader) error {
	var req agentproto.JobLogRequest
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	g.mu.Lock()
	j := g.jobLocked(req.ID)
	var out string
	var running bool
	if j != nil {
		out, running = j.output, j.State == agentproto.JobRunning
	}
	g.mu.Unlock()
	if j == nil {
		return agentproto.WriteJSONLine(st, agentproto.Error{Error: fmt.Sprintf("no job %s in this computer", req.ID)})
	}
	max := req.Max
	if max <= 0 || max > agentproto.MaxJobLog {
		max = agentproto.MaxJobLog
	}
	total := int64(len(out))
	from := req.From
	if from < 0 {
		from = max64(0, total-int64(max))
	}
	from = min(from, total)
	to := min(total, from+int64(max))
	return agentproto.WriteJSONLine(st, agentproto.JobLog{Output: out[from:to], From: from, To: to, Running: running})
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (g *Guest) serveJobWatch(st net.Conn, br *bufio.Reader) error {
	var req struct{}
	if err := agentproto.ReadJSONLineLimit(br, &req, 4<<10); err != nil {
		return err
	}
	wake := make(chan struct{}, 1)
	closed := make(chan struct{})
	go func() {
		_, _ = br.ReadByte()
		close(closed)
	}()
	g.mu.Lock()
	g.jobWatches = append(g.jobWatches, wake)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.jobWatches = slices.DeleteFunc(g.jobWatches, func(w chan struct{}) bool { return w == wake })
		g.mu.Unlock()
	}()
	wake <- struct{}{}
	var last string
	for {
		select {
		case <-closed:
			return nil
		case <-wake:
		}
		g.mu.Lock()
		states := agentproto.JobStates{Jobs: []agentproto.JobState{}}
		for _, j := range g.jobs {
			states.Jobs = append(states.Jobs, j.JobState)
		}
		g.mu.Unlock()
		line, _ := json.Marshal(states)
		if string(line) == last {
			continue
		}
		last = string(line)
		states.Clock = time.Now().Unix()
		if err := agentproto.WriteJSONLine(st, states); err != nil {
			return err
		}
	}
}

func (g *Guest) jobLocked(id string) *fakeJob {
	for _, j := range g.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// jobsChangedLocked wakes the job watches.
func (g *Guest) jobsChangedLocked() {
	for _, w := range g.jobWatches {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// ExitJob ends the running job name by itself with code, after it wrote output.
func (g *Guest) ExitJob(name string, code int, output string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, j := range g.jobs {
		if j.Name == name && j.State == agentproto.JobRunning {
			j.output += output
			j.State, j.Code, j.Ended = agentproto.JobExited, code, time.Now().Unix()
			g.jobsChangedLocked()
			return nil
		}
	}
	return fmt.Errorf("no job %s runs", name)
}

// WriteJob adds output to the running job name.
func (g *Guest) WriteJob(name, output string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, j := range g.jobs {
		if j.Name == name && j.State == agentproto.JobRunning {
			j.output += output
			return nil
		}
	}
	return fmt.Errorf("no job %s runs", name)
}

// NotifyACP sends a session update to the chat's scripted agent, as its harness does on its
// own, such as a background task that started or ended.
func (g *Guest) NotifyACP(chat string, update json.RawMessage) error {
	g.mu.Lock()
	var p *acpProcess
	for _, a := range g.acp {
		if a.start.Chat == chat {
			p = a
		}
	}
	g.mu.Unlock()
	if p == nil {
		return fmt.Errorf("no agent runs for chat %s", chat)
	}
	p.agent.Notify(update)
	return nil
}
