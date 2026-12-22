package sandboxes

import (
	"context"
	"errors"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A teammate's browser VM (docs/browser.md, internal/browser) is a sandbox row of kind browser.
// It runs the browser image, is created on the first browser call, stopped when idle and
// never shown or reachable as a sandbox: Public hides it from the sandbox API, terminals
// and previews.

// browserResources size a browser VM: Chromium wants memory, its profile little disk, and
// it runs no Docker.
var browserResources = resources.Resources{CPUs: 2, MemoryMiB: 2048, MaxMemoryMiB: 2048, WorkspaceMiB: 2048, DockerMiB: 256}

// browserReady bounds the wait for a booting browser VM's guest agent.
const browserReady = 90 * time.Second

// BrowserName is the name of a teammate's browser VM row.
func BrowserName(teammateID string) string { return "browser-" + teammateID }

// EnsureBrowser returns the teammate's browser VM with its guest agent connected and
// configured: it creates the VM from image on first use and starts it when stopped.
func (m *Manager) EnsureBrowser(ctx context.Context, envID, teammateID, image string) (store.Sandbox, error) {
	rec, err := m.Store.BrowserSandbox(ctx, envID, teammateID)
	if errors.Is(err, store.ErrNotFound) {
		rec, err = m.createBrowser(ctx, envID, teammateID, image)
	}
	if err != nil {
		return store.Sandbox{}, err
	}
	if m.browserOutdated(ctx, rec, image) {
		rec = m.renewBrowser(ctx, rec, image)
	}
	return rec, m.ready(ctx, rec, browserReady)
}

// browserMaxAge is how old a browser VM gets before a newer browser image replaces it. Each
// release of Studio brings an image, mostly with the same Chromium, so not every one is worth
// the pull.
const browserMaxAge = 14 * 24 * time.Hour

// browserOutdated reports whether the stopped browser VM rec is to be made again from image: it
// can't look up names under .local (runtime.Runtime.RefusesLocalNames), Studio doesn't know its
// image, as it recorded none before v0.48, or it is old and image another. A VM that couldn't be
// made again isn't tried again until Studio restarts.
func (m *Manager) browserOutdated(ctx context.Context, rec store.Sandbox, image string) bool {
	if image == "" {
		return false
	}
	if _, failed := m.browserKept.Load(rec.ID); failed {
		return false
	}
	status, err := m.Runtime.Status(ctx, VMName(rec))
	if err != nil || !runEnded(status) {
		return false
	}
	if rec.BaseImage == "" {
		return true
	}
	if refuser, ok := m.Runtime.(localNameRefuser); ok {
		if refuses, err := refuser.RefusesLocalNames(ctx, VMName(rec)); err == nil && refuses {
			return true
		}
	}
	if rec.BaseImage == image {
		return false
	}
	made := rec.CreatedAt
	events, err := m.Store.SandboxEvents(ctx, rec.EnvironmentID, rec.ID)
	if err != nil {
		return false
	}
	for _, ev := range events {
		if ev.Kind == store.EventRebase && ev.CreatedAt.After(made) {
			made = ev.CreatedAt
		}
	}
	return time.Since(made) > browserMaxAge
}

// renewBrowser makes the stopped browser VM rec again from image, as a rebase: its profile's disk
// moves into the new VM, so logins stay. It returns the browser's row, the old one's when that
// failed: the old VM still browses.
func (m *Manager) renewBrowser(ctx context.Context, rec store.Sandbox, image string) store.Sandbox {
	// A call that gives up must not leave the browser between two VMs.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), transferTimeout)
	defer cancel()
	if err := m.renewBrowserVM(ctx, rec, image); err != nil {
		m.Log.Warn("a teammate's browser keeps its old VM", "sandbox", rec.ID, "image", image, "err", err)
		if !errors.Is(err, ErrBusy) {
			m.browserKept.Store(rec.ID, struct{}{})
		}
	}
	if now, err := m.Store.Sandbox(ctx, rec.EnvironmentID, rec.ID); err == nil {
		return now
	}
	return rec
}

func (m *Manager) renewBrowserVM(ctx context.Context, rec store.Sandbox, image string) error {
	rt, err := m.transfer()
	if err != nil {
		return err
	}
	unlock, err := m.tryMutation(rec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.ensureSettled(ctx, rec.EnvironmentID, rec.ID, ""); err != nil {
		return err
	}
	if rec, err = m.Store.Sandbox(ctx, rec.EnvironmentID, rec.ID); err != nil {
		return err
	}
	if rec.BaseImage == image {
		return nil // an interrupted one, settled now
	}
	m.Log.Info("making a teammate's browser VM again", "sandbox", rec.ID, "image", image)
	return m.rebase(ctx, rt, rec, store.RebaseOperation{
		Kind: store.RebaseTemplate, SandboxID: rec.ID, EnvironmentID: rec.EnvironmentID,
		CPUs: rec.CPUs, MemoryMiB: rec.MemoryMiB, MaxMemoryMiB: rec.MaxMemoryMiB,
		WorkspaceMiB: rec.WorkspaceMiB, DockerMiB: rec.DockerMiB, HomeMiB: rec.HomeMiB, RootMiB: rec.RootMiB, BaseImage: image,
	}, nil, false, RebaseOptions{})
}

// ready starts a VM that isn't running, and waits until its guest agent is connected and
// configured. The lifecycle lock is released before it waits for the guest.
//
// A connected guest doesn't prove that the VM runs: msb says whether it does, as it does for
// the status the user sees. A session still open on a VM that msb reports stopped or crashed
// is left from the run that ended, and is dropped before the VM starts again: the hub would
// refuse the new run's guest while the old session looks live, and WaitReady would take the
// old session for the new one. Trusting the session instead left a crashed browser crashed
// for good: waking it changed nothing, and the Browser page kept saying it had stopped.
func (m *Manager) ready(ctx context.Context, rec store.Sandbox, timeout time.Duration) error {
	start := true
	if _, ok := m.Hub.Connected(rec.ID); ok {
		status, err := m.Runtime.Status(ctx, VMName(rec))
		if err != nil {
			return err
		}
		if start = runEnded(status); start {
			m.Log.Warn("guest agent connected to a VM that does not run; starting it", "sandbox", rec.ID, "status", status)
			m.Hub.Disconnect(rec.ID)
		}
	}
	began := time.Now()
	if start {
		if err := m.ensureVMRunning(ctx, rec); err != nil {
			return err
		}
	}
	if err := m.WaitReady(ctx, rec.ID, timeout); err != nil {
		return err
	}
	if err := m.ConfigureGuest(ctx, rec.EnvironmentID, rec.ID); err != nil {
		return err
	}
	// How long a wake takes is what the user waits for, so the log keeps it.
	if start {
		m.Log.Info("VM woke", "sandbox", rec.ID, "kind", rec.Kind, "took", time.Since(began).Round(100*time.Millisecond))
	}
	return nil
}

// ensureVMRunning prepares networking and starts or resumes a disconnected VM of a browser or
// a system sandbox.
func (m *Manager) ensureVMRunning(ctx context.Context, rec store.Sandbox) error {
	unlock, err := m.tryMutation(rec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	status, err := m.Runtime.Status(ctx, VMName(rec))
	if err != nil {
		return err
	}
	if _, err := m.Egress.Attach(rec); err != nil {
		return err
	}
	if err := m.Hub.Listen(rec.ID, m.Paths.AgentSocket(rec.ID)); err != nil {
		return err
	}
	switch status {
	case runtime.StatusSuspended:
		err = m.Runtime.Resume(ctx, VMName(rec))
	case runtime.StatusRunning, runtime.StatusStarting:
	default:
		err = m.Runtime.Start(ctx, VMName(rec))
	}
	return err
}

// runEnded reports whether a VM in status has no run a guest agent could be connected from.
func runEnded(status runtime.Status) bool {
	return status == runtime.StatusCreated || status == runtime.StatusStopped || status == runtime.StatusCrashed
}

func (m *Manager) createBrowser(ctx context.Context, envID, teammateID, image string) (store.Sandbox, error) {
	m.lowDisk("creating a teammate's browser VM")
	r := browserResources
	rec, err := m.Store.CreateBrowserSandbox(ctx, store.Sandbox{
		EnvironmentID: envID, TeammateID: teammateID, Name: BrowserName(teammateID),
		CPUs: int(r.CPUs), MemoryMiB: int(r.MemoryMiB), MaxMemoryMiB: int(r.MaxMemoryMiB),
		WorkspaceMiB: int(r.WorkspaceMiB), DockerMiB: int(r.DockerMiB), BaseImage: image,
	})
	if errors.Is(err, store.ErrExists) {
		// Another call created it first.
		return m.Store.BrowserSandbox(ctx, envID, teammateID)
	}
	if err != nil {
		return store.Sandbox{}, err
	}
	if err := m.provision(ctx, rec, r, image); err != nil {
		return store.Sandbox{}, err
	}
	return rec, nil
}

// provision creates the VM of a new sandbox row rec from image (the default image when empty),
// and removes the row again if that fails.
func (m *Manager) provision(ctx context.Context, rec store.Sandbox, r resources.Resources, image string) error {
	envID := rec.EnvironmentID
	unlock, err := m.tryMutation(rec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	deleteRow := func() {
		if err := m.Store.DeleteSandbox(context.WithoutCancel(ctx), envID, rec.ID); err != nil {
			m.Log.Warn("provision cleanup: delete the sandbox record", "sandbox", rec.ID, "err", err)
		}
	}
	egress, err := m.Egress.Attach(rec)
	if err != nil {
		deleteRow()
		return err
	}
	sock := m.Paths.AgentSocket(rec.ID)
	if err := m.Hub.Listen(rec.ID, sock); err != nil {
		m.Egress.Detach(rec.ID)
		deleteRow()
		return err
	}
	spec := runtime.Spec{
		CPUs: uint8(r.CPUs), MemoryMiB: uint32(r.MemoryMiB), MaxMemoryMiB: uint32(r.MaxMemoryMiB),
		WorkspaceMiB: uint32(r.WorkspaceMiB), DockerMiB: uint32(r.DockerMiB),
		BaseImage: image, Egress: egress,
	}
	if err := m.Runtime.Create(ctx, VMName(rec), spec, sock, sandboxLabels(rec)); err != nil {
		m.Hub.Close(rec.ID)
		m.Egress.Detach(rec.ID)
		if err := m.Runtime.Remove(context.WithoutCancel(ctx), VMName(rec)); err != nil {
			m.Log.Warn("provision cleanup: remove the VM", "sandbox", rec.ID, "err", err)
		}
		deleteRow()
		return err
	}
	return nil
}

// BrowserStatus returns the teammate's browser VM and its state; the VM may not exist.
func (m *Manager) BrowserStatus(ctx context.Context, envID, teammateID string) (store.Sandbox, runtime.Status, error) {
	rec, err := m.Store.BrowserSandbox(ctx, envID, teammateID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Sandbox{}, runtime.StatusAbsent, nil
	}
	if err != nil {
		return store.Sandbox{}, "", err
	}
	st, err := m.Runtime.Status(ctx, VMName(rec))
	return rec, st, err
}

// StopBrowser stops the teammate's browser VM, keeping its profile disk.
func (m *Manager) StopBrowser(ctx context.Context, envID, teammateID string) error {
	rec, err := m.Store.BrowserSandbox(ctx, envID, teammateID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.stopVM(ctx, rec)
}

// stopVM stops the VM of a sandbox Studio drives, keeping its disks.
func (m *Manager) stopVM(ctx context.Context, rec store.Sandbox) error {
	unlock, err := m.tryMutation(rec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	return m.haltVM(ctx, VMName(rec))
}

// RemoveBrowser deletes the teammate's browser VM, its profile (cookies, logins) and its
// row. The teammate can then be deleted.
func (m *Manager) RemoveBrowser(ctx context.Context, envID, teammateID string) error {
	rec, err := m.Store.BrowserSandbox(ctx, envID, teammateID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.removeHelperVM(ctx, rec)
}

// removeHelperVM deletes the VM of a sandbox Studio drives, with its disks and its row.
func (m *Manager) removeHelperVM(ctx context.Context, rec store.Sandbox) error {
	unlock, err := m.tryMutation(rec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.Runtime.Remove(ctx, VMName(rec)); err != nil {
		return err
	}
	m.Hub.Close(rec.ID)
	m.Egress.Detach(rec.ID)
	if err := m.Store.DeleteSandbox(ctx, rec.EnvironmentID, rec.ID); err != nil {
		return err
	}
	m.forget(rec.EnvironmentID, rec.ID)
	return nil
}
