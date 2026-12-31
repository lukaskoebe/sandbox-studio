// Package gitdefault keeps teammates and environments in git by default: it turns on each
// teammate's Studio repository, moves its settings and then its memory there, and moves an
// environment's settings into the environment's repository. New ones are moved right after they are
// made, those from before once, in the background after a start.
//
// Every step is done once and remembered, so what the user moves back afterwards stays back.
// Memory moves only when memrepo's check holds; otherwise it stays in the database, and Stayed
// says why.
package gitdefault

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

const (
	// startDelay lets the computers come back first after a start.
	startDelay = 2 * time.Minute
	// retryEvery is how long a step that failed waits, and maxTries how often it is tried.
	retryEvery = 6 * time.Hour
	maxTries   = 5
)

// prefix starts the settings keys the steps are remembered under: then the environment's ID, and
// a teammate's after a slash.
const prefix = "git-default/"

// backedUp is the settings key that says BackUp ran.
const backedUp = "git-default-backup"

// Service moves what isn't in git yet.
type Service struct {
	Store *store.Store
	// BackUp copies the database and the repositories, once, before the first move; nil copies
	// nothing.
	BackUp func(context.Context) error
	// TurnOn creates the teammate's repository and clones it into its running computers
	// (gitreview's StudioTurnedOn).
	TurnOn func(context.Context, store.Teammate) error
	// Settings, Memory and Environment are configrepo's, memrepo's and envrepo's Move.
	Settings    func(context.Context, store.Teammate) (store.Teammate, error)
	Memory      func(context.Context, store.Teammate) (memrepo.CheckResult, error)
	Environment func(context.Context, store.Environment) (store.Environment, error)
	// LastCheck is memrepo's: the latest check of a move of the memory, nil before any.
	LastCheck func(context.Context, store.Teammate) (*memrepo.CheckResult, error)
	// Changed tells open tabs that something of an environment moved.
	Changed func(envID string)
	Log     *slog.Logger
	Now     func() time.Time

	kick chan struct{}
}

// New returns s ready to Run and Kick.
func New(s Service) *Service {
	s.kick = make(chan struct{}, 1)
	if s.Now == nil {
		s.Now = time.Now
	}
	return &s
}

// state is what was done for one environment or teammate. A step that is done is never done
// again.
type state struct {
	Repository bool `json:"repository,omitempty"`
	Settings   bool `json:"settings,omitempty"`
	Memory     bool `json:"memory,omitempty"`
	// Stayed says why the memory stayed in the database.
	Stayed string `json:"stayed,omitempty"`
	// Tries counts the failures of the step that is next, tried again after Next.
	Tries int       `json:"tries,omitempty"`
	Next  time.Time `json:"next,omitzero"`
}

func (st state) waits(now time.Time) bool { return st.Tries >= maxTries || now.Before(st.Next) }

func key(env, teammate string) string {
	if teammate == "" {
		return prefix + env
	}
	return prefix + env + "/" + teammate
}

// Kick looks for new teammates and environments now. It never blocks; a nil Service does
// nothing.
func (s *Service) Kick() {
	if s == nil {
		return
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Run moves what isn't in git yet, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	wait := startDelay
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.kick:
			t.Stop()
		case <-t.C:
		}
		s.Pass(ctx)
		wait = time.Hour
	}
}

// Pass goes once over every environment and teammate, one after another: a check of a memory
// takes the embedding model, which has one computer to share with everything else.
func (s *Service) Pass(ctx context.Context) {
	envs, err := s.Store.Environments(ctx)
	if err != nil {
		s.Log.Warn("git by default: environments", "err", err)
		return
	}
	teammates := map[string][]store.Teammate{}
	for _, env := range envs {
		if teammates[env.ID], err = s.Store.Teammates(ctx, env.ID); err != nil {
			s.Log.Warn("git by default: teammates", "environment", env.ID, "err", err)
			return
		}
	}
	if err := s.backUp(ctx, envs, teammates); err != nil {
		if ctx.Err() == nil {
			s.Log.Warn("git by default: nothing moves without a backup; trying again later", "err", err)
		}
		return
	}
	for _, env := range envs {
		s.environment(ctx, env)
		tms := teammates[env.ID]
		for _, tm := range tms {
			if ctx.Err() != nil {
				return
			}
			s.teammate(ctx, tm)
		}
	}
}

// backUp runs BackUp before the first move there is to make.
func (s *Service) backUp(ctx context.Context, envs []store.Environment, teammates map[string][]store.Teammate) error {
	if s.BackUp == nil {
		return nil
	}
	if _, err := s.Store.Setting(ctx, backedUp); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	due := false
	for _, env := range envs {
		due = due || env.SettingsStorage != store.SettingsInRepository
		for _, tm := range teammates[env.ID] {
			due = due || !tm.StudioRepo || tm.SettingsStorage != store.SettingsInRepository || tm.MemoryStorage != store.MemoryInRepository
		}
	}
	if !due {
		return nil
	}
	if err := s.BackUp(ctx); err != nil {
		return err
	}
	return s.Store.SetSetting(ctx, backedUp, []byte(s.Now().UTC().Format(time.RFC3339)))
}

func (s *Service) environment(ctx context.Context, env store.Environment) {
	k := key(env.ID, "")
	st, err := s.load(ctx, k)
	if err != nil || st.Settings || st.waits(s.Now()) {
		return
	}
	if env.SettingsStorage != store.SettingsInRepository {
		back, err := s.movedBack(ctx, env.ID, "")
		if err == nil && !back {
			_, err = s.Environment(ctx, env)
		}
		if err != nil {
			s.failed(ctx, k, st, "an environment's settings", err)
			return
		}
	}
	s.save(ctx, k, state{Settings: true})
	s.changed(env.ID)
}

func (s *Service) teammate(ctx context.Context, tm store.Teammate) {
	k := key(tm.EnvironmentID, tm.ID)
	st, err := s.load(ctx, k)
	if err != nil || st.Memory || st.waits(s.Now()) {
		return
	}
	if !st.Repository {
		if !tm.StudioRepo {
			on, err := s.Store.SetTeammateStudioRepo(ctx, tm.EnvironmentID, tm.ID, true)
			if err == nil {
				if err = s.TurnOn(ctx, on); err != nil {
					// Never on without a repository behind it.
					_, _ = s.Store.SetTeammateStudioRepo(ctx, tm.EnvironmentID, tm.ID, false)
				}
			}
			if err != nil {
				s.failed(ctx, k, st, "a teammate's repository", err)
				return
			}
		}
		st = state{Repository: true}
		s.save(ctx, k, st)
		s.changed(tm.EnvironmentID)
	}
	// Turned off, or moved by hand, since the last step.
	if tm, err = s.Store.Teammate(ctx, tm.EnvironmentID, tm.ID); err != nil {
		return
	}
	if !tm.StudioRepo {
		s.save(ctx, k, state{Repository: true, Settings: true, Memory: true})
		return
	}
	if !st.Settings {
		if tm.SettingsStorage != store.SettingsInRepository {
			back, err := s.movedBack(ctx, tm.EnvironmentID, tm.ID)
			if err == nil && !back {
				_, err = s.Settings(ctx, tm)
			}
			if err != nil {
				s.failed(ctx, k, st, "a teammate's settings", err)
				return
			}
		}
		st = state{Repository: true, Settings: true}
		s.save(ctx, k, st)
		s.changed(tm.EnvironmentID)
		if tm, err = s.Store.Teammate(ctx, tm.EnvironmentID, tm.ID); err != nil {
			return
		}
	}
	done := state{Repository: true, Settings: true, Memory: true}
	if tm.MemoryStorage != store.MemoryInRepository {
		// A check that held, and the memory still in the database: the user looked at the move
		// and left it, or moved back.
		last, err := s.LastCheck(ctx, tm)
		if err == nil && (last == nil || !last.Holds) {
			var res memrepo.CheckResult
			res, err = s.Memory(ctx, tm)
			if errors.Is(err, memrepo.ErrDoesNotHold) {
				done.Stayed, err = "search finds less in the files than in the database", nil
				if len(res.Problems) > 0 {
					done.Stayed = res.Problems[0]
				}
			}
		}
		if err != nil {
			s.failed(ctx, k, st, "a teammate's memory", err)
			return
		}
	}
	s.save(ctx, k, done)
	s.changed(tm.EnvironmentID)
}

// movedBack says whether settings that live in the database lived in the repository before: the
// user moved them back, and they stay.
func (s *Service) movedBack(ctx context.Context, env, teammate string) (bool, error) {
	a, err := s.Store.SettingsAppliedOf(ctx, env, teammate)
	return a.Commit != "", err
}

// Stayed is why Studio left the teammate's memory in the database; empty when it moved, or
// wasn't looked at yet.
func (s *Service) Stayed(ctx context.Context, env, teammate string) string {
	if s == nil {
		return ""
	}
	st, _ := s.load(ctx, key(env, teammate))
	return st.Stayed
}

func (s *Service) load(ctx context.Context, k string) (state, error) {
	var st state
	raw, err := s.Store.Setting(ctx, k)
	if errors.Is(err, store.ErrNotFound) {
		return st, nil
	}
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &st)
	}
	if err != nil {
		s.Log.Warn("git by default: what was done", "key", k, "err", err)
	}
	return st, err
}

func (s *Service) save(ctx context.Context, k string, st state) {
	raw, err := json.Marshal(st)
	if err == nil {
		err = s.Store.SetSetting(ctx, k, raw)
	}
	if err != nil {
		s.Log.Warn("git by default: remember what was done", "key", k, "err", err)
	}
}

// failed remembers a step that failed, for another try later; Studio stopping isn't a failure.
func (s *Service) failed(ctx context.Context, k string, st state, what string, err error) {
	if ctx.Err() != nil {
		return
	}
	st.Tries++
	st.Next = s.Now().Add(retryEvery)
	s.Log.Warn("git by default: moving "+what+" failed", "key", k, "try", st.Tries, "err", err)
	s.save(ctx, k, st)
}

func (s *Service) changed(env string) {
	if s.Changed != nil {
		s.Changed(env)
	}
}
