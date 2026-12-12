// Package suggest lets an agent suggest a change to Studio's settings, which the user applies or
// declines (docs/design/agent-work-and-review.md#7-suggested-changes). A suggestion is an
// approval of a kind named for the settings operation it makes, suggest.<operation>, whose
// payload says the change and what it was suggested against. Its card is marked Proposed and
// shows the change before and after beside the agent's reason; Apply makes it with the settings
// page's own function, in one transaction with the decision, and refuses it when the setting
// moved since. The agent doesn't wait on it, and no notification goes out for it.
package suggest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/policy"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
)

// Prefix starts every suggestion kind; the rest is the settings operation it makes, whose tier
// (internal/api/tiers.go) says who may apply it.
const Prefix = "suggest."

// The suggestion kinds.
const (
	KindRuleAdd    = Prefix + "createRule"
	KindRuleChange = Prefix + "updateRule"
	KindRuleDelete = Prefix + "deleteRule"
	KindToolPolicy = Prefix + "setMCPToolPolicy"
	KindToolNote   = Prefix + "setMCPToolNote"
)

// Kinds lists the suggestion kinds.
var Kinds = []string{KindRuleAdd, KindRuleChange, KindRuleDelete, KindToolPolicy, KindToolNote}

// Is reports whether kind is a suggestion's.
func Is(kind string) bool { return strings.HasPrefix(kind, Prefix) }

// Operation is the settings operation a suggestion kind makes.
func Operation(kind string) string { return strings.TrimPrefix(kind, Prefix) }

// MaxReason bounds the agent's reason, in characters: a sentence or two for the user.
const MaxReason = 500

// MaxPerHour is how many suggestions of a kind for one rule or tool an agent may make in an
// hour; each replaces the card the user may be reading.
const MaxPerHour = 5

// MaxWaiting bounds a teammate's suggestions that wait at once, over every kind.
const MaxWaiting = 5

// keepClosed is how many of a subject's replaced or dismissed suggestions stay, for Activity.
const keepClosed = 10

// What became of a suggestion, in its payload's state.
const (
	Applied   = "applied"
	Declined  = "declined"
	Dismissed = "dismissed"
	Replaced  = store.ApprovalReplaced
	// Withdrawn: the agent took it back itself.
	Withdrawn = "withdrawn"
)

// SuggestedRule is a network rule as a suggestion shows it: what it covers, without a proxy rule's
// configuration.
type SuggestedRule struct {
	ID          string            `json:"id,omitempty"`
	Host        string            `json:"host"`
	Ports       []int             `json:"ports" doc:"Empty: any port, unless portRanges names some"`
	PortRanges  []store.PortRange `json:"portRanges,omitempty" doc:"Ranges of ports besides ports"`
	Action      string            `json:"action" enum:"allow,proxy,caddy,deny"`
	Method      string            `json:"method,omitempty"`
	PathPrefix  string            `json:"pathPrefix,omitempty"`
	Scope       string            `json:"scope" enum:"computer,teammate,environment" doc:"The asking computer, its teammate's computers, or the environment"`
	Note        string            `json:"note,omitempty"`
	BrowserOnly bool              `json:"browserOnly,omitempty"`
	ExpiresAt   *time.Time        `json:"expiresAt,omitempty"`
}

// SuggestedPolicy is a tool's policy as a suggestion shows it.
type SuggestedPolicy struct {
	MCPID  string `json:"mcpId"`
	Server string `json:"server" doc:"The server's slug"`
	Title  string `json:"title" doc:"The server's title"`
	Tool   string `json:"tool"`
	Before string `json:"before" enum:"allow,review,off" doc:"The tool's policy when suggested"`
	Policy string `json:"policy" enum:"allow,review" doc:"The policy suggested"`
}

// SuggestedNote is a tool's note as a suggestion shows it (internal/mcp/notes.go).
type SuggestedNote struct {
	MCPID  string `json:"mcpId"`
	Server string `json:"server" doc:"The server's slug"`
	Title  string `json:"title" doc:"The server's title"`
	Tool   string `json:"tool"`
	Before string `json:"before,omitempty" doc:"The tool's note when suggested; absent when it had none"`
	Note   string `json:"note" doc:"The note suggested, as the agent wrote it and Studio cleaned it; once the user edited it, the note as applied"`
}

// Payload is what a suggestion's card shows, and once decided, what became of it.
type Payload struct {
	TeammateID   string `json:"teammateId,omitempty"`
	TeammateName string `json:"teammateName,omitempty"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName"`
	ChatID       string `json:"chatId,omitempty" doc:"The chat the agent suggested it in, where a declining note goes"`
	ChatTitle    string `json:"chatTitle,omitempty"`
	// Key is the suggestion's subject: one of a kind waits per key, a newer one replacing it.
	Key    string `json:"key"`
	Title  string `json:"title" doc:"The change in a line, such as Allow api.example.com:443 for web-app"`
	Reason string `json:"reason" doc:"Why, in the agent's words"`
	// Rule is the rule as the change leaves it, for an add or a change; Before is the rule a
	// change or delete is about, as it was when suggested.
	Rule   *SuggestedRule   `json:"rule,omitempty" doc:"The rule after the change; absent for a delete"`
	Before *SuggestedRule   `json:"before,omitempty" doc:"The rule changed or deleted, as it was when suggested"`
	Tool   *SuggestedPolicy `json:"tool,omitempty"`
	// ToolNote is a tool's note, for suggest.setMCPToolNote.
	ToolNote *SuggestedNote `json:"toolNote,omitempty" doc:"For a tool's note: the note suggested, and the one the tool had"`
	// Base is what the change was suggested against: the rules for the host that apply to the
	// computer, or the tool's policy and definition. Apply refuses it once that moved.
	Base   string `json:"base"`
	State  string `json:"state,omitempty" enum:"applied,declined,dismissed,replaced,withdrawn" doc:"Empty while it waits; withdrawn: the agent took it back"`
	Note   string `json:"note,omitempty" doc:"The user's note on declining it"`
	RuleID string `json:"ruleId,omitempty" doc:"The rule applying it added or changed"`
	Edited bool   `json:"edited,omitempty" doc:"The user edited the rule or the note before applying it: rule or toolNote is what was applied"`
}

// Read decodes a suggestion's payload, refusing a field it doesn't know.
func Read(a store.Approval) (Payload, error) {
	var p Payload
	dec := json.NewDecoder(bytes.NewReader(a.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("suggestion %s: %w", a.ID, err)
	}
	return p, nil
}

// Settings are the settings pages' own steps, which a suggestion is checked against when made
// and makes when applied: internal/api's, so a suggestion and its page can't drift.
type Settings interface {
	// CheckRule checks a rule as the Rules page's Add and Save do, and returns it as written.
	CheckRule(ctx context.Context, env string, r store.Rule) (store.Rule, error)
	// ChangeRule is the Rules page's Add (r.ID empty), Save, or with del its Delete, whose
	// write commit makes; it settles the held connections the change decides.
	ChangeRule(ctx context.Context, env string, r store.Rule, del bool, commit func(store.Rule, store.Write) error) error
	// SetToolPolicy is the MCP server page's policy switch for one tool, whose write commit
	// makes.
	SetToolPolicy(ctx context.Context, env, mcpID, tool, policy string, commit func(store.Write) error) error
	// SetToolNote is the MCP server page's note of one tool, from a suggestion, whose write
	// commit makes. It returns the note as written, cleaned.
	SetToolNote(ctx context.Context, env, mcpID, tool, note string, commit func(store.Write) error) (string, error)
	// SendNote writes the user's note declining a suggestion into the chat it came from.
	SendNote(ctx context.Context, env, chatID, text string, from chat.FromSuggestion) error
}

// Invalid is a change the settings page refuses, as it says why.
type Invalid struct{ Msg string }

func (e Invalid) Error() string { return e.Msg }
func (e Invalid) Unwrap() error { return integrations.ErrAction }

// Stale is a suggestion whose base moved: Apply refuses it.
type Stale struct{ Why string }

func (e Stale) Error() string { return e.Why }
func (e Stale) Unwrap() error { return store.ErrConflict }

// Service serves `studio suggest` and settles the suggestions.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// Proposer proposes a teammate's rules as a change to its Studio repository, where they
	// live there (repo.go); nil: they are suggestion cards.
	Proposer studiorepo.Proposer

	mu       sync.Mutex
	settings Settings
}

// SetSettings gives the service the settings pages' steps, which exist once the API does.
func (s *Service) SetSettings(x Settings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = x
}

func (s *Service) pages() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settings == nil {
		return nil, errors.New("suggestions are not available yet")
	}
	return s.settings, nil
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "suggest" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Jobs() []integrations.Job      { return nil }

func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{
		{Def: agentcall.SuggestRuleAddCall, Handle: s.ruleAdd},
		{Def: agentcall.SuggestRuleChangeCall, Handle: s.ruleChange},
		{Def: agentcall.SuggestRuleDeleteCall, Handle: s.ruleDelete},
		{Def: agentcall.SuggestToolPolicyCall, Handle: s.toolPolicy},
		{Def: agentcall.SuggestToolNoteCall, Handle: s.toolNote},
		{Def: agentcall.SuggestWithdrawCall, Handle: s.withdraw},
	}
}

// ApprovalKinds: the agent goes on with its work while a suggestion waits, so its card holds
// up no scheduled run or check-in.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	out := make([]integrations.ApprovalKind, 0, len(Kinds))
	for _, k := range Kinds {
		kind := integrations.ApprovalKind{Kind: k, Decide: s.decide, Outcome: s.outcome, NoWait: true, Proposed: s.proposed}
		if k == KindRuleAdd || k == KindRuleChange || k == KindToolNote {
			kind.Options = Options{}
		}
		out = append(out, kind)
	}
	return out
}

// Options are the own options of a decision on a suggested rule, an added or changed one, or a
// suggested note of a tool.
type Options struct {
	// Rule is the rule as the user edited it before applying it. Nil applies it as suggested.
	Rule *EditedRule `json:"rule,omitempty" doc:"The suggested rule as edited, which Studio applies in its place. Omitted applies it as suggested"`
	// ToolNote is the note as the user edited it before applying it. Nil applies it as suggested.
	ToolNote *string `json:"toolNote,omitempty" minLength:"1" maxLength:"1000" doc:"For a suggested note of a tool: the note as edited, which Studio applies in its place, cleaned and at most 300 characters. Omitted applies it as suggested"`
}

// EditedRule is what the user may change of a suggested rule before applying it. Its host and
// its action stay the suggestion's: another host or the opposite action is another rule, which
// the Network page adds.
type EditedRule struct {
	Ports      []int             `json:"ports" maxItems:"64" doc:"Empty: any port, unless portRanges names some"`
	PortRanges []store.PortRange `json:"portRanges,omitempty" maxItems:"16" doc:"Ranges of ports besides ports"`
	Scope      string            `json:"scope" enum:"computer,teammate" doc:"The asking computer, or its teammate's computers"`
	Method     string            `json:"method,omitempty" maxLength:"16"`
	PathPrefix string            `json:"pathPrefix,omitempty" maxLength:"512"`
	Note       string            `json:"note,omitempty" maxLength:"500"`
}

// decode reads a call's arguments, refusing one it doesn't know.
func decode(params json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return integrations.ToolError("invalid arguments: %v", err)
	}
	return nil
}

// reasonOf is the agent's reason on one line, which a suggestion must have.
func reasonOf(reason string) (string, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	switch {
	case reason == "":
		return "", integrations.ToolError("say in a sentence or two why, with --reason: the user reads it beside the change")
	case utf8.RuneCountInString(reason) > MaxReason:
		return "", integrations.ToolError("the reason is longer than %d characters: say it in a sentence or two", MaxReason)
	}
	return reason, nil
}

// mayWait refuses a suggestion past the teammate's waiting ones, unless it replaces one of
// kind with key.
func (s *Service) mayWait(ctx context.Context, sb store.Sandbox, kind, key string) error {
	n := 0
	for _, k := range Kinds {
		list, err := s.Store.ApprovalsByKind(ctx, k, store.StatusPending, 500)
		if err != nil {
			return err
		}
		for _, a := range list {
			p, err := Read(a)
			if err != nil || a.EnvironmentID != sb.EnvironmentID {
				continue
			}
			if sb.TeammateID != "" && p.TeammateID != sb.TeammateID || sb.TeammateID == "" && p.SandboxID != sb.ID {
				continue
			}
			if k == kind && p.Key == key {
				return nil // it takes that one's place
			}
			n++
		}
	}
	if n >= MaxWaiting {
		return integrations.ToolError("%d of your suggestions wait for the user already, the most there may be: let them answer first", n)
	}
	return nil
}

// withdraw is `studio suggest withdraw`: the agent takes back a suggestion that still waits,
// one this computer made or, for a teammate's computer, any of the teammate's. The card
// closes as dismissed, with the state withdrawn, so Activity says who closed it.
func (s *Service) withdraw(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Approval string `json:"approval"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	a, err := s.Store.Approval(ctx, sb.EnvironmentID, strings.TrimSpace(in.Approval))
	if errors.Is(err, store.ErrNotFound) || err == nil && !Is(a.Kind) {
		return nil, integrations.ToolError("no suggestion %s: give the approval ID the suggest command returned", in.Approval)
	}
	if err != nil {
		return nil, err
	}
	p, err := Read(a)
	if err != nil {
		return nil, err
	}
	if sb.TeammateID != "" && p.TeammateID != sb.TeammateID || sb.TeammateID == "" && p.SandboxID != sb.ID {
		return nil, integrations.ToolError("suggestion %s isn't yours to withdraw", a.ID)
	}
	if a.Status != store.StatusPending {
		return nil, integrations.ToolError("suggestion %s no longer waits: `studio wait %s` says what became of it", a.ID, a.ID)
	}
	p.State = Withdrawn
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, raw); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, integrations.ToolError("suggestion %s no longer waits: `studio wait %s` says what became of it", a.ID, a.ID)
		}
		return nil, err
	}
	s.publish(a.EnvironmentID, a.ID)
	return map[string]any{"approval": a.ID, "status": Withdrawn, "suggestion": p.Title,
		"message": "Withdrawn: its card is closed and nothing changed."}, nil
}

// suggest raises the card for p, a suggestion of kind sb made.
func (s *Service) suggest(ctx context.Context, sb store.Sandbox, kind string, p Payload) (any, error) {
	if err := s.mayWait(ctx, sb, kind, p.Key); err != nil {
		return nil, err
	}
	p.SandboxID, p.SandboxName = sb.ID, sb.Name
	if sb.TeammateID != "" {
		// The card names the teammate, and a rule for its computers is written for it: without
		// the teammate, that rule would be the whole environment's.
		tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, integrations.ToolError("this computer's teammate is gone, so Studio can't tell whose suggestion this is")
		}
		if err != nil {
			return nil, err
		}
		p.TeammateID, p.TeammateName = tm.ID, tm.Name
	}
	if id := agentproto.CallerChat(ctx); id != "" {
		if c, err := s.Store.Chat(ctx, sb.EnvironmentID, id); err == nil && c.SandboxID == sb.ID {
			p.ChatID, p.ChatTitle = c.ID, c.Title
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	who := p.TeammateName
	if who == "" {
		who = sb.Name
	}
	a, _, err := s.Store.RequestApprovalInstead(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: kind,
		Subject: who + " suggests: " + p.Title, Payload: raw},
		store.Instead{Field: "key", Value: p.Key, Max: MaxPerHour, Within: time.Hour, Keep: keepClosed})
	if errors.Is(err, store.ErrTooManyRequests) {
		return nil, integrations.ToolError("you suggested this %d times in the last hour, the most there may be: let the user answer the one waiting", MaxPerHour)
	}
	if err != nil {
		return nil, err
	}
	s.publish(sb.EnvironmentID, a.ID)
	return map[string]any{"approval": a.ID, "status": "suggested", "suggestion": p.Title,
		"message": "The user sees it marked Proposed, with your reason, and applies or declines it; nothing changes until they apply it. " +
			"Don't wait for it: go on with your work. A note they decline it with comes to this chat; `studio wait " + a.ID + "` says what became of it."}, nil
}

// decide settles a suggestion. Allow makes the change with the settings page's own function,
// in one transaction with the decision, and refuses it once its base moved; deny declines it,
// and the user's note goes to the chat the agent suggested it in; dismiss closes it.
func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	p, err := Read(a)
	if err != nil {
		return err
	}
	switch d.Action {
	case integrations.Allow:
		x, err := s.pages()
		if err != nil {
			return err
		}
		var o Options
		if err := d.Read(&o); err != nil {
			return err
		}
		if o.Rule != nil {
			if p, err = edited(a, p, *o.Rule); err != nil {
				return err
			}
		}
		if o.ToolNote != nil {
			if p.ToolNote == nil || a.Kind != KindToolNote {
				return fmt.Errorf("%w: this suggestion has no note to edit", integrations.ErrAction)
			}
			n := *p.ToolNote
			n.Note, p.Edited = *o.ToolNote, true
			p.ToolNote = &n
		}
		if err := s.apply(ctx, x, a, p); err != nil {
			return s.settled(ctx, a, err)
		}
	case integrations.Deny, integrations.Dismiss:
		status := store.StatusDenied
		p.State, p.Note = Declined, strings.TrimSpace(d.Note)
		if d.Action == integrations.Dismiss {
			status, p.State, p.Note = store.StatusDismissed, Dismissed, ""
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
			return s.settled(ctx, a, err)
		}
		if p.State == Declined && p.Note != "" && p.ChatID != "" {
			s.sendNote(a, p)
		}
	default:
		return fmt.Errorf("%w %q", integrations.ErrAction, d.Action)
	}
	s.publish(a.EnvironmentID, a.ID)
	return nil
}

// edited is p with its rule as the user edited it before applying: the ports, whom it is for,
// the method, the path and the note. The settings page's own check runs on it as on any rule
// when it is applied.
func edited(a store.Approval, p Payload, e EditedRule) (Payload, error) {
	if p.Rule == nil || a.Kind != KindRuleAdd && a.Kind != KindRuleChange {
		return p, fmt.Errorf("%w: this suggestion has no rule to edit", integrations.ErrAction)
	}
	if e.Scope == ScopeTeammate && p.TeammateID == "" {
		return p, fmt.Errorf("%w: %s has no teammate, so the rule is for the computer", integrations.ErrAction, p.SandboxName)
	}
	r := *p.Rule
	ports := e.Ports
	if ports == nil {
		ports = []int{}
	}
	ranges, err := policy.ValidPortRanges(e.PortRanges)
	if err != nil {
		return p, fmt.Errorf("%w: %v", integrations.ErrAction, err)
	}
	r.PortRanges = ranges
	r.Ports, r.Scope, r.Method, r.PathPrefix, r.Note = ports, e.Scope, strings.TrimSpace(e.Method), strings.TrimSpace(e.PathPrefix), strings.TrimSpace(e.Note)
	p.Rule, p.Edited = &r, true
	p.Title = ruleTitle(r, p.SandboxName, p.TeammateName)
	return p, nil
}

// sendNote writes the user's note declining p into the chat it came from, in the background:
// the decision is made either way, and approval_status has the note too.
func (s *Service) sendNote(a store.Approval, p Payload) {
	x, err := s.pages()
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := x.SendNote(ctx, a.EnvironmentID, p.ChatID, p.Note, chat.FromSuggestion{ID: a.ID, Title: p.Title}); err != nil && s.Log != nil {
			s.Log.Warn("sending a declined suggestion's note", "approval", a.ID, "chat", p.ChatID, "err", err)
		}
	}()
}

// apply makes the change p suggests, as the settings page would, with the decision.
func (s *Service) apply(ctx context.Context, x Settings, a store.Approval, p Payload) error {
	p.State = Applied
	switch a.Kind {
	case KindRuleAdd, KindRuleChange, KindRuleDelete:
		var r store.Rule
		del := a.Kind == KindRuleDelete
		switch {
		case del && p.Before != nil:
			r = store.Rule{EnvironmentID: a.EnvironmentID, ID: p.Before.ID}
		case !del && p.Rule != nil:
			r = storeRule(a.EnvironmentID, p, *p.Rule)
			if a.Kind == KindRuleChange {
				if p.Before == nil {
					return fmt.Errorf("%w: the suggestion names no rule", integrations.ErrAction)
				}
				r.ID = p.Before.ID
			}
		default:
			return fmt.Errorf("%w: the suggestion names no rule", integrations.ErrAction)
		}
		return x.ChangeRule(ctx, a.EnvironmentID, r, del, func(r store.Rule, write store.Write) error {
			if !del {
				p.RuleID = r.ID
			}
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			return s.Store.ApplySuggestion(ctx, a.EnvironmentID, a.ID, raw, func(ctx context.Context, tx store.Tx) error {
				rules, err := store.RulesOfHostTx(ctx, tx, a.EnvironmentID, ruleHost(p))
				if err != nil {
					return err
				}
				if ruleBase(rules, p.SandboxID, p.TeammateID) != p.Base {
					return Stale{"the rules for " + ruleHost(p) + " changed since this was suggested: decline it, and the agent can suggest again"}
				}
				return write(ctx, tx)
			})
		})
	case KindToolNote:
		return s.applyNote(ctx, x, a, p)
	case KindToolPolicy:
		t := p.Tool
		if t == nil {
			return fmt.Errorf("%w: the suggestion names no tool", integrations.ErrAction)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		return x.SetToolPolicy(ctx, a.EnvironmentID, t.MCPID, t.Tool, t.Policy, func(write store.Write) error {
			return s.Store.ApplySuggestion(ctx, a.EnvironmentID, a.ID, raw, func(ctx context.Context, tx store.Tx) error {
				now, err := store.MCPToolTx(ctx, tx, t.MCPID, t.Tool)
				if errors.Is(err, store.ErrNotFound) {
					return Stale{"the server no longer has " + t.Tool}
				} else if err != nil {
					return err
				}
				if toolBase(now) != p.Base {
					return Stale{t.Tool + "'s policy or definition changed since this was suggested: decline it, and the agent can suggest again"}
				}
				return write(ctx, tx)
			})
		})
	}
	return fmt.Errorf("%w: unknown suggestion %q", integrations.ErrAction, a.Kind)
}

// settled says why a decision found nothing to decide: a newer suggestion took the card's
// place, or it was decided already; else err as it is.
func (s *Service) settled(ctx context.Context, a store.Approval, err error) error {
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	switch now, rerr := s.Store.Approval(ctx, a.EnvironmentID, a.ID); {
	case rerr != nil:
		return err
	case store.Replaced(now):
		return store.ErrApprovalReplaced
	case now.Status != store.StatusPending:
		return store.ErrApprovalDecided
	}
	return err
}

// outcome is what became of a suggestion, for approval_status.
func (s *Service) outcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := Read(a)
	if err != nil {
		return nil, false, err
	}
	if p.State == "" {
		return nil, false, nil
	}
	v := map[string]any{"status": p.State, "suggestion": p.Title}
	switch p.State {
	case Applied:
		v["message"] = "The user applied your suggestion: it is in Studio's settings now."
		if p.Edited && p.Rule != nil {
			v["edited"], v["rule"] = true, p.Rule
			v["message"] = "The user edited your suggestion before applying it: the rule in Studio's settings is the one rule says."
		}
		if p.Edited && p.ToolNote != nil {
			v["edited"], v["note"] = true, p.ToolNote.Note
			v["message"] = "The user edited your suggestion before applying it: the tool's note is the one note says."
		}
	case Declined:
		v["message"] = "The user declined your suggestion; nothing changed."
		if p.Note != "" {
			v["note"] = p.Note
		}
	case Dismissed:
		v["message"] = "The user closed your suggestion without applying it; nothing changed."
	case Replaced:
		v["message"] = "A newer suggestion of yours took its place."
	case Withdrawn:
		v["message"] = "You withdrew this suggestion; nothing changed."
	}
	return v, true, nil
}

func (s *Service) publish(envID, id string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: id})
	}
}
