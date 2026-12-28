package sandboxes

import (
	"context"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Why a computer stopped. Studio's own stops (the user's Stop, a rebase, a resize, a checkpoint
// restore, moving disks, a copy's VM) go through haltVM, which marks the VM, and most hold the
// sandbox's mutation while they run. A guest agent that disconnects while its VM is marked, or
// while a mutation holds the sandbox, went with a stop Studio made. One that disconnects
// otherwise, and whose VM is then found stopped, stopped unexpectedly: the VM exited by itself,
// crashed, or was killed. When the host's journal says an out-of-memory killer ended it
// (KilledForMemory), it stopped for want of memory. Either is logged as a warning, the
// computer's view says it until it runs again (View.StopReason), and so does what ended with
// it (StopCause): a job, a harness's background task.

// Causes of a computer's stop, as StopCause says them.
const (
	StopByStudio   = "studio"     // the user or Studio stopped it
	StopUnexpected = "unexpected" // it stopped without a stop from Studio
	StopMemory     = "memory"     // the host ran out of memory, and its out-of-memory killer ended it
)

// stopMarks are the VMs Studio stopped since they last started, by VM name, and the sandboxes
// whose computer stopped unexpectedly since, by ID.
type stopMarks struct {
	byVM     sync.Map // VM name → time.Time of Studio's stop
	lost     sync.Map // sandbox ID → StopUnexpected or StopMemory
	watching sync.Map // sandbox ID → int, GuestDisconnected's looking into its guest's going
}

// started forgets the marks of rec's VM, which runs again.
func (s *stopMarks) started(rec store.Sandbox) {
	s.byVM.Delete(VMName(rec))
	s.lost.Delete(rec.ID)
}

// haltVM stops the VM name, marked as Studio's stop.
func (m *Manager) haltVM(ctx context.Context, name string) error {
	m.stops.byVM.Store(name, time.Now())
	return m.Runtime.Stop(ctx, name)
}

// watch counts a GuestDisconnected of sandbox id begun (1) or done (-1).
func (m *Manager) watch(id string, d int) { count(&m.stops.watching, id, d) }

// hold counts a mutation of sandbox id taken (1) or let go (-1).
func (m *Manager) hold(id string, d int) { count(&m.held, id, d) }

// count adds d to counts[id], which goes when it reaches 0.
func count(counts *sync.Map, id string, d int) {
	for {
		v, _ := counts.LoadOrStore(id, 0)
		n := v.(int) + d
		if n <= 0 {
			if counts.CompareAndDelete(id, v) {
				return
			}
			continue
		}
		if counts.CompareAndSwap(id, v, n) {
			return
		}
	}
}

// stopRequested reports whether Studio stopped sb's VM since it last started, or is changing
// the sandbox now.
func (m *Manager) stopRequested(sb store.Sandbox) bool {
	if _, ok := m.stops.byVM.Load(VMName(sb)); ok {
		return true
	}
	_, ok := m.held.Load(sb.ID)
	return ok
}

// GuestConnected forgets why sandbox id's computer last stopped: it runs again.
func (m *Manager) GuestConnected(ctx context.Context, id string) {
	if sb, err := m.Store.LookupSandbox(ctx, id); err == nil {
		m.stops.started(sb)
	}
}

// GuestDisconnected looks into a guest agent that disconnected on its own (agentchan.Hub's
// OnDisconnect): when no stop of Studio's explains it and its VM is found stopped, the computer
// stopped unexpectedly, which it logs as a warning and remembers until the computer starts
// again. A guest that comes back, or a VM that keeps running, is no stop.
func (m *Manager) GuestDisconnected(id string) {
	m.watch(id, 1)
	defer m.watch(id, -1)
	ctx, cancel := context.WithTimeout(context.Background(), disconnectWatch+5*time.Second)
	defer cancel()
	sb, err := m.Store.LookupSandbox(ctx, id)
	if err != nil || sb.BuildJobID != "" {
		return
	}
	began := time.Now()
	deadline := began.Add(disconnectWatch)
	for {
		if m.stopRequested(sb) {
			return
		}
		if _, ok := m.Hub.Connected(id); ok {
			return
		}
		status, err := m.Runtime.Status(ctx, VMName(sb))
		if err == nil && !status.IsRunning() && status != runtime.StatusDraining && status != runtime.StatusSuspended {
			if m.stopRequested(sb) {
				return
			}
			if m.KilledForMemory != nil && m.KilledForMemory(ctx, VMName(sb), began.Add(-killLead)) {
				m.stops.lost.Store(id, StopMemory)
				m.Log.Warn("computer stopped because the host ran out of memory: its out-of-memory killer ended the VM",
					"sandbox", id, "name", sb.Name, "status", status, "memoryMiB", memoryMiB(sb))
			} else {
				m.stops.lost.Store(id, StopUnexpected)
				m.Log.Warn("computer stopped unexpectedly: its guest agent disconnected without a stop from Studio",
					"sandbox", id, "name", sb.Name, "status", status)
			}
			if _, ok := m.Hub.Connected(id); ok {
				m.stops.lost.Delete(id) // started again meanwhile
			}
			m.publish(sb.EnvironmentID, id)
			return
		}
		if time.Now().After(deadline) {
			m.Log.Info("guest agent disconnected while its computer runs", "sandbox", id)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(disconnectPoll):
		}
	}
}

// killLead is how long before its guest agent disconnected a VM may have been killed: a guest
// under memory pressure goes slowly.
const killLead = 30 * time.Second

// stopReason is why sandbox id's computer stopped when no stop of Studio's explains it, for its
// view: StopUnexpected, StopMemory or "".
func (m *Manager) stopReason(id string) string {
	if v, ok := m.stops.lost.Load(id); ok {
		return v.(string)
	}
	return ""
}

// How long GuestDisconnected looks for a VM that stopped, how often it and StopCause look
// again, and how long StopCause gives a guest's session to end; tests shorten them.
var (
	disconnectWatch = 30 * time.Second
	disconnectPoll  = time.Second
	disconnectGrace = time.Second
)

// StopCause says why sandbox id's computer stopped, waiting up to wait for GuestDisconnected
// to know: StopByStudio, StopUnexpected, StopMemory, or "" when nothing is known by then. It gives a guest
// that went disconnectGrace for its session to end and GuestDisconnected to begin (what ended
// with the computer may ask first), and waits no longer when nothing looks into a guest's
// going then: a computer that stopped while Studio was down, or an agent that ended alone.
func (m *Manager) StopCause(ctx context.Context, id string, wait time.Duration) string {
	sb, err := m.Store.LookupSandbox(ctx, id)
	if err != nil {
		return ""
	}
	start := time.Now()
	deadline := start.Add(wait)
	for {
		_, watching := m.stops.watching.Load(id) // before lost, which a watch sets before it ends
		if why := m.stopReason(id); why != "" {
			return why
		}
		if m.stopRequested(sb) {
			return StopByStudio
		}
		if !watching && time.Since(start) >= disconnectGrace || time.Now().After(deadline) {
			return ""
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(disconnectPoll):
		}
	}
}
