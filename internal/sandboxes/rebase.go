package sandboxes

import (
	"context"
	"errors"
	"fmt"

	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Rebase moves a sandbox onto another ready template in its environment, or onto the default
// image, the base new sandboxes get, when templateID is empty. It copies the workspace into a
// new VM generation built from the template, with a fresh Docker disk and the template's
// resources; onto the default image the sandbox keeps its resources. The home comes along
// when the target has a home disk, as the default image does: a
// sandbox with one can't move to a legacy template, which has none. Docker state and tmux
// sessions end. The sandbox keeps its identity and egress, and its checkpoints stay with
// their generations. With KeepTools the toolchains and global mise config in /opt/mise,
// what `mise use` installed, are merged into the template's (docs/sandboxes.md), and with
// KeepDocker Docker's images, containers and volumes are copied too.
// A sandbox that was running is booted again; a stopped one stays stopped. Until the
// catalog switches, any failure removes the new VM and returns the source to its state.
//
// Rebase checks the request and answers at once with the sandbox in state creating. The
// rebase runs in the background, holding the sandbox, and publishes its steps as a fork
// does; Wait returns its outcome. A failed rebase leaves the sandbox on its old template,
// and its view keeps the step that failed until the next rebase, ClearProgress or a delete.
func (m *Manager) Rebase(ctx context.Context, envID, id, templateID string, keep RebaseOptions) (View, error) {
	return m.startRebase(ctx, envID, id, OperationRebase, keep, func(sb store.Sandbox) (store.RebaseOperation, error) {
		resolved := resources.Resources{
			CPUs: int64(sb.CPUs), MemoryMiB: int64(sb.MemoryMiB), MaxMemoryMiB: int64(sb.MaxMemoryMiB),
			WorkspaceMiB: int64(sb.WorkspaceMiB), DockerMiB: int64(sb.DockerMiB), HomeMiB: int64(sb.HomeMiB),
		}
		if templateID != "" {
			var err error
			if resolved, err = m.templateResources(ctx, envID, templateID); err != nil {
				return store.RebaseOperation{}, err
			}
			// A rebase moves all that a disk holds, so a template's smaller disk, or one it
			// doesn't name, keeps the sandbox's: one resized to hold more would no longer fit.
			resolved.WorkspaceMiB = max(resolved.WorkspaceMiB, int64(sb.WorkspaceMiB))
			resolved.DockerMiB = max(resolved.DockerMiB, int64(sb.DockerMiB))
			resolved.HomeMiB = max(resolved.HomeMiB, int64(sb.HomeMiB))
		}
		// The home moves with the sandbox only onto a template with a home disk. Any other target
		// is refused: a sandbox with a home disk would lose it, and one without would lose what its
		// root disk keeps in /home/agent, which the rebase's dialog lists as kept.
		targetHome, err := m.homeFor(ctx, envID, templateID, resolved.Home())
		if err != nil {
			return store.RebaseOperation{}, err
		}
		if targetHome == 0 {
			return store.RebaseOperation{}, ErrTemplateWithoutHome
		}
		nested := sb.NestedVirt
		if keep.NestedVirt != nil {
			nested = *keep.NestedVirt
		}
		if err := m.checkNestedVirt(ctx, nested); err != nil {
			return store.RebaseOperation{}, err
		}
		return store.RebaseOperation{
			Kind: store.RebaseTemplate, SandboxID: sb.ID, EnvironmentID: envID, TemplateID: templateID,
			CPUs: int(resolved.CPUs), MemoryMiB: int(resolved.MemoryMiB), MaxMemoryMiB: int(resolved.MaxMemoryMiB),
			WorkspaceMiB: int(resolved.WorkspaceMiB), DockerMiB: int(resolved.DockerMiB), HomeMiB: targetHome,
			// What a rebase keeps on the root disk, such as the tools, needs the room it had.
			RootMiB:   sb.RootMiB,
			BaseImage: m.BaseImage, BaseVersion: m.BaseVersion, NestedVirt: nested,
		}, nil
	})
}

// RebaseOptions says what a rebase copies besides the workspace and the home.
type RebaseOptions struct {
	// KeepTools copies the toolchains in /opt/mise, what mise use installed.
	KeepTools bool
	// KeepDocker copies Docker's images, containers and volumes, which takes a while for many
	// images.
	KeepDocker bool
	// NestedVirt, if set, turns the new VM's nested virtualization on or off; nil keeps the
	// sandbox's. A disk resize always keeps it.
	NestedVirt *bool
}

// startRebase runs a rebase or a disk resize, operation, of a sandbox in any state with a VM to
// copy from: the copy stops the VM and starts it for itself. plan says where it goes, and the
// rest is the same. keep says what it copies besides the workspace and the home.
func (m *Manager) startRebase(ctx context.Context, envID, id, operation string, keep RebaseOptions, plan func(store.Sandbox) (store.RebaseOperation, error)) (View, error) {
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return View{}, err
	}
	unlock, err := m.tryMutation(id)
	if err != nil {
		return View{}, err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			unlock()
		}
	}()
	if _, err := m.PublicSandbox(ctx, envID, id); err != nil {
		return View{}, err
	}
	if err := m.ensureSettled(ctx, envID, id, ""); err != nil {
		return View{}, err
	}
	sb, err := m.PublicSandbox(ctx, envID, id)
	if err != nil {
		return View{}, err
	}
	if m.failedCreation(id) {
		return View{}, lifecycleError("the sandbox could not be created; delete it")
	}
	// Refused here, a sandbox that runs as the older msb started it keeps running: the copy
	// would stop it and then fail to start it.
	if err := m.checkDisksMoved(ctx, sb); err != nil {
		return View{}, err
	}
	rt, err := m.transfer()
	if err != nil {
		return View{}, err
	}
	req, err := plan(sb)
	if err != nil {
		return View{}, err
	}
	status, err := m.Runtime.Status(ctx, VMName(sb))
	if err != nil {
		return View{}, err
	}
	if status == runtime.StatusAbsent {
		return View{}, lifecycleError("the sandbox has no VM to copy from")
	}
	var image *runtime.ImageSource // the default image
	if req.TemplateID != "" {
		if image, err = m.templateImage(ctx, envID, req.TemplateID); err != nil {
			return View{}, err
		}
	}
	// A sandbox that wasn't up stays down, with a suspended one's memory lost to the copy.
	wasRunning := status.IsRunning()
	steps := rebaseStoppedSteps
	if wasRunning {
		steps = rebaseRunningSteps
	}
	if err := m.begin(ctx, sb, operation, steps); err != nil {
		return View{}, err
	}
	handedOff = true
	timeout := transferTimeout
	if keep.KeepDocker {
		timeout = diskResizeTimeout
	}
	// Another rebase or resize copying makes this one wait its turn, holding the sandbox.
	m.backgroundAfter(sb, func(ctx context.Context) (func(), error) { return m.waitForCopy(ctx, sb.ID) }, timeout, unlock,
		func(ctx context.Context) error {
			return m.rebase(ctx, rt, sb, req, image, wasRunning, keep)
		})
	return m.acceptedView(ctx, sb), nil
}

// rebase runs a rebase that Rebase accepted: it records it durably, builds and fills the
// new generation and switches the catalog to it, or rolls back.
func (m *Manager) rebase(ctx context.Context, rt transferRuntime, sb store.Sandbox, req store.RebaseOperation, image *runtime.ImageSource, wasRunning bool, keep RebaseOptions) error {
	op, err := m.Store.BeginRebase(ctx, req)
	if err != nil {
		return err
	}
	if op.FromGeneration != sb.Generation {
		return m.dropRebaseTarget(ctx, sb, op, errors.New("sandbox generation changed"))
	}
	target := rebaseTarget(sb, op)
	if stopped, err := m.rebaseInto(ctx, rt, sb, target, image, wasRunning, keep.KeepDocker, keep.KeepTools); err != nil {
		if !stopped {
			return m.dropRebaseTarget(ctx, sb, op, err)
		}
		return m.rollbackRebase(ctx, sb, op, wasRunning, err)
	}

	if err := m.Store.CommitRebase(ctx, op); err != nil {
		cleanupCtx, cancel := cleanupContext(ctx)
		current, readErr := m.Store.Sandbox(cleanupCtx, sb.EnvironmentID, sb.ID)
		cancel()
		if readErr == nil && current.Generation == op.FromGeneration {
			return m.rollbackRebase(ctx, sb, op, wasRunning, err)
		}
		// The switch may have taken effect. Recovery finishes it; the target is never removed.
		return errors.Join(err, readErr)
	}
	if wasRunning {
		m.markStarted(ctx, target)
	}
	cleanupCtx, cancel := cleanupContext(ctx)
	err = m.Runtime.Remove(cleanupCtx, VMName(sb))
	if err == nil {
		err = m.finishHandOver(VMName(target))
	}
	if err == nil {
		err = m.Store.EndRebase(cleanupCtx, op)
	}
	cancel()
	m.vmsChanged()
	if err != nil {
		return fmt.Errorf("rebase done but cleanup is pending: %w", err)
	}
	return nil
}

func rebaseTarget(sb store.Sandbox, op store.RebaseOperation) store.Sandbox {
	sb.Generation, sb.TemplateID = op.ToGeneration, op.TemplateID
	sb.BaseImage, sb.BaseVersion = op.BaseImage, op.BaseVersion
	sb.CPUs, sb.MemoryMiB, sb.MaxMemoryMiB = op.CPUs, op.MemoryMiB, op.MaxMemoryMiB
	sb.WorkspaceMiB, sb.DockerMiB, sb.HomeMiB, sb.RootMiB = op.WorkspaceMiB, op.DockerMiB, op.HomeMiB, op.RootMiB
	sb.NestedVirt = op.NestedVirt
	return sb
}

// rebaseInto builds and fills target, bringing Docker's data too when docker is set and copying
// the toolchains in /opt/mise when tools is. The target is made, its image pulled, before the
// source is stopped, so the sandbox stays as it was meanwhile: stopped reports whether the
// source was touched, which a failure has to undo.
//
// A disk whose size stays is handed over: with both VMs stopped it changes VM as it is, in no
// time however much it holds (planDisks). What is left to copy is copied first, between the two
// VMs running for it; then the target is stopped, takes the disks, and starts again, which also
// checks that msb takes them, before the catalog switches.
func (m *Manager) rebaseInto(ctx context.Context, rt transferRuntime, sb, target store.Sandbox, image *runtime.ImageSource, wasRunning, docker, tools bool) (stopped bool, err error) {
	clock := m.timePhases(sb.ID)
	defer func() { clock.finished(err) }()
	egress, err := m.Egress.Attach(sb)
	if err != nil {
		return false, err
	}
	// The target runs no agent until Boot, so it shares the socket the source's agent uses.
	sock := m.Paths.AgentSocket(sb.ID)
	spec := transferSpec(target, image, egress)
	spec.Progress = m.runtimeProgress(sb.ID)
	if err := rt.CreateForTransfer(ctx, VMName(target), spec, sock, sandboxLabels(target)); err != nil {
		return false, err
	}
	clock.done("new VM")
	m.advance(sb.ID, StepPrepare)
	if err := m.haltVM(ctx, VMName(sb)); err != nil {
		return true, err
	}
	clock.done("stop")
	// Drop the source agent's session; the target's agent connects on Boot.
	if err := m.resetHub(sb.ID); err != nil {
		return true, err
	}
	disks := m.planDisks(sb, target, docker)
	if disks.copies(tools) {
		m.lowDisk("copying " + sb.Name + "'s disks into its new VM")
		if err := m.copyInto(ctx, rt, sb, target, disks, tools, clock); err != nil {
			return true, err
		}
	} else {
		m.advance(sb.ID, StepCopy)
	}
	if len(disks.handOver) > 0 {
		if err := m.haltVM(ctx, VMName(target)); err != nil {
			return true, err
		}
		clock.done("stop the new VM")
		if err := m.handOverDisks(VMName(sb), VMName(target), disks); err != nil {
			return true, err
		}
		m.Log.Info("sandbox disks handed over", "sandbox", sb.ID, "disks", disks.handOver)
		clock.done("hand over disks")
		if err := rt.StartForTransfer(ctx, VMName(target)); err != nil {
			return true, err
		}
		clock.done("start the new VM")
	}
	if wasRunning {
		m.advance(sb.ID, StepBoot)
		err := rt.Boot(ctx, VMName(target))
		clock.done("boot")
		return true, err
	}
	err = m.haltVM(ctx, VMName(target))
	clock.done("stop the new VM")
	return true, err
}

// copyInto copies what disks leaves to copy from sb into target, and the toolchains when tools
// is set, with sb started for it and stopped again after.
func (m *Manager) copyInto(ctx context.Context, rt transferRuntime, sb, target store.Sandbox, disks rebaseDisks, tools bool, clock *phaseTimer) error {
	if err := rt.StartForTransfer(ctx, VMName(sb)); err != nil {
		return err
	}
	clock.done("start for the copy")
	m.advance(sb.ID, StepCopy)
	src, dst := ownedVM(sb), ownedVM(target)
	report := clock.copies(m.copying(sb.ID))
	if disks.workspace {
		if err := copyWorkspace(ctx, rt, src, dst, target.WorkspaceMiB, report); err != nil {
			return err
		}
	}
	if disks.home {
		if err := copyHome(ctx, rt, src, dst, target.HomeMiB, report); err != nil {
			return err
		}
	}
	if tools {
		if err := copyTools(ctx, rt, src, dst, report); err != nil {
			return err
		}
	}
	if disks.docker {
		if err := copyDocker(ctx, rt, src, dst, target.DockerMiB, report); err != nil {
			return err
		}
	}
	clock.done("copy")
	if err := m.haltVM(ctx, VMName(sb)); err != nil {
		return err
	}
	clock.done("stop after the copy")
	return nil
}

// dropRebaseTarget removes the target VM of a rebase that failed before it stopped the source,
// and ends the record. The source stays as it was. The record stays for recovery if that fails.
func (m *Manager) dropRebaseTarget(ctx context.Context, sb store.Sandbox, op store.RebaseOperation, cause error) error {
	cleanupCtx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := m.removeRebaseTarget(cleanupCtx, sb, op); err != nil {
		return errors.Join(cause, fmt.Errorf("target cleanup failed; rebase recovery retained: %w", err))
	}
	if err := m.Store.EndRebase(cleanupCtx, op); err != nil {
		return errors.Join(cause, fmt.Errorf("rebase record cleanup failed: %w", err))
	}
	return cause
}

// rollbackRebase removes the target VM, stops the source and ends the record. The record
// stays for recovery if any of that fails. A source that was running is then started
// again through the normal start path.
func (m *Manager) rollbackRebase(ctx context.Context, sb store.Sandbox, op store.RebaseOperation, wasRunning bool, cause error) error {
	cleanupCtx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := m.removeRebaseTarget(cleanupCtx, sb, op); err != nil {
		return errors.Join(cause, fmt.Errorf("target cleanup failed; rebase recovery retained: %w", err))
	}
	if err := m.haltVM(cleanupCtx, vmNameAtGeneration(sb, op.FromGeneration)); err != nil {
		return errors.Join(cause, fmt.Errorf("source stop failed; rebase recovery retained: %w", err))
	}
	current, err := m.Store.Sandbox(cleanupCtx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return errors.Join(cause, fmt.Errorf("catalog recovery check failed; rebase recovery retained: %w", err))
	}
	if current.Generation != op.FromGeneration {
		return errors.Join(cause, errors.New("catalog changed during rebase; rebase recovery retained"))
	}
	if err := m.Store.EndRebase(cleanupCtx, op); err != nil {
		return errors.Join(cause, fmt.Errorf("rebase record cleanup failed: %w", err))
	}
	if err := m.resetHub(sb.ID); err != nil {
		return errors.Join(cause, fmt.Errorf("agent listener recovery failed: %w", err))
	}
	if !wasRunning {
		return cause
	}
	if _, err := m.Egress.Attach(current); err != nil {
		return errors.Join(cause, fmt.Errorf("source restart failed: %w", err))
	}
	if err := m.Runtime.Start(cleanupCtx, VMName(current)); err != nil {
		return errors.Join(cause, fmt.Errorf("source restart failed: %w", err))
	}
	m.markStarted(cleanupCtx, current)
	return cause
}

// removeRebaseTarget removes the target VM of a rebase that didn't switch the catalog, once it
// gave back any disks the source handed over to it.
func (m *Manager) removeRebaseTarget(ctx context.Context, sb store.Sandbox, op store.RebaseOperation) error {
	target := vmNameAtGeneration(sb, op.ToGeneration)
	if err := m.undoHandOver(ctx, vmNameAtGeneration(sb, op.FromGeneration), target); err != nil {
		return err
	}
	return m.Runtime.Remove(ctx, target)
}

// recoverRebase finishes an interrupted rebase from its record: before the catalog switch
// it removes the target, which gives back any disks the source handed over, and stops the
// source; after it it removes the source and keeps the disks handed over.
func (m *Manager) recoverRebase(ctx context.Context, sb store.Sandbox, op store.RebaseOperation) error {
	if op.SandboxID != sb.ID || op.EnvironmentID != sb.EnvironmentID || op.ToGeneration != op.FromGeneration+1 {
		return errors.New("rebase record does not match sandbox")
	}
	cleanupCtx, cancel := cleanupContext(ctx)
	defer cancel()
	switch sb.Generation {
	case op.FromGeneration:
		if err := m.removeRebaseTarget(cleanupCtx, sb, op); err != nil {
			return err
		}
		if err := m.haltVM(cleanupCtx, vmNameAtGeneration(sb, op.FromGeneration)); err != nil {
			return err
		}
	case op.ToGeneration:
		if err := m.Runtime.Remove(cleanupCtx, vmNameAtGeneration(sb, op.FromGeneration)); err != nil {
			return err
		}
		if err := m.finishHandOver(vmNameAtGeneration(sb, op.ToGeneration)); err != nil {
			return err
		}
	default:
		return fmt.Errorf("catalog generation %d is neither rebase source %d nor target %d", sb.Generation, op.FromGeneration, op.ToGeneration)
	}
	return m.Store.EndRebase(cleanupCtx, op)
}

// ensureSettled finishes any interrupted restore, rebase or repair of a sandbox before another
// lifecycle change. It fails with ErrBusy while recovery cannot complete.
func (m *Manager) ensureSettled(ctx context.Context, envID, id, deletingCheckpointID string) error {
	if err := m.ensureNoRestore(ctx, envID, id, deletingCheckpointID); err != nil {
		return err
	}
	ops, err := m.Store.Rebases(ctx)
	if err != nil {
		return err
	}
	for _, op := range ops {
		if op.SandboxID != id {
			continue
		}
		if op.EnvironmentID != envID {
			return store.ErrNotFound
		}
		sb, err := m.Store.Sandbox(ctx, envID, id)
		if err != nil {
			return err
		}
		if err := m.recoverRebase(ctx, sb, op); err != nil {
			return fmt.Errorf("%w: rebase recovery is pending: %v", ErrBusy, err)
		}
	}
	if _, ok := m.Runtime.(vmAdopter); !ok {
		return nil
	}
	sb, err := m.Store.Sandbox(ctx, envID, id)
	if err != nil {
		return err
	}
	return m.settleRepair(ctx, sb)
}
