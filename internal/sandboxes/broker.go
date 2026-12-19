package sandboxes

import (
	"context"
	"errors"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/resources"
	"github.com/lukaskoebe/sandbox-studio/internal/runtime"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// An MCP server's broker VM (docs/mcp.md#local-servers, internal/mcp) is a sandbox row of kind
// mcp-broker, one per local server. It runs the base image, installs the server's package and
// runs a process of it for each computer that calls it. Like a browser VM it is created when
// first needed, stopped when idle, and never shown or reachable as a sandbox.

// brokerResources size a broker VM: a server process or a few want little, and it runs no
// Docker.
var brokerResources = resources.Resources{CPUs: 1, MemoryMiB: 1024, MaxMemoryMiB: 1024, WorkspaceMiB: 1024, DockerMiB: 256}

// imageBrokerResources size the broker VM of a server that runs a container image: Docker and
// the container want the memory, and the image, packed and unpacked, the disk.
// agentproto.MaxMCPImage fits it.
var imageBrokerResources = resources.Resources{CPUs: 1, MemoryMiB: 2048, MaxMemoryMiB: 2048, WorkspaceMiB: 1024, DockerMiB: 10 << 10}

// brokerReady bounds the wait for a booting broker VM's guest agent.
const brokerReady = 90 * time.Second

// BrokerName is the name of an MCP server's broker VM row. A computer may have taken it in the
// environment already: the row then gets the server's ID too.
func BrokerName(slug string) string { return "mcp-" + slug }

// EnsureBroker returns the broker VM of MCP server mcpID, whose slug is slug, with its guest
// agent connected and configured: it creates the VM from the base image on first use and
// starts it when stopped.
func (m *Manager) EnsureBroker(ctx context.Context, envID, mcpID, slug string) (store.Sandbox, error) {
	rec, err := m.Store.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		rec, err = m.createBroker(ctx, envID, mcpID, slug)
	}
	if err != nil {
		return store.Sandbox{}, err
	}
	return rec, m.ready(ctx, rec, brokerReady)
}

func (m *Manager) createBroker(ctx context.Context, envID, mcpID, slug string) (store.Sandbox, error) {
	m.lowDisk("creating an MCP server's VM")
	r := brokerResources
	if srv, err := m.Store.MCPServer(ctx, envID, mcpID); err != nil {
		return store.Sandbox{}, err
	} else if srv.Install != nil && srv.Install.Registry == agentproto.RegistryOCI {
		r = imageBrokerResources
	}
	row := store.Sandbox{
		EnvironmentID: envID, Name: BrokerName(slug),
		CPUs: int(r.CPUs), MemoryMiB: int(r.MemoryMiB), MaxMemoryMiB: int(r.MaxMemoryMiB),
		WorkspaceMiB: int(r.WorkspaceMiB), DockerMiB: int(r.DockerMiB),
	}
	rec, err := m.Store.CreateBrokerSandbox(ctx, row, mcpID)
	if errors.Is(err, store.ErrExists) {
		// Another call created it first, or a computer has the name.
		if rec, err := m.Store.BrokerSandbox(ctx, envID, mcpID); err == nil {
			return rec, nil
		}
		row.Name = BrokerName(slug) + "-" + mcpID
		rec, err = m.Store.CreateBrokerSandbox(ctx, row, mcpID)
	}
	if err != nil {
		return store.Sandbox{}, err
	}
	if err := m.provision(ctx, rec, r, ""); err != nil {
		return store.Sandbox{}, err
	}
	return rec, nil
}

// BrokerStatus returns the broker VM of MCP server mcpID and its state; the VM may not exist.
func (m *Manager) BrokerStatus(ctx context.Context, envID, mcpID string) (store.Sandbox, runtime.Status, error) {
	rec, err := m.Store.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Sandbox{}, runtime.StatusAbsent, nil
	}
	if err != nil {
		return store.Sandbox{}, "", err
	}
	st, err := m.Runtime.Status(ctx, VMName(rec))
	return rec, st, err
}

// StopBroker stops the broker VM of MCP server mcpID, keeping its disks and the install.
func (m *Manager) StopBroker(ctx context.Context, envID, mcpID string) error {
	rec, err := m.Store.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return m.stopVM(ctx, rec)
}

// RemoveBroker deletes the broker VM of MCP server mcpID, its disks and its row, as deleting
// the server does. A reinstall keeps the VM, its network rules and its processes' files.
func (m *Manager) RemoveBroker(ctx context.Context, envID, mcpID string) error {
	rec, err := m.Store.BrokerSandbox(ctx, envID, mcpID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := m.removeHelperVM(ctx, rec); err != nil {
		return err
	}
	return m.Store.ClearBroker(ctx, envID, mcpID)
}
