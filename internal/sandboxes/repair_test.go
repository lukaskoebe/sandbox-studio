package sandboxes

import (
	"context"
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// adoptingRuntime is the fake runtime with the disks of lost VMs: disks names the VMs whose
// disks are on hand, and AdoptDisks gives one a stopped record.
type adoptingRuntime struct {
	*fakeSandboxRuntime
	disks   map[string]bool
	adopted []string
	spec    runtime.Spec
	fail    error
	// pending names the VMs a repair was cut short for: msb has a record around empty disks,
	// and the disks are aside. SettleAdoption undoes it, unless settleErr is set.
	pending   map[string]bool
	settled   []string
	settleErr error
}

func (r *adoptingRuntime) AdoptionPending(name string) bool { return r.pending[name] }

func (r *adoptingRuntime) RemoveLostDisks(_ context.Context, name string) error {
	r.record("remove-lost-disks:" + name)
	delete(r.disks, name)
	return nil
}

func (r *adoptingRuntime) SettleAdoption(_ context.Context, name string) error {
	r.record("settle:" + name)
	if r.settleErr != nil {
		return r.settleErr
	}
	if r.pending[name] {
		delete(r.pending, name)
		r.settled = append(r.settled, name)
		r.setStatus(name, runtime.StatusAbsent)
		if r.disks == nil {
			r.disks = map[string]bool{}
		}
		r.disks[name] = true
	}
	return nil
}

func (r *adoptingRuntime) LostDisks(name string) (string, error) {
	if r.disks[name] {
		return "/msb/sandboxes/" + name, nil
	}
	return "", runtime.ErrNoDisks
}

func (r *adoptingRuntime) AdoptDisks(_ context.Context, name string, spec runtime.Spec, _ string, _ map[string]string) error {
	if r.fail != nil {
		return r.fail
	}
	r.adopted, r.spec = append(r.adopted, name), spec
	r.setStatus(name, runtime.StatusStopped)
	return nil
}

func TestRepairGivesALostVMANewRecordAroundItsDisks(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime, disks: map[string]bool{VMName(f.sandbox): true}}
	f.manager.Runtime = rt
	f.runtime.setStatus(VMName(f.sandbox), runtime.StatusAbsent)
	f.sandbox.BaseImage = "ghcr.io/example/base@sha256:old"
	if err := f.store.SetSandboxBase(f.ctx, f.env.ID, f.sandbox.ID, f.sandbox.BaseImage, "v0.19.0"); err != nil {
		t.Fatal(err)
	}

	v, err := f.manager.Get(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Repairable {
		t.Fatal("a lost VM with its disks on hand isn't repairable")
	}
	v, err = f.manager.RepairVM(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.adopted) != 1 || rt.adopted[0] != VMName(f.sandbox) {
		t.Fatalf("adopted %v", rt.adopted)
	}
	if rt.spec.WorkspaceMiB != uint32(f.sandbox.WorkspaceMiB) || rt.spec.HomeMiB != uint32(f.sandbox.HomeMiB) || rt.spec.DockerMiB != uint32(f.sandbox.DockerMiB) {
		t.Fatalf("spec disks %+v, want the sandbox's", rt.spec)
	}
	if rt.spec.BaseImage != f.sandbox.BaseImage {
		t.Fatalf("spec image %q, want the one the VM was made from, %q", rt.spec.BaseImage, f.sandbox.BaseImage)
	}
	if !v.Status.IsRunning() || v.Repairable {
		t.Fatalf("after the repair: status %s, repairable %v", v.Status, v.Repairable)
	}
	// There's nothing left to repair.
	if _, err := f.manager.RepairVM(f.ctx, f.env.ID, f.sandbox.ID); !errors.Is(err, ErrLifecycleState) {
		t.Fatalf("a second repair = %v, want a lifecycle error", err)
	}
}

func TestRepairRefusesWithoutDisks(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime}
	f.manager.Runtime = rt
	f.runtime.setStatus(VMName(f.sandbox), runtime.StatusAbsent)
	v, err := f.manager.Get(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Repairable {
		t.Fatal("a lost VM without disks is repairable")
	}
	if _, err := f.manager.RepairVM(f.ctx, f.env.ID, f.sandbox.ID); !errors.Is(err, ErrLifecycleState) || len(rt.adopted) != 0 {
		t.Fatalf("RepairVM = %v, adopted %v; want a lifecycle error and nothing adopted", err, rt.adopted)
	}
}

func TestRepairThatFailsLeavesTheSandboxLost(t *testing.T) {
	f := newCheckpointFixture(t)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime, disks: map[string]bool{VMName(f.sandbox): true}, fail: errors.New("msb said no")}
	f.manager.Runtime = rt
	f.runtime.setStatus(VMName(f.sandbox), runtime.StatusAbsent)
	if _, err := f.manager.RepairVM(f.ctx, f.env.ID, f.sandbox.ID); err == nil {
		t.Fatal("a failed adoption reported success")
	}
	v, err := f.manager.Get(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != runtime.StatusAbsent || !v.Repairable {
		t.Fatalf("after a failed repair: status %s, repairable %v; want it lost and repairable", v.Status, v.Repairable)
	}
}

// A repair cut short leaves msb a record of the VM around empty disks. Nothing may start it
// before the repair is settled, which makes the sandbox lost, and repairable, again.
func TestRepairCutShortIsSettledBeforeTheVMStarts(t *testing.T) {
	f := newCheckpointFixture(t)
	vm := VMName(f.sandbox)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime, pending: map[string]bool{vm: true}}
	f.manager.Runtime = rt
	f.runtime.setStatus(vm, runtime.StatusStopped) // the new record

	_, err := f.manager.Start(f.ctx, f.env.ID, f.sandbox.ID)
	if !errors.Is(err, ErrLifecycleState) || err.Error() != LostVM {
		t.Fatalf("Start = %v, want the lost VM's lifecycle error", err)
	}
	if len(rt.settled) != 1 || rt.settled[0] != vm || f.runtime.countCall("start:"+vm) != 0 {
		t.Fatalf("settled %v, starts %d; want the repair settled and no start", rt.settled, f.runtime.countCall("start:"+vm))
	}
	v, err := f.manager.Get(f.ctx, f.env.ID, f.sandbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != runtime.StatusAbsent || !v.Repairable {
		t.Fatalf("after settling: status %s, repairable %v; want it lost and repairable", v.Status, v.Repairable)
	}
}

func TestRepairThatCantBeSettledKeepsTheVMFromStarting(t *testing.T) {
	f := newCheckpointFixture(t)
	vm := VMName(f.sandbox)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime, pending: map[string]bool{vm: true}, settleErr: errors.New("msb is busy")}
	f.manager.Runtime = rt
	f.runtime.setStatus(vm, runtime.StatusStopped)
	if _, err := f.manager.Start(f.ctx, f.env.ID, f.sandbox.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("Start = %v, want ErrBusy", err)
	}
	if n := f.runtime.countCall("start:" + vm); n != 0 {
		t.Fatalf("started the VM %d times with its disks aside", n)
	}
	// Once it can, the next lifecycle change settles it.
	rt.settleErr = nil
	if _, err := f.manager.Start(f.ctx, f.env.ID, f.sandbox.ID); !errors.Is(err, ErrLifecycleState) || len(rt.settled) != 1 {
		t.Fatalf("Start = %v, settled %v; want the repair settled", err, rt.settled)
	}
}

// Deleting a sandbox whose VM msb lost removes the disks msb kept for it, which no record owns;
// a VM msb knows takes its disks with it.
func TestDeleteRemovesTheDisksOfALostVM(t *testing.T) {
	f := newCheckpointFixture(t)
	vm := VMName(f.sandbox)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime, disks: map[string]bool{vm: true}}
	f.manager.Runtime = rt
	f.runtime.setStatus(vm, runtime.StatusAbsent)
	if err := f.manager.Delete(f.ctx, f.env.ID, f.sandbox.ID); err != nil {
		t.Fatal(err)
	}
	if rt.disks[vm] || f.runtime.countCall("remove-lost-disks:"+vm) != 1 {
		t.Fatalf("the lost VM's disks are kept: %v", f.runtime.calls)
	}

	other, err := f.store.CreateSandbox(f.ctx, store.Sandbox{EnvironmentID: f.env.ID, Name: "known", CPUs: 1, MemoryMiB: 512, WorkspaceMiB: 1024, DockerMiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	f.runtime.setStatus(VMName(other), runtime.StatusStopped)
	if err := f.manager.Delete(f.ctx, f.env.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.runtime.countCall("remove-lost-disks:" + VMName(other)); n != 0 {
		t.Fatal("removed lost disks of a VM msb knows")
	}
}

func TestReconcileSettlesARepairCutShort(t *testing.T) {
	f := newCheckpointFixture(t)
	vm := VMName(f.sandbox)
	rt := &adoptingRuntime{fakeSandboxRuntime: f.runtime, pending: map[string]bool{vm: true}}
	f.manager.Runtime = rt
	f.runtime.setStatus(vm, runtime.StatusStopped)
	if err := f.manager.Reconcile(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(rt.settled) != 1 || rt.settled[0] != vm {
		t.Fatalf("settled %v, want %s", rt.settled, vm)
	}
}
