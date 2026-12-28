package sandboxes

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
)

// A guest agent that goes while Studio stops its computer went with Studio's stop; one that goes
// while nothing stops it, and whose VM is found stopped, went with an unexpected stop, which is
// logged as a warning until the computer runs again. A VM that keeps running is no stop.
func TestWhyAComputerStopped(t *testing.T) {
	shortWatch(t)
	f := newCheckpointFixture(t)
	m, sb, ctx := f.manager, f.sandbox, f.ctx
	var logs syncBuffer
	m.Log = slog.New(slog.NewTextHandler(&logs, nil))
	vm := VMName(sb)

	// Studio's stop.
	f.runtime.setStatus(vm, runtime.StatusRunning)
	if err := m.haltVM(ctx, vm); err != nil {
		t.Fatal(err)
	}
	m.GuestDisconnected(sb.ID)
	if got := m.StopCause(ctx, sb.ID, 0); got != StopByStudio || strings.Contains(logs.String(), "unexpectedly") {
		t.Fatalf("Studio's stop: %q, log %s", got, logs.String())
	}

	// It runs again, then its VM goes by itself.
	m.GuestConnected(ctx, sb.ID)
	f.runtime.setStatus(vm, runtime.StatusRunning)
	if got := m.StopCause(ctx, sb.ID, 0); got != "" {
		t.Fatalf("running again: %q", got)
	}
	f.runtime.setStatus(vm, runtime.StatusStopped)
	m.GuestDisconnected(sb.ID)
	if got := m.StopCause(ctx, sb.ID, 0); got != StopUnexpected {
		t.Fatalf("an unexpected stop: %q", got)
	}
	if l := logs.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "computer stopped unexpectedly") || !strings.Contains(l, "sandbox="+sb.ID) {
		t.Fatalf("log: %s", l)
	}

	// While a mutation holds the sandbox, its stop is Studio's.
	m.GuestConnected(ctx, sb.ID)
	unlock, err := m.tryMutation(sb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.StopCause(ctx, sb.ID, 0); got != StopByStudio {
		t.Fatalf("during a mutation: %q", got)
	}
	unlock()

	// A guest agent that goes while its VM runs on is no stop.
	f.runtime.setStatus(vm, runtime.StatusRunning)
	m.GuestDisconnected(sb.ID)
	if got := m.StopCause(ctx, sb.ID, 0); got != "" {
		t.Fatalf("a VM that runs on: %q", got)
	}
}

// A VM the host's out-of-memory killer ended: the cause and the computer's view say so until it
// runs again, and open tabs hear of it.
func TestAComputerEndedForMemory(t *testing.T) {
	shortWatch(t)
	f := newCheckpointFixture(t)
	m, sb, ctx := f.manager, f.sandbox, f.ctx
	vm := VMName(sb)
	m.Bus = &events.Bus{}
	heard, cancel := m.Bus.Subscribe()
	defer cancel()
	killed := true
	m.KilledForMemory = func(_ context.Context, name string, since time.Time) bool {
		if name != vm || time.Since(since) < killLead || time.Since(since) > killLead+time.Minute {
			t.Errorf("asked about %s since %s", name, since)
		}
		return killed
	}
	reason := func() string {
		t.Helper()
		v, err := m.Get(ctx, sb.EnvironmentID, sb.ID)
		if err != nil {
			t.Fatal(err)
		}
		return v.StopReason
	}
	f.runtime.setStatus(vm, runtime.StatusStopped)
	m.GuestDisconnected(sb.ID)
	if got := m.StopCause(ctx, sb.ID, 0); got != StopMemory || reason() != StopMemory {
		t.Fatalf("cause %q, view %q", got, reason())
	}
	select {
	case e := <-heard:
		if e.Topic != events.TopicSandboxes || e.ID != sb.ID {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	m.GuestConnected(ctx, sb.ID)
	if got := reason(); got != "" {
		t.Fatalf("running again: %q", got)
	}
	killed = false
	m.GuestDisconnected(sb.ID)
	if got := reason(); got != StopUnexpected {
		t.Fatalf("another stop: %q", got)
	}
}

func shortWatch(t *testing.T) {
	watch, poll, grace := disconnectWatch, disconnectPoll, disconnectGrace
	disconnectWatch, disconnectPoll, disconnectGrace = 500*time.Millisecond, 10*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { disconnectWatch, disconnectPoll, disconnectGrace = watch, poll, grace })
}

// What ends with a computer may ask why before the guest's session is gone from the hub: the
// stop is still found unexpected, not taken for a guest that is connected.
func TestWhyAskedBeforeTheGuestIsGone(t *testing.T) {
	shortWatch(t)
	f := newCheckpointFixture(t)
	m, sb, ctx := f.manager, f.sandbox, f.ctx
	m.Hub.OnDisconnect = m.GuestDisconnected
	dir, err := os.MkdirTemp("", "sw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s")
	if err := m.Hub.Listen(sb.ID, socket); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Hub.Disconnect(sb.ID) })
	guest, err := connectGuest(socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Hub.WaitConnected(ctx, sb.ID); err != nil {
		t.Fatal(err)
	}
	f.runtime.setStatus(VMName(sb), runtime.StatusStopped)
	why := make(chan string, 1)
	go func() { why <- m.StopCause(ctx, sb.ID, 3*time.Second) }()
	time.Sleep(20 * time.Millisecond) // asked while the session still stands
	guest.Close()
	if got := <-why; got != StopUnexpected {
		t.Fatalf("got %q", got)
	}
}

// A computer that stopped while Studio was down has nothing looking into it: asking why waits
// out the grace, not the whole wait.
func TestWhyWithNothingWatching(t *testing.T) {
	shortWatch(t)
	f := newCheckpointFixture(t)
	f.runtime.setStatus(VMName(f.sandbox), runtime.StatusStopped)
	start := time.Now()
	if got := f.manager.StopCause(f.ctx, f.sandbox.ID, 5*time.Second); got != "" || time.Since(start) > time.Second {
		t.Fatalf("%q after %s", got, time.Since(start))
	}
}
