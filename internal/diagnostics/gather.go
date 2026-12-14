package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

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
	Secrets(ctx context.Context, envID string) ([]store.Secret, error)
	GitPushesIn(ctx context.Context, envID string, since, until time.Time) ([]store.GitPush, error)
}

// pushesSince is how far back the pushes go whose repositories and branches are replaced.
const pushesSince = 180 * 24 * time.Hour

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
		secs, err := c.Secrets(ctx, e.ID)
		if err != nil {
			return err
		}
		for _, sec := range secs {
			add("secret-name", sec.Name, sec.Username)
		}
		now := time.Now()
		pushes, err := c.GitPushesIn(ctx, e.ID, now.Add(-pushesSince), now.Add(time.Hour))
		if err != nil {
			return err
		}
		for _, p := range pushes {
			add("repository", p.Owner+"/"+p.Repo, p.Owner, p.Repo)
			if b := strings.TrimPrefix(strings.TrimPrefix(p.Ref, "refs/heads/"), "refs/tags/"); !commonBranch(b) {
				add("branch", b)
			}
		}
	}
	return nil
}

// commonBranch is a branch whose name tells nothing, and "main" is in every Go file name.
func commonBranch(b string) bool {
	switch b {
	case "", "main", "master", "develop", "dev", "trunk", "HEAD":
		return true
	}
	return false
}

// minSecretValue is the shortest secret value an archive replaces wherever it appears: a
// shorter one, such as a PIN, would take every number like it in the logs with it.
const minSecretValue = 8

// Unsealer opens a secret's value: the vault (secrets.Vault.Value).
type Unsealer func(ctx context.Context, envID, id string) (string, error)

// SecretValues are the vault's values, which an archive replaces before anything else,
// wherever they appear: a password or a token of an unusual shape that reached a log. A value
// that is a JSON object, as a credential recipe's is, gives its string fields too. It fails
// when a value can't be opened, so the archive can say they weren't replaced.
func SecretValues(ctx context.Context, c Catalog, open Unsealer) ([]reports.Name, error) {
	envs, err := c.Environments(ctx)
	if err != nil {
		return nil, err
	}
	var out []reports.Name
	add := func(v string) {
		if v = strings.TrimSpace(v); len(v) >= minSecretValue {
			out = append(out, reports.Name{Text: v, Label: "secret"})
		}
	}
	for _, e := range envs {
		secs, err := c.Secrets(ctx, e.ID)
		if err != nil {
			return nil, err
		}
		for _, sec := range secs {
			v, err := open(ctx, e.ID, sec.ID)
			if err != nil {
				return nil, fmt.Errorf("secret %s: %w", sec.Name, err)
			}
			add(v)
			var fields map[string]any
			if json.Unmarshal([]byte(v), &fields) == nil {
				for _, f := range fields {
					if s, ok := f.(string); ok {
						add(s)
					}
				}
			}
		}
	}
	return out, nil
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
