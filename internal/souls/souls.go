// Package souls lets a teammate's agent propose a new soul for itself, which the user reviews
// before Studio saves it (docs/teammates.md#soul-changes). The soul is how the teammate works,
// in the user's words, so an agent never writes it alone: the card shows the change as a diff
// beside the agent's reason, and the user saves it, edits it first, or declines it with a note.
package souls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/manifest"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/studiorepo"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// Kind is a teammate's proposal for its own soul.
const Kind = "teammate.soul"

// MaxReason bounds the agent's reason, in characters: a sentence or two for the user.
const MaxReason = 500

// MaxPerHour is how many proposals a teammate may make in an hour: a lasting lesson comes
// rarely, and each one replaces the card the user may be reading.
const MaxPerHour = 5

// keepClosed is how many of a teammate's replaced or dismissed proposals stay, for Activity;
// older ones are deleted as a new one comes.
const keepClosed = 10

// What became of a proposal, in its payload's state.
const (
	Saved     = "saved"
	Declined  = "declined"
	Dismissed = "dismissed"
	// Replaced is a proposal a newer one of the same teammate took the place of.
	Replaced = store.ApprovalReplaced
)

// Payload is what a teammate.soul card shows, and once decided, what became of it.
type Payload struct {
	TeammateID   string `json:"teammateId"`
	TeammateName string `json:"teammateName"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName"`
	Old          string `json:"old" doc:"The teammate's soul when it proposed the change"`
	Soul         string `json:"soul" doc:"The soul the teammate proposes, in full"`
	Reason       string `json:"reason" doc:"Why, in the teammate's words"`
	State        string `json:"state,omitempty" enum:"saved,declined,dismissed,replaced" doc:"Empty while it waits; replaced when a newer proposal of the teammate took its place"`
	Saved        string `json:"saved,omitempty" doc:"The soul as Studio saved it: the proposal, or the user's edit of it"`
	Edited       bool   `json:"edited,omitempty" doc:"The user edited the proposal before saving it"`
	Note         string `json:"note,omitempty" doc:"The user's note on declining it"`
}

// Proposal is a teammate.soul approval as its card shows it.
type Proposal struct {
	Payload
	// Current lets the card compare the proposal with the soul as it is, which the user may
	// have edited since the teammate proposed the change.
	Current *string `json:"current,omitempty" doc:"The teammate's soul now, while the proposal waits; absent once it is decided or if the teammate is gone"`
}

// ReadProposal decodes a teammate.soul approval and, while it waits, adds the teammate's soul now.
func ReadProposal(ctx context.Context, st *store.Store, a store.Approval) (*Proposal, error) {
	var d Proposal
	if err := json.Unmarshal(a.Payload, &d.Payload); err != nil {
		return nil, err
	}
	if a.Status == store.StatusPending {
		if tm, err := st.Teammate(ctx, a.EnvironmentID, d.TeammateID); err == nil {
			d.Current = &tm.Soul
		}
	}
	return &d, nil
}

// Service raises and settles teammate.soul approvals.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// Proposer proposes a teammate's soul as a change to soul.md of its Studio repository,
	// where its settings live there; nil: a teammate.soul card as for the others.
	Proposer studiorepo.Proposer
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "souls" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Jobs() []integrations.Job      { return nil }
func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{{Def: agentcall.SoulProposeTool, Handle: s.propose}}
}
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: Kind, Decide: s.decide, Outcome: s.outcome, Options: Options{}, Proposed: s.proposed}}
}

// proposed is a soul proposal as the proposals' frame shows it: a change to the teammate's
// instructions, as lines of the environment file while it waits, against the instructions as
// they are now. Once they changed after the teammate proposed, it can't be applied as it is:
// the user edits it, with both in view, or asks for it again.
func (s *Service) proposed(ctx context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	var p Payload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	out := &approvals.ProposedChange{What: "Instructions", Verb: approvals.Changes, Path: manifest.Instructions(p.TeammateName),
		By: p.TeammateName, On: p.SandboxName}
	if a.Status != store.StatusPending {
		return out, nil
	}
	out.Editable, out.Again = true, true
	tm, err := s.Store.Teammate(ctx, a.EnvironmentID, p.TeammateID)
	if errors.Is(err, store.ErrNotFound) {
		out.Stale = p.TeammateName + " is no longer a teammate here."
		return out, nil
	} else if err != nil {
		return nil, err
	}
	out.Patch = approvals.PatchText(out.Path, tm.Soul, p.Soul)
	if moved(tm.Soul, p.Old) {
		out.Stale = movedSince(p.TeammateName)
		out.ChangedAt = &tm.UpdatedAt
	}
	return out, nil
}

// moved reports whether a teammate's soul is no longer the one a proposal was made against.
func moved(now, old string) bool { return strings.TrimSpace(now) != strings.TrimSpace(old) }

// movedSince says so.
func movedSince(name string) string {
	return name + "'s instructions changed after " + name + " proposed this."
}

// Moved refuses to save a proposal as it is once the soul changed after it was made: saving
// it would undo that change unseen. An edit of the proposal is the user's own text and saves.
type Moved struct{ Why string }

func (e Moved) Error() string { return e.Why }
func (e Moved) Unwrap() error { return store.ErrConflict }

func (s *Service) propose(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Soul   string `json:"soul"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	if sb.TeammateID == "" {
		return nil, integrations.ToolError("this computer has no teammate, so there is no soul to change")
	}
	soul, reason := strings.TrimSpace(in.Soul), strings.Join(strings.Fields(in.Reason), " ")
	switch {
	case soul == "":
		return nil, integrations.ToolError("give the whole new soul: it replaces the one you have")
	case reason == "":
		return nil, integrations.ToolError("say in a sentence or two why: the user reads it beside the change")
	case utf8.RuneCountInString(reason) > MaxReason:
		return nil, integrations.ToolError("the reason is longer than %d characters: say it in a sentence or two", MaxReason)
	}
	if err := teammates.CheckSoul(soul); err != nil {
		return nil, integrations.ToolError("%s", strings.TrimPrefix(err.Error(), teammates.ErrInvalid.Error()+": "))
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return nil, err
	}
	if soul == strings.TrimSpace(tm.Soul) {
		return nil, integrations.ToolError("that is your soul as it is: propose only a change")
	}
	if s.Proposer != nil && studiorepo.SettingsInRepository(tm) {
		// The soul is soul.md of the teammate's repository: the change is a proposal there.
		res, err := s.Proposer.Propose(ctx, sb, studiorepo.ProposalRequest{Name: "soul", Title: "Change my instructions", Reason: reason,
			Chat: agentproto.CallerChat(ctx),
			Edit: func(func(string) ([]byte, bool)) (map[string][]byte, error) {
				return map[string][]byte{studiorepo.SoulFile: []byte(soul + "\n")}, nil
			}})
		if err != nil {
			return nil, integrations.ToolError("%v", err)
		}
		return map[string]any{"approval": res.Approval, "status": "awaiting approval", "branch": res.Branch,
			"message": "Your soul is soul.md of your Studio repository: the change is proposed as " + res.Branch +
				", and the user approves it by merging. Go on with your work; `studio wait " + res.Approval + "` says what became of it, " +
				"and an approved soul reaches your instructions from your next session."}, nil
	}
	raw, err := json.Marshal(Payload{TeammateID: tm.ID, TeammateName: tm.Name, SandboxID: sb.ID, SandboxName: sb.Name,
		Old: tm.Soul, Soul: soul, Reason: reason})
	if err != nil {
		return nil, err
	}
	// One proposal per teammate waits: a newer one, from any of its computers, takes the old
	// card's place, so the user never answers a change the teammate has moved on from.
	a, _, err := s.Store.RequestApprovalInstead(ctx, store.Approval{
		EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: Kind,
		Subject: tm.Name + " wants to change its instructions", Payload: raw,
	}, store.Instead{Field: "teammateId", Value: tm.ID, Max: MaxPerHour, Within: time.Hour, Keep: keepClosed})
	if errors.Is(err, store.ErrTooManyRequests) {
		return nil, integrations.ToolError("you proposed %d souls in the last hour, the most there may be: let the user answer the one waiting, "+
			"and fold what you learn meanwhile into your next proposal", MaxPerHour)
	}
	if err != nil {
		return nil, err
	}
	s.publish(events.TopicApprovals, sb.EnvironmentID, a.ID, "")
	return map[string]any{"approval": a.ID, "status": "awaiting approval",
		"message": "The user reviews the change on Studio's Home and saves, edits or declines it. Go on with your work; `studio wait " + a.ID +
			"` says what became of it, and a saved soul reaches your instructions from your next session."}, nil
}

// Options are a teammate.soul decision's own.
type Options struct {
	// Soul is the soul as the user edited it. Nil saves the proposal as it is.
	Soul *string `json:"soul,omitempty" maxLength:"16384" doc:"The soul as edited, which Studio saves. Omitted saves the proposal as it is"`
}

// decide settles a proposal. Allow saves the soul, as the user edited it or as proposed, the
// way the teammate's settings do, so its computers get it as an edit there reaches them; deny
// declines it with the user's note; dismiss closes it.
func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	var p Payload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return fmt.Errorf("soul proposal: %w", err)
	}
	switch d.Action {
	case integrations.Allow:
		var o Options
		if err := d.Read(&o); err != nil {
			return err
		}
		text := p.Soul
		if o.Soul != nil {
			text = strings.TrimSpace(*o.Soul)
		}
		if err := teammates.CheckSoul(text); err != nil {
			return fmt.Errorf("%w: %v", integrations.ErrAction, err)
		}
		tm, err := s.Store.Teammate(ctx, a.EnvironmentID, p.TeammateID)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: %s is no longer a teammate here, so there is no soul to save", integrations.ErrAction, p.TeammateName)
		} else if err != nil {
			return err
		}
		if o.Soul == nil && moved(tm.Soul, p.Old) {
			return Moved{movedSince(p.TeammateName) + " Edit it with both in view, or decline it and " + p.TeammateName + " can propose it again."}
		}
		p.State, p.Saved, p.Edited = Saved, text, text != p.Soul
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := s.Store.ApproveTeammateSoul(ctx, a.EnvironmentID, a.ID, p.TeammateID, text, raw); err != nil {
			return s.settled(ctx, a, err)
		}
		// As a save in the settings does: open tabs refetch the teammate, and its connected
		// computers get their managed instructions written again.
		s.publish(events.TopicTeammates, a.EnvironmentID, "", p.TeammateID)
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
	default:
		return fmt.Errorf("%w %q", integrations.ErrAction, d.Action)
	}
	s.publish(events.TopicApprovals, a.EnvironmentID, a.ID, "")
	return nil
}

// settled says why a decision found nothing to decide: a newer proposal took the card's place,
// or the proposal was decided already, while the user looked at it; else err as it is.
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

// outcome is what became of a proposal, for approval_status: saved (with the soul as saved when
// the user edited it), declined with the user's note, dismissed, or replaced by a newer one.
func (s *Service) outcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	var p Payload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, false, err
	}
	if p.State == "" {
		return nil, false, nil
	}
	return View(p), true, nil
}

// View is a decided proposal as the agent reads it.
func View(p Payload) map[string]any {
	v := map[string]any{"status": p.State}
	switch p.State {
	case Saved:
		if p.Edited {
			v["edited"], v["soul"] = true, p.Saved
			v["message"] = "The user edited your proposal before saving it: your soul now reads as soul says. Work by it from now on; your instructions carry it from your next session."
		} else {
			v["message"] = "The user saved your soul as you proposed it. Work by it from now on; your instructions carry it from your next session."
		}
	case Declined:
		v["message"] = "The user declined the change; your soul stays as it was."
		if p.Note != "" {
			v["note"] = p.Note
		}
	case Dismissed:
		v["message"] = "The user closed the proposal without saving it; your soul stays as it was."
	case Replaced:
		v["message"] = "A newer proposal of yours took its place."
	}
	return v
}

func (s *Service) publish(topic, envID, id, teammateID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: topic, EnvironmentID: envID, ID: id, TeammateID: teammateID})
	}
}
