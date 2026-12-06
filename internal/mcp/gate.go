package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// KindCall is the card for one tool call of a tool at review. Its subject is
// <slug>/<tool>/<16 hex of the arguments' hash>, so different calls are different cards and
// an identical call made again counts an attempt of the same one.
const KindCall = "mcp.call"

// HoldFor is how long a call that needs review waits for the user before the agent is told
// it is queued: below the tool timeouts Studio writes into the harnesses' config.
const HoldFor = 30 * time.Second

// What became of a reviewed call, in its card's payload.
const (
	CallRunning   = "running"   // allowed, and running upstream
	CallDone      = "done"      // ran; Result holds what the server answered
	CallFailed    = "failed"    // allowed, but the call failed; Error says why
	CallDenied    = "denied"    // the user denied it
	CallDismissed = "dismissed" // closed without an answer, or replaced by a changed tool's card
)

// CallPayload is what an mcp.call card shows, and once decided, what became of the call.
type CallPayload struct {
	MCPID       string          `json:"mcpId"`
	Slug        string          `json:"mcp" doc:"The server's slug"`
	Title       string          `json:"title"`
	Tool        string          `json:"tool"`
	ToolHash    string          `json:"toolHash" doc:"The hash of the tool's definition the call was made against"`
	Description string          `json:"description,omitempty" doc:"The tool's description, in full"`
	ReadOnly    bool            `json:"readOnly,omitempty" doc:"The server marks the tool read-only (readOnlyHint), a hint only"`
	Arguments   json.RawMessage `json:"arguments" doc:"The call's arguments, canonical JSON: what an Allow runs, exactly"`
	SandboxID   string          `json:"sandboxId"`
	Computer    string          `json:"computer" doc:"The computer whose agent made the call"`
	State       string          `json:"state,omitempty" enum:"running,done,failed,denied,dismissed" doc:"Empty while it waits"`
	Result      json.RawMessage `json:"result,omitempty" doc:"The server's answer, once it ran: an MCP CallToolResult"`
	Error       string          `json:"error,omitempty" doc:"Why the allowed call failed"`
	Note        string          `json:"note,omitempty" doc:"The user's note on denying it"`
	Remembered  bool            `json:"remembered,omitempty" doc:"The user allowed the tool from now on"`
}

// argsHash is the SHA-256 of a call's canonical arguments, and those arguments.
func argsHash(args json.RawMessage) (string, json.RawMessage, error) {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	c, err := canonical(args)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:]), c, nil
}

// review raises an mcp.call card for a call and holds it for up to Hold. Decided in time,
// the agent gets what became of it; otherwise it is told the call is queued and how to wait
// for the result.
func (s *Service) review(ctx context.Context, sb store.Sandbox, m store.MCPServer, t store.MCPTool, args json.RawMessage) (*sdk.CallToolResult, error) {
	hash, canon, err := argsHash(args)
	if err != nil {
		return nil, invalidParams("the arguments aren't JSON: %v", err)
	}
	var def struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(t.Def, &def)
	raw, err := json.Marshal(CallPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, Tool: t.Name, ToolHash: t.Hash, Description: def.Description,
		ReadOnly: readOnly(t.Def), Arguments: canon, SandboxID: sb.ID, Computer: sb.Name})
	if err != nil {
		return nil, err
	}
	a, created, err := s.Store.RequestExactApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindCall,
		Subject: m.Slug + "/" + t.Name + "/" + hash[:16], Payload: raw})
	if err != nil {
		return nil, err
	}
	if created {
		s.publishApproval(sb.EnvironmentID, a.ID, sb.ID)
	}
	done := s.watch(a.ID)
	defer s.unwatch(a.ID, done)
	hold := time.NewTimer(s.hold())
	defer hold.Stop()
	for {
		if res, ok := s.callOutcome(ctx, sb.EnvironmentID, a.ID); ok {
			return res, nil
		}
		select {
		case <-done:
			done = s.watch(a.ID) // it may still be running: look, then wait again
			defer s.unwatch(a.ID, done)
		case <-hold.C:
			return textResult(fmt.Sprintf("Queued for review (approval %s): the user decides on Studio's Home whether this call of %s runs. "+
				"`studio wait %s` prints the result once it has run; don't make the call again.", a.ID, t.Name, a.ID)), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (s *Service) hold() time.Duration {
	if s.Hold > 0 {
		return s.Hold
	}
	return HoldFor
}

// callOutcome is what a held call answers once its card is settled: the server's result, or
// an error result saying the user denied it or the call failed. ok is false while it waits or
// runs.
func (s *Service) callOutcome(ctx context.Context, envID, id string) (*sdk.CallToolResult, bool) {
	a, err := s.Store.Approval(ctx, envID, id)
	if err != nil {
		return errorResult("Studio lost the approval of this call: make it again."), true
	}
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return errorResult("Studio can't read the approval of this call: make it again."), true
	}
	switch {
	case a.Status == store.StatusPending:
		return nil, false
	case p.State == CallDone:
		var res sdk.CallToolResult
		if err := json.Unmarshal(p.Result, &res); err != nil {
			return errorResult("The call ran, but Studio can't read its result."), true
		}
		return &res, true
	case p.State == CallFailed:
		return errorResult("The user allowed the call, but it failed: " + p.Error), true
	case a.Status == store.StatusDenied:
		msg := "The user denied this call in Studio."
		if p.Note != "" {
			msg += " Their note: " + p.Note
		}
		return errorResult(msg), true
	case a.Status == store.StatusDismissed:
		return errorResult("The call's card was closed without an answer, or the tool changed since: make the call again if it is still needed."), true
	}
	return nil, false // allowed, still running
}

// watch returns a channel closed when the approval's call is settled.
func (s *Service) watch(id string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiters == nil {
		s.waiters = map[string][]chan struct{}{}
	}
	ch := make(chan struct{})
	s.waiters[id] = append(s.waiters[id], ch)
	return ch
}

func (s *Service) unwatch(id string, ch chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.waiters[id]
	for i, c := range list {
		if c == ch {
			s.waiters[id] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(s.waiters[id]) == 0 {
		delete(s.waiters, id)
	}
}

// settled wakes the calls held for an approval.
func (s *Service) settled(id string) {
	s.mu.Lock()
	list := s.waiters[id]
	delete(s.waiters, id)
	s.mu.Unlock()
	for _, ch := range list {
		close(ch)
	}
}

// decideCall settles an mcp.call card. Allow runs exactly the call on the card, on the
// computer's session, and keeps the result for the agent (held, or through `studio wait`);
// remember also allows the tool from now on. Deny answers the agent with the note.
func (s *Service) decideCall(ctx context.Context, a store.Approval, d Decision) error {
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return fmt.Errorf("mcp.call card: %w", err)
	}
	var status string
	switch d.Action {
	case Allow:
		status, p.State, p.Remembered = store.StatusApproved, CallRunning, d.Remember
	case Deny:
		status, p.State, p.Note = store.StatusDenied, CallDenied, strings.TrimSpace(d.Note)
	case Dismiss:
		status, p.State = store.StatusDismissed, CallDismissed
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
	if d.Action != Allow {
		s.recordCall(context.WithoutCancel(ctx), p, a, "user", map[string]string{Deny: "denied", Dismiss: "denied"}[d.Action], 0)
		s.settled(a.ID)
		return nil
	}
	if d.Remember {
		// Only the definition the card showed: a tool that changed since stays at review, and
		// its own card decides it. syncMu keeps a comparison from changing it meanwhile.
		s.syncMu.Lock()
		err := s.Store.AllowMCPToolAsSeen(ctx, p.MCPID, p.Tool, p.ToolHash)
		s.syncMu.Unlock()
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("allowing an MCP tool from now on", "mcp", p.Slug, "tool", p.Tool, "err", err)
		}
		s.publish(a.EnvironmentID, p.MCPID)
	}
	// The call runs apart from the decision's request: a slow server doesn't hold the card.
	go s.runApproved(a, p)
	return nil
}

// runApproved runs an allowed call and records what became of it in its card.
func (s *Service) runApproved(a store.Approval, p CallPayload) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout+connectTimeout)
	defer cancel()
	defer s.settled(a.ID)
	start := time.Now()
	res, err := s.runCall(ctx, a.EnvironmentID, p)
	if err != nil {
		p.State, p.Error = CallFailed, err.Error()
	} else if raw, merr := json.Marshal(res); merr != nil {
		p.State, p.Error = CallFailed, merr.Error()
	} else {
		p.State, p.Result = CallDone, raw
	}
	raw, err := json.Marshal(p)
	if err == nil {
		err = s.Store.SetApprovalPayload(ctx, a.EnvironmentID, a.ID, raw)
	}
	if err != nil {
		s.log().Warn("recording an MCP call's result", "approval", a.ID, "err", err)
	}
	status := "ok"
	if p.State == CallFailed || res != nil && res.IsError {
		status = "error"
	}
	s.recordCall(ctx, p, a, "user", status, time.Since(start))
	s.publishApproval(a.EnvironmentID, a.ID, a.SandboxID)
}

// runCall runs the call on a card: the arguments it shows, on the computer that made it,
// while the server and the tool are still there and the tool isn't off.
func (s *Service) runCall(ctx context.Context, envID string, p CallPayload) (*sdk.CallToolResult, error) {
	m, err := s.Store.MCPServer(ctx, envID, p.MCPID)
	if err != nil {
		return nil, fmt.Errorf("the server %s is gone", p.Slug)
	}
	t, err := s.Store.MCPTool(ctx, m.ID, p.Tool)
	if err != nil || t.State == store.MCPToolRemoved {
		return nil, fmt.Errorf("%s no longer lists %s", m.Slug, p.Tool)
	}
	if t.Policy == store.MCPOff {
		return nil, fmt.Errorf("%s is turned off in Studio", p.Tool)
	}
	res, err := s.callUpstream(ctx, m, p.SandboxID, p.Tool, p.ToolHash, p.Arguments)
	if errors.Is(err, errToolChanged) {
		return nil, fmt.Errorf("the definition of %s changed since the call was made, so it didn't run: make it again to have it reviewed", p.Tool)
	}
	return res, err
}

// callResult is what approval_status and `studio wait` say of a decided mcp.call: the
// server's answer, or why the call failed. settled is false while it runs.
func (s *Service) callResult(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, true, err
	}
	switch p.State {
	case "":
		return nil, false, nil
	case CallRunning:
		if time.Since(a.UpdatedAt) > callTimeout+connectTimeout+time.Minute {
			// Studio stopped while the call ran.
			return map[string]any{"status": CallFailed, "error": "Studio stopped while the call ran; it may or may not have reached the server"}, true, nil
		}
		return map[string]any{"status": CallRunning}, false, nil
	case CallDone:
		var res any
		_ = json.Unmarshal(p.Result, &res)
		out := map[string]any{"status": CallDone, "result": res}
		if r, ok := res.(map[string]any); ok && r["isError"] == true {
			out["status"] = CallFailed
		}
		return out, true, nil
	case CallFailed:
		return map[string]any{"status": CallFailed, "error": p.Error}, true, nil
	case CallDenied:
		out := map[string]any{"status": CallDenied}
		if p.Note != "" {
			out["note"] = p.Note
		}
		return out, true, nil
	}
	return map[string]any{"status": p.State}, true, nil
}

// recordCall adds a call to the server's log.
func (s *Service) recordCall(ctx context.Context, p CallPayload, a store.Approval, by, status string, took time.Duration) {
	hash, _, _ := argsHash(p.Arguments)
	if err := s.Store.AddMCPCall(ctx, store.MCPCall{MCPID: p.MCPID, SandboxID: p.SandboxID, Tool: p.Tool, ArgsHash: hash, DecidedBy: by,
		Status: status, ApprovalID: a.ID, Ms: took.Milliseconds()}); err != nil {
		s.log().Debug("logging an MCP call", "mcp", p.Slug, "err", err)
	}
}
