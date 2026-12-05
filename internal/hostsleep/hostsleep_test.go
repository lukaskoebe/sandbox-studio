package hostsleep

import (
	"context"
	"testing"
	"time"
)

// fakeClock is a host whose clocks the test moves: awake moves both the wall clock and the
// monotonic clocks, sleep only the wall clock and the sleep counter.
type fakeClock struct {
	wall   time.Time
	asleep time.Duration
}

func (c *fakeClock) read() Reading         { return Reading{Wall: c.wall, Asleep: c.asleep} }
func (c *fakeClock) awake(d time.Duration) { c.wall = c.wall.Add(d) }
func (c *fakeClock) sleep(d time.Duration) { c.wall = c.wall.Add(d); c.asleep += d }

var t0 = time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)

func newWatcher() (*Watcher, *fakeClock) {
	c := &fakeClock{wall: t0, asleep: 3 * time.Hour} // asleep since boot: only changes count
	return &Watcher{Clock: c.read}, c
}

func TestWatcherRecordsSleeps(t *testing.T) {
	w, c := newWatcher()
	w.Poll()
	c.awake(2 * time.Minute)
	w.Poll()
	if got := w.Sleeps(); len(got) != 0 {
		t.Fatalf("awake host slept: %+v", got)
	}
	// Asleep from 14:02 to 16:10, noticed by the next look 3 s after the wake.
	c.sleep(2*time.Hour + 8*time.Minute)
	c.awake(3 * time.Second)
	w.Poll()
	got := w.Sleeps()
	want := Sleep{Start: t0.Add(2*time.Minute + 3*time.Second), End: t0.Add(2*time.Hour + 10*time.Minute + 3*time.Second)}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("sleeps %+v, want %+v", got, want)
	}
	// A short sleep is ignored, and so is a counter that goes back.
	c.awake(time.Hour)
	c.sleep(2 * time.Second)
	w.Poll()
	c.asleep -= time.Minute
	c.awake(time.Second)
	w.Poll()
	if got := w.Sleeps(); len(got) != 1 {
		t.Fatalf("sleeps %+v", got)
	}
}

// TestWatcherLooksOnDemand: Sleeps looks at the clocks itself, so a hook that reaches Studio
// before Run's next look still sees the sleep it woke from.
func TestWatcherLooksOnDemand(t *testing.T) {
	w, c := newWatcher()
	w.Poll()
	c.sleep(time.Hour)
	c.awake(500 * time.Millisecond)
	if got := w.Sleeps(); len(got) != 1 || got[0].End != c.wall {
		t.Fatalf("sleeps %+v", got)
	}
}

// TestWatcherStartsNoEarlierThanTheLastLook: a sleep can't have begun before the last look,
// even when the wall clock advanced less than the counter (it was set back meanwhile).
func TestWatcherStartsNoEarlierThanTheLastLook(t *testing.T) {
	w, c := newWatcher()
	w.Poll()
	c.asleep += time.Hour
	c.wall = c.wall.Add(10 * time.Minute)
	got := w.Sleeps()
	if len(got) != 1 || got[0].Start != t0 || got[0].End != t0.Add(10*time.Minute) {
		t.Fatalf("sleeps %+v", got)
	}
	// A wall clock set back across the whole sleep gives no times.
	c.asleep += time.Hour
	c.wall = c.wall.Add(-time.Hour)
	if got := w.Sleeps(); len(got) != 1 {
		t.Fatalf("sleeps %+v", got)
	}
}

// TestWatcherMergesAndBounds: dark wakes a minute long join one sleep; old sleeps and those
// over keepMax go.
func TestWatcherMergesAndBounds(t *testing.T) {
	w, c := newWatcher()
	w.Poll()
	for range 5 {
		c.sleep(time.Hour)
		c.awake(time.Minute)
		w.Poll()
	}
	// The first ends at its look, a minute late, so it starts a minute late too.
	got := w.Sleeps()
	if len(got) != 1 || got[0].Start != t0.Add(time.Minute) || got[0].End != c.wall {
		t.Fatalf("dark wakes: %+v", got)
	}
	for range keepMax + 5 {
		c.awake(time.Hour)
		w.Poll()
		c.sleep(10 * time.Minute)
		w.Poll()
	}
	got = w.Sleeps()
	if len(got) != keepMax || got[len(got)-1].End != c.wall {
		t.Fatalf("%d sleeps, last %+v", len(got), got[len(got)-1])
	}
	c.awake(keepFor + time.Hour)
	w.Poll()
	if got := w.Sleeps(); len(got) != 0 {
		t.Fatalf("a week later: %+v", got)
	}
}

func TestWatcherRun(t *testing.T) {
	w, c := newWatcher()
	w.Every = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	// The first look is the base; poll until Run has taken it, then sleep.
	for {
		w.mu.Lock()
		have := w.have
		w.mu.Unlock()
		if have {
			break
		}
		time.Sleep(time.Millisecond)
	}
	w.mu.Lock()
	c.sleep(time.Hour)
	w.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		w.mu.Lock()
		n := len(w.sleeps)
		w.mu.Unlock()
		if n == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Run never noticed the sleep")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestSystemClock reads the real clocks: they must work, and an awake test host sleeps for
// no measurable time between two looks.
func TestSystemClock(t *testing.T) {
	a := systemClock()
	time.Sleep(10 * time.Millisecond)
	b := systemClock()
	if a.Wall.IsZero() || b.Wall.Before(a.Wall) {
		t.Fatalf("wall %v then %v", a.Wall, b.Wall)
	}
	// Windows' interrupt times move in clock ticks of about 16 ms, so allow some jitter.
	if d := b.Asleep - a.Asleep; d < -100*time.Millisecond || d > time.Second {
		t.Fatalf("asleep moved %v while awake", d)
	}
	if d := fallback.read().Asleep; d < -time.Second || d > time.Second {
		t.Logf("fallback clock says %v asleep since the test started (a wall clock step?)", d)
	}
}
