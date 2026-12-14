package sandboxes

import (
	"context"
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// holdsMemory says whether a VM in status st holds its memory: a suspended one keeps it too.
func holdsMemory(st runtime.Status) bool {
	switch st {
	case runtime.StatusRunning, runtime.StatusStarting, runtime.StatusDraining, runtime.StatusSuspended, StatusCreating:
		return true
	}
	return false
}

// memoryMiB is the memory a VM of rec has, or gets when it starts.
func memoryMiB(rec store.Sandbox) int {
	if rec.LiveMemoryMiB > 0 {
		return rec.LiveMemoryMiB
	}
	return rec.MemoryMiB
}

// RunningMemory is the memory Studio's running VMs are given, every kind of them, in MiB, and
// how many there are, leaving out the VM of skip.
func (m *Manager) RunningMemory(ctx context.Context, skip string) (mib uint64, n int, err error) {
	vms, err := m.AllVMs(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, vm := range vms {
		if vm.ID == skip {
			continue
		}
		st := vm.Status
		if m.creating(vm.ID) {
			st = StatusCreating
		}
		if holdsMemory(st) {
			mib += uint64(memoryMiB(vm.Sandbox))
			n++
		}
	}
	return mib, n, nil
}

// memoryWarning says, when rec starting would give the running VMs more than
// resources.MemoryShare of the host's memory, how much they would take; "" when they fit or
// the host's memory is unknown. Studio starts it anyway, and logs the warning.
func (m *Manager) memoryWarning(ctx context.Context, rec store.Sandbox) string {
	if m.HostMemory == nil {
		return ""
	}
	total, err := m.HostMemory()
	if err != nil || total == 0 {
		return ""
	}
	others, n, err := m.RunningMemory(ctx, rec.ID)
	if err != nil {
		return ""
	}
	own := uint64(memoryMiB(rec))
	if !resources.Overcommitted(others+own, total) {
		return ""
	}
	with := ""
	if n > 0 {
		with = fmt.Sprintf("Together with the %s already running, ", plural(n, "computer", "computers"))
	}
	msg := fmt.Sprintf("%s%s brings the memory the computers are given to %s, more than %d%% of this machine's %s. "+
		"If they use it, the machine runs out, and its out-of-memory killer may end a computer. Stop computers you don't need, or give them less memory.",
		with, rec.Name, gb((others+own)<<20), int(resources.MemoryShare*100), gb(total))
	m.Log.Warn("starting a computer overcommits the host's memory", "sandbox", rec.ID, "computers", gb((others+own)<<20), "host", gb(total))
	return msg
}

func gb(n uint64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
