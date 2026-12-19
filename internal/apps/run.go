package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/preview"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// The programs of served apps. Each is a job of its computer under the name the app gives
// (internal/jobs), so its output, its restarts and its failures are a job's, and this file only
// decides when it starts and stops: opening the app starts the computer, if it is off, and the
// job; on-open stops it once nobody used its port for a while; keep starts it with the
// computer. Studio keeps no computer running for an app.

// Programs runs jobs (jobs.Service).
type Programs interface {
	StartApp(ctx context.Context, j store.Job, name string) (store.Job, error)
	Stop(ctx context.Context, j store.Job, by string) (store.Job, error)
	Output(ctx context.Context, j store.Job, from int64, max int) (agentproto.JobLog, error)
}

// Computers starts computers and reaches their ports.
type Computers interface {
	// Ready starts the computer if it is off, and waits for its agent.
	Ready(ctx context.Context, envID, id string) error
	// Listens reports whether something listens on a port of the computer. A Dial doesn't tell:
	// the computer's agent takes it, and hangs up when nothing does.
	Listens(ctx context.Context, id string, port int) (bool, error)
	// Dial connects to a loopback port of the computer.
	Dial(ctx context.Context, id string, port int) (net.Conn, error)
	// Connected reports whether the computer's agent is connected.
	Connected(id string) bool
}

// The states of an app.
const (
	StateReady    = "ready"    // a page, which needs nothing to run
	StateRunning  = "running"  // its program runs
	StateStarting = "starting" // it is being started, or started again
	StateAsleep   = "asleep"   // it starts when opened
	StateFailed   = "failed"   // Reason says why
)

// Vars, so that tests needn't wait.
var (
	// portWait is how long a start waits for the app's port to answer, portEvery how often it
	// looks.
	portWait  = time.Minute
	portEvery = 250 * time.Millisecond
	// idleEvery is how often unused apps are looked for.
	idleEvery = time.Minute
)

// startWait bounds a whole start, its computer's included.
const startWait = 10 * time.Minute

// AppState is an app as Studio shows it.
type AppState struct {
	store.App
	TeammateName string `json:"teammateName"`
	SandboxName  string `json:"sandboxName,omitempty" doc:"The computer a served app runs in"`
	State        string `json:"state" enum:"ready,running,starting,asleep,failed" doc:"ready: a page, which needs nothing to run; asleep: opening it starts it"`
	Reason       string `json:"reason,omitempty" doc:"Why it failed, or starts again"`
	JobID        string `json:"jobId,omitempty" doc:"The last run of its program, whose output getJobLog has"`
	// DeviceProblem is for an app with Devices on.
	DeviceProblem string `json:"deviceProblem,omitempty" doc:"Why paired devices don't reach it though they may open it"`
}

// start is a start under way.
type start struct {
	done   chan struct{}
	cancel context.CancelFunc
}

// use is the use of one port of a computer.
type use struct {
	open int       // requests and connections under way
	last time.Time // when the last one ended
}

func portKey(sandboxID string, port int) string { return fmt.Sprintf("%s:%d", sandboxID, port) }

// Run lets the service start apps in computers c, until ctx ends. Before it none starts.
func (s *Service) Run(ctx context.Context, c Computers) {
	s.mu.Lock()
	s.ctx, s.vms = ctx, c
	s.mu.Unlock()
}

// Wait returns once the service's goroutines ended, after Run's context did.
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) base() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx
}

func (s *Service) computers() Computers {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vms
}

// computer is the one a served app runs in: the one it names, else the one it was set up in,
// else the teammate's latest. It is always one of the teammate's.
func (s *Service) computer(ctx context.Context, a store.App) (store.Sandbox, error) {
	if a.Serve != nil && a.Serve.Computer != "" {
		list, err := s.Store.Sandboxes(ctx, a.EnvironmentID)
		if err != nil {
			return store.Sandbox{}, err
		}
		for _, sb := range list {
			if sb.Name == a.Serve.Computer && sb.TeammateID == a.TeammateID && sb.Kind == "" {
				return sb, nil
			}
		}
	}
	if a.SandboxID != "" {
		sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, a.SandboxID)
		if err == nil && sb.TeammateID == a.TeammateID && sb.Kind == "" {
			return sb, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return sb, err
		}
	}
	return s.Store.TeammateSandbox(ctx, a.EnvironmentID, a.TeammateID)
}

// job is the newest run of a's program in sb.
func (s *Service) job(ctx context.Context, sb store.Sandbox, a store.App) (store.Job, bool, error) {
	j, err := s.Store.SandboxJob(ctx, sb.ID, a.Serve.Job)
	if errors.Is(err, store.ErrNotFound) {
		return j, false, nil
	}
	return j, err == nil, err
}

// view is an app with its state. page, for a static one, reports whether its page is there.
func (s *Service) view(ctx context.Context, a store.App, teammate string, page bool) (AppState, error) {
	v := AppState{App: a, TeammateName: teammate, State: StateReady}
	if a.Serve == nil {
		if !page {
			v.State, v.Reason = StateFailed, a.Page+" isn't on main of "+teammate+"'s Studio repository."
		}
		return v, nil
	}
	if a.Devices && s.Devices != nil {
		v.DeviceProblem = s.Devices.AppProblem(a.ID)
	}
	sb, err := s.computer(ctx, a)
	if errors.Is(err, store.ErrNotFound) {
		v.State, v.Reason = StateFailed, teammate+" has no computer to run it in."
		return v, nil
	}
	if err != nil {
		return v, err
	}
	v.SandboxID, v.SandboxName = sb.ID, sb.Name
	j, has, err := s.job(ctx, sb, a)
	if err != nil {
		return v, err
	}
	if has {
		v.JobID = j.ID
	}
	s.mu.Lock()
	_, starting := s.starting[a.ID]
	failed := s.failed[a.ID]
	s.mu.Unlock()
	switch {
	case has && j.Waits == store.JobWaitsRetry:
		v.State, v.Reason = StateStarting, fmt.Sprintf("It %s; Studio starts it again, %d of %d.", ended(j), j.Attempt+1, j.MaxRetries)
	case starting:
		v.State = StateStarting
	case failed != "":
		v.State, v.Reason = StateFailed, failed
	case has && j.Running():
		v.State = StateRunning
	case has && j.State == store.JobExited && (j.ExitCode != 0 || j.Signal != ""):
		v.State, v.Reason = StateFailed, "It "+ended(j)+"."
	default:
		v.State = StateAsleep
	}
	return v, nil
}

// ended says how an exited job ended, after "It".
func ended(j store.Job) string {
	if j.Signal != "" {
		return "was ended by " + j.Signal
	}
	return fmt.Sprintf("exited with code %d", j.ExitCode)
}

// Views are the apps of an environment, or of one teammate, with their states.
func (s *Service) Views(ctx context.Context, envID, teammateID string) ([]AppState, error) {
	list, err := s.Store.Apps(ctx, envID)
	if teammateID != "" {
		list, err = s.Store.TeammateApps(ctx, envID, teammateID)
	}
	if err != nil {
		return nil, err
	}
	tms, err := s.Store.Teammates(ctx, envID)
	if err != nil {
		return nil, err
	}
	out := make([]AppState, 0, len(list))
	has := map[string]map[string]bool{} // the pages main has, by teammate
	for _, tm := range tms {
		var paths []string
		for _, a := range list {
			if a.TeammateID == tm.ID && a.Page != "" {
				paths = append(paths, a.Page)
			}
		}
		has[tm.ID] = map[string]bool{}
		if len(paths) == 0 {
			continue
		}
		if err := s.pages(tm, paths, has[tm.ID]); err != nil {
			s.log().Warn("apps: looking for their pages", "teammate", tm.ID, "err", err)
		}
	}
	for _, a := range list {
		v, err := s.view(ctx, a, teammateName(tms, a.TeammateID), has[a.TeammateID][a.Page])
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func teammateName(tms []store.Teammate, id string) string {
	for _, tm := range tms {
		if tm.ID == id {
			return tm.Name
		}
	}
	return ""
}

// Of is one app with its state.
func (s *Service) Of(ctx context.Context, envID, id string) (AppState, error) {
	a, err := s.Store.App(ctx, envID, id)
	if err != nil {
		return AppState{}, err
	}
	tm, err := s.Store.Teammate(ctx, envID, a.TeammateID)
	if err != nil {
		return AppState{}, err
	}
	page := false
	if a.Page != "" {
		if page, err = s.hasPage(tm, a.Page); err != nil {
			s.log().Warn("apps: looking for a page", "teammate", tm.ID, "err", err)
		}
	}
	return s.view(ctx, a, tm.Name, page)
}

// ErrNoServer is a start or stop of an app that is a page.
var ErrNoServer = errors.New("the app is a page: nothing runs")

// Open starts a served app's computer and program as they need, at once returning how it
// stands, and counts as a use of one that runs. again starts a program that runs anew, and one
// that failed.
func (s *Service) Open(ctx context.Context, envID, id string, again bool) (AppState, error) {
	v, err := s.Of(ctx, envID, id)
	if err != nil {
		return v, err
	}
	if v.Serve == nil {
		if again {
			return v, ErrNoServer
		}
		return v, nil
	}
	if v.SandboxID == "" {
		return v, nil // it has no computer
	}
	if v.State == StateStarting && !again || v.State == StateFailed && !again {
		return v, nil
	}
	if v.State == StateRunning && !again && s.answers(ctx, v.SandboxID, v.Serve.Port, time.Second) {
		s.touch(portKey(v.SandboxID, v.Serve.Port))
		return v, nil
	}
	if s.begin(v.App, v.SandboxID, again) {
		v.State, v.Reason = StateStarting, ""
	}
	return v, nil
}

// begin starts a's program in a goroutine, unless that is under way. again stops one that runs
// first.
func (s *Service) begin(a store.App, sandboxID string, again bool) bool {
	s.mu.Lock()
	base := s.ctx
	if base == nil || s.Programs == nil || s.vms == nil {
		s.mu.Unlock()
		return false
	}
	if s.starting[a.ID] != nil {
		s.mu.Unlock()
		return true
	}
	if s.starting == nil {
		s.starting, s.failed = map[string]*start{}, map[string]string{}
	}
	ctx, cancel := context.WithTimeout(base, startWait)
	st := &start{done: make(chan struct{}), cancel: cancel}
	s.starting[a.ID] = st
	delete(s.failed, a.ID)
	s.mu.Unlock()
	s.publish(a.EnvironmentID)
	s.wg.Go(func() {
		err := s.run(ctx, a, sandboxID, again)
		stopped := errors.Is(ctx.Err(), context.Canceled)
		cancel()
		s.mu.Lock()
		delete(s.starting, a.ID)
		if err != nil && !stopped {
			s.failed[a.ID] = sentence(err)
		}
		s.mu.Unlock()
		close(st.done)
		if err != nil {
			s.log().Info("app did not start", "app", a.ID, "name", a.Name, "err", err)
		}
		s.publish(a.EnvironmentID)
	})
	return true
}

// sentence is err as the user reads it.
func sentence(err error) string {
	m := strings.TrimSpace(err.Error())
	if m == "" {
		return "It did not start."
	}
	m = strings.ToUpper(m[:1]) + m[1:]
	if !strings.HasSuffix(m, ".") {
		m += "."
	}
	return m
}

// run starts a's program in its computer and waits until its port answers.
func (s *Service) run(ctx context.Context, a store.App, sandboxID string, again bool) error {
	if err := s.computers().Ready(ctx, a.EnvironmentID, sandboxID); err != nil {
		return err
	}
	sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, sandboxID)
	if err != nil {
		return err
	}
	j, has, err := s.job(ctx, sb, a)
	if err != nil {
		return err
	}
	if has && again && (j.Running() || j.Waiting()) {
		if j, err = s.Programs.Stop(ctx, j, store.JobByUser); err != nil {
			return err
		}
	}
	if !has || !j.Running() && !j.Waiting() {
		p := a.Serve
		_, err = s.Programs.StartApp(ctx, store.Job{EnvironmentID: a.EnvironmentID, SandboxID: sandboxID, Command: []string{p.Command}, Dir: p.Dir, Port: p.Port,
			Restart: p.Restart, MaxRetries: p.MaxRetries, OnDemand: p.Start != store.AppKeep, ChatID: a.ChatID, TeammateID: a.TeammateID}, p.Job)
		if err != nil {
			return err
		}
	}
	s.touch(portKey(sandboxID, a.Serve.Port))
	deadline := time.Now().Add(portWait)
	for i := 1; ; i++ {
		if s.answers(ctx, sandboxID, a.Serve.Port, time.Second) {
			return nil
		}
		if i%4 == 0 || time.Now().After(deadline) {
			now, has, err := s.job(ctx, sb, a)
			switch {
			case err != nil:
				return err
			case !has || now.State == store.JobStopped:
				return errors.New("it was stopped before it answered")
			case now.State == store.JobExited && !now.Waiting():
				return fmt.Errorf("it %s before it answered on port %d", ended(now), a.Serve.Port)
			case now.State == store.JobEnded && !now.Waiting():
				return errors.New("its computer stopped")
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("nothing answers on port %d after %s", a.Serve.Port, waited())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(portEvery):
		}
	}
}

func waited() string {
	if portWait == time.Minute {
		return "a minute"
	}
	return portWait.String()
}

// answers reports whether something listens on the computer's port.
func (s *Service) answers(ctx context.Context, sandboxID string, port int, within time.Duration) bool {
	vms := s.computers()
	if vms == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	on, err := vms.Listens(ctx, sandboxID, port)
	return err == nil && on
}

// Stop stops a served app's program, by whom (store.JobByUser, JobByAgent or JobByIdle), or
// its start.
func (s *Service) Stop(ctx context.Context, envID, id, by string) (AppState, error) {
	a, err := s.Store.App(ctx, envID, id)
	if err != nil {
		return AppState{}, err
	}
	if a.Serve == nil {
		return AppState{}, ErrNoServer
	}
	if err := s.stop(ctx, a, by); err != nil {
		return AppState{}, err
	}
	s.publish(envID)
	return s.Of(ctx, envID, id)
}

func (s *Service) stop(ctx context.Context, a store.App, by string) error {
	s.mu.Lock()
	st := s.starting[a.ID]
	delete(s.failed, a.ID)
	s.mu.Unlock()
	if st != nil {
		st.cancel()
		select {
		case <-st.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	sb, err := s.computer(ctx, a)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	j, has, err := s.job(ctx, sb, a)
	if err != nil || !has || !j.Running() && !j.Waiting() || s.Programs == nil {
		return err
	}
	_, err = s.Programs.Stop(ctx, j, by)
	return err
}

// forget stops what runs of an app that is gone.
func (s *Service) forget(ctx context.Context, a store.App) {
	if a.Serve == nil || s.base() == nil {
		return
	}
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := s.stop(ctx, a, store.JobByUser); err != nil {
			s.log().Warn("apps: stopping a removed app", "app", a.ID, "err", err)
		}
	})
}

// changed has what runs follow an app's change from old (nil: a new app) to a: a program that
// ran another way starts again, one that keeps running starts if its computer runs.
func (s *Service) changed(ctx context.Context, old *store.App, a store.App) {
	if s.base() == nil {
		return
	}
	ran := false
	if old != nil && old.Serve != nil {
		if a.Serve != nil && *old.Serve == *a.Serve && old.SandboxID == a.SandboxID {
			return
		}
		if v, err := s.view(ctx, *old, "", false); err == nil {
			ran = v.State == StateRunning || v.State == StateStarting
		}
	}
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if ran {
			if err := s.stop(ctx, *old, store.JobByUser); err != nil {
				s.log().Warn("apps: stopping an app that changed", "app", a.ID, "err", err)
				return
			}
		}
		s.mu.Lock()
		delete(s.failed, a.ID)
		s.mu.Unlock()
		if a.Serve == nil || !ran && a.Serve.Start != store.AppKeep {
			return
		}
		if sb, err := s.computer(ctx, a); err == nil && s.computers().Connected(sb.ID) {
			s.begin(a, sb.ID, false)
		}
	})
}

// Connected starts the apps that keep running in a computer whose agent just connected. One
// whose job waits for the computer is the jobs', and one the user or its teammate stopped, or
// that gave up, stays off until it is opened. It returns at once.
func (s *Service) Connected(sandboxID string) {
	base := s.base()
	if base == nil {
		return
	}
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(base, time.Minute)
		defer cancel()
		list, err := s.Store.ServedApps(ctx)
		if err != nil {
			s.log().Warn("apps: reading the apps to start", "sandbox", sandboxID, "err", err)
			return
		}
		for _, a := range list {
			if a.Serve.Start != store.AppKeep {
				continue
			}
			sb, err := s.computer(ctx, a)
			if err != nil || sb.ID != sandboxID {
				continue
			}
			j, has, err := s.job(ctx, sb, a)
			if err != nil || has && j.State != store.JobEnded || has && j.Waiting() {
				continue
			}
			s.begin(a, sb.ID, false)
		}
	})
}

// --- use ------------------------------------------------------------------------------------

// touch counts a use of a port, now.
func (s *Service) touch(key string) { s.enter(key)() }

// enter counts a use of a port until done.
func (s *Service) enter(key string) (done func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used == nil {
		s.used = map[string]*use{}
	}
	u := s.used[key]
	if u == nil {
		u = &use{}
		s.used[key] = u
	}
	u.open++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		u.open--
		u.last = time.Now()
	}
}

// stopIdle stops the on-open apps nobody used for their idle-stop. After a restart of Studio
// each one's time starts anew.
func (s *Service) stopIdle(ctx context.Context) error {
	list, err := s.Store.ServedApps(ctx)
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, a := range list {
		if a.Serve.Start == store.AppKeep {
			continue
		}
		sb, err := s.computer(ctx, a)
		if err != nil {
			continue
		}
		j, has, err := s.job(ctx, sb, a)
		if err != nil || !has || !j.Running() || !j.OnDemand {
			continue // what its agent started by hand is the agent's
		}
		key := portKey(sb.ID, a.Serve.Port)
		kept[key] = true
		s.mu.Lock()
		u := s.used[key]
		idle := u != nil && u.open == 0 && time.Since(u.last) >= time.Duration(a.Serve.IdleStop)*time.Minute
		if s.starting[a.ID] != nil {
			idle = false
		}
		s.mu.Unlock()
		if u == nil {
			s.touch(key)
		}
		if !idle {
			continue
		}
		s.log().Info("app stopped: nobody used it", "app", a.ID, "name", a.Name)
		if _, err := s.Programs.Stop(ctx, j, store.JobByIdle); err != nil {
			s.log().Warn("apps: stopping an unused app", "app", a.ID, "err", err)
		}
		s.publish(a.EnvironmentID)
	}
	s.mu.Lock()
	for key, u := range s.used {
		if !kept[key] && u.open == 0 && time.Since(u.last) > time.Hour {
			delete(s.used, key)
		}
	}
	s.mu.Unlock()
	return nil
}

// --- the preview hosts ------------------------------------------------------------------------

// Route counts the uses of apps at their preview addresses, and has one that is asleep start
// when its address is opened in a tab of its own, with a page that waits for it. It belongs
// behind the sign-in of the preview hosts.
func (s *Service) Route(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, port, ok := preview.Parse(r.Host)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && !strings.HasPrefix(r.URL.Path, "/__studio/") {
			if v, ok := s.at(r.Context(), id, port); ok && !s.answers(r.Context(), id, port, 2*time.Second) {
				s.wait(w, r, v)
				return
			}
		}
		done := s.enter(portKey(id, port))
		defer done()
		next.ServeHTTP(w, r)
	})
}

// at is the app a port of a computer serves.
func (s *Service) at(ctx context.Context, sandboxID string, port int) (AppState, bool) {
	sb, err := s.Store.LookupSandbox(ctx, sandboxID)
	if err != nil || sb.TeammateID == "" {
		return AppState{}, false
	}
	list, err := s.Store.TeammateApps(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return AppState{}, false
	}
	for _, a := range list {
		if a.Serve == nil || a.Serve.Port != port {
			continue
		}
		if v, err := s.Of(ctx, a.EnvironmentID, a.ID); err == nil && v.SandboxID == sandboxID {
			return v, true
		}
	}
	return AppState{}, false
}

// wait opens v, whose port doesn't answer, and answers with a page that loads again until it
// does. A failed one says why, and is started again from Studio: a page that loads again
// would start it over and over.
func (s *Service) wait(w http.ResponseWriter, r *http.Request, v AppState) {
	if v.State != StateFailed {
		if now, err := s.Open(r.Context(), v.EnvironmentID, v.ID, false); err == nil {
			v = now
		}
	}
	WriteWaiting(w, v)
}

// --- the agent's commands ---------------------------------------------------------------------

// agentView is an app as `studio app list` shows it.
type agentView struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Page     string `json:"page,omitempty"`
	Job      string `json:"job,omitempty"`
	Command  string `json:"command,omitempty"`
	Port     int    `json:"port,omitempty"`
	Start    string `json:"start,omitempty"`
	Computer string `json:"computer,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
}

func viewForAgent(v AppState) agentView {
	out := agentView{Name: v.Name, Title: v.Title, Page: v.Page, Computer: v.SandboxName, State: v.State, Reason: v.Reason}
	if p := v.Serve; p != nil {
		out.Job, out.Command, out.Port, out.Start = p.Job, p.Command, p.Port, p.Start
	}
	return out
}

func (s *Service) toolList(ctx context.Context, sb store.Sandbox, _ json.RawMessage) (any, error) {
	if sb.TeammateID == "" {
		return nil, integrations.ToolError("this computer has no teammate, and apps are a teammate's")
	}
	list, err := s.Views(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return nil, err
	}
	out := make([]agentView, 0, len(list))
	for _, v := range list {
		out = append(out, viewForAgent(v))
	}
	return map[string]any{"apps": out, "most": studiorepo.MaxApps}, nil
}

// toolStart is `studio app start`: it starts the app anew and waits until it answers.
func (s *Service) toolStart(ctx context.Context, sb store.Sandbox, raw json.RawMessage) (any, error) {
	_, a, err := s.mine(ctx, sb, raw)
	if err != nil {
		return nil, err
	}
	v, err := s.Open(ctx, a.EnvironmentID, a.ID, true)
	if errors.Is(err, ErrNoServer) {
		return nil, integrations.ToolError("%s is a page: nothing runs. It shows %s as main has it", a.Name, a.Page)
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	st := s.starting[a.ID]
	s.mu.Unlock()
	if st != nil {
		select {
		case <-st.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if v, err = s.Of(ctx, a.EnvironmentID, a.ID); err != nil {
		return nil, err
	}
	if v.State == StateFailed {
		return nil, integrations.ToolError("%s did not start. %s `studio job logs %s` has what it printed", a.Name, v.Reason, a.Serve.Job)
	}
	return viewForAgent(v), nil
}

func (s *Service) toolStop(ctx context.Context, sb store.Sandbox, raw json.RawMessage) (any, error) {
	_, a, err := s.mine(ctx, sb, raw)
	if err != nil {
		return nil, err
	}
	v, err := s.Stop(ctx, a.EnvironmentID, a.ID, store.JobByAgent)
	if errors.Is(err, ErrNoServer) {
		return nil, integrations.ToolError("%s is a page: nothing runs", a.Name)
	}
	if err != nil {
		return nil, err
	}
	return viewForAgent(v), nil
}
