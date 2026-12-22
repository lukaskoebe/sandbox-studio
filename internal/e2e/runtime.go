//go:build e2e

// Package e2e holds the in-process fakes of the end-to-end test build (`go build -tags e2e`):
// a VM runtime whose sandboxes "boot" in milliseconds, a guest agent that speaks the real
// channel protocol over the per-sandbox agent socket, an upstream for the gateway, and a
// loopback control API the Playwright suite drives them with. Production builds never
// contain this package. See docs/architecture.md#testing-and-ci.
package e2e

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	goruntime "runtime"
	"strings"
	"sync"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/sandboxes"
	"github.com/lukaskoebe/sandbox-studio/internal/templateimage"
)

// ErrNoVMs is returned for what needs a real VM: template builds and checkpoint restores.
var ErrNoVMs = errors.New("the e2e build has no VMs")

// Runtime fakes the microsandbox runtime. Creating or starting a VM starts a fake guest
// agent that dials the VM's agent socket; stopping it disconnects the guest.
type Runtime struct {
	Image string
	Log   *slog.Logger
	// Upstream is the forges behind Studio's git remote; Studio sets it.
	Upstream *Upstream

	mu     sync.Mutex
	vms    map[string]*vm    // by VM name
	guests map[string]*Guest // by sandbox ID, the guest of the current generation
}

type vm struct {
	sandboxID string
	name      string // the sandbox's name: browser-<teammate> for a browser VM
	status    runtime.Status
	socket    string
	egress    runtime.Egress
	size      runtime.Size // what the VM starts with
	room      runtime.Size // what it booted with room for: twice the size it booted with
	image     string       // the image it was made from
	// oldLayout is a VM whose disks msb keeps in its layout from before 0.7.12, as macOS has
	// them after Studio's upgrade: it won't start until MoveDisks moves them.
	oldLayout bool
	// oldResolver is a VM made before Studio turned microsandbox's rebind protection off: it
	// can't look up a name under .local.
	oldResolver bool
}

// NewRuntime returns a runtime without VMs.
func NewRuntime(image string, log *slog.Logger) *Runtime {
	return &Runtime{Image: image, Log: log, vms: map[string]*vm{}, guests: map[string]*Guest{}}
}

// Guest returns the guest agent of a sandbox, if one ever ran.
func (r *Runtime) Guest(sandboxID string) (*Guest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.guests[sandboxID]
	return g, ok
}

// BrokerGuest returns the sandbox ID and guest of the broker VM that installed the MCP server
// slug, if one did.
func (r *Runtime) BrokerGuest(slug string) (string, *Guest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, g := range r.guests {
		g.mu.Lock()
		_, ok := g.installs[slug]
		g.mu.Unlock()
		if ok {
			return id, g, true
		}
	}
	return "", nil, false
}

// BrowserGuest returns the guest agent of a teammate's browser VM, if it exists.
func (r *Runtime) BrowserGuest(teammateID string) (*Guest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.vms {
		if v.name == sandboxes.BrowserName(teammateID) {
			g, ok := r.guests[v.sandboxID]
			return g, ok
		}
	}
	return nil, false
}

func (r *Runtime) Create(_ context.Context, name string, spec runtime.Spec, socket string, labels map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.vms[name]; ok {
		return errors.New("a VM named " + name + " already exists")
	}
	v := &vm{sandboxID: labels["studio.sandbox-id"], name: labels["studio.sandbox-name"], socket: socket, egress: spec.Egress, size: runtime.Size{CPUs: spec.CPUs, MemoryMiB: spec.MemoryMiB}, image: cmp.Or(spec.BaseImage, r.Image)}
	if spec.Image != nil {
		v.image = spec.Image.Reference
	}
	r.vms[name] = v
	r.bootLocked(v)
	return nil
}

func (r *Runtime) Start(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return errors.New("no VM named " + name)
	}
	if v.oldLayout && v.status != runtime.StatusRunning {
		return fmt.Errorf("%w (macOS legacy storage requires explicit maintenance recovery)", runtime.ErrMoveDisks)
	}
	if v.status != runtime.StatusRunning {
		r.bootLocked(v)
	}
	return nil
}

// setOldLayout puts the disks of the VMs of sandboxID in msb's old layout, or takes them out.
func (r *Runtime) setOldLayout(sandboxID string, old bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	found := false
	for _, v := range r.vms {
		if v.sandboxID == sandboxID {
			v.oldLayout, found = old, true
		}
	}
	if !found {
		return errors.New("no VM of sandbox " + sandboxID)
	}
	return nil
}

// setOldResolver makes the VMs of sandboxID ones that can't look up a name under .local, as
// those from before Studio 0.39 are, or ones that can.
func (r *Runtime) setOldResolver(sandboxID string, old bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	found := false
	for _, v := range r.vms {
		if v.sandboxID == sandboxID {
			v.oldResolver, found = old, true
		}
	}
	if !found {
		return errors.New("no VM of sandbox " + sandboxID)
	}
	return nil
}

// RefusesLocalNames reports whether the VM name can't look up a name under .local.
func (r *Runtime) RefusesLocalNames(_ context.Context, name string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return false, errors.New("no VM " + name)
	}
	return v.oldResolver, nil
}

// StorageStates lists the VMs whose disks are in msb's old layout, as msb on macOS does.
func (r *Runtime) StorageStates(_ context.Context, prefix string) ([]runtime.StorageState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []runtime.StorageState
	for name, v := range r.vms {
		if v.oldLayout && strings.HasPrefix(name, prefix) {
			out = append(out, runtime.StorageState{VM: name, Status: "maintenance_required", Running: v.status.IsRunning(),
				Reasons: []string{"macOS legacy storage requires explicit maintenance recovery"}})
		}
	}
	return out, nil
}

// MoveDisks moves a stopped VM's disks to the new layout; msb refuses while the VM runs.
func (r *Runtime) MoveDisks(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return errors.New("no VM named " + name)
	}
	if v.status == runtime.StatusRunning || v.status == runtime.StatusSuspended {
		return errors.New("legacy storage migration on macOS cannot exclude a writer in sandbox '" + name + "'")
	}
	v.oldLayout = false
	return nil
}

// bootLocked starts a fresh guest, as a reboot would: terminals and sessions are gone, the
// recorded configuration and connections stay for the tests to read.
func (r *Runtime) bootLocked(v *vm) {
	v.room = runtime.Size{CPUs: 2 * v.size.CPUs, MemoryMiB: 2 * v.size.MemoryMiB}
	v.status = runtime.StatusRunning
	g, ok := r.guests[v.sandboxID]
	if !ok {
		g = newGuest(v.sandboxID, r.Log)
		g.upstream = r.Upstream
		r.guests[v.sandboxID] = g
	}
	g.boot(v.socket, v.egress)
}

func (r *Runtime) Stop(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.vms[name]; ok {
		v.status = runtime.StatusStopped
		if g, ok := r.guests[v.sandboxID]; ok {
			g.shutdown()
		}
	}
	return nil
}

func (r *Runtime) Pause(_ context.Context, name string) error {
	return r.setStatus(name, runtime.StatusRunning, runtime.StatusSuspended)
}

func (r *Runtime) Resume(_ context.Context, name string) error {
	return r.setStatus(name, runtime.StatusSuspended, runtime.StatusRunning)
}

func (r *Runtime) setStatus(name string, from, to runtime.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok || v.status != from {
		return errors.New("VM " + name + " is not " + string(from))
	}
	v.status = to
	return nil
}

// Resize models msb with boot headroom: a running VM takes a change live up to twice what it
// booted with, and saves anything else for the next start, as a VM that doesn't run does.
func (r *Runtime) Resize(_ context.Context, name string, size runtime.Size) (runtime.Resized, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return runtime.Resized{}, errors.New("no VM named " + name)
	}
	out := r.planLocked(v, size)
	v.size = size
	return out, nil
}

// GrowRootDisk enlarges a VM's root disk in place. A running one's guest reports the room at
// once, as it does in a real VM.
func (r *Runtime) GrowRootDisk(_ context.Context, name string, sizeMiB uint32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return errors.New("no VM named " + name)
	}
	if v.status == runtime.StatusSuspended {
		return runtime.ErrRootDiskNeedsResume
	}
	if g, ok := r.guests[v.sandboxID]; ok {
		g.growRoot(int64(sizeMiB) << 20)
	}
	return nil
}

// PlanResize answers what Resize would do.
func (r *Runtime) PlanResize(_ context.Context, name string, size runtime.Size) (runtime.Resized, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return runtime.Resized{}, errors.New("no VM named " + name)
	}
	return r.planLocked(v, size), nil
}

func (r *Runtime) planLocked(v *vm, size runtime.Size) runtime.Resized {
	running := v.status == runtime.StatusRunning
	plan := func(changed, fits bool) runtime.Applied {
		switch {
		case !changed:
			return runtime.AppliedUnchanged
		case running && fits:
			return runtime.AppliedLive
		}
		return runtime.AppliedNextStart
	}
	return runtime.Resized{
		CPUs:      plan(v.size.CPUs != size.CPUs, size.CPUs <= v.room.CPUs),
		MemoryMiB: plan(v.size.MemoryMiB != size.MemoryMiB, size.MemoryMiB <= v.room.MemoryMiB),
	}
}

func (r *Runtime) Remove(_ context.Context, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return nil
	}
	delete(r.vms, name)
	if g, ok := r.guests[v.sandboxID]; ok {
		g.shutdown()
		delete(r.guests, v.sandboxID)
	}
	return nil
}

func (r *Runtime) Status(_ context.Context, name string) (runtime.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.vms[name]; ok {
		return v.status, nil
	}
	return runtime.StatusAbsent, nil
}

// FakeCPUPercent and FakeMemoryBytes are the use every running fake VM reports: half of one
// vCPU, and 768 MiB.
const (
	FakeCPUPercent  = 50
	FakeMemoryBytes = 768 << 20
)

// Usage reports the same use for every running VM; msb reports none for a VM that doesn't run.
func (r *Runtime) Usage(_ context.Context, name string) (runtime.Usage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok || v.status != runtime.StatusRunning {
		return runtime.Usage{}, errors.New("VM " + name + " is not running")
	}
	return runtime.Usage{CPUPercent: FakeCPUPercent, MemoryBytes: FakeMemoryBytes, MemoryLimitBytes: uint64(v.size.MemoryMiB) << 20}, nil
}

func (r *Runtime) Statuses(_ context.Context, prefix string) (map[string]runtime.Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]runtime.Status{}
	for name, v := range r.vms {
		if strings.HasPrefix(name, prefix) {
			out[name] = v.status
		}
	}
	return out, nil
}

// Checkpoints are recorded by the manager; the fake keeps no disk state to snapshot.
func (r *Runtime) CreateCheckpoint(context.Context, string, string, string) error { return nil }
func (r *Runtime) RemoveCheckpoint(context.Context, string, string) error         { return nil }
func (r *Runtime) CheckpointRestoreSupported() bool                               { return false }
func (r *Runtime) RestoreCheckpoint(context.Context, string, string, string, runtime.Egress) error {
	return ErrNoVMs
}

// The template build worker's side: jobs fail, as there is no image to build on.

func (r *Runtime) BaseReference() string { return r.Image }

// ImageOf returns the image a VM was made from, as msb's catalog would.
func (r *Runtime) ImageOf(_ context.Context, name string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.vms[name]
	if !ok {
		return "", errors.New("no VM named " + name)
	}
	return v.image, nil
}
func (r *Runtime) TargetPlatform() string { return "linux/" + goruntime.GOARCH }
func (r *Runtime) PendingRun() bool       { return false }
func (r *Runtime) PrepareTemplateBaseOwned(context.Context, runtime.BaseOwner) (templateimage.Base, error) {
	return templateimage.Base{}, ErrNoVMs
}
func (r *Runtime) RemovePrewarm(context.Context, string, string) error { return nil }
func (r *Runtime) Run(context.Context, runtime.OwnedVM, runtime.RunCommand, chan<- runtime.RunOutput) (runtime.RunResult, error) {
	return runtime.RunResult{}, ErrNoVMs
}
