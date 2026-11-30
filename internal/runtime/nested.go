package runtime

import (
	"context"
	"encoding/json"
	"os/exec"
	goruntime "runtime"
	"sync"
	"time"
)

// nestedVirt caches what msb said of the host, once it said it.
var nestedVirt struct {
	sync.Mutex
	known, ok bool
}

// NestedVirt reports whether msb can give a VM nested virtualization on this host, and why not
// when it can't. msb's `__launch-protocol` says so without starting anything: it asks the
// hypervisor, so a Linux host needs its KVM module's nested parameter on, and a Mac an M3 or
// later and macOS 15. An answer is kept for the process; a failure to ask is not.
func NestedVirt(ctx context.Context) (bool, string) {
	nestedVirt.Lock()
	defer nestedVirt.Unlock()
	if !nestedVirt.known {
		ok, err := askNestedVirt(ctx)
		if err != nil {
			return false, "Studio couldn't ask microsandbox whether this computer can: " + err.Error()
		}
		nestedVirt.known, nestedVirt.ok = true, ok
	}
	if nestedVirt.ok {
		return true, ""
	}
	return false, nestedVirtHint(goruntime.GOOS, goruntime.GOARCH)
}

func askNestedVirt(ctx context.Context) (bool, error) {
	path, err := MSBPath()
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "__launch-protocol").Output()
	if err != nil {
		return false, err
	}
	var caps struct {
		NestedVirt *bool `json:"nested_virt"`
	}
	if err := json.Unmarshal(out, &caps); err != nil {
		return false, err
	}
	// An msb that doesn't say has no nested virtualization to give.
	return caps.NestedVirt != nil && *caps.NestedVirt, nil
}

// nestedVirtHint says why a host has no nested virtualization, and what would give it some.
func nestedVirtHint(goos, goarch string) string {
	switch {
	case goarch == "arm64" && goos != "darwin":
		return "microsandbox has no nested virtualization on ARM64 Linux or Windows."
	case goos == "darwin":
		return "Nested virtualization needs a Mac with an M3 or later chip and macOS 15 or later."
	case goos == "linux":
		return "Turn on nested virtualization in KVM: the nested parameter of the kvm_intel or kvm_amd module, and inside a VM, in its hypervisor too."
	case goos == "windows":
		return "Turn on nested virtualization in Windows' hypervisor; inside a VM, in its hypervisor too."
	default:
		return "This computer has no nested virtualization for microsandbox."
	}
}
