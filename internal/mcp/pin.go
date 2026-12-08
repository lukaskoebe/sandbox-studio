package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// KindTools is the card that shows a server's new, changed and removed tools with their
// definitions before and after. The tools are listed at review already (D5); the card's
// Allow marks the change read, and Deny turns the new and changed tools off.
const KindTools = "mcp.tools"

// ToolsPayload is what an mcp.tools card shows.
type ToolsPayload struct {
	MCPID   string       `json:"mcpId"`
	Slug    string       `json:"mcp" doc:"The server's slug"`
	Title   string       `json:"title"`
	Added   []ToolChange `json:"added" doc:"Tools the server lists that it didn't before; they are listed at review"`
	Changed []ToolChange `json:"changed" doc:"Tools whose definition changed; they are listed at review, even those that were allowed"`
	Removed []ToolChange `json:"removed" doc:"Tools the server no longer lists; they are gone from the agents' list"`
	State   string       `json:"state,omitempty" enum:"read,off,dismissed" doc:"Empty while it waits; read when the user took note, off when they turned the tools off"`
}

// ToolChange is one tool on an mcp.tools card.
type ToolChange struct {
	Name     string          `json:"name"`
	Before   json.RawMessage `json:"before,omitempty" doc:"The definition the user saw before"`
	After    json.RawMessage `json:"after,omitempty" doc:"The definition the server lists now"`
	Hash     string          `json:"hash,omitempty" doc:"The hash of After, which the card's decision applies to"`
	ReadOnly bool            `json:"readOnly,omitempty" doc:"The server marks the tool read-only (readOnlyHint), a hint only"`
}

// canonical is JSON with object keys sorted and no spaces, for hashing.
func canonical(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// toolDef is a tool's definition as Studio pins it, canonical, and its hash.
func toolDef(t *sdk.Tool) (json.RawMessage, string, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return nil, "", err
	}
	c, err := canonical(raw)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(c)
	return c, hex.EncodeToString(sum[:]), nil
}

// readOnly tells whether a definition carries readOnlyHint: true.
func readOnly(def json.RawMessage) bool {
	var t struct {
		Annotations *struct {
			ReadOnlyHint bool `json:"readOnlyHint"`
		} `json:"annotations"`
	}
	return json.Unmarshal(def, &t) == nil && t.Annotations != nil && t.Annotations.ReadOnlyHint
}

// countsAsRead tells whether a tool's calls are reads: the server marks it read-only, or the
// user treats it as a read. Agents may watch it, and its calls count against the reads' limit.
func countsAsRead(t store.MCPTool) bool {
	return t.TreatAsRead || readOnly(t.Def)
}

// SetupTools pins a new server's first list: a tool the server marks read-only starts
// allowed, every other one at review. The user sees them all in full at setup.
func SetupTools(listed []*sdk.Tool) ([]store.MCPTool, error) {
	var out []store.MCPTool
	for _, t := range listed {
		def, hash, err := toolDef(t)
		if err != nil {
			return nil, err
		}
		policy := store.MCPReview
		if readOnly(def) {
			policy = store.MCPAllow
		}
		if slices.ContainsFunc(out, func(o store.MCPTool) bool { return o.Name == t.Name }) {
			return nil, fmt.Errorf("the server lists tool %s twice", t.Name)
		}
		out = append(out, store.MCPTool{Name: t.Name, Def: def, Hash: hash, Policy: policy, State: store.MCPToolSeen})
	}
	return out, nil
}

// Sync compares a server's list with the pinned one. A new tool is pinned at review and
// listed at once; a changed one drops back to review, from allow too, and one that is gone
// leaves the list. Any difference raises the server's mcp.tools card with every change not
// read yet. changed tells whether anything differed.
func (s *Service) Sync(ctx context.Context, m store.MCPServer, listed []*sdk.Tool) (changed bool, err error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	pinned, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return false, err
	}
	at := time.Now()
	var put []store.MCPTool
	seen := map[string]bool{}
	for _, t := range listed {
		if seen[t.Name] {
			continue
		}
		seen[t.Name] = true
		def, hash, err := toolDef(t)
		if err != nil {
			return false, err
		}
		i := slices.IndexFunc(pinned, func(p store.MCPTool) bool { return p.Name == t.Name })
		if i < 0 {
			put = append(put, store.MCPTool{MCPID: m.ID, Name: t.Name, Def: def, Hash: hash, Policy: store.MCPReview, State: store.MCPToolChanged,
				SeenAt: at, ChangedAt: at})
			continue
		}
		p := pinned[i]
		if p.Hash == hash && p.State != store.MCPToolRemoved {
			continue
		}
		next := p
		next.Def, next.Hash, next.ChangedAt, next.SeenAt = def, hash, at, at
		if p.State == store.MCPToolSeen || p.State == store.MCPToolRemoved && len(p.PrevDef) == 0 {
			next.PrevDef = p.Def // what the user saw: the card's before
		}
		next.State = store.MCPToolChanged
		if next.Policy == store.MCPAllow {
			next.Policy = store.MCPReview
		}
		put = append(put, next)
	}
	for _, p := range pinned {
		if seen[p.Name] || p.State == store.MCPToolRemoved {
			continue
		}
		next := p
		next.State, next.ChangedAt = store.MCPToolRemoved, at
		if p.State == store.MCPToolSeen {
			next.PrevDef = p.Def
		} else if len(p.PrevDef) == 0 {
			// A new tool that went before anyone read it: nothing to show.
			next.PrevDef = nil
		}
		put = append(put, next)
	}
	if len(put) == 0 {
		return false, nil
	}
	if err := s.Store.PutMCPTools(ctx, put); err != nil {
		return false, err
	}
	s.publish(m.EnvironmentID, m.ID)
	return true, s.raiseToolsCard(ctx, m)
}

// raiseToolsCard raises the server's mcp.tools card with every change the user hasn't read,
// in place of an older card of the server: one card says what an answer applies to.
func (s *Service) raiseToolsCard(ctx context.Context, m store.MCPServer) error {
	tools, err := s.Store.MCPTools(ctx, m.ID)
	if err != nil {
		return err
	}
	p := ToolsPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, Added: []ToolChange{}, Changed: []ToolChange{}, Removed: []ToolChange{}}
	for _, t := range tools {
		switch {
		case t.State == store.MCPToolChanged && len(t.PrevDef) == 0:
			p.Added = append(p.Added, ToolChange{Name: t.Name, After: t.Def, Hash: t.Hash, ReadOnly: readOnly(t.Def)})
		case t.State == store.MCPToolChanged:
			p.Changed = append(p.Changed, ToolChange{Name: t.Name, Before: t.PrevDef, After: t.Def, Hash: t.Hash, ReadOnly: readOnly(t.Def)})
		case t.State == store.MCPToolRemoved && len(t.PrevDef) > 0:
			p.Removed = append(p.Removed, ToolChange{Name: t.Name, Before: t.PrevDef})
		}
	}
	if len(p.Added)+len(p.Changed)+len(p.Removed) == 0 {
		return nil
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	a, _, err := s.Store.RequestExactApproval(ctx, store.Approval{EnvironmentID: m.EnvironmentID, Kind: KindTools,
		Subject: m.Slug + ": tools changed", Payload: raw})
	if err != nil {
		return err
	}
	s.publishApproval(m.EnvironmentID, a.ID, "")
	return nil
}

// decideTools settles an mcp.tools card. Allow marks the changes on it read, so the tools
// stay at their policy, review for those that changed; Deny does that and turns the new and
// changed tools off. Dismiss closes the card and leaves the changes unread. A tool that
// changed again since the card was raised is left alone: a newer card shows it.
func (s *Service) decideTools(ctx context.Context, a store.Approval, d Decision) error {
	var p ToolsPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return fmt.Errorf("mcp.tools card: %w", err)
	}
	status := store.StatusApproved
	switch d.Action {
	case Allow:
		p.State = "read"
	case Deny:
		status, p.State = store.StatusDenied, "off"
	case Dismiss:
		status, p.State = store.StatusDismissed, "dismissed"
	default:
		return fmt.Errorf("%w: %s", ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
		return err
	}
	if d.Action != Dismiss {
		tools, err := s.Store.MCPTools(ctx, p.MCPID)
		if err != nil {
			return err
		}
		var put []store.MCPTool
		for _, t := range tools {
			if card, ok := cardHash(p, t.Name); ok && (card == t.Hash || t.State == store.MCPToolRemoved && card == "") {
				t.PrevDef = nil
				if t.State == store.MCPToolChanged {
					t.State = store.MCPToolSeen
					if d.Action == Deny {
						t.Policy = store.MCPOff
					}
				}
				put = append(put, t)
			}
		}
		if err := s.Store.PutMCPTools(ctx, put); err != nil {
			return err
		}
	}
	s.publish(a.EnvironmentID, p.MCPID)
	s.publishApproval(a.EnvironmentID, a.ID, "")
	return nil
}

// cardHash finds a tool on a card, with the hash the card showed for it.
func cardHash(p ToolsPayload, name string) (string, bool) {
	for _, list := range [][]ToolChange{p.Added, p.Changed, p.Removed} {
		for _, c := range list {
			if c.Name == name {
				return c.Hash, true
			}
		}
	}
	return "", false
}

// refreshSoon reads a server's list again after it said the list changed.
func (s *Service) refreshSoon(envID, mcpID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		defer cancel()
		if err := s.refresh(ctx, envID, mcpID); err != nil {
			s.log().Info("reading an MCP server's tools again", "mcp", mcpID, "err", err)
		}
	}()
}

func (s *Service) refresh(ctx context.Context, envID, mcpID string) error {
	m, err := s.Store.MCPServer(ctx, envID, mcpID)
	if err != nil {
		return err
	}
	if IsPackage(m) {
		// A list never starts a broker VM: it is read on a process that runs, if any.
		u := s.liveSession(m.ID)
		if u == nil {
			return nil
		}
		tools, err := listTools(ctx, u.cs)
		if err != nil {
			return err
		}
		_, err = s.Sync(ctx, m, tools)
		return err
	}
	tools, err := s.listUpstream(ctx, m)
	if err != nil {
		s.failed(ctx, m, err)
		return err
	}
	s.ready(ctx, m)
	_, err = s.Sync(ctx, m, tools)
	return err
}

// publish tells open tabs, and the sandbox manager, that a server changed.
func (s *Service) publish(envID, mcpID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicMCP, EnvironmentID: envID, ID: mcpID})
	}
}

func (s *Service) publishApproval(envID, id, sandboxID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: id, SandboxID: sandboxID})
	}
}
