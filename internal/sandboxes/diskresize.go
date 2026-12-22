package sandboxes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

var (
	// ErrDockerTooLarge means Docker's data does not fit the new Docker disk.
	ErrDockerTooLarge = errors.New("Docker's images, containers and volumes do not fit the new Docker disk; remove what you no longer need (docker system prune), or pick a bigger size, and try again")
	// ErrNoHomeDisk means a resize was asked of a sandbox whose home is on its root disk, as
	// with a template built before the home directory existed. A resize replaces the root
	// disk and copies only what is on the three disks, so that home would be lost.
	ErrNoHomeDisk = fmt.Errorf("%w: this sandbox keeps its home on its root disk, which a resize replaces, so its home would be lost; only its root disk can grow. Rebase it onto a rebuilt template first, which gives it a home disk", resources.ErrInvalid)
)

// DiskSizes are new sizes for a sandbox's disks. A size left at 0 stays as it is.
type DiskSizes struct {
	WorkspaceMiB int `json:"workspaceMiB,omitempty" doc:"The size of /workspace in MiB, at least 1024"`
	DockerMiB    int `json:"dockerMiB,omitempty" doc:"The size of Docker's disk in MiB, at least 1024"`
	HomeMiB      int `json:"homeMiB,omitempty" doc:"The size of /home/agent in MiB, at least 1024"`
	RootMiB      int `json:"rootMiB,omitempty" doc:"The size of the root disk at / in MiB. It can only grow, and grows in place: with no other size given nothing is copied, a running sandbox keeps running and has the room at once, and a stopped one has it at its next start. A suspended one is refused; resume it first"`
}

// ResizeDisks gives a sandbox's workspace, Docker and home disks new sizes. A disk can't
// change its size in place, so this is a rebase onto the sandbox's own template, or onto
// the default image for a sandbox without one, that keeps its CPUs and memory and copies
// Docker's images, containers and volumes as well as the workspace and the home. A disk can
// shrink as long as what it holds fits. As with a rebase, what was installed outside the
// three disks is lost and tmux sessions end, the sandbox keeps its identity, and the history
// records a disks event. It answers at once with the sandbox in state creating; Wait returns
// the outcome, and a failed resize leaves the sandbox as it was. A sandbox with no home disk
// is refused: its home is on the root disk, which the resize would replace.
//
// The root disk is the exception: msb grows it in place, so a request for it alone does that
// (growRootDisk), for a sandbox without a home disk too, and one that names other disks as
// well makes the new VM with it.
func (m *Manager) ResizeDisks(ctx context.Context, envID, id string, sizes DiskSizes) (View, error) {
	if sizes.RootMiB != 0 && sizes.WorkspaceMiB == 0 && sizes.DockerMiB == 0 && sizes.HomeMiB == 0 {
		return m.growRootDisk(ctx, envID, id, sizes.RootMiB)
	}
	// The same template's VM again, so everything on the old disks comes along, the tools too.
	return m.startRebase(ctx, envID, id, OperationDisks, RebaseOptions{KeepTools: true, KeepDocker: true}, func(sb store.Sandbox) (store.RebaseOperation, error) {
		if sb.HomeMiB == 0 {
			return store.RebaseOperation{}, ErrNoHomeDisk
		}
		workspace, docker := cmp.Or(sizes.WorkspaceMiB, sb.WorkspaceMiB), cmp.Or(sizes.DockerMiB, sb.DockerMiB)
		home := cmp.Or(sizes.HomeMiB, sb.HomeMiB)
		disks := resources.Resources{WorkspaceMiB: int64(workspace), DockerMiB: int64(docker), HomeMiB: int64(home)}
		if err := disks.ValidateDisks(); err != nil {
			return store.RebaseOperation{}, err
		}
		root := sb.RootMiB
		if sizes.RootMiB != 0 && sizes.RootMiB != rootMiB(sb) {
			if err := checkRootDisk(sb, sizes.RootMiB); err != nil {
				return store.RebaseOperation{}, err
			}
			root = sizes.RootMiB
		}
		if workspace == sb.WorkspaceMiB && docker == sb.DockerMiB && home == sb.HomeMiB && root == sb.RootMiB {
			return store.RebaseOperation{}, fmt.Errorf("%w: the disks already have these sizes", resources.ErrInvalid)
		}
		// A disk that grows is copied into a larger one: not on a nearly full host disk.
		if workspace > sb.WorkspaceMiB || docker > sb.DockerMiB || home > sb.HomeMiB || root > sb.RootMiB {
			if err := m.roomForNew(); err != nil {
				return store.RebaseOperation{}, err
			}
		}
		return store.RebaseOperation{
			Kind: store.RebaseDisks, SandboxID: sb.ID, EnvironmentID: envID, TemplateID: sb.TemplateID,
			CPUs: sb.CPUs, MemoryMiB: sb.MemoryMiB, MaxMemoryMiB: sb.MaxMemoryMiB,
			WorkspaceMiB: workspace, DockerMiB: docker, HomeMiB: home, RootMiB: root,
			BaseImage: m.BaseImage, BaseVersion: m.BaseVersion, NestedVirt: sb.NestedVirt,
		}, nil
	})
}

// rootMiB is the size of a sandbox's root disk: what it was enlarged to, or what msb made it
// with.
func rootMiB(sb store.Sandbox) int { return cmp.Or(sb.RootMiB, runtime.DefaultRootMiB) }

// checkRootDisk refuses a root disk smaller than the sandbox's, or one msb couldn't hold.
func checkRootDisk(sb store.Sandbox, mib int) error {
	if mib < rootMiB(sb) {
		return fmt.Errorf("%w: the root disk can only grow, and has %d MiB", resources.ErrInvalid, rootMiB(sb))
	}
	if int64(mib) > math.MaxUint32 {
		return fmt.Errorf("%w: rootMiB must not exceed %d", resources.ErrInvalid, uint32(math.MaxUint32))
	}
	return nil
}

// growRootDisk enlarges a sandbox's root disk in place. Nothing is copied, and what runs in
// the sandbox goes on.
func (m *Manager) growRootDisk(ctx context.Context, envID, id string, mib int) (View, error) {
	defer m.publish(envID, id)
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return View{}, err
	}
	unlock, err := m.tryMutation(id)
	if err != nil {
		return View{}, err
	}
	defer unlock()
	if err := m.ensureSettled(ctx, envID, id, ""); err != nil {
		return View{}, err
	}
	rec, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	if m.failedCreation(id) {
		return View{}, lifecycleError("the sandbox could not be created; delete it")
	}
	if err := checkRootDisk(rec, mib); err != nil {
		return View{}, err
	}
	if mib == rootMiB(rec) {
		return View{}, fmt.Errorf("%w: the disks already have these sizes", resources.ErrInvalid)
	}
	status, err := m.Runtime.Status(ctx, VMName(rec))
	if err != nil {
		return View{}, err
	}
	switch status {
	case runtime.StatusRunning, runtime.StatusStopped, runtime.StatusCrashed:
	case runtime.StatusSuspended:
		return View{}, lifecycleError(runtime.ErrRootDiskNeedsResume.Error())
	default:
		return View{}, lifecycleError(fmt.Sprintf("the sandbox is %s; resize it once it has settled", status))
	}
	if err := m.roomForNew(); err != nil {
		return View{}, err
	}
	if err := m.Runtime.GrowRootDisk(ctx, VMName(rec), uint32(mib)); err != nil {
		return View{}, err
	}
	// The disk has grown, so its size is kept even when the client is gone.
	if err := m.Store.SetSandboxRootDisk(context.WithoutCancel(ctx), envID, id, mib); err != nil {
		return View{}, err
	}
	rec.RootMiB = mib
	if status == runtime.StatusRunning {
		m.forgetLowDisk(id, agentproto.DiskRoot)
	}
	return m.view(ctx, rec)
}
