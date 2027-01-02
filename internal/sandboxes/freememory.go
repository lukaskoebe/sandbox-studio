package sandboxes

import (
	"context"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
)

// How WatchMemory decides. Out-of-memory killers act at about 10% available (earlyoom's
// default), so the computers give their cache back well before that.
const (
	// memoryEvery is how often the host's memory is looked at.
	memoryEvery = 15 * time.Second
	// memoryShort is the share of the host's memory under which it is short.
	memoryShort = 0.20
	// memoryAgain is how long a VM keeps the cache it built up since it was last asked.
	memoryAgain = 5 * time.Minute
	// memoryAsk bounds one VM's answer, which takes well under a second.
	memoryAsk = 10 * time.Second
)

// WatchMemory asks the running VMs, of every kind, to give back the memory they only cache files
// with whenever the host runs short of it. Nothing in them ends; files read again come from the
// disk.
func (m *Manager) WatchMemory(ctx context.Context) {
	if m.FreeHostMemory == nil {
		return
	}
	tick := time.NewTicker(memoryEvery)
	defer tick.Stop()
	asked := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		m.freeMemoryIfShort(ctx, time.Now(), asked)
	}
}

// freeMemoryIfShort asks the VMs not asked within memoryAgain, when the host is short of memory
// now. asked is when each was.
func (m *Manager) freeMemoryIfShort(ctx context.Context, now time.Time, asked map[string]time.Time) {
	available, total, err := m.FreeHostMemory()
	if err != nil || total == 0 || float64(available) >= memoryShort*float64(total) {
		return
	}
	for id, at := range asked {
		if now.Sub(at) >= memoryAgain {
			delete(asked, id)
		}
	}
	var due []string
	for _, id := range m.Hub.ConnectedIDs() {
		if _, ok := asked[id]; !ok {
			due = append(due, id)
		}
	}
	if len(due) == 0 {
		return
	}
	// A suspended VM stays connected and can't answer.
	vms, err := m.AllVMs(ctx)
	if err != nil {
		return
	}
	running := map[string]bool{}
	for _, vm := range vms {
		running[vm.ID] = vm.Status == runtime.StatusRunning
	}
	var freed uint64
	n := 0
	for _, id := range due {
		if !running[id] {
			continue
		}
		asked[id] = now
		if got, ok := m.freeMemory(ctx, id); ok {
			freed += got
			n++
		}
	}
	if n > 0 {
		m.Log.Info("the host is short of memory: computers gave back their file cache",
			"computers", n, "cache", gb(freed), "available", gb(available), "host", gb(total))
	}
}

// freeMemory asks one VM, and says how much of its cache it dropped. A guest older than the
// request can't.
func (m *Manager) freeMemory(ctx context.Context, id string) (uint64, bool) {
	ctx, cancel := context.WithTimeout(ctx, memoryAsk)
	defer cancel()
	got, err := m.Hub.FreeMemory(ctx, id)
	if err != nil {
		m.Log.Debug("asking a computer for its file cache", "sandbox", id, "err", err)
		return 0, false
	}
	return got.Before - min(got.After, got.Before), true
}
