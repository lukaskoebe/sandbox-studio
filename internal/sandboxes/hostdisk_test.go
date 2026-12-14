package sandboxes

import (
	"errors"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/hostdisk"
)

// Under the host disk's floor no new computer is made, by a create, a template, a fork or an
// import; the computers there are keep going.
func TestNoNewComputersOnAFullHostDisk(t *testing.T) {
	f := newCheckpointFixture(t)
	free := uint64(2 << 30)
	watch := &hostdisk.Watch{Dirs: []string{"/data"}, Free: func(string) (uint64, error) { return free, nil }}
	f.manager.RoomForNew = watch.RoomForNew
	tpl := rebaseTemplate(t, f, rebaseResources)

	if _, err := f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "fresh"}); !errors.Is(err, hostdisk.ErrLowDisk) {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.manager.CreateFromTemplateWith(f.ctx, f.env.ID, tpl.ID, "fresh", "", false); !errors.Is(err, hostdisk.ErrLowDisk) {
		t.Fatalf("from a template: %v", err)
	}
	if _, err := f.manager.Fork(f.ctx, f.env.ID, f.sandbox.ID, "copy", ForkOptions{}); !errors.Is(err, hostdisk.ErrLowDisk) {
		t.Fatalf("fork: %v", err)
	}
	if _, err := f.manager.Import(f.ctx, f.env.ID, nil, 0); !errors.Is(err, hostdisk.ErrLowDisk) {
		t.Fatalf("import: %v", err)
	}
	list, err := f.store.Sandboxes(f.ctx, f.env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("a refused computer left a record: %+v", list)
	}

	free = 20 << 30
	f.runtime.guestBoots = true
	view, err := f.manager.Create(f.ctx, f.env.ID, CreateRequest{Name: "fresh"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Wait(f.ctx, view.ID); err != nil {
		t.Fatal(err)
	}
}

// A template's build and a disk that grows are refused on a nearly full disk too; a restore
// goes ahead, with a warning.
func TestBuildsAndGrowingDisksOnAFullHostDisk(t *testing.T) {
	f := newCheckpointFixture(t)
	newTransferFake(f)
	setHomeMiB(t, f, DefaultHomeMiB)
	job, sb := createOwnedBuildSandbox(t, f)
	watch := &hostdisk.Watch{Dirs: []string{"/data"}, Free: func(string) (uint64, error) { return 2 << 30, nil }}
	f.manager.RoomForNew = watch.RoomForNew
	var warned []string
	f.manager.LowDisk = func(what string) { warned = append(warned, what) }

	if err := f.manager.BootBuildSandbox(f.ctx, f.env.ID, job.ID, sb.ID, privateBuildImageSourceForTest(f.env.ID)); !errors.Is(err, hostdisk.ErrLowDisk) {
		t.Fatalf("build: %v", err)
	}
	if _, err := f.manager.ResizeDisks(f.ctx, f.env.ID, f.sandbox.ID, DiskSizes{WorkspaceMiB: f.sandbox.WorkspaceMiB * 2}); !errors.Is(err, hostdisk.ErrLowDisk) {
		t.Fatalf("grow: %v", err)
	}
	if _, err := f.manager.RestoreCheckpoint(f.ctx, f.env.ID, f.sandbox.ID, "none"); err == nil {
		t.Fatal("restored a checkpoint that isn't there")
	}
	if len(warned) != 1 || warned[0] != "restoring a checkpoint" {
		t.Errorf("warned %q", warned)
	}
}
