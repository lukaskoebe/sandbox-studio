package jobs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentchan"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The restart policy (docs/agent-cli.md#restarting): never, on-failure or always. Each start is
// a run of its own, a new row of the job's series, since the guest knows a run by its ID; lists
// show the newest. A job that ended waits in its row for its computer or for a moment
// (store.Job.Waits), so a Studio that restarts, or a computer that stops, loses none. Stopping
// it, by its agent or the user, ends that.

const (
	// DefaultRetries is how often in a row Studio starts a job again unless --retries says.
	DefaultRetries = 5
	// MaxRetries bounds --retries.
	MaxRetries = 20
	// startTries is how often a start is tried that fails without the job having run.
	startTries = 3
	// seriesKept is how many runs of a job stay recorded.
	seriesKept = 10
	// noteEvery is how often a chat hears that a job that had run well starts again.
	noteEvery = time.Hour
)

// Vars, so that tests needn't wait.
var (
	// The first start again comes retryFirst after the exit, and each next one in a row after
	// twice as long, up to retryMost.
	retryFirst = time.Second
	retryMost  = time.Minute
	// steadyRun is a run long enough that the count of starts in a row begins anew.
	steadyRun = time.Minute
	// startRetry is the wait between startTries.
	startRetry = 5 * time.Second
)

// planRestart has the end e of j's run say that the job starts again, if its policy does so: one
// whose computer stopped with its computer, one that exited after a while that grows.
func (s *Service) planRestart(j store.Job, e *store.JobEnd) {
	if !j.Restarts() {
		return
	}
	if e.State == store.JobEnded {
		if j.OnDemand {
			return // it starts when its app is opened
		}
		e.Waits, e.News, e.Attempt = store.JobWaitsComputer, store.JobNewsNone, 0
		return
	}
	if e.State != store.JobExited || (j.Restart == store.RestartOnFailure && e.ExitCode == 0 && e.Signal == "") {
		return
	}
	if e.At.Sub(j.StartedAt) >= steadyRun {
		e.Attempt = 0
	}
	if e.Attempt >= j.MaxRetries {
		return
	}
	e.Waits, e.RetryAt, e.News = store.JobWaitsRetry, time.Now().Add(retryDelay(e.Attempt)), store.JobNewsNone
}

// retryDelay is how long after its exit a job starts again that did so attempt times in a row.
func retryDelay(attempt int) time.Duration {
	d := retryFirst
	for range attempt {
		if d *= 2; d >= retryMost {
			return retryMost
		}
	}
	return d
}

// gaveUp reports whether j's end is the one after the last of its starts in a row.
func gaveUp(j store.Job) bool {
	return j.State == store.JobExited && j.Restarts() && j.Attempt > 0 && j.Attempt >= j.MaxRetries && !j.Waiting() &&
		(j.Restart == store.RestartAlways || j.ExitCode != 0 || j.Signal != "")
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// noteRestart reports whether j's chat gets a line for it starting again: each of the starts in
// a row, but for one that runs well for a while each time only one an hour.
func (s *Service) noteRestart(j store.Job) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if j.Attempt == 0 && now.Sub(s.noted[j.SeriesID]) < noteEvery {
		return false
	}
	if s.noted == nil {
		s.noted = map[string]time.Time{}
	}
	for k, at := range s.noted {
		if now.Sub(at) >= noteEvery {
			delete(s.noted, k)
		}
	}
	s.noted[j.SeriesID] = now
	return true
}

// claimResume has the caller be the one that starts the ended job again; done lets it go.
func (s *Service) claimResume(id string) (done func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resuming[id] {
		return nil, false
	}
	if s.resuming == nil {
		s.resuming = map[string]bool{}
	}
	s.resuming[id] = true
	return func() {
		s.mu.Lock()
		delete(s.resuming, id)
		s.mu.Unlock()
	}, true
}

// retryLater starts j again at its RetryAt, in a goroutine. A computer that is off by then, or
// whose guest agent is away, has the job wait for it.
func (s *Service) retryLater(j store.Job) {
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	if ctx == nil {
		return
	}
	done, ok := s.claimResume(j.ID)
	if !ok {
		return
	}
	s.wg.Go(func() {
		select {
		case <-ctx.Done():
			done()
			return
		case <-time.After(time.Until(j.RetryAt)):
		}
		held := s.resume(ctx, j, true)
		done()
		if held && s.watching(j.SandboxID) {
			// It connected while the job was being held, and left it to this goroutine.
			s.startWaiting(ctx, j.SandboxID)
		}
	})
}

// watching reports whether the computer's guest agent is connected.
func (s *Service) watching(sandboxID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.watches[sandboxID]
	return w != nil && w.last != nil
}

// startWaiting starts the computer's jobs again that wait for it, once its guest agent connected
// and has its configuration, and has those that wait for their moment start then: a Studio that
// restarted forgot them. ctx ends with the connection.
func (s *Service) startWaiting(ctx context.Context, sandboxID string) {
	list, err := s.Store.WaitingJobs(ctx, sandboxID)
	if err != nil {
		s.log().Warn("jobs: reading the jobs to start again", "sandbox", sandboxID, "err", err)
		return
	}
	for _, j := range list {
		if j.Waits == store.JobWaitsRetry {
			s.retryLater(j)
			continue
		}
		done, ok := s.claimResume(j.ID)
		if !ok {
			continue
		}
		s.resume(ctx, j, false)
		done()
		if ctx.Err() != nil {
			return
		}
	}
}

// resume starts the ended job j again, as a new run. Its row waits until that did, so a computer
// that stops meanwhile loses none. hold has a job whose computer isn't there wait for it, which
// it reports; else the job waits on as it does.
func (s *Service) resume(ctx context.Context, j store.Job, hold bool) (held bool) {
	if now, err := s.Store.Job(ctx, j.EnvironmentID, j.ID); err != nil || !now.Waiting() {
		return false // stopped meanwhile
	}
	run := again(j)
	run.SeriesID = j.SeriesID
	if j.Waits == store.JobWaitsRetry {
		run.Attempt = j.Attempt + 1
	}
	var next store.Job
	var err error
	for try := 1; ; try++ {
		if next, err = s.start(ctx, run, j.Name, false); err == nil || errors.Is(err, errNameTaken) || try == startTries {
			break
		}
		if hold && errors.Is(err, agentchan.ErrNotConnected) {
			if j.OnDemand {
				_, derr := s.Store.DropJobWait(ctx, j.ID)
				s.publish(j)
				if derr != nil {
					s.log().Warn("jobs: forgetting an app's start", "job", j.ID, "err", derr)
				}
				return false
			}
			if herr := s.Store.HoldJobRetry(ctx, j.ID); herr != nil {
				s.log().Warn("jobs: having a job wait for its computer", "job", j.ID, "err", herr)
			}
			s.publish(j)
			return true
		}
		select {
		case <-ctx.Done():
		case <-time.After(startRetry):
		}
		if ctx.Err() != nil {
			return false // the computer or Studio went: the job waits for the next start
		}
		run.ID = store.NewID()
	}
	if ctx.Err() != nil && err != nil {
		return false
	}
	waited, derr := s.Store.DropJobWait(context.WithoutCancel(ctx), j.ID)
	if derr != nil {
		s.log().Warn("jobs: recording a job that started again", "job", j.ID, "err", derr)
	}
	switch {
	case err == nil && derr == nil && !waited: // stopped as it started
		if _, err := s.Stop(context.WithoutCancel(ctx), next, store.JobByUser); err != nil {
			s.log().Warn("jobs: stopping a job that started again", "job", next.ID, "err", err)
		}
	case err == nil:
		s.log().Info("job started again", "sandbox", j.SandboxID, "name", j.Name, "attempt", run.Attempt)
		if terr := s.Store.TrimJobSeries(context.WithoutCancel(ctx), j.SeriesID, seriesKept); terr != nil {
			s.log().Warn("jobs: forgetting a job's old runs", "job", j.ID, "err", terr)
		}
	case waited && !errors.Is(err, errNameTaken): // one of its name runs: its agent started it
		s.log().Warn("jobs: a job didn't start again", "sandbox", j.SandboxID, "name", j.Name, "err", err)
		if j.Quiet {
			break
		}
		note := plainError(err)
		if rerr := s.Store.RenewJobNews(ctx, j.ID); rerr == nil {
			j.News, j.Waits = "", ""
			s.wg.Go(func() { s.deliver(j, note) })
		}
	}
	s.publish(j)
	return false
}

// plainError is why a start failed, as its agent reads it.
func plainError(err error) string {
	if refused, ok := errors.AsType[refusedStart](err); ok {
		err = guestError(refused.error)
	}
	return err.Error()
}

// again is a job that runs j's command the same way.
func again(j store.Job) store.Job {
	return store.Job{ID: store.NewID(), EnvironmentID: j.EnvironmentID, SandboxID: j.SandboxID, Command: j.Command, Dir: j.Dir, Port: j.Port,
		Quiet: j.Quiet, Steer: j.Steer, Restart: j.Restart, MaxRetries: j.MaxRetries, OnDemand: j.OnDemand, ChatID: j.ChatID, TeammateID: j.TeammateID}
}
