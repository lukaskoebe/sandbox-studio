package mcp

import (
	"context"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// GrantSources are the MCP servers' kept answers (docs/approvals.md#standing-answers): the tools
// someone allowed without review, and the rules for some of a tool's calls (rules.go).
func (s *Service) GrantSources() []approvals.Source {
	return []approvals.Source{toolGrants{s}, ruleGrants{s}}
}

// toolGrants are the tools that go through without a card because someone said so: on the
// server's page, with a suggestion, or with "allow this tool" on a call's card. A tool the
// server marks read-only that was pinned allowed is no one's answer, and isn't listed.
type toolGrants struct{ s *Service }

func (toolGrants) GrantSource() string { return "mcp-tool" }

// granted reports whether t's policy is an answer someone gave.
func granted(t store.MCPTool) bool {
	return t.Policy == store.MCPAllow && t.State != store.MCPToolRemoved && (t.PolicySource != "" || !readOnly(t.Def))
}

func (g toolGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	servers, err := g.s.Store.MCPServers(ctx, envID)
	if err != nil {
		return nil, err
	}
	var out []approvals.Grant
	for _, m := range servers {
		tools, err := g.s.Store.MCPTools(ctx, m.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tools {
			if !granted(t) {
				continue
			}
			gr := approvals.Grant{ID: m.ID + "/" + t.Name, Kind: KindCall, Effect: store.ActionAllow, What: m.Title + ": " + t.Name,
				Scope: "environment", Lifetime: approvals.LifetimeOf(t.PolicyUntil), ExpiresAt: t.PolicyUntil, Origin: t.PolicySource,
				Refs: map[string]string{"mcp": m.ID, "tool": t.Name}}
			if !t.PolicyAt.IsZero() {
				at := t.PolicyAt
				gr.CreatedAt = &at
			}
			out = append(out, gr)
		}
	}
	return out, nil
}

// RevokeGrant puts the tool back at review, as its server's page does.
func (g toolGrants) RevokeGrant(ctx context.Context, envID, id string) error {
	mcpID, tool, ok := strings.Cut(id, "/")
	if !ok {
		return store.ErrNotFound
	}
	if _, err := g.s.Store.MCPServer(ctx, envID, mcpID); err != nil {
		return err
	}
	t, err := g.s.Store.MCPTool(ctx, mcpID, tool)
	if err != nil {
		return err
	}
	if !granted(t) {
		return store.ErrNotFound
	}
	if err := g.s.Store.SetMCPToolPolicy(ctx, mcpID, tool, store.MCPReview); err != nil {
		return err
	}
	g.s.Changed(envID, mcpID)
	return nil
}
