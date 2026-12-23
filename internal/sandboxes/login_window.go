package sandboxes

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A login window's browser VM (store.SandboxKindMCPLogin) runs the browser image for one
// sign-in of a local MCP server's program, and goes with its disks when the sign-in ends
// (internal/mcp, login_browser.go). It is sized as a teammate's browser VM, and like it, it is
// never shown or reachable as a sandbox.

// CreateLoginBrowser creates the browser VM of a login window in envID from image and returns
// it with its guest agent connected and configured. A VM that doesn't come up is removed.
func (m *Manager) CreateLoginBrowser(ctx context.Context, envID, image string) (store.Sandbox, error) {
	m.lowDisk("creating a login window's browser VM")
	r := browserResources()
	rec, err := m.Store.CreateLoginSandbox(ctx, store.Sandbox{
		EnvironmentID: envID,
		CPUs:          int(r.CPUs), MemoryMiB: int(r.MemoryMiB), MaxMemoryMiB: int(r.MaxMemoryMiB),
		WorkspaceMiB: int(r.WorkspaceMiB), DockerMiB: int(r.DockerMiB),
	})
	if err != nil {
		return store.Sandbox{}, err
	}
	if err := m.provision(ctx, rec, r, image); err != nil {
		return store.Sandbox{}, err
	}
	if err := m.ready(ctx, rec, browserReady); err != nil {
		if rerr := m.removeHelperVM(context.WithoutCancel(ctx), rec); rerr != nil {
			m.Log.Warn("removing a login window's VM that didn't start", "sandbox", rec.ID, "err", rerr)
		}
		return store.Sandbox{}, err
	}
	return rec, nil
}

// RemoveLoginBrowser deletes a login window's browser VM, its disks and its row: whatever the
// sign-in left in its profile goes with them.
func (m *Manager) RemoveLoginBrowser(ctx context.Context, rec store.Sandbox) error {
	if rec.Kind != store.SandboxKindMCPLogin {
		return errors.New("not a login window's VM")
	}
	return m.removeHelperVM(ctx, rec)
}
