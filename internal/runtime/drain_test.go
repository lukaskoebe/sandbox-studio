package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// fakeDrain is a VM stuck draining: states and writes answer each poll, counted from 0.
type fakeDrain struct {
	mu       sync.Mutex
	polls    int
	states   func(poll int) Status
	writes   func(poll int) (uint64, error)
	killErr  error
	kills    int
	killedAt time.Time
}

func (f *fakeDrain) status(context.Context) (Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	if f.states == nil {
		return StatusDraining, nil
	}
	return f.states(f.polls - 1), nil
}

func (f *fakeDrain) diskWrites(context.Context) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes == nil {
		return 7, nil
	}
	return f.writes(f.polls - 1)
}

func (f *fakeDrain) kill(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills++
	f.killedAt = time.Now()
	return f.killErr
}

// shortDrain shrinks the waits for a test.
func shortDrain(t *testing.T) {
	t.Helper()
	after, quiet, poll, maxWait := stuckAfter, stuckQuiet, stuckPoll, stuckMaxWait
	stuckAfter, stuckQuiet, stuckPoll, stuckMaxWait = 60*time.Millisecond, 30*time.Millisecond, 2*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { stuckAfter, stuckQuiet, stuckPoll, stuckMaxWait = after, quiet, poll, maxWait })
}

var errTimedOut = errors.New("graceful stop timed out")

func TestEndStuckDrainKillsOnceQuiet(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{}
	since := time.Now()
	killed, err := endStuckDrain(context.Background(), vm, since, errTimedOut)
	if err != nil || !killed || vm.kills != 1 {
		t.Fatalf("killed %v, err %v, kills %d: want one kill", killed, err, vm.kills)
	}
	if got := vm.killedAt.Sub(since); got < stuckAfter {
		t.Fatalf("killed %s after the drain began, before stuckAfter %s", got, stuckAfter)
	}
}

// TestEndStuckDrainLongDrained: a VM that drained long ago, as after an earlier stop timed
// out, is killed once its disks were quiet, without waiting stuckAfter again.
func TestEndStuckDrainLongDrained(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{}
	start := time.Now()
	killed, err := endStuckDrain(context.Background(), vm, start.Add(-time.Hour), errTimedOut)
	if err != nil || !killed {
		t.Fatalf("killed %v, err %v: want a kill", killed, err)
	}
	if got := vm.killedAt.Sub(start); got < stuckQuiet || got >= stuckMaxWait {
		t.Fatalf("killed after %s: want once quiet for %s", got, stuckQuiet)
	}
}

func TestEndStuckDrainStopsOnItsOwn(t *testing.T) {
	shortDrain(t)
	// The VM stops by its third poll, long before its disks could count as quiet, however slow
	// the machine's polls are.
	stuckQuiet = time.Minute
	for _, end := range []Status{StatusStopped, StatusCrashed} {
		vm := &fakeDrain{states: func(poll int) Status {
			if poll >= 3 {
				return end
			}
			return StatusDraining
		}}
		killed, err := endStuckDrain(context.Background(), vm, time.Now().Add(-time.Hour), errTimedOut)
		if err != nil || killed || vm.kills != 0 {
			t.Fatalf("%s: killed %v, err %v, kills %d: want no kill", end, killed, err, vm.kills)
		}
	}
}

// TestEndStuckDrainWaitsWhileWriting: disks that still write hold the kill off until they
// have been quiet for stuckQuiet.
func TestEndStuckDrainWaitsWhileWriting(t *testing.T) {
	shortDrain(t)
	var mu sync.Mutex
	var lastWrite time.Time
	var written uint64
	// The disks write for 100 ms by the clock, not for a number of polls: Windows' timer ticks
	// every 15.6 ms, so 40 polls would outlast stuckMaxWait there.
	writeUntil := time.Now().Add(100 * time.Millisecond)
	vm := &fakeDrain{writes: func(int) (uint64, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().Before(writeUntil) {
			written++
			lastWrite = time.Now()
		}
		return written, nil
	}}
	killed, err := endStuckDrain(context.Background(), vm, time.Now().Add(-time.Hour), errTimedOut)
	if err != nil || !killed {
		t.Fatalf("killed %v, err %v: want a kill once quiet", killed, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := vm.killedAt.Sub(lastWrite); got < stuckQuiet {
		t.Fatalf("killed %s after the last write, before %s of quiet", got, stuckQuiet)
	}
}

func TestEndStuckDrainGivesUpWhileWriting(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{writes: func(poll int) (uint64, error) { return uint64(poll), nil }}
	start := time.Now()
	killed, err := endStuckDrain(context.Background(), vm, start.Add(-time.Hour), errTimedOut)
	if killed || vm.kills != 0 || !errors.Is(err, errTimedOut) {
		t.Fatalf("killed %v, kills %d, err %v: want the timeout and no kill", killed, vm.kills, err)
	}
	if got := time.Since(start); got < stuckMaxWait {
		t.Fatalf("gave up after %s, before stuckMaxWait %s", got, stuckMaxWait)
	}
}

// TestEndStuckDrainBlind: when msb can't say what the disks write, the kill waits
// stuckAfter+stuckQuiet from the drain's start.
func TestEndStuckDrainBlind(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{writes: func(int) (uint64, error) { return 0, errors.New("no metrics") }}
	since := time.Now()
	killed, err := endStuckDrain(context.Background(), vm, since, errTimedOut)
	if err != nil || !killed {
		t.Fatalf("killed %v, err %v: want a kill", killed, err)
	}
	if got := vm.killedAt.Sub(since); got < stuckAfter+stuckQuiet {
		t.Fatalf("killed %s after the drain began, before %s", got, stuckAfter+stuckQuiet)
	}
}

// TestEndStuckDrainFailedReadThenWriting: one failed reading doesn't make the rest blind:
// readings that keep climbing after it hold the kill off until stuckMaxWait.
func TestEndStuckDrainFailedReadThenWriting(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{writes: func(poll int) (uint64, error) {
		if poll == 0 {
			return 0, errors.New("metrics not ready")
		}
		return uint64(poll), nil
	}}
	start := time.Now()
	killed, err := endStuckDrain(context.Background(), vm, start, errTimedOut)
	if killed || vm.kills != 0 || !errors.Is(err, errTimedOut) {
		t.Fatalf("killed %v, kills %d, err %v: want the timeout and no kill", killed, vm.kills, err)
	}
	if got := time.Since(start); got < stuckMaxWait {
		t.Fatalf("gave up after %s, before stuckMaxWait %s", got, stuckMaxWait)
	}
}

// TestEndStuckDrainFailedReadIsNotQuiet: once a reading succeeded, failed ones after it never
// count as quiet disks.
func TestEndStuckDrainFailedReadIsNotQuiet(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{writes: func(poll int) (uint64, error) {
		if poll == 0 {
			return 5, nil
		}
		return 0, errors.New("no metrics")
	}}
	killed, err := endStuckDrain(context.Background(), vm, time.Now(), errTimedOut)
	if killed || vm.kills != 0 || !errors.Is(err, errTimedOut) {
		t.Fatalf("killed %v, kills %d, err %v: want the timeout and no kill", killed, vm.kills, err)
	}
}

func TestEndStuckDrainCanceled(t *testing.T) {
	shortDrain(t)
	vm := &fakeDrain{writes: func(poll int) (uint64, error) { return uint64(poll), nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	killed, err := endStuckDrain(ctx, vm, time.Now().Add(-time.Hour), errTimedOut)
	if killed || vm.kills != 0 || !errors.Is(err, errTimedOut) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("killed %v, kills %d, err %v: want the timeout and the deadline, no kill", killed, vm.kills, err)
	}
}

func TestEndStuckDrainKillFails(t *testing.T) {
	shortDrain(t)
	refused := errors.New("kill refused")
	vm := &fakeDrain{killErr: refused}
	killed, err := endStuckDrain(context.Background(), vm, time.Now().Add(-time.Hour), errTimedOut)
	if killed || !errors.Is(err, errTimedOut) || !errors.Is(err, refused) {
		t.Fatalf("killed %v, err %v: want the timeout and the kill's error", killed, err)
	}
}

func TestDrainStartRemembers(t *testing.T) {
	r := New(Options{})
	first := r.drainStart("vm-a")
	time.Sleep(time.Millisecond)
	if again := r.drainStart("vm-a"); !again.Equal(first) {
		t.Fatalf("second drainStart %v, want the first %v", again, first)
	}
	if other := r.drainStart("vm-b"); !other.After(first) {
		t.Fatalf("vm-b's drain %v shares vm-a's %v", other, first)
	}
	r.drainEnd("vm-a")
	time.Sleep(time.Millisecond)
	if fresh := r.drainStart("vm-a"); !fresh.After(first) {
		t.Fatalf("drainStart after drainEnd %v, want a new time after %v", fresh, first)
	}
}

// TestStartForgetsDrain: a VM that runs again has no drain left of its last stop, so a later
// stop that finds it draining doesn't count from that one and skip stuckAfter. A start that
// fails keeps it.
func TestStartForgetsDrain(t *testing.T) {
	r := New(Options{})
	was := startDetached
	t.Cleanup(func() { startDetached = was })
	refused := errors.New("refused")
	startDetached = func(context.Context, string) (*msb.Sandbox, error) { return nil, refused }
	first := r.drainStart("vm-a")
	time.Sleep(time.Millisecond)
	if _, err := r.startVM(context.Background(), "vm-a"); !errors.Is(err, refused) {
		t.Fatalf("startVM: %v, want the refusal", err)
	}
	if kept := r.drainStart("vm-a"); !kept.Equal(first) {
		t.Fatalf("drainStart after a failed start %v, want the drain's %v", kept, first)
	}
	startDetached = func(context.Context, string) (*msb.Sandbox, error) { return nil, nil }
	if _, err := r.startVM(context.Background(), "vm-a"); err != nil {
		t.Fatalf("startVM: %v", err)
	}
	if fresh := r.drainStart("vm-a"); !fresh.After(first) {
		t.Fatalf("drainStart after a start %v, want a new time after %v", fresh, first)
	}
}
