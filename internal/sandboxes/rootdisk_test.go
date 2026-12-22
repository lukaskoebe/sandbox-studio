package sandboxes

import (
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// The root disk grows in place: the sandbox keeps its VM and its generation, running or not,
// with or without a home disk.
func TestTheRootDiskGrowsInPlace(t *testing.T) {
	for name, tc := range map[string]struct {
		status runtime.Status
		home   int
	}{
		"running":             {runtime.StatusRunning, DefaultHomeMiB},
		"stopped":             {runtime.StatusStopped, DefaultHomeMiB},
		"without a home disk": {runtime.StatusRunning, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCheckpointFixture(t)
			setHomeMiB(t, f, tc.home)
			vm := VMName(f.sandbox)
			f.runtime.setStatus(vm, tc.status)
			f.manager.noteDisks(f.env.ID, f.sandbox.ID, []agentproto.Disk{
				{Name: "docker", Free: 1 << 20, Total: 1 << 30}, {Name: "root", Free: 1 << 20, Total: 4 << 30}})

			view, err := f.manager.ResizeDisks(f.ctx, f.env.ID, f.sandbox.ID, DiskSizes{RootMiB: 8192})
			if err != nil {
				t.Fatal(err)
			}
			if view.RootMiB != 8192 || view.Generation != f.sandbox.Generation || view.Status != tc.status || view.Progress != nil {
				t.Errorf("view = %+v", view)
			}
			if got := f.runtime.root(vm); got != 8192 {
				t.Errorf("the VM's root disk has %d MiB", got)
			}
			// A running sandbox has the room now, so it isn't nearly full any more.
			wantLow := 1
			if tc.status != runtime.StatusRunning {
				wantLow = 2
			}
			if low := f.manager.LowDisks(f.sandbox.ID); len(low) != wantLow || low[0].Name != "docker" {
				t.Errorf("low disks = %+v", low)
			}
			if rec, err := f.store.Sandbox(f.ctx, f.env.ID, f.sandbox.ID); err != nil || rec.RootMiB != 8192 {
				t.Errorf("record = %+v, %v", rec, err)
			}
		})
	}
}

func TestTheRootDiskRefusesWhatItCanNotDo(t *testing.T) {
	f := newCheckpointFixture(t)
	setHomeMiB(t, f, DefaultHomeMiB)
	newTransferFake(f)
	vm := VMName(f.sandbox)
	grow := func(sizes DiskSizes) error {
		_, err := f.manager.ResizeDisks(f.ctx, f.env.ID, f.sandbox.ID, sizes)
		return err
	}
	for name, sizes := range map[string]DiskSizes{
		"smaller":                    {RootMiB: 2048},
		"the size it has":            {RootMiB: runtime.DefaultRootMiB},
		"smaller, with another disk": {RootMiB: 2048, DockerMiB: 8192},
		"negative":                   {RootMiB: -1},
	} {
		if err := grow(sizes); !errors.Is(err, resources.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	f.runtime.setStatus(vm, runtime.StatusSuspended)
	if err := grow(DiskSizes{RootMiB: 8192}); !errors.Is(err, ErrLifecycleState) {
		t.Errorf("suspended: err = %v, want a lifecycle error", err)
	}
	// A disk that didn't grow isn't recorded as larger.
	f.runtime.setStatus(vm, runtime.StatusRunning)
	f.runtime.fail("grow-root:"+vm, errors.New("injected"))
	if err := grow(DiskSizes{RootMiB: 8192}); err == nil {
		t.Error("a failed resize succeeded")
	}
	if rec, err := f.store.Sandbox(f.ctx, f.env.ID, f.sandbox.ID); err != nil || rec.RootMiB != 0 {
		t.Errorf("record = %+v, %v", rec, err)
	}
}

// Every VM made from the sandbox's gets its root disk: a resize of other disks, with a larger
// root disk in the same request or without, a rebase and a fork.
func TestAnEnlargedRootDiskStaysEnlarged(t *testing.T) {
	f := newCheckpointFixture(t)
	setHomeMiB(t, f, DefaultHomeMiB)
	tf := newTransferFake(f)
	tf.setStatus(VMName(f.sandbox), runtime.StatusStopped)

	view, err := resizeDisksNow(f, f.sandbox.ID, DiskSizes{DockerMiB: 8192, RootMiB: 6144})
	if err != nil {
		t.Fatal(err)
	}
	if view.RootMiB != 6144 || view.DockerMiB != 8192 || tf.specs[VMName(view.Sandbox)].RootMiB != 6144 {
		t.Errorf("resized with others: view %+v, spec %+v", view.Sandbox, tf.specs[VMName(view.Sandbox)])
	}

	if view, err = resizeDisksNow(f, f.sandbox.ID, DiskSizes{DockerMiB: 9216}); err != nil {
		t.Fatal(err)
	}
	if view.RootMiB != 6144 || tf.specs[VMName(view.Sandbox)].RootMiB != 6144 {
		t.Errorf("resized without: view %+v, spec %+v", view.Sandbox, tf.specs[VMName(view.Sandbox)])
	}

	if _, err := f.manager.Rebase(f.ctx, f.env.ID, f.sandbox.ID, "", RebaseOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Wait(f.ctx, f.sandbox.ID); err != nil {
		t.Fatal(err)
	}
	if view, err = f.manager.Get(f.ctx, f.env.ID, f.sandbox.ID); err != nil {
		t.Fatal(err)
	}
	if view.RootMiB != 6144 || tf.specs[VMName(view.Sandbox)].RootMiB != 6144 {
		t.Errorf("rebased: view %+v, spec %+v", view.Sandbox, tf.specs[VMName(view.Sandbox)])
	}
	if got := transferSpec(view.Sandbox, nil, runtime.Egress{}).RootMiB; got != 6144 {
		t.Errorf("a fork's spec has %d MiB", got)
	}
}

// A checkpoint from before the root disk was enlarged comes back with the larger one.
func TestARestoredCheckpointGetsTheEnlargedRootDisk(t *testing.T) {
	f := newCheckpointFixture(t)
	f.runtime.setStatus(VMName(f.sandbox), runtime.StatusStopped)
	checkpoint, err := f.manager.CreateCheckpoint(f.ctx, f.env.ID, f.sandbox.ID, "before")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetSandboxRootDisk(f.ctx, f.env.ID, f.sandbox.ID, 8192); err != nil {
		t.Fatal(err)
	}
	view, err := f.manager.RestoreCheckpoint(f.ctx, f.env.ID, f.sandbox.ID, checkpoint.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.runtime.root(VMName(view.Sandbox)); got != 8192 {
		t.Errorf("the restored VM's root disk has %d MiB", got)
	}
	if err := f.store.SetSandboxRootDisk(f.ctx, f.env.ID, "nobody", 8192); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
