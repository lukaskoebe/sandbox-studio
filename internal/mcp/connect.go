package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/manifest"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// KindConnect is an agent asking for an MCP server its computer doesn't have (request_mcp).
// The card names the best matches: a server the user has, which Give access assigns to the
// computer, or a template or registry entry, which the user sets up in Studio first. The
// server's key never passes through the agent.
const KindConnect = "mcp.connect"

// What became of a request, in its card's payload.
const (
	ConnectConnected = "connected"
	ConnectDeclined  = "declined"
	ConnectDismissed = "dismissed"
)

// What a match is.
const (
	MatchServer   = "server"
	MatchTemplate = "template"
	MatchRegistry = "registry"
)

// maxConnectPending is how many requests of one computer may wait at once: more read as an
// agent in a loop.
const maxConnectPending = 3

// ConnectPayload is what an mcp.connect card shows, and once decided, what became of it.
type ConnectPayload struct {
	Name          string         `json:"name" doc:"What the agent asked for, in its words"`
	Reason        string         `json:"reason" doc:"Why, in the agent's words"`
	SandboxID     string         `json:"sandboxId"`
	Computer      string         `json:"computer" doc:"The computer whose agent asked"`
	Teammate      string         `json:"teammate,omitempty" doc:"The teammate the computer belongs to"`
	Matches       []ConnectMatch `json:"matches" doc:"The best matches, best first: servers the user has, then templates, then registry entries"`
	RegistryError string         `json:"registryError,omitempty" doc:"Why Studio couldn't search the MCP Registry"`
	State         string         `json:"state,omitempty" enum:"connected,declined,dismissed" doc:"Empty while it waits"`
	MCPID         string         `json:"mcpId,omitempty" doc:"The server the computer was given"`
	Slug          string         `json:"mcp,omitempty" doc:"Its name in the harnesses"`
	Title         string         `json:"title,omitempty"`
	Note          string         `json:"note,omitempty" doc:"The user's note on declining it"`
	// Proposal is set when the agent proposed a setup (`studio mcp propose`) rather than
	// asking for a server by its name.
	Proposal *SetupProposal `json:"proposal,omitempty" doc:"A setup the agent proposes: what the Add form opens with, secret fields empty for the user"`
	// ChatID is the chat the agent proposed it in, where the user's note on declining goes.
	ChatID string `json:"chatId,omitempty"`
}

// ConnectMatch is a server, template or registry entry that fits a request.
type ConnectMatch struct {
	Kind        string `json:"kind" enum:"server,template,registry"`
	ID          string `json:"id" doc:"The server's ID, the template's ID or the registry entry's name"`
	Version     string `json:"version,omitempty" doc:"A registry entry's version"`
	Title       string `json:"title"`
	Slug        string `json:"slug,omitempty" doc:"A server's name in the harnesses"`
	Description string `json:"description,omitempty"`
	Assigned    bool   `json:"assigned,omitempty" doc:"A server the computer has already"`
	Off         bool   `json:"off,omitempty" doc:"A server the user turned off; Give access turns it on"`
	Remote      bool   `json:"remote,omitempty" doc:"A registry entry with a remote Studio reaches"`
	Local       bool   `json:"local,omitempty" doc:"A registry entry with an npm or PyPI package Studio can run in a VM of its own"`

	score  int
	direct bool // matched on the name or title itself, not an alias
}

// ConnectAnswer is what request_mcp answers the agent, and what `studio wait` prints of a
// request once the user decided it.
type ConnectAnswer struct {
	Status   string `json:"status" doc:"connected, declined, dismissed, or awaiting approval"`
	Approval string `json:"approval,omitempty"`
	MCP      string `json:"mcp,omitempty" doc:"The server's name in the harnesses"`
	Title    string `json:"title,omitempty"`
	URL      string `json:"url,omitempty"`
	Note     string `json:"note,omitempty"`
	Message  string `json:"message"`
}

// connectProposed is a request for an MCP server as the proposals' frame shows it: the
// computer added to the computers of the server Studio has that fits best, as lines of the
// environment file while the request waits, or a server added to the environment where the
// user has yet to set one up. The card's own body lists the matches, and which one the
// computer gets is the user's choice there.
func (s *Service) connectProposed(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	p, err := ReadConnect(a)
	if err != nil {
		return nil, err
	}
	out := &approvals.ProposedChange{What: "MCP server", Verb: approvals.Adds, Path: manifest.Servers, By: p.Teammate, On: p.Computer}
	if p.Slug != "" {
		out.Path = manifest.Computers(p.Slug)
	}
	if a.Status != store.StatusPending {
		return out, nil
	}
	for _, m := range p.Matches {
		if m.Kind != MatchServer || m.Assigned {
			continue
		}
		srv, err := s.Store.MCPServer(ctx, a.EnvironmentID, m.ID)
		if err != nil || srv.AssignAll {
			continue
		}
		ids, err := s.Store.MCPAssignments(ctx, srv.ID)
		if err != nil {
			return nil, err
		}
		var before []string
		for _, id := range ids {
			if id == a.SandboxID {
				before = nil
				break
			}
			if sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, id); err == nil {
				before = append(before, sb.Name)
			}
		}
		out.Path = manifest.Computers(srv.Slug)
		out.Patch = approvals.Patch(out.Path, manifest.YAML(before), manifest.YAML(append(slices.Clone(before), p.Computer)))
		break
	}
	return out, nil
}

// ReadConnect decodes an mcp.connect approval for the inbox.
func ReadConnect(a store.Approval) (*ConnectPayload, error) {
	var p ConnectPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Service) connectHold() time.Duration {
	if s.ConnectHold > 0 {
		return s.ConnectHold
	}
	return s.hold()
}

// requestMCP is the request_mcp tool: it raises an mcp.connect card and holds the call for
// up to connectHold. Decided in time, the agent hears whether it got a server; otherwise it is
// told how to wait for the answer. A server the computer has already, asked for by its name,
// is answered at once.
func (s *Service) requestMCP(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	in.Name, in.Reason = strings.TrimSpace(in.Name), strings.TrimSpace(in.Reason)
	switch {
	case in.Name == "" || in.Reason == "":
		return nil, integrations.ToolError("give the name of the service you need and a reason the user reads")
	case len(in.Name) > 100 || len(in.Reason) > 500:
		return nil, integrations.ToolError("the name takes at most 100 characters, the reason 500")
	case sb.BuildJobID != "" || sb.Kind != "":
		return nil, integrations.ToolError("this computer gets no MCP servers from Studio")
	}
	matches, regErr, err := s.Match(ctx, sb, in.Name)
	if err != nil {
		return nil, err
	}
	if len(matches) > 0 {
		if m := matches[0]; m.Kind == MatchServer && m.Assigned && !m.Off && m.direct && m.score >= strongMatch {
			return ConnectAnswer{Status: ConnectConnected, MCP: m.Slug, Title: m.Title, URL: URL(m.Slug),
				Message: fmt.Sprintf("This computer has %s already, as the MCP server `%s`. If your tools don't list it, your agent started "+
					"before it was given: ask the user to click Restart to apply on this computer's screen.", m.Title, m.Slug)}, nil
		}
	}
	subject := "MCP server for " + sb.Name + ": " + normName(in.Name)
	pending, err := s.Store.Approvals(ctx, sb.EnvironmentID, store.StatusPending, 1000)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, a := range pending {
		if a.Kind == KindConnect && a.SandboxID == sb.ID && a.Subject != subject {
			n++
		}
	}
	if n >= maxConnectPending {
		return nil, integrations.ToolError("the user has %d requests of this computer for MCP servers to answer already: wait for them with `studio wait <id>`", n)
	}
	p := ConnectPayload{Name: in.Name, Reason: in.Reason, SandboxID: sb.ID, Computer: sb.Name, Matches: matches, RegistryError: regErr}
	if sb.TeammateID != "" {
		if tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID); err == nil {
			p.Teammate = tm.Name
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	// An identical request while one waits counts an attempt of it: the card the user may be
	// reading doesn't change.
	asks := s.asks(ctx, sb)
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindConnect,
		Subject: subject, Payload: raw, Alone: asks == approvals.Alone})
	if err != nil {
		return nil, err
	}
	if created {
		s.publishApproval(sb.EnvironmentID, a.ID, sb.ID)
	}
	done, stop := s.waits().Watch(a.ID)
	defer func() { stop() }()
	wait := asks.Hold(s.connectHold())
	defer s.held(sb, a.ID, wait)()
	hold := time.NewTimer(wait)
	defer hold.Stop()
	for {
		cur, err := s.Store.Approval(ctx, sb.EnvironmentID, a.ID)
		if err != nil {
			return nil, integrations.ToolError("Studio lost the request: ask again")
		}
		if cur.Status != store.StatusPending {
			return connectAnswer(cur), nil
		}
		select {
		case <-done:
			stop()
			done, stop = s.waits().Watch(a.ID)
		case <-hold.C:
			if msg := refusal(asks, "Another MCP server for this computer", a.ID, false); msg != "" {
				return ConnectAnswer{Status: "awaiting approval", Approval: a.ID, Message: msg}, nil
			}
			return ConnectAnswer{Status: "awaiting approval", Approval: a.ID,
				Message: fmt.Sprintf("The user hasn't answered yet. `studio wait %s` waits for the answer; go on with other work meanwhile, and don't ask again.", a.ID)}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// connectAnswer is what a decided request tells the agent.
func connectAnswer(a store.Approval) ConnectAnswer {
	var p ConnectPayload
	_ = json.Unmarshal(a.Payload, &p)
	if p.Proposal != nil {
		return proposalAnswer(a, p)
	}
	switch a.Status {
	case store.StatusApproved:
		return ConnectAnswer{Status: ConnectConnected, Approval: a.ID, MCP: p.Slug, Title: p.Title, URL: URL(p.Slug),
			Message: fmt.Sprintf("The user gave this computer %s, as the MCP server `%s`. Agents read their MCP servers when they start, so you see "+
				"its tools after a restart: ask the user to click Restart to apply on this computer's screen, or go on without it until then.", p.Title, p.Slug)}
	case store.StatusDenied:
		msg := fmt.Sprintf("The user declined to give this computer an MCP server for %q.", p.Name)
		if p.Note != "" {
			msg += " Their note: " + p.Note
		}
		return ConnectAnswer{Status: ConnectDeclined, Approval: a.ID, Note: p.Note, Message: msg}
	}
	return ConnectAnswer{Status: ConnectDismissed, Approval: a.ID,
		Message: "The user closed the request without an answer. Ask again only if you still need the server, with a clearer reason."}
}

// proposalAnswer is what a decided proposal tells the agent.
func proposalAnswer(a store.Approval, p ConnectPayload) ConnectAnswer {
	switch a.Status {
	case store.StatusApproved:
		msg := fmt.Sprintf("The user set up %s from your proposal, maybe with changes, as the MCP server `%s`, and gave it to this computer. "+
			"Agents read their MCP servers when they start, so you see its tools after a restart: ask the user to click Restart to apply on this computer's screen, "+
			"or go on without it until then. `studio mcp %s` lists its tools now.", p.Title, p.Slug, p.Slug)
		if len(p.Proposal.Waiting) > 0 {
			msg += fmt.Sprintf(" It hasn't listed its tools yet (an install or a sign-in); Studio sets the policies for %s once it does.", strings.Join(p.Proposal.Waiting, ", "))
		}
		return ConnectAnswer{Status: ConnectConnected, Approval: a.ID, MCP: p.Slug, Title: p.Title, URL: URL(p.Slug), Message: msg}
	case store.StatusDenied:
		msg := fmt.Sprintf("The user declined your proposal to set up %s.", p.Proposal.Title)
		if p.Note != "" {
			msg += " Their note: " + p.Note
		}
		return ConnectAnswer{Status: ConnectDeclined, Approval: a.ID, Note: p.Note, Message: msg}
	}
	return ConnectAnswer{Status: ConnectDismissed, Approval: a.ID,
		Message: "The user closed your proposal without an answer. Propose again only if you still need the server, with a clearer note."}
}

// connectResult is what approval_status and `studio wait` say of a decided request.
func (s *Service) connectResult(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	if a.Status == store.StatusPending {
		return nil, false, nil
	}
	ans := connectAnswer(a)
	out := map[string]any{"status": ans.Status, "message": ans.Message}
	if ans.MCP != "" {
		out["mcp"], out["title"], out["url"] = ans.MCP, ans.Title, ans.URL
	}
	if ans.Note != "" {
		out["note"] = ans.Note
	}
	return out, true, nil
}

// decideConnect settles an mcp.connect card. Allow gives the computer the server the decision
// names (Decision.MCPID): it assigns it, and turns it on if the user had turned it off. A
// server the user set up from the card is given the same way, once it exists. Deny answers the
// agent with the note.
// ConnectOptions are an mcp.connect decision's own.
type ConnectOptions struct {
	// MCPID is the MCP server to give the computer, which allow names.
	MCPID string `json:"mcpId,omitempty" maxLength:"64" doc:"The MCP server to give the computer. Studio assigns it, and turns it on if it was off"`
	// Policies are a proposal's tool policies the user kept.
	Policies map[string]string `json:"policies,omitempty" doc:"For a proposal: the tool policies the user kept, by tool (allow, review or off). Studio sets them for the tools the server lists, and the rest once it lists them"`
}

func (s *Service) decideConnect(ctx context.Context, a store.Approval, d Decision) error {
	var p ConnectPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return fmt.Errorf("mcp.connect card: %w", err)
	}
	var o ConnectOptions
	if err := d.Read(&o); err != nil {
		return err
	}
	var status string
	switch d.Action {
	case Allow:
		if o.MCPID == "" {
			return fmt.Errorf("%w: allow names the server to give the computer (mcpId)", ErrAction)
		}
		m, err := s.Store.MCPServer(ctx, a.EnvironmentID, o.MCPID)
		if err != nil {
			return err
		}
		sb, err := s.Store.Sandbox(ctx, a.EnvironmentID, a.SandboxID)
		if err != nil {
			return fmt.Errorf("the computer that asked: %w", err)
		}
		if err := checkPolicies(o.Policies); err != nil {
			return err
		}
		if err := s.give(ctx, m, sb); err != nil {
			return err
		}
		if p.Proposal != nil {
			if err := s.applyProposalPolicies(ctx, m, p.Proposal, o.Policies); err != nil {
				return err
			}
		} else if len(o.Policies) > 0 {
			return fmt.Errorf("%w: policies are for a proposal's card", ErrAction)
		}
		status, p.State, p.MCPID, p.Slug, p.Title = store.StatusApproved, ConnectConnected, m.ID, m.Slug, m.Title
	case Deny:
		status, p.State, p.Note = store.StatusDenied, ConnectDeclined, strings.TrimSpace(d.Note)
	case Dismiss:
		status, p.State = store.StatusDismissed, ConnectDismissed
	default:
		return fmt.Errorf("%w: %s", ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
		return err
	}
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
	s.waits().Changed(a.ID)
	if d.Action == Deny && p.Proposal != nil && p.Note != "" {
		s.sendDeclinedNote(a, p)
	}
	return nil
}

// sendDeclinedNote writes the user's note declining a proposal into the chat it came from, in
// the background, as a declined suggestion's goes: approval_status has the note too.
func (s *Service) sendDeclinedNote(a store.Approval, p ConnectPayload) {
	m := s.messenger()
	if m == nil || p.ChatID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := m.SendDeclinedNote(ctx, a.EnvironmentID, p.ChatID, p.Note, a.ID, "Set up the MCP server "+p.Proposal.Title); err != nil {
			s.log().Warn("sending a declined proposal's note", "approval", a.ID, "chat", p.ChatID, "err", err)
		}
	}()
}

// give assigns a server to a computer, and turns it on if it was off. The computer's config
// carries it at once; its harnesses see it once they restart.
func (s *Service) give(ctx context.Context, m store.MCPServer, sb store.Sandbox) error {
	if sb.BuildJobID != "" || sb.Kind != "" {
		return errors.New("that computer gets no MCP servers from Studio")
	}
	if m.Status == "off" {
		if err := s.Store.SetMCPServerStatus(ctx, m.EnvironmentID, m.ID, "ready", ""); err != nil {
			return err
		}
	}
	if !m.AssignAll {
		ids, err := s.Store.MCPAssignments(ctx, m.ID)
		if err != nil {
			return err
		}
		if !slices.Contains(ids, sb.ID) {
			if err := s.Store.SetMCPAssignments(ctx, m.EnvironmentID, m.ID, false, append(ids, sb.ID)); err != nil {
				return err
			}
		}
	}
	s.Changed(m.EnvironmentID, m.ID)
	return nil
}
