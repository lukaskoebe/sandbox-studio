// Package jobs records the jobs agents start with `studio job start` (docs/agent-cli.md#jobs):
// long-running programs, such as a dev server, that the guest agent runs apart from the chat's
// agent. The guest runs them and keeps their output; Studio keeps a row per job, follows each
// computer's jobs while its guest agent is connected, and tells the chat that started a job
// when it exits.
//
// A job lives as long as its computer's guest agent: when the computer stops, its jobs end. A
// Studio restart leaves them running, as it leaves computers running: on connecting again,
// the guest lists what still runs and what exited meanwhile, and the rows catch up. One with a
// restart policy starts again as a new run, with its computer or after it exited (restart.go).
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// KindEnded is the card on Home for a job whose end no chat could hear of: one started from a
// terminal, or whose chat is gone. One card per computer gathers them until the user saw it.
const KindEnded = "job.ended"

const (
	homeSubject = "news"
	maxHomeNews = 20
	// keepFor is how long ended jobs stay listed in Studio.
	keepFor = 7 * 24 * time.Hour
	// recent is how long `studio job list` and the lists show an ended job.
	recent = 24 * time.Hour
	// tailBytes is how much of a job's output its news carries, its last lines.
	tailBytes = 3000
	tailLines = 30
	// sweepEvery is how often running jobs are checked against their computers.
	sweepEvery = time.Minute
	// stopCauseWait bounds how long ending a stopped computer's jobs waits to hear why it stopped.
	stopCauseWait = 5 * time.Second
)

// Guest runs jobs in computers (agentchan.Hub).
type Guest interface {
	StartJob(ctx context.Context, id string, req agentproto.JobStart) (agentproto.JobState, error)
	StopJob(ctx context.Context, id, job string) (agentproto.JobState, error)
	JobLog(ctx context.Context, id string, req agentproto.JobLogRequest) (agentproto.JobLog, error)
	WatchJobs(ctx context.Context, id string, each func(agentproto.JobStates)) error
}

// Messenger writes a job's news into the chat that started it: after the turn that runs,
// starting the computer if it is off.
type Messenger interface {
	SendJobNews(ctx context.Context, env, chatID, text string, from chat.FromJob, steer bool) error
}

// Markers leave a line in a chat (chat.Service).
type Markers interface {
	AddJobMarker(ctx context.Context, envID, chatID string, m chat.JobMarker) error
}

// Service is the jobs integration.
type Service struct {
	Store *store.Store
	Guest Guest
	Bus   *events.Bus
	Log   *slog.Logger
	Chats Markers
	// Stopped says whether a computer is stopped, so that its running jobs ended.
	Stopped func(ctx context.Context, envID, id string) (bool, error)
	// StopCause says why a computer stopped, waiting up to wait to know (sandboxes.Manager):
	// "unexpected" for a stop Studio didn't make, which the jobs' end says. Nil: never.
	StopCause func(ctx context.Context, id string, wait time.Duration) string

	mu        sync.Mutex
	ctx       context.Context
	messenger Messenger
	watches   map[string]*watch
	starting  map[string]bool      // the jobs a start is under way for, which the guest may not list yet
	stopping  map[string]string    // the jobs a stop is under way for, and who stops them
	sending   map[string]bool      // the jobs whose news goes now
	resuming  map[string]bool      // the ended jobs that start again now, or at their RetryAt
	noted     map[string]time.Time // when a chat last had a line for a job that started again, by series
	checking  map[string]int       // the computers checkLater checks, and the checks asked meanwhile
	home      sync.Mutex           // the Home cards' payloads
	wg        sync.WaitGroup
}

// watch follows one computer's jobs.
type watch struct {
	cancel context.CancelFunc
	last   *agentproto.JobStates // the guest's latest list; s.mu guards it
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// SetMessenger sets what writes news into chats, once the API server exists.
func (s *Service) SetMessenger(m Messenger) {
	s.mu.Lock()
	s.messenger = m
	s.mu.Unlock()
}

func (s *Service) getMessenger() Messenger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messenger
}

func (s *Service) ID() string                    { return "jobs" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }

func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: KindEnded, Decide: s.decideEnded}}
}

func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{
		{Def: agentcall.JobStartCall, Handle: s.toolStart},
		{Def: agentcall.JobListCall, Handle: s.toolList},
		{Def: agentcall.JobLogsCall, Handle: s.toolLogs},
		{Def: agentcall.JobStopCall, Handle: s.toolStop},
		{Def: agentcall.JobRestartCall, Handle: s.toolRestart},
	}
}

func (s *Service) Jobs() []integrations.Job {
	return []integrations.Job{
		{Name: "jobs-sweep", Every: sweepEvery, Run: s.sweep},
		{Name: "jobs-prune", Every: time.Hour, Run: func(ctx context.Context) error { return s.Store.PruneJobs(ctx, time.Now().Add(-keepFor)) }},
	}
}

// Start begins following computers: the jobs of computers that stopped while Studio didn't run
// end, news that didn't go before goes, and each computer that stops ends its jobs. Connected
// follows a computer's guest. It returns at once.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	s.wg.Go(func() {
		if err := s.sweep(ctx); err != nil && ctx.Err() == nil {
			s.log().Warn("jobs: checking computers' jobs", "err", err)
		}
		s.resendNews(ctx)
	})
	if s.Bus != nil {
		// Subscribed here, not in the goroutine: a computer that stops right after Start is heard.
		ch, stop := s.Bus.Subscribe()
		s.wg.Go(func() { s.follow(ctx, ch, stop) })
	}
}

// Wait returns once the service's goroutines ended, after Start's context did.
func (s *Service) Wait() { s.wg.Wait() }

// follow ends the jobs of computers as they stop.
func (s *Service) follow(ctx context.Context, ch <-chan events.Event, stop func()) {
	for first := true; ctx.Err() == nil; first = false {
		if !first {
			ch, stop = s.Bus.Subscribe()
		}
		for open := true; open; {
			select {
			case <-ctx.Done():
				stop()
				return
			case e, ok := <-ch:
				if !ok {
					open = false // dropped for falling behind: subscribe again, and look at all
					break
				}
				if e.Topic == events.TopicSandboxes && e.ID != "" {
					s.checkLater(ctx, e.EnvironmentID, e.ID)
				}
			}
		}
		stop()
		_ = s.sweep(ctx)
	}
}

// sweep ends the running jobs of computers that stopped.
func (s *Service) sweep(ctx context.Context) error {
	running, err := s.Store.RunningJobs(ctx, "")
	if err != nil {
		return err
	}
	// At once: each may wait to hear why its computer stopped.
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for _, j := range running {
		if !seen[j.SandboxID] {
			seen[j.SandboxID] = true
			wg.Go(func() { s.checkComputer(ctx, j.EnvironmentID, j.SandboxID) })
		}
	}
	wg.Wait()
	return nil
}

// checkLater runs checkComputer for follow in a goroutine, one at a time for a computer, again
// when it was asked again meanwhile: waiting to hear why one computer stopped holds up neither
// the events nor the other computers.
func (s *Service) checkLater(ctx context.Context, envID, id string) {
	s.mu.Lock()
	if s.checking == nil {
		s.checking = map[string]int{}
	}
	s.checking[id]++
	again := s.checking[id] > 1
	s.mu.Unlock()
	if again {
		return
	}
	s.wg.Go(func() {
		for {
			s.checkComputer(ctx, envID, id)
			s.mu.Lock()
			if s.checking[id] == 1 || ctx.Err() != nil {
				delete(s.checking, id)
				s.mu.Unlock()
				return
			}
			s.checking[id] = 1
			s.mu.Unlock()
		}
	})
}

// checkComputer ends the running jobs of a computer that stopped, or was deleted.
func (s *Service) checkComputer(ctx context.Context, envID, sandboxID string) {
	if s.Stopped == nil {
		return
	}
	running, err := s.Store.RunningJobs(ctx, sandboxID)
	if err != nil || len(running) == 0 {
		return
	}
	stopped, err := s.Stopped(ctx, envID, sandboxID)
	if errors.Is(err, store.ErrNotFound) {
		stopped, err = true, nil
	}
	if err != nil || !stopped {
		return
	}
	why := store.JobEndComputer
	if s.StopCause != nil {
		switch s.StopCause(ctx, sandboxID, stopCauseWait) {
		case "unexpected":
			why = store.JobEndUnexpected
		case "memory":
			why = store.JobEndMemory
		}
	}
	for _, j := range running {
		news := store.JobNewsNone
		if j.ChatID != "" && !j.Quiet && !j.OnDemand {
			news = store.JobNewsLater // unless it starts again by itself (planRestart)
		}
		s.finish(ctx, j, store.JobEnd{State: store.JobEnded, EndReason: why, News: news, At: time.Now()}, true)
	}
}

// Connected follows the jobs of a computer whose guest agent just connected: the guest lists
// what runs and what ended, which the rows catch up with, and then each change. It returns at
// once.
func (s *Service) Connected(id string) {
	s.mu.Lock()
	base := s.ctx
	s.mu.Unlock()
	if base == nil {
		return
	}
	sb, err := s.Store.LookupSandbox(base, id)
	if err != nil || sb.Kind != "" || sb.BuildJobID != "" {
		return // only agents' computers run jobs
	}
	ctx, cancel := context.WithCancel(base)
	w := &watch{cancel: cancel}
	s.mu.Lock()
	if s.watches == nil {
		s.watches = map[string]*watch{}
	}
	if old := s.watches[id]; old != nil {
		old.cancel()
	}
	s.watches[id] = w
	s.mu.Unlock()
	s.wg.Go(func() {
		defer cancel()
		first := true
		err := s.Guest.WatchJobs(ctx, id, func(st agentproto.JobStates) {
			s.mu.Lock()
			w.last = &st
			s.mu.Unlock()
			s.reconcile(ctx, id, st, first)
			if first {
				s.wg.Go(func() {
					s.startWaiting(ctx, id)
					s.tellBack(ctx, id)
				})
			}
			first = false
		})
		gone := ctx.Err() != nil
		cancel() // before its jobs end below: startWaiting leaves them for the next connection
		s.mu.Lock()
		if s.watches[id] == w {
			delete(s.watches, id)
		}
		s.mu.Unlock()
		if err != nil && !gone && first && unknownKind(err) {
			s.log().Debug("jobs: the computer's guest agent predates jobs", "sandbox", id)
		}
		if base.Err() == nil {
			s.checkComputer(base, sb.EnvironmentID, id)
		}
	})
}

// unknownKind is a guest agent's refusal of a stream kind it doesn't know.
func unknownKind(err error) bool { return strings.Contains(err.Error(), "unknown stream kind") }

// reconcile brings the computer's running jobs in line with what its guest lists. A job the
// guest no longer knows ended with it: full is the first list of a connection, which has every
// job the guest knew when it wrote it. The list may be older than a job started meanwhile, so
// one missing from it is asked about before it counts as gone.
func (s *Service) reconcile(ctx context.Context, sandboxID string, list agentproto.JobStates, full bool) {
	running, err := s.Store.RunningJobs(ctx, sandboxID)
	if err != nil {
		s.log().Warn("jobs: reading a computer's jobs", "sandbox", sandboxID, "err", err)
		return
	}
	byID := map[string]agentproto.JobState{}
	for _, st := range list.Jobs {
		byID[st.ID] = st
	}
	mine := map[string]bool{}
	for _, j := range running {
		mine[j.ID] = true
		if s.isStarting(j.ID) {
			continue
		}
		st, ok := byID[j.ID]
		switch {
		case !ok && full:
			if s.unknown(ctx, sandboxID, j.ID) {
				s.finish(ctx, j, store.JobEnd{State: store.JobEnded, EndReason: store.JobEndGone, At: time.Now()}, true)
			}
		case ok && st.State == agentproto.JobExited:
			s.ended(ctx, j, st)
		}
	}
	// A job the guest runs that Studio has no running row for isn't one Studio shows: one from
	// a copy of another computer, or that Studio thought ended. It stops. A job is recorded
	// before it starts, so one started since the rows were read has its row now.
	var stray []agentproto.JobState
	for _, st := range list.Jobs {
		if st.State == agentproto.JobRunning && !mine[st.ID] && !s.isStarting(st.ID) {
			stray = append(stray, st)
		}
	}
	if len(stray) == 0 {
		return
	}
	if running, err = s.Store.RunningJobs(ctx, sandboxID); err != nil {
		return
	}
	for _, j := range running {
		mine[j.ID] = true
	}
	for _, st := range stray {
		if mine[st.ID] {
			continue
		}
		s.wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if _, err := s.Guest.StopJob(ctx, sandboxID, st.ID); err != nil {
				s.log().Debug("jobs: stopping a job Studio doesn't show", "sandbox", sandboxID, "job", st.ID, "err", err)
			}
		})
	}
}

// unknown asks the computer's guest whether it knows the job: only its "no job" answer says
// no.
func (s *Service) unknown(ctx context.Context, sandboxID, id string) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := s.Guest.JobLog(ctx, sandboxID, agentproto.JobLogRequest{ID: id, From: -1, Max: 1})
	return err != nil && strings.Contains(err.Error(), "no job ")
}

// recheck reconciles a computer's jobs with the guest's latest list again: a job that ended
// while it was starting was left for later.
func (s *Service) recheck(ctx context.Context, sandboxID string) {
	s.mu.Lock()
	var last *agentproto.JobStates
	if w := s.watches[sandboxID]; w != nil {
		last = w.last
	}
	s.mu.Unlock()
	if last != nil {
		s.reconcile(ctx, sandboxID, *last, false)
	}
}

func (s *Service) isStarting(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starting[id]
}

// ended records how a job ended as its guest says: stopped, if Studio stopped it, else exited.
func (s *Service) ended(ctx context.Context, j store.Job, st agentproto.JobState) {
	e := store.JobEnd{At: time.Now()}
	if st.Ended != 0 && st.Ended <= e.At.Unix() {
		e.At = time.Unix(st.Ended, 0)
	}
	s.mu.Lock()
	by, stopping := s.stopping[j.ID]
	s.mu.Unlock()
	switch {
	case stopping || st.Stopped:
		e.State, e.StoppedBy, e.News = store.JobStopped, by, store.JobNewsNone
		if e.StoppedBy == "" {
			e.StoppedBy = store.JobByUser
		}
	default:
		e.State, e.ExitCode, e.Signal = store.JobExited, st.Code, st.Signal
		if j.Quiet {
			e.News = store.JobNewsNone
		}
	}
	s.finish(ctx, j, e, e.State == store.JobExited)
}

// finish ends a running job's row, once: the chat that started it gets a line, or its news.
// again lets the job's restart policy start it again, which then tells its chat no news.
func (s *Service) finish(ctx context.Context, j store.Job, e store.JobEnd, again bool) {
	e.Attempt = j.Attempt
	if again {
		s.planRestart(j, &e)
	}
	ok, err := s.Store.EndJob(ctx, j.ID, e)
	if err != nil {
		s.log().Warn("jobs: recording a job's end", "job", j.ID, "err", err)
		return
	}
	if !ok {
		return
	}
	j.State, j.ExitCode, j.Signal, j.StoppedBy, j.EndReason, j.News, j.EndedAt = e.State, e.ExitCode, e.Signal, e.StoppedBy, e.EndReason, e.News, e.At
	j.Attempt, j.Waits, j.RetryAt = e.Attempt, e.Waits, e.RetryAt
	s.publish(j)
	if e.Waits == store.JobWaitsRetry {
		s.retryLater(j)
		if !s.noteRestart(j) {
			return
		}
	}
	if e.News == "" {
		s.wg.Go(func() { s.deliver(j, "") })
		return
	}
	s.mark(ctx, j)
}

// mark leaves a line in the job's chat for its end.
func (s *Service) mark(ctx context.Context, j store.Job) {
	if j.ChatID == "" || s.Chats == nil || j.OnDemand && j.State != store.JobExited {
		return // an app the user opens and leaves starts and stops many times
	}
	m := chat.JobMarker{ID: j.ID, Name: j.Name, State: j.State, Code: j.ExitCode, Signal: j.Signal, StoppedBy: j.StoppedBy, EndReason: j.EndReason, Again: j.Waits == store.JobWaitsComputer,
		Seconds: int64(max(0, j.EndedAt.Sub(j.StartedAt).Seconds()))}
	if j.Waits == store.JobWaitsRetry {
		m.Attempt, m.Retries = j.Attempt+1, j.MaxRetries
	}
	if err := s.Chats.AddJobMarker(ctx, j.EnvironmentID, j.ChatID, m); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log().Warn("jobs: noting a job's end in its chat", "job", j.ID, "chat", j.ChatID, "err", err)
	}
}

func (s *Service) publish(j store.Job) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicJobs, EnvironmentID: j.EnvironmentID, ID: j.ChatID, SandboxID: j.SandboxID})
	}
}

// --- starting and stopping --------------------------------------------------------------

// ErrNotRunning is a stop of a job that ended already.
var ErrNotRunning = errors.New("the job doesn't run")

// errNameTaken is a start under the name of a job that runs.
var errNameTaken = errors.New("the job's name is taken")

// refusedStart is what a computer's guest agent answered to a start, as it came.
type refusedStart struct{ error }

func (e refusedStart) Unwrap() error { return e.error }

// StartApp starts j, the program of an app, as the job name. The job's restart policy and its
// chat take it from there, also when it exits at once.
func (s *Service) StartApp(ctx context.Context, j store.Job, name string) (store.Job, error) {
	if j.ID == "" {
		j.ID = store.NewID()
	}
	j, err := s.start(ctx, j, name, false)
	if refused, ok := errors.AsType[refusedStart](err); ok {
		return j, guestError(refused.error)
	}
	if errors.Is(err, errNameTaken) {
		return j, nil // one runs: its agent started it meanwhile
	}
	return j, err
}

// launch starts j for an agent or the user, who read how that went in its result. name is the
// one asked for, or "" for one made from the command.
func (s *Service) launch(ctx context.Context, j store.Job, name string) (store.Job, error) {
	j, err := s.start(ctx, j, name, true)
	if refused, ok := errors.AsType[refusedStart](err); ok {
		return j, guestError(refused.error)
	}
	if errors.Is(err, errNameTaken) {
		return j, integrations.ToolError("a job named %s runs already: `studio job restart %s` starts it again, or give another --name", name, name)
	}
	return j, err
}

// start picks j's name, records it and starts it in its computer. answered says that its
// caller tells the job's agent of one that exits at once; else its chat hears of it.
func (s *Service) start(ctx context.Context, j store.Job, name string, answered bool) (store.Job, error) {
	if err := agentproto.CheckJobCommand(j.Command, j.Dir); err != nil {
		return j, integrations.ToolError("%s", upperFirst(err.Error()))
	}
	if name != "" && !agentproto.ValidJobName(name) {
		return j, integrations.ToolError("%q is no job name: use letters, digits, dot, dash and underscore, up to %d", name, agentproto.MaxJobName)
	}
	s.mu.Lock()
	running, err := s.Store.RunningJobs(ctx, j.SandboxID)
	if err != nil {
		s.mu.Unlock()
		return j, err
	}
	taken := map[string]bool{}
	for _, r := range running {
		taken[r.Name] = true
	}
	for id := range s.starting {
		if r, err := s.Store.Job(ctx, j.EnvironmentID, id); err == nil {
			taken[r.Name] = true
		}
	}
	if len(running) >= agentproto.MaxJobs {
		s.mu.Unlock()
		return j, integrations.ToolError("this computer runs %d jobs, as many as it may: stop one first", agentproto.MaxJobs)
	}
	switch {
	case name != "" && taken[name]:
		s.mu.Unlock()
		return j, errNameTaken
	case name == "":
		base := agentproto.JobName(j.Command)
		name = base
		for n := 2; taken[name]; n++ {
			suffix := fmt.Sprintf("-%d", n)
			name = base[:min(len(base), agentproto.MaxJobName-len(suffix))] + suffix
		}
	}
	j.Name, j.State, j.StartedAt = name, store.JobRunning, time.Now()
	if j.Restarts() && j.SeriesID == "" {
		j.SeriesID = j.ID
	}
	if err := s.Store.CreateJob(ctx, j); err != nil {
		s.mu.Unlock()
		return j, err
	}
	if s.starting == nil {
		s.starting = map[string]bool{}
	}
	s.starting[j.ID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.starting, j.ID)
		s.mu.Unlock()
		s.recheck(context.WithoutCancel(ctx), j.SandboxID)
	}()

	st, err := s.Guest.StartJob(ctx, j.SandboxID, agentproto.JobStart{ID: j.ID, Name: j.Name, Command: j.Command, Dir: j.Dir})
	if err != nil {
		if derr := s.Store.DeleteJob(context.WithoutCancel(ctx), j.ID); derr != nil {
			s.log().Warn("jobs: forgetting a job that didn't start", "job", j.ID, "err", derr)
		}
		return j, refusedStart{err}
	}
	s.publish(j)
	if st.State == agentproto.JobExited {
		e := store.JobEnd{State: store.JobExited, ExitCode: st.Code, Signal: st.Signal, At: time.Now()}
		if answered || j.Quiet {
			e.News = store.JobNewsNone // its agent reads it in the reply, so its chat gets a line only
		}
		// One its agent started that exits at once didn't start: its agent mends the command.
		s.finish(ctx, j, e, !answered)
		j.State, j.ExitCode, j.Signal, j.News, j.EndedAt = e.State, e.ExitCode, e.Signal, e.News, e.At
	}
	return j, nil
}

// guestError is a guest's refusal as the agent and the user read it.
func guestError(err error) error {
	switch {
	case errors.Is(err, agentchan.ErrNotConnected):
		return integrations.ToolError("the computer's agent isn't connected; is the computer running?")
	case unknownKind(err):
		return integrations.ToolError("this computer's agent is older than jobs: restart the computer to update it")
	}
	return integrations.ToolError("%s", upperFirst(err.Error()))
}

// Stop stops a running job, by whom (store.JobByUser or store.JobByAgent), and returns it as it
// ended. One that ended and waits to start again no longer does.
func (s *Service) Stop(ctx context.Context, j store.Job, by string) (store.Job, error) {
	if j.Running() {
		var err error
		if j, err = s.stop(ctx, j, by); err != nil {
			return j, err
		}
	}
	if j.Waiting() {
		if _, err := s.Store.DropJobWait(ctx, j.ID); err != nil {
			return j, err
		}
		j.Waits, j.RetryAt = "", time.Time{}
		s.publish(j)
	}
	return j, nil
}

func (s *Service) stop(ctx context.Context, j store.Job, by string) (store.Job, error) {
	s.mu.Lock()
	if s.stopping == nil {
		s.stopping = map[string]string{}
	}
	s.stopping[j.ID] = by
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.stopping, j.ID)
		s.mu.Unlock()
	}()
	st, err := s.Guest.StopJob(ctx, j.SandboxID, j.ID)
	switch {
	case err == nil && st.State == agentproto.JobExited:
		st.Stopped = true
		s.ended(ctx, j, st)
	case err == nil:
		return j, integrations.ToolError("the job didn't end in time; its computer's agent keeps at it")
	case errors.Is(err, agentchan.ErrNotConnected):
		s.checkComputer(ctx, j.EnvironmentID, j.SandboxID)
		if now, _ := s.Store.Job(ctx, j.EnvironmentID, j.ID); now.Running() {
			return j, guestError(err)
		}
	case strings.Contains(err.Error(), "no job "):
		// The guest no longer knows it: it ended with an earlier run of the guest agent.
		s.finish(ctx, j, store.JobEnd{State: store.JobEnded, EndReason: store.JobEndGone, News: store.JobNewsNone, At: time.Now()}, false)
	default:
		return j, guestError(err)
	}
	return s.Store.Job(ctx, j.EnvironmentID, j.ID)
}

// Restart stops a job if it runs and starts it again the same way, under its name, as a new
// job of chatID (its own chat for ""), its restarts counted anew.
func (s *Service) Restart(ctx context.Context, j store.Job, by, chatID string) (store.Job, error) {
	next := again(j)
	if j.Running() {
		ended, err := s.Stop(ctx, j, by)
		if err != nil {
			return j, err
		}
		if ended.Running() {
			return j, integrations.ToolError("the job didn't end in time; try again")
		}
	}
	if chatID != "" {
		next.ChatID = chatID
	}
	next, err := s.launch(ctx, next, j.Name)
	if err == nil && j.Waiting() {
		_, err = s.Store.DropJobWait(ctx, j.ID)
	}
	return next, err
}

// --- news -------------------------------------------------------------------------------

// deliver sends the news of a job's end: into the chat that started it, or else on Home.
// failed is why a job didn't start again as its restart policy has it.
func (s *Service) deliver(j store.Job, failed string) {
	s.mu.Lock()
	base := s.ctx
	s.mu.Unlock()
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, 20*time.Minute)
	defer cancel()
	// Once: a job's end and Studio's start may both find its news unsent.
	s.mu.Lock()
	if s.sending[j.ID] {
		s.mu.Unlock()
		return
	}
	if s.sending == nil {
		s.sending = map[string]bool{}
	}
	s.sending[j.ID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sending, j.ID)
		s.mu.Unlock()
	}()
	if now, err := s.Store.Job(ctx, j.EnvironmentID, j.ID); err != nil || now.News != "" {
		return
	}
	tail := s.tail(ctx, j)
	reason := ""
	if m := s.getMessenger(); j.ChatID != "" && m != nil {
		from := chat.FromJob{ID: j.ID, Name: j.Name, Event: event(j), Code: j.ExitCode}
		err := m.SendJobNews(ctx, j.EnvironmentID, j.ChatID, newsText(j, tail, failed), from, j.Steer)
		if err == nil {
			s.newsWent(ctx, j, store.JobNewsChat)
			return
		}
		if ctx.Err() != nil {
			return // Studio stops: the news goes after its restart
		}
		s.log().Warn("jobs: writing a job's news into its chat", "job", j.ID, "chat", j.ChatID, "err", err)
		reason = "Studio couldn't write into its chat: " + err.Error()
	}
	if err := s.homeCard(ctx, j, tail, reason, failed); err != nil {
		s.log().Warn("jobs: showing a job's news on Home", "job", j.ID, "err", err)
		return
	}
	s.newsWent(ctx, j, store.JobNewsHome)
}

// tellBack tells the chats of a computer that runs again which of their jobs ended with it and don't
// start by themselves: one message each, so that their agents start what they still need. What
// couldn't be told as ctx, the connection, ended is told on the next one.
func (s *Service) tellBack(ctx context.Context, sandboxID string) {
	m := s.getMessenger()
	list, err := s.Store.LaterJobNews(ctx, sandboxID)
	if err != nil {
		s.log().Warn("jobs: reading the jobs that ended with their computer", "sandbox", sandboxID, "err", err)
	}
	if err != nil || m == nil || len(list) == 0 {
		return
	}
	done, ok := s.claimResume("back " + sandboxID)
	if !ok {
		return
	}
	defer done()
	// One that stopped again right away is told of on its next start.
	if s.Stopped != nil {
		if stopped, err := s.Stopped(ctx, list[0].EnvironmentID, sandboxID); err != nil || stopped {
			return
		}
	}
	running, err := s.Store.RunningJobs(ctx, sandboxID)
	if err != nil {
		return
	}
	settle := func(j store.Job, to string) {
		if err := s.Store.SettleJobNews(context.WithoutCancel(ctx), j.ID, to); err != nil {
			s.log().Warn("jobs: recording where a job's news went", "job", j.ID, "err", err)
		}
		s.publish(j)
	}
	var chats []string
	byChat := map[string][]store.Job{}
	for _, j := range list {
		if slices.ContainsFunc(running, func(r store.Job) bool { return r.Name == j.Name }) {
			settle(j, store.JobNewsNone) // its agent started it already
			continue
		}
		if byChat[j.ChatID] == nil {
			chats = append(chats, j.ChatID)
		}
		byChat[j.ChatID] = append(byChat[j.ChatID], j)
	}
	for _, id := range chats {
		ended := byChat[id]
		last := ended[len(ended)-1]
		names := make([]string, len(ended))
		for i, j := range ended {
			names[i] = j.Name
		}
		from := chat.FromJob{ID: last.ID, Name: strings.Join(names, ", "), Event: "computer"}
		err := m.SendJobNews(ctx, last.EnvironmentID, id, backText(ended), from, false)
		if err != nil && ctx.Err() != nil {
			return
		}
		to := store.JobNewsChat
		if err != nil {
			// The chat has a line for each already.
			s.log().Warn("jobs: telling a chat of the jobs that ended with its computer", "sandbox", sandboxID, "chat", id, "err", err)
			to = store.JobNewsNone
		}
		for _, j := range ended {
			settle(j, to)
		}
	}
}

// backText is the message on the jobs that ended with their computer, once it runs again.
func backText(ended []store.Job) string {
	var b strings.Builder
	why := "stopped"
	switch ended[len(ended)-1].EndReason {
	case store.JobEndUnexpected:
		why = "stopped unexpectedly"
	case store.JobEndMemory:
		why = "was stopped as the machine ran out of memory"
	}
	fmt.Fprintf(&b, "Your computer %s and runs again. These jobs of yours ended with it and didn't start again:\n", why)
	for _, j := range ended {
		fmt.Fprintf(&b, "\n- `%s`, after %s: `%s`", j.Name, agentcall.Spell(j.EndedAt.Sub(j.StartedAt)), agentproto.JobCommandLine(j.Command))
		if j.Dir != "" {
			fmt.Fprintf(&b, ", in %s", j.Dir)
		}
	}
	b.WriteString("\n\nStart again what you still need, with `studio job restart <name>`. For one that should always run, " +
		"stop it and start it with `studio job start --restart on-failure`: then it comes back with the computer by itself.")
	return b.String()
}

func (s *Service) newsWent(ctx context.Context, j store.Job, to string) {
	if _, err := s.Store.ClaimJobNews(ctx, j.ID, to); err != nil {
		s.log().Warn("jobs: recording where a job's news went", "job", j.ID, "err", err)
	}
	s.publish(j)
}

// resendNews sends the news of the jobs that ended before Studio stopped, and whose news
// didn't go.
func (s *Service) resendNews(ctx context.Context) {
	list, err := s.Store.UnsentJobNews(ctx)
	if err != nil {
		s.log().Warn("jobs: sending jobs' news", "err", err)
		return
	}
	for _, j := range list {
		s.wg.Go(func() { s.deliver(j, "") })
	}
}

func event(j store.Job) string {
	if j.State == store.JobEnded {
		return "gone"
	}
	return "exited"
}

// tail is the last lines of an exited job's output, if its guest still has them.
func (s *Service) tail(ctx context.Context, j store.Job) string {
	if j.State != store.JobExited {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	l, err := s.Guest.JobLog(ctx, j.SandboxID, agentproto.JobLogRequest{ID: j.ID, From: -1, Max: tailBytes})
	if err != nil {
		return ""
	}
	out := strings.TrimRight(l.Output, "\n")
	lines := strings.Split(out, "\n")
	if len(lines) > tailLines {
		lines = lines[len(lines)-tailLines:]
	}
	if l.From > 0 && len(lines) > 1 {
		lines = lines[1:] // the first may be cut
	}
	return strings.Join(lines, "\n")
}

// newsText is the message a job's end is in its chat.
func newsText(j store.Job, tail, failed string) string {
	var b strings.Builder
	ran := agentcall.Spell(j.EndedAt.Sub(j.StartedAt))
	switch {
	case failed != "" && j.State == store.JobEnded:
		fmt.Fprintf(&b, "Job `%s` ended with its computer after %s and couldn't start again with it: %s.", j.Name, ran, strings.TrimRight(failed, "."))
	case failed != "":
		fmt.Fprintf(&b, "Job `%s` exited after %s and couldn't start again: %s.", j.Name, ran, strings.TrimRight(failed, "."))
	case j.State == store.JobEnded:
		fmt.Fprintf(&b, "Job `%s` ended after %s: the computer's agent no longer knew it, so it or the computer restarted.", j.Name, ran)
	case j.Signal != "":
		fmt.Fprintf(&b, "Job `%s` was ended by %s after %s.", j.Name, j.Signal, ran)
	default:
		fmt.Fprintf(&b, "Job `%s` exited with code %d after %s.", j.Name, j.ExitCode, ran)
	}
	if gaveUp(j) && failed == "" {
		fmt.Fprintf(&b, " Studio had started it again %s in a row and now leaves it off.", times(j.Attempt))
	}
	fmt.Fprintf(&b, " Its command: `%s`", agentproto.JobCommandLine(j.Command))
	if j.Dir != "" {
		fmt.Fprintf(&b, ", in %s", j.Dir)
	}
	b.WriteString(".")
	if tail != "" {
		fence := "```"
		for strings.Contains(tail, fence) {
			fence += "`"
		}
		fmt.Fprintf(&b, "\n\nIts last lines:\n\n%s\n%s\n%s", fence, tail, fence)
	} else if j.State == store.JobExited {
		b.WriteString("\n\nIt wrote nothing.")
	}
	if j.State == store.JobExited {
		fmt.Fprintf(&b, "\n\n`studio job logs %s` shows more; `studio job restart %s` starts it again.", j.Name, j.Name)
	} else {
		fmt.Fprintf(&b, "\n\n`studio job restart %s` starts it again.", j.Name)
	}
	return b.String()
}

// JobEnded is a job's end on Home: a card per computer, its latest job first.
type JobEnded struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Command   string     `json:"command"`
	SandboxID string     `json:"sandboxId"`
	Computer  string     `json:"computer" doc:"The computer's name"`
	Event     string     `json:"event" enum:"exited,gone" doc:"Its program exited, or its computer's agent no longer knew it"`
	Code      int        `json:"code"`
	Signal    string     `json:"signal,omitempty"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   time.Time  `json:"endedAt"`
	Tail      string     `json:"tail,omitempty" doc:"Its last lines of output"`
	Reason    string     `json:"reason,omitempty" doc:"Why its news is on Home, not in a chat"`
	Restarts  int        `json:"restarts,omitempty" doc:"How often in a row Studio had started it again before it left it off"`
	Earlier   []JobEnded `json:"earlier,omitempty" doc:"The computer's jobs that ended before, newest first"`
}

// ReadEnded decodes a job.ended card's payload.
func ReadEnded(a store.Approval) (*JobEnded, error) {
	var n JobEnded
	if err := json.Unmarshal(a.Payload, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

// homeCard puts a job's news on its computer's card on Home.
func (s *Service) homeCard(ctx context.Context, j store.Job, tail, reason, failed string) error {
	computer := j.SandboxID
	if sb, err := s.Store.LookupSandbox(ctx, j.SandboxID); err == nil {
		computer = sb.Name
	}
	if failed != "" {
		reason = "It couldn't start again: " + failed
	} else if reason == "" {
		reason = "No chat started it."
		if j.ChatID != "" {
			reason = "Its chat is gone."
		}
	}
	n := JobEnded{ID: j.ID, Name: j.Name, Command: agentproto.JobCommandLine(j.Command), SandboxID: j.SandboxID, Computer: computer, Event: event(j),
		Code: j.ExitCode, Signal: j.Signal, StartedAt: j.StartedAt, EndedAt: j.EndedAt, Tail: tail, Reason: reason}
	if gaveUp(j) {
		n.Restarts = j.Attempt
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	s.home.Lock()
	defer s.home.Unlock()
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: j.EnvironmentID, SandboxID: j.SandboxID, Kind: KindEnded,
		Subject: homeSubject, Payload: raw})
	if err != nil {
		return err
	}
	if !created {
		if old, err := ReadEnded(a); err == nil {
			earlier := old.Earlier
			old.Earlier = nil
			n.Earlier = append([]JobEnded{*old}, earlier...)
			if len(n.Earlier) > maxHomeNews-1 {
				n.Earlier = n.Earlier[:maxHomeNews-1]
			}
		}
		if raw, err = json.Marshal(n); err != nil {
			return err
		}
		if err := s.Store.SetApprovalPayload(ctx, j.EnvironmentID, a.ID, raw); err != nil {
			return err
		}
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: j.EnvironmentID, ID: a.ID, SandboxID: j.SandboxID})
	}
	return nil
}

// decideEnded answers a job.ended card: Seen, whatever the button.
func (s *Service) decideEnded(ctx context.Context, a store.Approval, d integrations.Decision) error {
	if d.Action != integrations.Dismiss && d.Action != integrations.Allow && d.Action != integrations.Deny {
		return fmt.Errorf("%w: %s", integrations.ErrAction, d.Action)
	}
	s.home.Lock()
	err := s.Store.DecideApproval(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, "")
	s.home.Unlock()
	if err != nil {
		return err
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: a.EnvironmentID, ID: a.ID, SandboxID: a.SandboxID})
	}
	return nil
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
