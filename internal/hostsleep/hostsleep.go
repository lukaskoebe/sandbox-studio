// Package hostsleep notices when the host computer slept and tells agents whose tool calls
// ran across a sleep.
//
// While the host sleeps its microVMs are frozen with it. When it wakes, the guests' clocks
// catch up at once (KVM's kvmclock follows the host's boot time), so a timer in a tool call
// that was running, such as Claude Code's Bash timeout or an MCP request's, fires as if the
// command had hung. The agent then sees a timeout it can't explain. Studio sleeps too, so it
// can tell from its own clocks when the host slept, and the guest's hooks ask it after each
// tool call (internal/agenthook, ToolEnd).
//
// The sleep is read from counters the OS keeps, never inferred from timers: Linux's
// CLOCK_BOOTTIME runs on through a suspend and CLOCK_MONOTONIC doesn't, macOS has the same
// pair, and Windows has its interrupt time with and without sleep. Their difference grows by
// exactly the time asleep, so the watcher only has to look at it now and then.
package hostsleep

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Sleep is one time the host slept, in Studio's wall clock. Sleeps closer together than
// mergeGap are one: a laptop that wakes in the dark for a minute to check mail and sleeps
// again was asleep the whole night as far as an agent is concerned.
type Sleep struct {
	Start, End time.Time
}

// Reading is one look at the clocks: the wall time and how long the host has been asleep
// since some fixed point (since boot on Linux and macOS, since Studio started on Windows).
// Only differences of Asleep mean anything.
type Reading struct {
	Wall   time.Time
	Asleep time.Duration
}

const (
	// defaultEvery is how often Run looks. A sleep is noticed this long after the wake at
	// worst, and Sleeps looks itself, so a hook that comes first sees it anyway.
	defaultEvery = 5 * time.Second
	// defaultMinSleep is the shortest sleep kept: no timer of a tool call notices less.
	defaultMinSleep = 5 * time.Second
	// mergeGap joins sleeps with less time awake between them.
	mergeGap = 2 * time.Minute
	// keepFor and keepMax bound the sleeps kept: a tool call or a turn that ran longer than
	// a week across more than 32 sleeps is told about the last ones.
	keepFor = 7 * 24 * time.Hour
	keepMax = 32
)

// Watcher keeps the recent sleeps. Its zero value reads the system's clocks.
type Watcher struct {
	// Clock reads the clocks; nil reads the system's. Tests inject one.
	Clock    func() Reading
	Every    time.Duration
	MinSleep time.Duration
	Log      *slog.Logger

	mu     sync.Mutex
	last   Reading
	have   bool
	sleeps []Sleep
}

// Run looks at the clocks every Every until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = defaultEvery
	}
	w.Poll()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Poll()
		}
	}
}

// Poll looks at the clocks once and records a sleep since the last look.
func (w *Watcher) Poll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.poll()
}

// Sleeps returns the recent sleeps, oldest first. It looks at the clocks first: a guest's
// hook can reach Studio in the first second after a wake, before Run's next look.
func (w *Watcher) Sleeps() []Sleep {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.poll()
	return append([]Sleep(nil), w.sleeps...)
}

func (w *Watcher) poll() {
	clock := w.Clock
	if clock == nil {
		clock = systemClock
	}
	r := clock()
	r.Wall = r.Wall.Round(0) // wall time only: a monotonic reading would hide the sleep
	if !w.have {
		w.last, w.have = r, true
		return
	}
	prev := w.last
	w.last = r
	defer w.prune(r.Wall)
	asleep := r.Asleep - prev.Asleep
	minSleep := w.MinSleep
	if minSleep <= 0 {
		minSleep = defaultMinSleep
	}
	if asleep < minSleep {
		// A counter that went back or barely moved: nothing slept. The base moves on, so
		// rounding in the fallback clock never adds up to a sleep.
		return
	}
	// The sleep ended at the latest now and lasted asleep; it can't have begun before the
	// last look. Ending it late errs towards telling an agent rather than not.
	s := Sleep{Start: r.Wall.Add(-asleep), End: r.Wall}
	if s.Start.Before(prev.Wall) {
		s.Start = prev.Wall
	}
	if !s.End.After(s.Start) {
		return // the wall clock went back across the sleep: no times to give
	}
	if w.Log != nil {
		w.Log.Info("the host slept", "from", s.Start.Format(time.RFC3339), "to", s.End.Format(time.RFC3339), "asleep", asleep.Round(time.Second).String())
	}
	if n := len(w.sleeps); n > 0 && s.Start.Sub(w.sleeps[n-1].End) < mergeGap {
		w.sleeps[n-1].End = s.End
	} else {
		w.sleeps = append(w.sleeps, s)
	}
}

// prune drops the sleeps over keepMax and those that ended more than keepFor ago.
func (w *Watcher) prune(now time.Time) {
	for len(w.sleeps) > 0 && (len(w.sleeps) > keepMax || now.Sub(w.sleeps[0].End) > keepFor) {
		w.sleeps = w.sleeps[1:]
	}
}

// sinceStart is the fallback clock: the wall clock's advance minus Go's monotonic clock's
// since Studio started. On Linux and macOS Go's monotonic clock stops while the host sleeps
// and the wall clock doesn't. It also counts a step of the wall clock, so it is used only
// where the OS has no counter.
type sinceStart struct {
	base time.Time
}

func (s sinceStart) read() Reading {
	now := time.Now()
	return Reading{Wall: now.Round(0), Asleep: now.Round(0).Sub(s.base.Round(0)) - now.Sub(s.base)}
}

var fallback = sinceStart{base: time.Now()}
