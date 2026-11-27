package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// handOverFake is a transferFake whose runtime hands disks over between stopped VMs, as
// runtime.Runtime does: the trees on the disks change VM, and the target can't be removed
// until the hand-over is undone or finished.
//
// As msb checks a disk's size at start, a disk is handed over only to a disk of its size: a
// target's sizes are those it was made with, the source's the fixture's sandbox's.
type handOverFake struct {
	*transferFake
	fixture *checkpointFixture
	aside   map[string]map[runtime.Tree][]byte // the target's own trees, by target VM
	pending map[string]string                  // the source of an unsettled hand-over, by target VM
	moved   map[string][]string                // the paths handed over, by target VM
}

func newHandOverFake(f *checkpointFixture) *handOverFake {
	h := &handOverFake{transferFake: newTransferFake(f), fixture: f,
		aside: map[string]map[runtime.Tree][]byte{}, pending: map[string]string{}, moved: map[string][]string{}}
	f.manager.Runtime = h
	return h
}

// diskMiB returns the size of vm's disk at the guest path.
func (h *handOverFake) diskMiB(vm, path string) int {
	h.mu.Lock()
	spec, ok := h.specs[vm]
	h.mu.Unlock()
	if !ok {
		spec = transferSpec(h.fixture.sandbox, nil, runtime.Egress{})
	}
	switch path {
	case runtime.WorkspacePath:
		return int(spec.WorkspaceMiB)
	case runtime.HomePath:
		return int(spec.HomeMiB)
	}
	return int(spec.DockerMiB)
}

// sameSizeTemplate returns a ready template whose disks have the sizes of f's sandbox's.
func sameSizeTemplate(t *testing.T, f *checkpointFixture) store.Template {
	t.Helper()
	res := rebaseResources
	res.WorkspaceMiB, res.DockerMiB, res.HomeMiB = int64(f.sandbox.WorkspaceMiB), int64(f.sandbox.DockerMiB), int64(f.sandbox.HomeMiB)
	return rebaseTemplate(t, f, res)
}

var guestTrees = map[string]runtime.Tree{runtime.WorkspacePath: runtime.TreeWorkspace, runtime.HomePath: runtime.TreeHome, runtime.DockerPath: runtime.TreeDocker}

func (h *handOverFake) CanHandOverDisks(src, dst string, paths []string) []runtime.DiskCheck {
	h.record("can-hand-over:" + src + ">" + dst)
	checks := make([]runtime.DiskCheck, len(paths))
	for i, p := range paths {
		checks[i].Path = p
		if have, want := h.diskMiB(src, p), h.diskMiB(dst, p); have != want {
			checks[i].Reason = fmt.Sprintf("it has %d MiB and the new VM's disk %d MiB", have, want)
		}
	}
	return checks
}

func (h *handOverFake) HandOverDisks(src, dst string, paths []string) error {
	h.record("hand-over:" + src + ">" + dst)
	if err := h.failure("hand-over:" + dst); err != nil {
		return err
	}
	for _, vm := range []string{src, dst} {
		if status, _ := h.Status(context.Background(), vm); status.IsRunning() {
			return fmt.Errorf("%s still runs", vm)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.pending[dst]; ok {
		return errors.New("an earlier hand-over isn't settled")
	}
	h.aside[dst] = map[runtime.Tree][]byte{}
	for _, p := range paths {
		trees, _ := h.trees(guestTrees[p])
		h.aside[dst][guestTrees[p]] = trees[dst]
		trees[dst] = trees[src]
		delete(trees, src)
	}
	h.pending[dst], h.moved[dst] = src, paths
	return nil
}

func (h *handOverFake) HandedOver(dst string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.pending[dst]
	return ok
}

func (h *handOverFake) UndoHandOver(dst string) error {
	h.record("undo-hand-over:" + dst)
	if err := h.failure("undo-hand-over:" + dst); err != nil {
		return err
	}
	h.mu.Lock()
	src, ok := h.pending[dst]
	h.mu.Unlock()
	if !ok {
		return nil
	}
	for _, vm := range []string{src, dst} {
		if status, _ := h.Status(context.Background(), vm); status.IsRunning() {
			return fmt.Errorf("%s still runs", vm)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.moved[dst] {
		trees, _ := h.trees(guestTrees[p])
		trees[src] = trees[dst]
		trees[dst] = h.aside[dst][guestTrees[p]]
	}
	delete(h.pending, dst)
	delete(h.aside, dst)
	return nil
}

func (h *handOverFake) FinishHandOver(dst string) error {
	h.record("finish-hand-over:" + dst)
	if err := h.failure("finish-hand-over:" + dst); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.pending, dst)
	delete(h.aside, dst)
	return nil
}

func (h *handOverFake) Remove(ctx context.Context, name string) error {
	if h.HandedOver(name) {
		h.record("remove:" + name)
		return runtime.ErrDisksHandedOver
	}
	return h.transferFake.Remove(ctx, name)
}

// callIndex returns where call is in the calls the fake recorded, -1 if not there.
func (h *handOverFake) callIndex(call string) int {
	h.fakeSandboxRuntime.mu.Lock()
	defer h.fakeSandboxRuntime.mu.Unlock()
	return slices.Index(h.calls, call)
}

func (h *handOverFake) docker(name string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.dockers[name])
}

func TestRebaseHandsTheDisksOverWithoutStartingTheSource(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	template := sameSizeTemplate(t, f)
	source := VMName(f.sandbox)
	h.setStatus(source, runtime.StatusRunning)
	h.setWorkspace(source, "files")
	h.setHome(source, "opencode sessions")
	var logged syncBuffer
	f.manager.Log = slog.New(slog.NewTextHandler(&logged, nil))

	view, err := rebaseNow(f, f.sandbox.ID, template.ID)
	if err != nil {
		t.Fatal(err)
	}
	target := VMName(view.Sandbox)
	if view.Status != runtime.StatusRunning || !h.booted[target] {
		t.Fatalf("view = %+v, booted %v", view, h.booted[target])
	}
	if h.workspace(target) != "files" || h.home(target) != "opencode sessions" {
		t.Fatalf("target workspace %q, home %q", h.workspace(target), h.home(target))
	}
	// Nothing to copy: the source isn't started for it, and no tree is exported.
	for _, call := range []string{"start-transfer:" + source, "export:" + source, "export-home:" + source} {
		if h.countCall(call) != 0 {
			t.Errorf("%s was called: %v", call, h.calls)
		}
	}
	// The target stops for the hand-over and starts again after it, before it boots.
	stop, handOver, start, boot := h.callIndex("stop:"+target), h.callIndex("hand-over:"+source+">"+target), h.callIndex("start-transfer:"+target), h.callIndex("boot:"+target)
	if stop < 0 || stop > handOver || handOver > start || start > boot {
		t.Fatalf("calls = %v", h.calls)
	}
	if h.hasVM(source) || h.HandedOver(target) || h.countCall("finish-hand-over:"+target) != 1 {
		t.Fatalf("source present %v, hand-over pending %v, calls %v", h.hasVM(source), h.HandedOver(target), h.calls)
	}
	if i, j := h.callIndex("remove:"+source), h.callIndex("finish-hand-over:"+target); i < 0 || j < i {
		t.Fatalf("the hand-over finished before the source was removed: %v", h.calls)
	}
	for _, want := range []string{"sandbox disks handed over", `phase="hand over disks"`, `phase="start the new VM"`, "phase=boot"} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log lacks %s:\n%s", want, logged.String())
		}
	}
	if ops, err := f.store.Rebases(f.ctx); err != nil || len(ops) != 0 {
		t.Fatalf("rebase records = %+v, %v", ops, err)
	}
}

func TestRebaseCopiesWhatItCannotHandOver(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	template := rebaseTemplate(t, f, rebaseResources)
	source := VMName(f.sandbox)
	h.setWorkspace(source, "files")
	h.setHome(source, "opencode sessions")
	var logged syncBuffer
	f.manager.Log = slog.New(slog.NewTextHandler(&logged, nil))

	view, err := rebaseKeeping(f, f.sandbox.ID, template.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	target := VMName(view.Sandbox)
	if view.Status != runtime.StatusStopped || h.workspace(target) != "files" || h.home(target) != "opencode sessions" {
		t.Fatalf("view = %+v, workspace %q, home %q", view, h.workspace(target), h.home(target))
	}
	// The workspace and the tools are copied with the source started for it, the home handed over.
	if h.countCall("export:"+source) != 1 || h.countCall("export-tools:"+source) != 1 || h.countCall("export-home:"+source) != 0 {
		t.Fatalf("calls = %v", h.calls)
	}
	if !slices.Equal(h.moved[target], []string{runtime.HomePath}) {
		t.Fatalf("handed over %v", h.moved[target])
	}
	if copied, handOver := h.callIndex("import:"+target), h.callIndex("hand-over:"+source+">"+target); copied < 0 || handOver < copied {
		t.Fatalf("calls = %v", h.calls)
	}
	// A stopped sandbox's target starts once on the disks, so msb checks them, and stops again.
	if h.countCall("start-transfer:"+target) != 1 || h.booted[target] {
		t.Fatalf("calls = %v", h.calls)
	}
	if status, _ := h.Status(f.ctx, target); status != runtime.StatusStopped {
		t.Fatalf("target is %s", status)
	}
	if !strings.Contains(logged.String(), `"sandbox disk copied" sandbox=`+f.sandbox.ID+" disk=/workspace") {
		t.Errorf("the log doesn't say why the workspace was copied:\n%s", logged.String())
	}
}

func TestRebaseHandsOverDockerOnlyWhenKept(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprint("keepDocker=", keep), func(t *testing.T) {
			f := newCheckpointFixture(t)
			h := newHandOverFake(f)
			template := sameSizeTemplate(t, f)
			source := VMName(f.sandbox)
			h.setWorkspace(source, "files")
			h.mu.Lock()
			h.dockers[source] = []byte("images")
			h.mu.Unlock()

			view, err := rebaseWith(f, f.sandbox.ID, template.ID, RebaseOptions{KeepDocker: keep})
			if err != nil {
				t.Fatal(err)
			}
			target := VMName(view.Sandbox)
			want := []string{runtime.WorkspacePath, runtime.HomePath}
			if keep {
				want = append(want, runtime.DockerPath)
			}
			if !slices.Equal(h.moved[target], want) {
				t.Fatalf("handed over %v, want %v", h.moved[target], want)
			}
			if got := h.docker(target); (got == "images") != keep {
				t.Fatalf("target's Docker data %q", got)
			}
		})
	}
}

// A sandbox of a legacy template keeps its home on the root disk, so the home is copied onto
// the target's home disk.
func TestRebaseCopiesTheHomeOfASourceWithoutAHomeDisk(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	template := sameSizeTemplate(t, f)
	setHomeMiB(t, f, 0)
	source := VMName(f.sandbox)
	h.setHome(source, "root disk home")

	view, err := rebaseNow(f, f.sandbox.ID, template.ID)
	if err != nil {
		t.Fatal(err)
	}
	target := VMName(view.Sandbox)
	if !slices.Equal(h.moved[target], []string{runtime.WorkspacePath}) || h.home(target) != "root disk home" {
		t.Fatalf("handed over %v, target home %q, calls %v", h.moved[target], h.home(target), h.calls)
	}
}

// Once disks were handed over, a failure gives them back before the target is removed: the
// removal would take them along.
func TestRebaseFailureAfterTheHandOverGivesTheDisksBack(t *testing.T) {
	for _, running := range []bool{true, false} {
		// Nothing is copied, so the target's only start for the copy is the one on the disks.
		for _, step := range []string{"hand-over", "start-transfer", "boot"} {
			if step == "boot" && !running {
				continue
			}
			t.Run(fmt.Sprintf("%s/running=%t", step, running), func(t *testing.T) {
				f := newCheckpointFixture(t)
				h := newHandOverFake(f)
				template := sameSizeTemplate(t, f)
				source := VMName(f.sandbox)
				target := vmNameAtGeneration(f.sandbox, f.sandbox.Generation+1)
				if running {
					h.setStatus(source, runtime.StatusRunning)
				}
				h.setWorkspace(source, "files")
				h.setHome(source, "sessions")
				h.fail(step+":"+target, errors.New("injected"))

				_, err := rebaseNow(f, f.sandbox.ID, template.ID)
				if err == nil {
					t.Fatal("Rebase succeeded")
				}
				if h.HandedOver(target) || h.hasVM(target) {
					t.Fatalf("hand-over pending %v, target present %v, calls %v", h.HandedOver(target), h.hasVM(target), h.calls)
				}
				if h.workspace(source) != "files" || h.home(source) != "sessions" {
					t.Fatalf("source workspace %q, home %q", h.workspace(source), h.home(source))
				}
				if step != "hand-over" {
					if undo, remove := h.callIndex("undo-hand-over:"+target), h.callIndex("remove:"+target); undo < 0 || remove < undo {
						t.Fatalf("calls = %v", h.calls)
					}
				}
				want := runtime.StatusStopped
				if running {
					want = runtime.StatusRunning
				}
				if status, _ := h.Status(f.ctx, source); status != want {
					t.Fatalf("source is %s, want %s", status, want)
				}
				if ops, err := f.store.Rebases(f.ctx); err != nil || len(ops) != 0 {
					t.Fatalf("rebase records = %+v, %v", ops, err)
				}
			})
		}
	}
}

// A hand-over whose undo fails keeps the target, and the record for recovery to try again.
func TestRebaseWhoseUndoFailsKeepsTheRecord(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	template := sameSizeTemplate(t, f)
	source := VMName(f.sandbox)
	target := vmNameAtGeneration(f.sandbox, f.sandbox.Generation+1)
	h.setWorkspace(source, "files")
	h.fail("start-transfer:"+target, errors.New("msb refused the disk"))
	h.fail("undo-hand-over:"+target, errors.New("undo failed"))

	if _, err := rebaseNow(f, f.sandbox.ID, template.ID); err == nil {
		t.Fatal("Rebase succeeded")
	}
	if !h.HandedOver(target) || !h.hasVM(target) || h.countCall("remove:"+target) != 0 {
		t.Fatalf("hand-over pending %v, target present %v, calls %v", h.HandedOver(target), h.hasVM(target), h.calls)
	}
	if ops, err := f.store.Rebases(f.ctx); err != nil || len(ops) != 1 {
		t.Fatalf("rebase records = %+v, %v", ops, err)
	}

	h.clearFailure("undo-hand-over:" + target)
	if err := f.manager.Reconcile(f.ctx); err != nil {
		t.Fatal(err)
	}
	if h.HandedOver(target) || h.hasVM(target) || h.workspace(source) != "files" {
		t.Fatalf("hand-over pending %v, target present %v, source workspace %q", h.HandedOver(target), h.hasVM(target), h.workspace(source))
	}
	if ops, err := f.store.Rebases(f.ctx); err != nil || len(ops) != 0 {
		t.Fatalf("rebase records = %+v, %v", ops, err)
	}
}

func TestRebaseRecoveryGivesBackOrKeepsHandedOverDisks(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint("committed=", committed), func(t *testing.T) {
			f := newCheckpointFixture(t)
			h := newHandOverFake(f)
			template := rebaseTemplate(t, f, rebaseResources)
			source := VMName(f.sandbox)
			target := vmNameAtGeneration(f.sandbox, f.sandbox.Generation+1)
			op, err := f.store.BeginRebase(f.ctx, store.RebaseOperation{SandboxID: f.sandbox.ID, EnvironmentID: f.env.ID, TemplateID: template.ID,
				CPUs: 2, MemoryMiB: 1024, MaxMemoryMiB: 2048, WorkspaceMiB: 4096, DockerMiB: 2048, HomeMiB: DefaultHomeMiB})
			if err != nil {
				t.Fatal(err)
			}
			h.setWorkspace(source, "files")
			h.setWorkspace(target, "")
			h.setStatus(source, runtime.StatusStopped)
			h.setStatus(target, runtime.StatusStopped)
			if err := h.HandOverDisks(source, target, []string{runtime.WorkspacePath}); err != nil {
				t.Fatal(err)
			}
			// Studio went down while the new VM started on the disks.
			h.setStatus(target, runtime.StatusRunning)
			if committed {
				if err := f.store.CommitRebase(f.ctx, op); err != nil {
					t.Fatal(err)
				}
			}

			if err := f.manager.Reconcile(f.ctx); err != nil {
				t.Fatal(err)
			}
			if ops, err := f.store.Rebases(f.ctx); err != nil || len(ops) != 0 {
				t.Fatalf("rebase records = %+v, %v", ops, err)
			}
			if h.HandedOver(target) {
				t.Fatal("the hand-over is still pending")
			}
			if committed {
				if h.hasVM(source) || !h.hasVM(target) || h.workspace(target) != "files" {
					t.Fatalf("source present %v, target present %v, target workspace %q", h.hasVM(source), h.hasVM(target), h.workspace(target))
				}
				return
			}
			if h.hasVM(target) || h.workspace(source) != "files" {
				t.Fatalf("target present %v, source workspace %q, calls %v", h.hasVM(target), h.workspace(source), h.calls)
			}
			if stop, undo := h.callIndex("stop:"+target), h.callIndex("undo-hand-over:"+target); stop < 0 || undo < stop {
				t.Fatalf("the undo didn't wait for the new VM to stop: %v", h.calls)
			}
		})
	}
}

// A disk resize copies the disk it resizes and hands over the others.
func TestResizeDisksCopiesOnlyTheResizedDisk(t *testing.T) {
	f := newCheckpointFixture(t)
	h := newHandOverFake(f)
	source := VMName(f.sandbox)
	h.setWorkspace(source, "files")
	h.setHome(source, "dotfiles")
	h.mu.Lock()
	h.dockers[source] = []byte("images")
	h.mu.Unlock()

	view, err := resizeDisksNow(f, f.sandbox.ID, DiskSizes{DockerMiB: 4096})
	if err != nil {
		t.Fatal(err)
	}
	target := VMName(view.Sandbox)
	if view.DockerMiB != 4096 || h.docker(target) != "images" || h.workspace(target) != "files" || h.home(target) != "dotfiles" {
		t.Fatalf("view = %+v, docker %q, workspace %q, home %q", view.Sandbox, h.docker(target), h.workspace(target), h.home(target))
	}
	if !slices.Equal(h.moved[target], []string{runtime.WorkspacePath, runtime.HomePath}) {
		t.Fatalf("handed over %v", h.moved[target])
	}
	if h.countCall("export-docker:"+source) != 1 || h.countCall("export:"+source) != 0 || h.countCall("export-home:"+source) != 0 {
		t.Fatalf("calls = %v", h.calls)
	}
}
