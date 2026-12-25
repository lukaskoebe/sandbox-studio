package runtime

import (
	"context"
	"errors"
	"fmt"
	"time"

	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// A graceful stop has msb drain the VM: its guest agent unmounts the disks and powers off. In a
// VM that msb 0.8.3 to 0.8.5 started, that teardown can hang and never power off ("teardown:
// deadline reached, skipping remaining mounts" and then nothing). msb then shows the VM draining
// for good, waits for it without end, and every later stop, start or rebase of the computer fails
// the same way. msb 0.8.6 fixed it (#2344) in the guest's agent, which a VM that runs on through
// Studio's update doesn't have yet. On Windows it isn't all: a VM that 0.8.7 started has hung
// after "teardown: deadline reached, proceeding to poweroff" (2026-12-25). So this stays.
//
// So once a VM has drained for stuckAfter, and its disks have written nothing for stuckQuiet,
// Studio kills it. By then its kernel has written back what it held: Linux writes a dirty page
// back within about 35 seconds. A guest that keeps writing is left to finish until stuckMaxWait,
// and its stop then fails as before, without a kill.
var (
	stuckAfter   = 40 * time.Second
	stuckQuiet   = 10 * time.Second
	stuckPoll    = time.Second
	stuckMaxWait = 2 * time.Minute
	stuckKill    = 10 * time.Second
)

// stopTimedOut reports whether a stop ran out of time without a kill. The SDK's own deadline has
// another kind than msb's.
func stopTimedOut(err error) bool {
	return msb.IsKind(err, msb.ErrStopTimeout) || msb.IsKind(err, msb.ErrSandboxStopTimedOut)
}

// errStillDraining is a stop's error for a VM that was draining already and kept writing.
var errStillDraining = errors.New("the VM is still shutting down (status is draining) and still writing to its disks")

// drainingVM is what endStuckDrain needs of a VM whose graceful stop didn't finish.
type drainingVM interface {
	status(ctx context.Context) (Status, error)
	diskWrites(ctx context.Context) (uint64, error)
	kill(ctx context.Context) error
}

// msbDraining is drainingVM on msb's handle.
type msbDraining struct{ h *msb.Sandbox }

func (v msbDraining) status(ctx context.Context) (Status, error) { return statusNow(ctx, v.h) }

func (v msbDraining) diskWrites(ctx context.Context) (uint64, error) {
	m, err := v.h.Metrics(ctx)
	if err != nil {
		return 0, err
	}
	return m.DiskWriteBytes, nil
}

func (v msbDraining) kill(ctx context.Context) error {
	return v.h.Kill(ctx, msb.WithKillTimeout(stuckKill))
}

// endStuckDrain waits for a VM that has drained since since, and kills it once that is
// stuckAfter ago and its disks have been quiet for stuckQuiet. While msb hasn't said once what
// the disks write, it waits stuckAfter+stuckQuiet instead; once it has, only readings count,
// and a failed one is never quiet: the disk counter only grows, so the next good reading says
// whether the disks wrote since the last. It returns whether it killed the VM, and nil once
// the VM is stopped either way; timedOut, when the guest kept writing until stuckMaxWait; and
// timedOut joined with the cause when ctx ended or the kill failed.
func endStuckDrain(ctx context.Context, vm drainingVM, since time.Time, timedOut error) (bool, error) {
	start := time.Now()
	var written uint64
	var quietSince time.Time // zero until a reading succeeds
	for {
		if s, err := vm.status(ctx); err == nil && stopped(s) {
			return false, nil
		}
		now := time.Now()
		w, err := vm.diskWrites(ctx)
		if err == nil && (quietSince.IsZero() || w != written) {
			written, quietSince = w, now
		}
		var quiet bool
		switch {
		case err == nil:
			quiet = now.Sub(quietSince) >= stuckQuiet
		case quietSince.IsZero(): // blind so far
			quiet = now.Sub(since) >= stuckAfter+stuckQuiet
		}
		if quiet && now.Sub(since) >= stuckAfter {
			if err := vm.kill(ctx); err != nil {
				return false, errors.Join(timedOut, fmt.Errorf("force stop of a VM that drained for %s: %w", now.Sub(since).Round(time.Second), err))
			}
			return true, nil
		}
		if now.Sub(start) >= stuckMaxWait {
			return false, timedOut
		}
		select {
		case <-ctx.Done():
			return false, errors.Join(timedOut, ctx.Err())
		case <-time.After(stuckPoll):
		}
	}
}

// stopped reports whether s is a VM that no longer runs.
func stopped(s Status) bool {
	return s == StatusStopped || s == StatusCrashed || s == StatusCreated || s == StatusAbsent
}

// drainStart returns when Studio first asked name to stop, or saw it draining, and records now
// if it hasn't yet.
func (r *Runtime) drainStart(name string) time.Time {
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	if since, ok := r.drainSince[name]; ok {
		return since
	}
	if r.drainSince == nil {
		r.drainSince = map[string]time.Time{}
	}
	now := time.Now()
	r.drainSince[name] = now
	return now
}

// drainEnd forgets name's drain, once it stopped or is seen running again.
func (r *Runtime) drainEnd(name string) {
	r.drainMu.Lock()
	defer r.drainMu.Unlock()
	delete(r.drainSince, name)
}
