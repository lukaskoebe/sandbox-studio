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

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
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
	Destructive bool            `json:"destructive,omitempty" doc:"The server marks the tool destructive (destructiveHint: true), a hint only"`
	OpenWorld   bool            `json:"openWorld,omitempty" doc:"The server marks the tool as reaching outside its own data (openWorldHint: true), a hint only"`
	Schema      json.RawMessage `json:"schema,omitempty" doc:"The tool's input schema, as pinned when the call was made: what the card's form is made from and an edit is checked against"`
	Arguments   json.RawMessage `json:"arguments" doc:"The call's arguments, canonical JSON: what an Allow runs, exactly. Once the user edited them, what the call ran with"`
	SandboxID   string          `json:"sandboxId"`
	ChatID      string          `json:"chatId,omitempty" doc:"The chat whose agent made the call, when Studio knows it: where a note on denying it goes once nothing waits for the answer"`
	Computer    string          `json:"computer" doc:"The computer whose agent made the call"`
	Teammate    string          `json:"teammate,omitempty" doc:"The teammate the computer belongs to"`
	Draft       bool            `json:"draft,omitempty" doc:"The agent drafted the call for the user to fill in or change, then send (studio mcp --draft); it waits for them even for a tool at Allow"`
	AskedByRule bool            `json:"askedByRule,omitempty" doc:"One of the user's rules for the tool asks about calls like this one: allowing the tool, or a rule that allows, wouldn't change that"`
	RuleMade    string          `json:"ruleMade,omitempty" doc:"The ID of the rule the user made with their answer: calls like this one go through from now on"`
	State       string          `json:"state,omitempty" enum:"running,done,failed,denied,dismissed" doc:"Empty while it waits"`
	Result      json.RawMessage `json:"result,omitempty" doc:"The server's answer, once it ran: an MCP CallToolResult"`
	Error       string          `json:"error,omitempty" doc:"Why the allowed call failed"`
	Note        string          `json:"note,omitempty" doc:"The user's note: on denying the call, or with their edit"`
	Remembered  bool            `json:"remembered,omitempty" doc:"The user allowed the tool from now on, or until rememberedUntil"`
	// RememberedUntil is when a tool allowed for a time is at review again.
	RememberedUntil *time.Time      `json:"rememberedUntil,omitempty" doc:"With remembered: when the tool is at review again; absent when it was allowed for good"`
	Edited          bool            `json:"edited,omitempty" doc:"The user changed the arguments before allowing the call: arguments are what it ran with, asked what the agent gave"`
	Asked           json.RawMessage `json:"asked,omitempty" doc:"The arguments as the agent gave them, when the user edited them"`
	Files           []CallFile      `json:"files,omitempty" doc:"The files of the computer the arguments name, as copied to the server's machine (studio mcp put)"`
	Changes         []ArgChange     `json:"changes,omitempty" doc:"What the user changed, in order"`
	KeptNote        bool            `json:"keptNote,omitempty" doc:"The user kept their note on denying the call as the tool's note"`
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
// the agent gets what became of it, with the user's edit if they made one; otherwise waits names
// the card, which the agent waits on for the result, and says why nobody was asked if nobody was.
// A draft's card asks the user to fill
// the call in and send it, whatever the tool's policy. byRule says that a rule of the user's asks
// about the call, not the tool's policy.
func (s *Service) review(ctx context.Context, sb store.Sandbox, m store.MCPServer, t store.MCPTool, args json.RawMessage, draft, byRule bool) (_ *sdk.CallToolResult, _ *CallEdit, waits *gated, _ error) {
	hash, canon, err := argsHash(args)
	if err != nil {
		return nil, nil, nil, invalidParams("the arguments aren't JSON: %v", err)
	}
	var def struct {
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
		Annotations *struct {
			DestructiveHint *bool `json:"destructiveHint"`
			OpenWorldHint   *bool `json:"openWorldHint"`
		} `json:"annotations"`
	}
	_ = json.Unmarshal(t.Def, &def)
	p := CallPayload{MCPID: m.ID, Slug: m.Slug, Title: m.Title, Tool: t.Name, ToolHash: t.Hash, Description: def.Description,
		ReadOnly: readOnly(t.Def), Schema: def.InputSchema, Arguments: canon, SandboxID: sb.ID, ChatID: s.callerChat(ctx, sb), Computer: sb.Name, Draft: draft, AskedByRule: byRule}
	p.Files = s.callFiles(ctx, m, sb, canon)
	if h := def.Annotations; h != nil {
		p.Destructive = h.DestructiveHint != nil && *h.DestructiveHint
		p.OpenWorld = h.OpenWorldHint != nil && *h.OpenWorldHint
	}
	subject := m.Slug + "/" + t.Name + "/" + hash[:16]
	if draft {
		p.Teammate = s.teammateName(ctx, sb)
		subject += "/draft"
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, nil, nil, err
	}
	// The tool's first review has the utility model write its sentence, in the background: the
	// card shows the form until it is there (views.go).
	s.writeViewSoon(ctx, sb.EnvironmentID, m, t)
	// A draft is for the user to send: it waits for them as ever, also while nobody is there.
	asks := s.asks(ctx, sb)
	a, created, err := s.Store.RequestExactApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: KindCall,
		Subject: subject, Payload: raw, Alone: asks == approvals.Alone && !draft})
	if err != nil {
		return nil, nil, nil, err
	}
	if created {
		s.publishApproval(sb.EnvironmentID, a.ID, sb.ID)
	}
	done, stop := s.waits().Watch(a.ID)
	defer func() { stop() }()
	wait := asks.Hold(s.hold())
	defer s.held(sb, a.ID, wait)()
	hold := time.NewTimer(wait)
	defer hold.Stop()
	for {
		if res, edit, ok := s.callOutcome(ctx, sb.EnvironmentID, a.ID); ok {
			return res, edit, nil, nil
		}
		select {
		case <-done:
			stop()
			done, stop = s.waits().Watch(a.ID) // it may still be running: look, then wait again
		case <-hold.C:
			return nil, nil, &gated{kind: gateWaiting, approval: a.ID, message: refusal(asks, "A call of "+t.Name+" on "+m.Slug, a.ID, draft)}, nil
		case <-ctx.Done():
			return nil, nil, nil, ctx.Err()
		}
	}
}

// held notes that the agent waits on the approval for the time, and has open pages read it
// again: the card then says that something still waits. Nothing is noted for no time, as in an
// environment that asks nobody. The returned function ends it.
func (s *Service) held(sb store.Sandbox, id string, wait time.Duration) (release func()) {
	if wait <= 0 {
		return func() {}
	}
	release = s.waits().Hold(id, time.Now().Add(wait))
	s.publishApproval(sb.EnvironmentID, id, sb.ID)
	return release
}

// callerChat is the chat whose agent makes the call ctx serves: the one `studio mcp` ran in,
// or, for a call the harness made itself, which names no chat, the computer's one chat with a
// turn running. Empty when that doesn't settle it.
func (s *Service) callerChat(ctx context.Context, sb store.Sandbox) string {
	if id := agentproto.CallerChat(ctx); id != "" {
		return id
	}
	chats, err := s.Store.Chats(ctx, sb.EnvironmentID, sb.ID)
	if err != nil {
		return ""
	}
	running := ""
	for _, c := range chats {
		if c.State != store.ChatRunning {
			continue
		}
		if running != "" {
			return ""
		}
		running = c.ID
	}
	return running
}

// sendDeniedNote writes the user's note on denying p into the chat its agent made the call
// in, in the background: the decision is made either way, and approval_status has the note too.
func (s *Service) sendDeniedNote(a store.Approval, p CallPayload) {
	m := s.messenger()
	if m == nil || p.ChatID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := m.SendDeniedNote(ctx, a.EnvironmentID, p.ChatID, p.Note, a.ID, p.Tool+" on "+p.Title); err != nil {
			s.log().Warn("sending a denied call's note", "approval", a.ID, "chat", p.ChatID, "err", err)
		}
	}()
}

// asks reports whether the user is asked about a request of sb's agent (approvals.Asks).
func (s *Service) asks(ctx context.Context, sb store.Sandbox) approvals.Answer {
	return approvals.Asks(ctx, s.Store, s.Presence, approvals.From{Environment: sb.EnvironmentID, Sandbox: sb.ID, Chat: agentproto.CallerChat(ctx)})
}

// refusal words a request that nobody is asked about, or is empty when somebody is: what wasn't
// allowed, and that `studio wait` has the answer if one comes. proposal is a request nothing is
// held for, which a teammate that works on its own makes as any other.
func refusal(asks approvals.Answer, what, approval string, proposal bool) string {
	if asks == approvals.Ask || asks == approvals.Alone && proposal {
		return ""
	}
	return asks.Refusal(what) + fmt.Sprintf(" (approval %s; `studio wait %s` has the answer if one comes).", approval, approval)
}

func (s *Service) hold() time.Duration {
	if s.Hold > 0 {
		return s.Hold
	}
	return HoldFor
}

// callOutcome is what a held call answers once its card is settled: the server's result, or
// an error result saying the user denied it or the call failed, and the user's edit of the
// call if they made one. ok is false while it waits or runs.
func (s *Service) callOutcome(ctx context.Context, envID, id string) (*sdk.CallToolResult, *CallEdit, bool) {
	a, err := s.Store.Approval(ctx, envID, id)
	if err != nil {
		return errorResult("Studio lost the approval of this call: make it again."), nil, true
	}
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return errorResult("Studio can't read the approval of this call: make it again."), nil, true
	}
	switch {
	case a.Status == store.StatusPending:
		return nil, nil, false
	case p.State == CallDone:
		var res sdk.CallToolResult
		if err := json.Unmarshal(p.Result, &res); err != nil {
			return errorResult("The call ran, but Studio can't read its result."), p.edit(a.ID), true
		}
		return &res, p.edit(a.ID), true
	case p.State == CallFailed:
		return errorResult("The user allowed the call, but it failed: " + p.Error), p.edit(a.ID), true
	case a.Status == store.StatusDenied:
		msg := "The user denied this call in Studio."
		if p.Draft {
			msg = "The user declined your draft of this call in Studio."
		}
		if p.Note != "" {
			msg += " Their note: " + p.Note
			if p.KeptNote {
				msg += " (They kept it as the tool's note: its description says it from now on.)"
			}
		}
		return errorResult(msg), nil, true
	case a.Status == store.StatusDismissed:
		return errorResult("The call's card was closed without an answer, or the tool changed since: make the call again if it is still needed."), nil, true
	}
	return nil, nil, false // allowed, still running
}

// waits is where held calls wait for their approval: Studio's shared one, or the service's own
// when none was given.
func (s *Service) waits() *approvals.Waiters {
	if s.Waiters != nil {
		return s.Waiters
	}
	return &s.ownWaiters
}

// decideCall settles an mcp.call card. Allow runs exactly the call on the card, on the
// computer's session, and keeps the result for the agent (held, or through `studio wait`);
// with the lifetime always the tool is allowed from now on too. With an ArgsPatch, the call runs as the user
// edited it (editCall), once: neither an edit nor a draft is remembered. Deny answers the
// agent with the note.
// CallOptions are an mcp.call decision's own.
type CallOptions struct {
	// ArgsPatch is the user's edit of the call's arguments: what changed, as JSON Patch. Empty
	// runs the call as the agent made it.
	ArgsPatch []PatchOp `json:"argsPatch,omitempty" maxItems:"200" doc:"What the user changed, as JSON Patch operations on the arguments the card shows. An edited call runs once: it takes no lifetime but once"`
	// Rule, with an allow, also allows the calls like this one from now on (rules.go).
	Rule []store.MCPCondition `json:"rule,omitempty" maxItems:"64" doc:"With allow: Always allow calls like this one. Makes a rule that allows the tool's calls whose arguments fit these conditions; the card's own call must fit them. Not with an edit, a draft or another lifetime than once"`
	// KeepNote, with a deny and a note, keeps the note as the tool's note too (notes.go).
	KeepNote bool `json:"keepNote,omitempty" doc:"With deny and a note: Keep as a note for this tool. The note becomes the tool's note too, which Studio adds to the tool's description wherever an agent lists the server's tools, from now on. Plain text, at most 300 characters"`
}

func (s *Service) decideCall(ctx context.Context, a store.Approval, d Decision) (reterr error) {
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return fmt.Errorf("mcp.call card: %w", err)
	}
	var o CallOptions
	if err := d.Read(&o); err != nil {
		return err
	}
	// For good or for a time: either way the tool is allowed beyond this call.
	remember := d.Always() || d.Lifetime.For > 0
	until := d.Lifetime.Expiry(time.Now())
	if o.KeepNote && d.Action != Deny {
		return fmt.Errorf("%w: only a denial's note is kept as the tool's note", ErrAction)
	}
	if len(o.Rule) > 0 {
		if d.Action != Allow || remember || p.Draft || len(o.ArgsPatch) > 0 {
			return fmt.Errorf("%w: a rule for calls like this goes with allowing the call once, as the agent made it", ErrAction)
		}
		made, err := s.ruleForCall(ctx, p, o.Rule)
		if err != nil {
			return err
		}
		p.RuleMade = made.ID
		// The rule and the answer go together: without the answer, the rule goes too.
		defer func() {
			if reterr != nil {
				_ = s.Store.DeleteMCPRule(context.WithoutCancel(ctx), p.MCPID, made.ID)
			} else {
				s.rulesChanged(a.EnvironmentID, p.MCPID)
			}
		}()
	}
	var status, keep string
	switch d.Action {
	case Allow:
		edit := len(o.ArgsPatch) > 0
		if remember && (p.Draft || edit) {
			return fmt.Errorf("%w: an edited call or a draft runs once; a tool's policy is set on its server's page", ErrAction)
		}
		if edit {
			if err := s.editCall(ctx, a.EnvironmentID, &p, o.ArgsPatch, d.Note); err != nil {
				return err
			}
		}
		status, p.State, p.Remembered, p.RememberedUntil = store.StatusApproved, CallRunning, remember, until
	case Deny:
		status, p.State, p.Note = store.StatusDenied, CallDenied, strings.TrimSpace(d.Note)
		if o.KeepNote {
			note, err := noteForDenial(p.Note)
			if err != nil {
				return err
			}
			p.KeptNote, keep = true, note
		}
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
	if keep != "" {
		// The user's own words, made the tool's note: every agent reads it with the tool from now on.
		if err := s.Store.SetMCPToolNote(context.WithoutCancel(ctx), p.MCPID, p.Tool, keep, store.MCPNoteDenial); err != nil {
			s.log().Warn("keeping a denied call's note as the tool's", "mcp", p.Slug, "tool", p.Tool, "err", err)
		} else {
			s.publish(a.EnvironmentID, p.MCPID)
		}
	}
	if d.Action != Allow {
		s.recordCall(context.WithoutCancel(ctx), p, a, "user", map[string]string{Deny: "denied", Dismiss: "denied"}[d.Action], 0)
		// A held call, or `studio wait`, hands the agent the note with the answer. Once nothing
		// waits, the agent has moved on: the note goes into its chat.
		waited := s.waits().Watching(a.ID)
		s.waits().Changed(a.ID)
		if d.Action == Deny && p.Note != "" && !waited {
			s.sendDeniedNote(a, p)
		}
		return nil
	}
	if remember {
		// Only the definition the card showed: a tool that changed since stays at review, and
		// its own card decides it. syncMu keeps a comparison from changing it meanwhile.
		s.syncMu.Lock()
		err := s.Store.AllowMCPToolAsSeen(ctx, p.MCPID, p.Tool, p.ToolHash, until)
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
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout+startTimeout)
	defer cancel()
	defer s.waits().Changed(a.ID)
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
// server's answer, or why the call failed, and as of a soul edit, what the user changed
// first. settled is false while it runs.
func (s *Service) callResult(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	var p CallPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, true, err
	}
	out, settled := map[string]any{"status": p.State}, true
	switch p.State {
	case "":
		return nil, false, nil
	case CallRunning:
		if time.Since(a.UpdatedAt) > callTimeout+startTimeout+time.Minute {
			// Studio stopped while the call ran.
			out = map[string]any{"status": CallFailed, "error": "Studio stopped while the call ran; it may or may not have reached the server"}
		} else {
			settled = false
		}
	case CallDone:
		var res any
		var r sdk.CallToolResult
		if err := json.Unmarshal(p.Result, &r); err == nil {
			if plain, src, ok := takeSource(&r); ok {
				out["source"] = src.line()
				if note := src.note(); note != "" {
					out["removed"] = note
				}
				if b, err := json.Marshal(plain); err == nil {
					_ = json.Unmarshal(b, &res)
				}
			}
		}
		if res == nil {
			_ = json.Unmarshal(p.Result, &res)
		}
		out["result"] = res
		if r, ok := res.(map[string]any); ok && r["isError"] == true {
			out["status"] = CallFailed
		}
	case CallFailed:
		out["error"] = p.Error
	case CallDenied:
		if p.Draft {
			out["message"] = "The user declined your draft: it didn't run."
		}
		if p.Note != "" {
			out["note"] = p.Note
		}
		if p.KeptNote {
			out["keptNote"] = true
		}
	}
	if p.Draft {
		out["draft"] = true
	}
	switch {
	case p.Edited:
		out["edited"], out["changes"], out["arguments"] = true, p.Changes, p.Arguments
		out["message"] = "The user edited your call before it ran: changes says what they changed, arguments what it ran with."
		if p.Note != "" {
			out["note"] = p.Note
		}
	case p.Draft && a.Status == store.StatusApproved:
		out["message"] = "The user sent your draft as you wrote it."
	}
	return out, settled, nil
}

// recordCall adds a call to the server's log.
func (s *Service) recordCall(ctx context.Context, p CallPayload, a store.Approval, by, status string, took time.Duration) {
	hash, _, _ := argsHash(p.Arguments)
	if err := s.Store.AddMCPCall(ctx, store.MCPCall{MCPID: p.MCPID, SandboxID: p.SandboxID, Tool: p.Tool, ArgsHash: hash, DecidedBy: by,
		Status: status, ApprovalID: a.ID, Ms: took.Milliseconds(), Edited: p.Edited}); err != nil {
		s.log().Debug("logging an MCP call", "mcp", p.Slug, "err", err)
	}
}
