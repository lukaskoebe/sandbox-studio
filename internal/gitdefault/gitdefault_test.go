package gitdefault

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/memrepo"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

type fixture struct {
	*Service
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	env   store.Environment
	tm    store.Teammate
	did   []string
	fail  map[string]error
	check memrepo.CheckResult
	last  *memrepo.CheckResult
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, ctx: ctx, st: st, fail: map[string]error{}, now: time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)}
	if f.env, err = st.CreateEnvironment(ctx, "Work"); err != nil {
		t.Fatal(err)
	}
	if f.tm, err = st.CreateTeammate(ctx, store.Teammate{EnvironmentID: f.env.ID, Name: "Iris", Harness: "claude"}); err != nil {
		t.Fatal(err)
	}
	step := func(name string) error {
		f.did = append(f.did, name)
		return f.fail[name]
	}
	f.Service = New(Service{Store: st, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return f.now },
		TurnOn: func(context.Context, store.Teammate) error { return step("repository") },
		Settings: func(ctx context.Context, tm store.Teammate) (store.Teammate, error) {
			if err := step("settings"); err != nil {
				return tm, err
			}
			return st.SetTeammateSettingsStorage(ctx, tm.EnvironmentID, tm.ID, store.SettingsInRepository)
		},
		Memory: func(ctx context.Context, tm store.Teammate) (memrepo.CheckResult, error) {
			if err := step("memory"); err != nil {
				return f.check, err
			}
			_, err := st.SetTeammateMemoryStorage(ctx, tm.EnvironmentID, tm.ID, store.MemoryInRepository)
			return f.check, err
		},
		Environment: func(ctx context.Context, env store.Environment) (store.Environment, error) {
			if err := step("environment"); err != nil {
				return env, err
			}
			return st.SetEnvironmentSettingsStorage(ctx, env.ID, store.SettingsInRepository)
		},
		LastCheck: func(context.Context, store.Teammate) (*memrepo.CheckResult, error) { return f.last, nil },
	})
	return f
}

// pass runs one pass and checks the steps it took and where the teammate's things are after it.
func (f *fixture) pass(steps string, repo bool, settings, mem string) {
	f.t.Helper()
	f.did = nil
	f.Pass(f.ctx)
	if got := strings.Join(f.did, " "); got != steps {
		f.t.Errorf("steps %q, want %q", got, steps)
	}
	tm, err := f.st.Teammate(f.ctx, f.env.ID, f.tm.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if tm.StudioRepo != repo || tm.SettingsStorage != settings || tm.MemoryStorage != mem {
		f.t.Errorf("repository %v, settings in the %s, memory in the %s", tm.StudioRepo, tm.SettingsStorage, tm.MemoryStorage)
	}
}

const (
	inRepo = store.SettingsInRepository
	inDB   = store.SettingsInDatabase
)

func TestEverythingMovesOnce(t *testing.T) {
	f := newFixture(t)
	f.pass("environment repository settings memory", true, inRepo, inRepo)
	f.pass("", true, inRepo, inRepo)
	// What the user moves back stays back, the repository too.
	if _, err := f.st.SetTeammateMemoryStorage(f.ctx, f.env.ID, f.tm.ID, inDB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetTeammateSettingsStorage(f.ctx, f.env.ID, f.tm.ID, inDB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetTeammateStudioRepo(f.ctx, f.env.ID, f.tm.ID, false); err != nil {
		t.Fatal(err)
	}
	f.pass("", false, inDB, inDB)
	// A new teammate is moved by the next pass.
	if _, err := f.st.CreateTeammate(f.ctx, store.Teammate{EnvironmentID: f.env.ID, Name: "Otto", Harness: "claude"}); err != nil {
		t.Fatal(err)
	}
	f.pass("repository settings memory", false, inDB, inDB)
}

func TestMemoryThatDoesNotHoldStays(t *testing.T) {
	f := newFixture(t)
	f.fail["memory"], f.check.Problems = memrepo.ErrDoesNotHold, []string{"2 conflicts are open"}
	f.pass("environment repository settings memory", true, inRepo, inDB)
	if got := f.Stayed(f.ctx, f.env.ID, f.tm.ID); got != "2 conflicts are open" {
		t.Errorf("stayed: %q", got)
	}
	f.pass("", true, inRepo, inDB)
}

func TestFailedStepIsTriedAgainLater(t *testing.T) {
	f := newFixture(t)
	f.fail["repository"] = errors.New("disk full")
	f.pass("environment repository", false, inDB, inDB)
	f.pass("", false, inDB, inDB)
	f.now = f.now.Add(retryEvery)
	f.fail = map[string]error{"memory": memrepo.ErrCheckTooLong}
	f.pass("repository settings memory", true, inRepo, inDB)
	for range maxTries + 2 {
		f.now = f.now.Add(retryEvery)
		f.Pass(f.ctx)
	}
	if n := len(slices.DeleteFunc(f.did, func(s string) bool { return s != "memory" })); n != maxTries {
		t.Errorf("tried the memory %d times, want %d", n, maxTries)
	}
}

// Nothing moves before a backup was made, and it is made once.
func TestBackUpComesFirst(t *testing.T) {
	f := newFixture(t)
	n := 0
	fail := errors.New("disk full")
	f.BackUp = func(context.Context) error { n++; f.did = append(f.did, "backup"); return fail }
	f.pass("backup", false, inDB, inDB)
	fail = nil
	f.pass("backup environment repository settings memory", true, inRepo, inRepo)
	if _, err := f.st.CreateTeammate(f.ctx, store.Teammate{EnvironmentID: f.env.ID, Name: "Otto", Harness: "claude"}); err != nil {
		t.Fatal(err)
	}
	f.pass("repository settings memory", true, inRepo, inRepo)
	if n != 2 {
		t.Errorf("%d backups", n)
	}
}

// What was moved back before this version stays back.
func TestMovedBackBefore(t *testing.T) {
	f := newFixture(t)
	for _, tm := range []string{"", f.tm.ID} {
		if err := f.st.SetSettingsApplied(f.ctx, f.env.ID, tm, store.SettingsApplied{Commit: "abc"}); err != nil {
			t.Fatal(err)
		}
	}
	f.last = &memrepo.CheckResult{Holds: true}
	f.pass("repository", true, inDB, inDB)
}
