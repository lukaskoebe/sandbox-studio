package suggest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// toolPolicy is `studio suggest tool-policy`: allow or review for a tool of an MCP server the
// computer has. Off and Treat as read stay the user's alone.
func (s *Service) toolPolicy(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Server string `json:"server"`
		Tool   string `json:"tool"`
		Policy string `json:"policy"`
		Reason string `json:"reason"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return nil, err
	}
	if in.Policy != store.MCPAllow && in.Policy != store.MCPReview {
		return nil, integrations.ToolError("--policy is allow or review")
	}
	if _, err := s.pages(); err != nil {
		return nil, err
	}
	servers, err := s.Store.MCPServersFor(ctx, sb)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Server)
	var m *store.MCPServer
	for i := range servers {
		if strings.EqualFold(servers[i].Slug, name) || servers[i].ID == name || strings.EqualFold(servers[i].Title, name) {
			m = &servers[i]
			break
		}
	}
	if m == nil {
		return nil, integrations.ToolError("this computer has no MCP server %q: studio mcp lists the ones it has", name)
	}
	tool := strings.TrimSpace(in.Tool)
	t, err := s.Store.MCPTool(ctx, m.ID, tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
		return nil, integrations.ToolError("%s has no tool %q: studio mcp %s lists its tools", m.Slug, tool, m.Slug)
	} else if err != nil {
		return nil, err
	}
	if t.State == store.MCPToolChanged {
		return nil, integrations.ToolError("%s changed since the user last saw it, and the change waits for them: suggest its policy once they've seen it", tool)
	}
	if t.Policy == in.Policy {
		return nil, integrations.ToolError("%s's policy is %s already", tool, t.Policy)
	}
	verb := "Allow"
	if in.Policy == store.MCPReview {
		verb = "Review"
	}
	p := Payload{Key: "tool:" + m.ID + "/" + t.Name, Title: verb + " calls of " + t.Name + " on " + m.Title, Reason: reason,
		Tool: &SuggestedPolicy{MCPID: m.ID, Server: m.Slug, Title: m.Title, Tool: t.Name, Before: t.Policy, Policy: in.Policy}, Base: toolBase(t)}
	return s.suggest(ctx, sb, KindToolPolicy, p)
}
