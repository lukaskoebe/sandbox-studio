package diagnostics

import (
	"context"
	"net/url"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/reports"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Catalog is what Gather reads of Studio's catalog: a *store.Store, the running Studio's or
// one opened read-only (store.OpenReadOnly) by `studio diagnostics` without a running Studio.
type Catalog interface {
	Environments(ctx context.Context) ([]store.Environment, error)
	Sandboxes(ctx context.Context, envID string) ([]store.Sandbox, error)
	Chats(ctx context.Context, envID, sandboxID string) ([]store.Chat, error)
	Teammates(ctx context.Context, envID string) ([]store.Teammate, error)
	MCPServers(ctx context.Context, envID string) ([]store.MCPServer, error)
	Forges(ctx context.Context, envID string) ([]store.Forge, error)
	PrivateHosts(ctx context.Context, envID string) ([]store.PrivateHost, error)
}

// Gather adds to in how many environments, computers, chats, teammates and MCP servers there
// are, and the names that identify the user in every environment, which the report replaces.
func Gather(ctx context.Context, c Catalog, in *Input) error {
	add := func(label string, texts ...string) {
		for _, t := range texts {
			if t = strings.TrimSpace(t); t != "" {
				in.Names = append(in.Names, reports.Name{Text: t, Label: label})
			}
		}
	}
	envs, err := c.Environments(ctx)
	if err != nil {
		return err
	}
	in.Counts.Environments = len(envs)
	for _, e := range envs {
		add("environment", e.Name)
		sbs, err := c.Sandboxes(ctx, e.ID)
		if err != nil {
			return err
		}
		in.Counts.Computers += len(sbs)
		for _, sb := range sbs {
			add("computer", sb.Name)
		}
		chats, err := c.Chats(ctx, e.ID, "")
		if err != nil {
			return err
		}
		in.Counts.Chats += len(chats)
		tms, err := c.Teammates(ctx, e.ID)
		if err != nil {
			return err
		}
		in.Counts.Teammates += len(tms)
		for _, t := range tms {
			add("teammate", t.Name, t.GitName)
			add("email", t.GitEmail)
		}
		servers, err := c.MCPServers(ctx, e.ID)
		if err != nil {
			return err
		}
		in.Counts.MCPServers += len(servers)
		for _, m := range servers {
			add("mcp", m.Title, m.Slug)
		}
		forges, err := c.Forges(ctx, e.ID)
		if err != nil {
			return err
		}
		for _, f := range forges {
			add("forge", f.Name, f.Username)
			if u, err := url.Parse(f.BaseURL); err == nil && u.Hostname() != "" {
				add("host", u.Hostname())
			}
		}
		hosts, err := c.PrivateHosts(ctx, e.ID)
		if err != nil {
			return err
		}
		for _, h := range hosts {
			add("host", strings.TrimPrefix(h.Host, "*."))
		}
	}
	return nil
}

// Computers lists the VMs of sbs, with the status each has: status gives it, or "" when
// unknown.
func Computers(sbs []store.Sandbox, status func(store.Sandbox) string) []Computer {
	out := make([]Computer, 0, len(sbs))
	for _, sb := range sbs {
		kind := sb.Kind
		if kind == "" && sb.BuildJobID != "" {
			kind = "build"
		}
		out = append(out, Computer{Name: sb.Name, Kind: kind, Status: status(sb), CPUs: sb.CPUs, MemoryMiB: sb.MemoryMiB,
			DisksMiB: sb.WorkspaceMiB + sb.DockerMiB + sb.HomeMiB})
	}
	return out
}
