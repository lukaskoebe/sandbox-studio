package sandboxes

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func hostWithNestedVirt(ok bool) func(context.Context) (bool, string) {
	return func(context.Context) (bool, string) {
		if ok {
			return true, ""
		}
		return false, "Turn it on in KVM."
	}
}

// A sandbox asks for nested virtualization when it is created; a host without it refuses, saying
// why. A fork keeps it, a disk resize keeps it, and a rebase keeps it or changes it.
func TestNestedVirt(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		f := newCheckpointFixture(t)
		rt := &templateRecordingRuntime{SandboxRuntime: f.runtime}
		f.manager.Runtime = rt
		f.runtime.guestBoots = true
		if _, err := f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "nested", NestedVirt: true}); !errors.Is(err, ErrNoNestedVirt) {
			t.Fatalf("without a probe: err = %v", err)
		}
		f.manager.NestedVirt = hostWithNestedVirt(false)
		_, err := f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "nested", NestedVirt: true})
		if !errors.Is(err, ErrNoNestedVirt) || !strings.Contains(err.Error(), "Turn it on in KVM.") {
			t.Fatalf("on a host without it: err = %v", err)
		}
		f.manager.NestedVirt = hostWithNestedVirt(true)
		view, err := f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "nested", NestedVirt: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.manager.Wait(f.ctx, view.ID); err != nil {
			t.Fatal(err)
		}
		if !rt.spec.NestedVirt || !view.NestedVirt {
			t.Fatalf("spec nested = %v, view nested = %v", rt.spec.NestedVirt, view.NestedVirt)
		}
	})

	t.Run("template", func(t *testing.T) {
		f := newCheckpointFixture(t)
		f.manager.NestedVirt = hostWithNestedVirt(false)
		tpl := rebaseTemplate(t, f, rebaseResources)
		if _, err := f.manager.CreateFromTemplateWith(f.ctx, f.env.ID, tpl.ID, "nested", "", true); !errors.Is(err, ErrNoNestedVirt) {
			t.Fatalf("err = %v", err)
		}
		list, err := f.store.Sandboxes(f.ctx, f.env.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, sb := range list {
			if sb.Name == "nested" {
				t.Fatal("a refused create left a record")
			}
		}
	})

	t.Run("fork, disks and rebase", func(t *testing.T) {
		f := newCheckpointFixture(t)
		tf := newTransferFake(f)
		tf.guestBoots = true
		f.manager.NestedVirt = hostWithNestedVirt(true)
		setHomeMiB(t, f, DefaultHomeMiB)
		if _, err := f.store.DB().ExecContext(f.ctx, "UPDATE sandboxes SET nested_virt = 1 WHERE id = ?", f.sandbox.ID); err != nil {
			t.Fatal(err)
		}

		answered, err := f.manager.Fork(f.ctx, f.env.ID, f.sandbox.ID, "copy", ForkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.manager.Wait(f.ctx, answered.ID); err != nil {
			t.Fatal(err)
		}
		fork, err := f.store.Sandbox(f.ctx, f.env.ID, answered.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !fork.NestedVirt || !tf.specs[VMName(fork)].NestedVirt {
			t.Fatalf("fork nested = %v, spec %v", fork.NestedVirt, tf.specs[VMName(fork)].NestedVirt)
		}

		view, err := resizeDisksNow(f, f.sandbox.ID, DiskSizes{WorkspaceMiB: 8192})
		if err != nil {
			t.Fatal(err)
		}
		if !view.NestedVirt || !tf.specs[VMName(view.Sandbox)].NestedVirt {
			t.Fatalf("after a disk resize: nested = %v, spec %v", view.NestedVirt, tf.specs[VMName(view.Sandbox)].NestedVirt)
		}

		// A host that lost it refuses a rebase that keeps it, and takes one that turns it off.
		f.manager.NestedVirt = hostWithNestedVirt(false)
		if _, err := rebaseNow(f, f.sandbox.ID, ""); !errors.Is(err, ErrNoNestedVirt) {
			t.Fatalf("a rebase keeping it: err = %v", err)
		}
		off := false
		view, err = rebaseWith(f, f.sandbox.ID, "", RebaseOptions{NestedVirt: &off})
		if err != nil {
			t.Fatal(err)
		}
		if view.NestedVirt || tf.specs[VMName(view.Sandbox)].NestedVirt {
			t.Fatalf("after turning it off: nested = %v, spec %v", view.NestedVirt, tf.specs[VMName(view.Sandbox)].NestedVirt)
		}
		f.manager.NestedVirt = hostWithNestedVirt(true)
		on := true
		view, err = rebaseWith(f, f.sandbox.ID, "", RebaseOptions{NestedVirt: &on})
		if err != nil {
			t.Fatal(err)
		}
		if !view.NestedVirt || !tf.specs[VMName(view.Sandbox)].NestedVirt {
			t.Fatalf("after turning it on: nested = %v, spec %v", view.NestedVirt, tf.specs[VMName(view.Sandbox)].NestedVirt)
		}
	})
}
