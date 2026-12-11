package suggest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/mcp"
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

// toolNote is `studio suggest tool-note`: the user's note on a tool of an MCP server the
// computer has, which Studio adds to the tool's description for every agent (internal/mcp/
// notes.go). The agent never writes one itself: a note is an instruction to every later
// session, which a page the agent read could have planted.
func (s *Service) toolNote(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Server string `json:"server"`
		Tool   string `json:"tool"`
		Note   string `json:"note"`
		Reason string `json:"reason"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return nil, err
	}
	note, err := mcp.CleanNote(in.Note)
	switch {
	case err != nil:
		return nil, integrations.ToolError("a tool's note is plain text of at most %d characters: say it shorter", mcp.MaxNote)
	case note == "":
		return nil, integrations.ToolError("give the note, such as \"always create tickets in English\"")
	}
	if _, err := s.pages(); err != nil {
		return nil, err
	}
	m, t, err := s.agentTool(ctx, sb, in.Server, in.Tool)
	if err != nil {
		return nil, err
	}
	if t.Policy == store.MCPOff {
		return nil, integrations.ToolError("the user turned %s off, so no agent sees it or its note", t.Name)
	}
	if t.Note == note {
		return nil, integrations.ToolError("%s's note says that already", t.Name)
	}
	p := Payload{Key: "note:" + m.ID + "/" + t.Name, Title: "Note on " + t.Name + " on " + m.Title + ": " + note, Reason: reason,
		ToolNote: &SuggestedNote{MCPID: m.ID, Server: m.Slug, Title: m.Title, Tool: t.Name, Before: t.Note, Note: note}, Base: noteBase(t)}
	return s.suggest(ctx, sb, KindToolNote, p)
}

// agentTool finds a tool of a server the computer has, by the server's slug, ID or title, as
// the agent names them.
func (s *Service) agentTool(ctx context.Context, sb store.Sandbox, server, tool string) (store.MCPServer, store.MCPTool, error) {
	servers, err := s.Store.MCPServersFor(ctx, sb)
	if err != nil {
		return store.MCPServer{}, store.MCPTool{}, err
	}
	name := strings.TrimSpace(server)
	i := slices.IndexFunc(servers, func(m store.MCPServer) bool {
		return strings.EqualFold(m.Slug, name) || m.ID == name || strings.EqualFold(m.Title, name)
	})
	if i < 0 {
		return store.MCPServer{}, store.MCPTool{}, integrations.ToolError("this computer has no MCP server %q: studio mcp lists the ones it has", name)
	}
	m := servers[i]
	tool = strings.TrimSpace(tool)
	t, err := s.Store.MCPTool(ctx, m.ID, tool)
	if errors.Is(err, store.ErrNotFound) || err == nil && t.State == store.MCPToolRemoved {
		return m, t, integrations.ToolError("%s has no tool %q: studio mcp %s lists its tools", m.Slug, tool, m.Slug)
	}
	return m, t, err
}

// noteBase is what a suggested note was suggested against: the tool's note then.
func noteBase(t store.MCPTool) string {
	sum := sha256.Sum256([]byte("note\x00" + t.Note))
	return hex.EncodeToString(sum[:12])
}

// applyNote makes the note p suggests the tool's, with the server page's own step, unless the
// tool's note changed since. An edited note is cleaned as the page cleans one.
func (s *Service) applyNote(ctx context.Context, x Settings, a store.Approval, p Payload) error {
	if p.ToolNote == nil {
		return fmt.Errorf("%w: the suggestion names no tool", integrations.ErrAction)
	}
	n := *p.ToolNote
	note, err := mcp.CleanNote(n.Note)
	if err != nil {
		return Invalid{strings.TrimPrefix(err.Error(), mcp.ErrInvalid.Error()+": ")}
	}
	if note == "" {
		return Invalid{"the note is empty: decline the suggestion instead, or clear the tool's note on its server's page"}
	}
	n.Note = note
	p.ToolNote = &n
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = x.SetToolNote(ctx, a.EnvironmentID, n.MCPID, n.Tool, note, func(write store.Write) error {
		return s.Store.ApplySuggestion(ctx, a.EnvironmentID, a.ID, raw, func(ctx context.Context, tx store.Tx) error {
			now, err := store.MCPToolTx(ctx, tx, n.MCPID, n.Tool)
			if errors.Is(err, store.ErrNotFound) {
				return Stale{"the server no longer has " + n.Tool}
			} else if err != nil {
				return err
			}
			if noteBase(now) != p.Base {
				return Stale{n.Tool + "'s note changed since this was suggested: decline it, and the agent can suggest again"}
			}
			return write(ctx, tx)
		})
	})
	return err
}
