package sandboxes

import (
	"context"

	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// diskHandOver is the runtime surface that hands a stopped VM's owned disks over to another
// stopped VM, so that a rebase or a disk resize keeps a disk of unchanged size as it is instead
// of copying what it holds (runtime/handover.go). A runtime without it copies every disk.
type diskHandOver interface {
	CanHandOverDisks(src, dst string, paths []string) []runtime.DiskCheck
	HandOverDisks(src, dst string, paths []string) error
	HandedOver(dst string) bool
	UndoHandOver(dst string) error
	FinishHandOver(dst string) error
}

var _ diskHandOver = (*runtime.Runtime)(nil)

// rebaseDisks says how a rebase brings each disk of the sandbox into its new VM: the guest
// paths of those it hands over, and which of the others it copies.
type rebaseDisks struct {
	handOver                []string
	workspace, home, docker bool
}

// planDisks says how a rebase of sb into target brings its disks along, Docker's data only
// with docker. A disk is handed over when the runtime can, and copied otherwise: when its size
// changes, say, or the source has no home disk, its home being on the root disk. It logs why a
// disk that could have been handed over is copied.
func (m *Manager) planDisks(sb, target store.Sandbox, docker bool) rebaseDisks {
	d := rebaseDisks{workspace: true, home: target.HomeMiB > 0, docker: docker}
	h, ok := m.Runtime.(diskHandOver)
	if !ok {
		return d
	}
	paths := []string{runtime.WorkspacePath}
	if d.home && sb.HomeMiB > 0 {
		paths = append(paths, runtime.HomePath)
	}
	if docker {
		paths = append(paths, runtime.DockerPath)
	}
	for _, c := range h.CanHandOverDisks(VMName(sb), VMName(target), paths) {
		if c.Reason != "" {
			m.Log.Info("sandbox disk copied", "sandbox", sb.ID, "disk", c.Path, "reason", c.Reason)
			continue
		}
		d.handOver = append(d.handOver, c.Path)
		switch c.Path {
		case runtime.WorkspacePath:
			d.workspace = false
		case runtime.HomePath:
			d.home = false
		case runtime.DockerPath:
			d.docker = false
		}
	}
	return d
}

// copies reports whether anything is copied, with the tools when tools is set, so that the
// source has to run for it.
func (d rebaseDisks) copies(tools bool) bool { return tools || d.workspace || d.home || d.docker }

// handOverDisks hands the disks of d over from the VM src to the VM dst. Both must be stopped.
func (m *Manager) handOverDisks(src, dst string, d rebaseDisks) error {
	h, ok := m.Runtime.(diskHandOver)
	if !ok || len(d.handOver) == 0 {
		return nil
	}
	return h.HandOverDisks(src, dst, d.handOver)
}

// undoHandOver puts back the disks a rebase handed over from the VM src to the VM dst, if it
// did, after stopping both so that what they wrote is on the disks. It has to run before dst is
// removed, which would remove them, and the runtime refuses that until it has.
func (m *Manager) undoHandOver(ctx context.Context, src, dst string) error {
	h, ok := m.Runtime.(diskHandOver)
	if !ok || !h.HandedOver(dst) {
		return nil
	}
	if err := m.Runtime.Stop(ctx, dst); err != nil {
		return err
	}
	if err := m.Runtime.Stop(ctx, src); err != nil {
		return err
	}
	return h.UndoHandOver(dst)
}

// finishHandOver keeps the disks handed over to the VM dst there, once the catalog switched
// to it, and drops dst's own that were put aside.
func (m *Manager) finishHandOver(dst string) error {
	h, ok := m.Runtime.(diskHandOver)
	if !ok {
		return nil
	}
	return h.FinishHandOver(dst)
}
