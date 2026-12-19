// Package nextstep lets a teammate's agent set the next step of its chat with `studio next`
// (docs/teammates.md#on-its-own). What becomes of the step is the user's choice, per teammate:
// off refuses it; suggests raises a card marked Proposed, whose Apply starts the step as a turn of
// that chat; acts starts it once the running turn ended, up to so many a day. A step that acts
// can't start, because the own turns are used up, it repeats the last one, or the turn before it
// didn't end well, becomes a card too.
//
// It starts turns and nothing else. What those turns may do is the gates' matter: in a turn nobody
// started they refuse at once what nothing allows (approvals.Asks).
package nextstep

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
	"unicode"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Kind is the card of a proposed next step.
const Kind = "chat.next"

const (
	// MaxTitle and MaxBrief bound a step, in characters.
	MaxTitle = 120
	MaxBrief = 2000
	// MaxPerHour is how many steps a chat's agent may propose in an hour, each taking the place of
	// the one waiting; maxActsPerHour is that for a teammate that acts, whose turns of the day
	// bound what starts.
	MaxPerHour     = 5
	maxActsPerHour = 30
	// MaxOwnTurns bounds the own turns a day the user may set.
	MaxOwnTurns = 100
	// keepClosed is how many of a chat's closed cards stay, for Activity.
	keepClosed = 10
	// keepFor is how long steps that ended are kept.
	keepFor = 7 * 24 * time.Hour
	// sendFor bounds starting a step: its computer may have to start.
	sendFor = 20 * time.Minute
)

// What became of a card, in its payload's state.
const (
	Applied   = "applied"
	Declined  = "declined"
	Dismissed = "dismissed"
	// Off: the user took the level back.
	Off = "off"
)

// ProposedStep is what a step's card shows, and once decided, what became of it.
type ProposedStep struct {
	StepID       string `json:"stepId"`
	TeammateID   string `json:"teammateId"`
	TeammateName string `json:"teammateName"`
	SandboxID    string `json:"sandboxId"`
	SandboxName  string `json:"sandboxName"`
	ChatID       string `json:"chatId" doc:"The chat the step is a turn of"`
	ChatTitle    string `json:"chatTitle,omitempty"`
	Title        string `json:"title" doc:"The step in a line, in the agent's words"`
	Brief        string `json:"brief,omitempty" doc:"What to do and when it is done, in the agent's words"`
	Why          string `json:"why,omitempty" doc:"At acts: why it is proposed instead of started, such as the own turns of the day being used up"`
	State        string `json:"state,omitempty" enum:"applied,declined,dismissed,off,replaced" doc:"Empty while it waits; off: the user turned working on its own off"`
	Note         string `json:"note,omitempty" doc:"The user's note on declining it"`
}

// Read decodes a card's payload.
func Read(a store.Approval) (ProposedStep, error) {
	var p ProposedStep
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return p, fmt.Errorf("next step %s: %w", a.ID, err)
	}
	return p, nil
}

// ErrLevel refuses to start a step by itself: the user took acts back since it was set.
var ErrLevel = errors.New("the teammate doesn't act on its own any more")

// Messenger starts turns in chats: after the one that runs, starting the computer if it is off.
type Messenger interface {
	// SendNext writes a step into its chat.
	SendNext(ctx context.Context, env, chatID, text string, from chat.FromNext) error
	// SendNote writes the user's note on declining a step into its chat.
	SendNote(ctx context.Context, env, chatID, text string, from chat.FromSuggestion) error
	// UnqueueNext takes the steps nobody started that still wait for a turn of a teammate's to end
	// off its chats' queues.
	UnqueueNext(ctx context.Context, env, teammateID string) []chat.FromNext
}

// Service sets, starts and settles next steps.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// Budget counts a step's turn toward its teammate's turns of the day, and its week.
	Budget budget.Spender
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu        sync.Mutex // guards what follows
	messenger Messenger
	busy      map[string]bool // steps whose turn just ended, on their way

	starting sync.Mutex // one step at a time is counted against its teammate's own turns
	wg       sync.WaitGroup
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "nextstep" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{{Def: agentcall.NextTool, Handle: s.next}}
}

func (s *Service) Jobs() []integrations.Job {
	return []integrations.Job{
		{Name: "settle next steps", Every: 30 * time.Second, Run: s.Sweep},
		{Name: "prune next steps", Every: 6 * time.Hour, Run: func(ctx context.Context) error {
			return s.Store.PruneNextSteps(ctx, s.now().Add(-keepFor))
		}},
	}
}

// ApprovalKinds: no agent waits on a step's card, so it holds up no scheduled run or check-in.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: Kind, Decide: s.decide, Outcome: s.outcome, NoWait: true, Proposed: s.proposed}}
}

// SetMessenger gives the service what writes into chats, once the API server is up.
func (s *Service) SetMessenger(m Messenger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messenger = m
}

func (s *Service) chats() Messenger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messenger
}

// Wait waits for what is under way, for tests.
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

func (s *Service) publish(envID, id string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: id})
	}
}

// plain is an agent's text without what a page or a terminal would act on: control characters and
// the ones that change its direction. lines keeps its line breaks and tabs.
func plain(text string, lines bool) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case lines && (r == '\n' || r == '\t'):
			return r
		case !lines && unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == utf8.RuneError:
			return -1
		}
		return r
	}, text))
}

// answer is what `studio next` prints.
type answer struct {
	Status   string `json:"status"`
	Step     string `json:"step"`
	Approval string `json:"approval,omitempty"`
	Message  string `json:"message"`
}

// next is `studio next`.
func (s *Service) next(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Title string `json:"title"`
		Brief string `json:"brief"`
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, integrations.ToolError("invalid arguments: %v", err)
	}
	if sb.TeammateID == "" {
		return nil, integrations.ToolError("studio next is for a teammate's chats, and this computer has no teammate")
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return nil, err
	}
	if tm.OnItsOwn != store.OwnSuggests && tm.OnItsOwn != store.OwnActs {
		return nil, integrations.ToolError("the user hasn't turned this on: nothing was set. It is \"On its own\" in your settings in Studio, and theirs to choose. " +
			"End your turn and say in it what you would do next")
	}
	chatID := agentproto.CallerChat(ctx)
	if chatID == "" {
		return nil, integrations.ToolError("studio next sets the next turn of the chat that calls it, and this call came from no chat Studio runs " +
			"(a terminal, or a command outside one)")
	}
	c, err := s.Store.Chat(ctx, sb.EnvironmentID, chatID)
	if errors.Is(err, store.ErrNotFound) || err == nil && c.SandboxID != sb.ID {
		return nil, integrations.ToolError("this computer has no chat %q", chatID)
	}
	if err != nil {
		return nil, err
	}
	if c.State == store.ChatTerminal {
		return nil, integrations.ToolError("this chat runs in a terminal, where Studio can't start a turn")
	}
	in.Title, in.Brief = strings.Join(strings.Fields(plain(in.Title, false)), " "), plain(in.Brief, true)
	switch {
	case in.Title == "":
		return nil, integrations.ToolError("say what the next step is: studio next \"<what>\" [--brief \"<how, and when it is done>\"]")
	case utf8.RuneCountInString(in.Title) > MaxTitle:
		return nil, integrations.ToolError("the step is longer than %d characters: say it in a line, and the rest in --brief", MaxTitle)
	case utf8.RuneCountInString(in.Brief) > MaxBrief:
		return nil, integrations.ToolError("the brief is longer than %d characters", MaxBrief)
	}
	limit := MaxPerHour
	if tm.OnItsOwn == store.OwnActs {
		limit = maxActsPerHour
	}
	if n, err := s.Store.CountNextSteps(ctx, c.ID, s.now().Add(-time.Hour)); err != nil {
		return nil, err
	} else if n >= limit {
		return nil, integrations.ToolError("you set %d steps in this chat in the last hour, the most there may be: leave the one waiting, or end your turn and say what you would do next", n)
	}
	n := store.NextStep{ID: store.NewID(), EnvironmentID: c.EnvironmentID, TeammateID: tm.ID, SandboxID: sb.ID, ChatID: c.ID,
		Title: in.Title, Brief: in.Brief, State: store.StepProposed, CreatedAt: s.now()}
	used := 0
	if tm.OnItsOwn == store.OwnActs {
		if used, err = s.Used(ctx, tm.ID); err != nil {
			return nil, err
		}
		if n.Reason, err = s.holds(ctx, tm, n, used); err != nil {
			return nil, err
		}
		if n.Reason == "" && c.State != store.ChatRunning {
			n.Reason = "No turn was running in its chat."
		}
		if n.Reason == "" {
			n.State = store.StepQueued
		}
	}
	replaced, err := s.Store.AddNextStep(ctx, n)
	if err != nil {
		return nil, err
	}
	if n.State == store.StepQueued {
		if replaced != nil {
			s.closeCard(ctx, *replaced, store.ApprovalReplaced)
		}
		return answer{Status: "queued", Step: n.Title, Message: fmt.Sprintf("Studio starts it as a turn of its own in this chat once this turn ends "+
			"(it has used %d of its %d own turns today). End your turn now, unless you have more to do in it. Nobody is there in that turn: "+
			"what the user hasn't allowed yet is refused at once and recorded for them.", used, tm.OwnTurns)}, nil
	}
	a, err := s.propose(ctx, n)
	if err != nil {
		return nil, err
	}
	msg := "The user sees it marked Proposed, and starts or declines it; nothing runs until they do. Don't wait for it, and don't start on it: end your turn. "
	if n.Reason != "" {
		msg = n.Reason + " " + msg
	}
	return answer{Status: "proposed", Step: n.Title, Approval: a.ID, Message: msg +
		"A note they decline it with comes to this chat; `studio wait " + a.ID + "` says what became of it."}, nil
}

// Used is how many steps of its own a teammate started today.
func (s *Service) Used(ctx context.Context, teammateID string) (int, error) {
	d, err := s.Store.TeammateTurnDay(ctx, teammateID, budget.Day(s.now()))
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return d.Kinds[budget.Next], err
}

// holds says why a step isn't started by itself at acts, or "": the own turns of the day are used
// up, or it repeats the last one of its chat.
func (s *Service) holds(ctx context.Context, tm store.Teammate, n store.NextStep, used int) (string, error) {
	if used >= tm.OwnTurns {
		return fmt.Sprintf("%s used its %s today.", tm.Name, ownTurns(tm.OwnTurns)), nil
	}
	last, err := s.Store.LastOwnStep(ctx, n.ChatID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if err == nil && last.ID != n.ID && same(last, n) {
		return "It is the step it took before.", nil
	}
	return "", nil
}

func ownTurns(n int) string {
	if n == 1 {
		return "1 own turn"
	}
	return fmt.Sprintf("%d own turns", n)
}

// same reports whether two steps are one step in other letters: their titles, or their briefs if
// both have one, have the same words.
func same(a, b store.NextStep) bool {
	words := func(t string) string {
		return strings.Join(strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ")
	}
	if words(a.Title) == words(b.Title) {
		return true
	}
	return words(a.Brief) != "" && words(a.Brief) == words(b.Brief)
}

// propose raises the card of a proposed step, in place of its chat's one still waiting.
func (s *Service) propose(ctx context.Context, n store.NextStep) (store.Approval, error) {
	p := ProposedStep{StepID: n.ID, TeammateID: n.TeammateID, SandboxID: n.SandboxID, ChatID: n.ChatID, Title: n.Title, Brief: n.Brief, Why: n.Reason}
	if tm, err := s.Store.Teammate(ctx, n.EnvironmentID, n.TeammateID); err == nil {
		p.TeammateName = tm.Name
	}
	if sb, err := s.Store.Sandbox(ctx, n.EnvironmentID, n.SandboxID); err == nil {
		p.SandboxName = sb.Name
	}
	if c, err := s.Store.Chat(ctx, n.EnvironmentID, n.ChatID); err == nil {
		p.ChatTitle = c.Title
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return store.Approval{}, err
	}
	a, _, err := s.Store.RequestApprovalInstead(ctx, store.Approval{EnvironmentID: n.EnvironmentID, SandboxID: n.SandboxID, Kind: Kind,
		Subject: p.TeammateName + " proposes: " + n.Title, Payload: raw}, store.Instead{Field: "chatId", Value: n.ChatID, Keep: keepClosed})
	if err != nil {
		return a, err
	}
	if err := s.Store.SetNextStepApproval(ctx, n.ID, a.ID); err != nil {
		return a, err
	}
	s.publish(n.EnvironmentID, a.ID)
	return a, nil
}

// toCard turns a step that was to start, or did, into a card, for reason.
func (s *Service) toCard(ctx context.Context, n store.NextStep, reason string) {
	moved, err := s.Store.MoveNextStep(ctx, n.ID, n.State, store.StepProposed, reason, false, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return // replaced or dropped meanwhile
	}
	if err == nil {
		_, err = s.propose(ctx, moved)
	}
	if err != nil {
		s.log().Warn("proposing a next step", "step", n.ID, "chat", n.ChatID, "err", err)
	}
}

// drop ends a step that won't run, and closes its card as state.
func (s *Service) drop(ctx context.Context, n store.NextStep, reason, state string) {
	if _, err := s.Store.MoveNextStep(ctx, n.ID, n.State, store.StepDropped, reason, false, s.now()); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("dropping a next step", "step", n.ID, "err", err)
		}
		return
	}
	s.closeCard(ctx, n, state)
}

// closeCard closes a step's card, if it has one that waits.
func (s *Service) closeCard(ctx context.Context, n store.NextStep, state string) {
	if n.ApprovalID == "" {
		return
	}
	a, err := s.Store.Approval(ctx, n.EnvironmentID, n.ApprovalID)
	if err != nil || a.Status != store.StatusPending {
		return
	}
	s.closeAs(ctx, a, state)
}

func (s *Service) closeAs(ctx context.Context, a store.Approval, state string) {
	p, err := Read(a)
	if err != nil {
		return
	}
	p.State = state
	raw, err := json.Marshal(p)
	if err == nil {
		err = s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, store.StatusDismissed, raw)
	}
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("closing a next step's card", "approval", a.ID, "err", err)
		}
		return
	}
	s.publish(a.EnvironmentID, a.ID)
}

// TurnEnded is told that a turn of a chat ended, before the chat is idle again
// (chat.Service.OnTurnEnd): the step its agent set goes now.
func (s *Service) TurnEnded(c store.Chat, t store.ChatTurn) {
	ctx, cancel := context.WithTimeout(context.Background(), sendFor)
	list, err := s.Store.LiveNextSteps(ctx, "", c.ID)
	if err != nil {
		cancel()
		s.log().Warn("looking for a chat's next step", "chat", c.ID, "err", err)
		return
	}
	var n store.NextStep
	for _, x := range list {
		if x.State == store.StepQueued {
			n = x
		}
	}
	if n.ID == "" {
		cancel()
		return
	}
	s.hold(n.ID, true)
	s.wg.Go(func() {
		defer cancel()
		defer s.hold(n.ID, false)
		s.start(ctx, n, t)
	})
}

func (s *Service) hold(id string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy == nil {
		s.busy = map[string]bool{}
	}
	if on {
		s.busy[id] = true
	} else {
		delete(s.busy, id)
	}
}

func (s *Service) isBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy[id]
}

// start starts a queued step after the turn before it, as its teammate may now, or makes it a card.
func (s *Service) start(ctx context.Context, n store.NextStep, before store.ChatTurn) {
	started, ok := s.claim(ctx, n, before)
	if !ok {
		return
	}
	m := s.chats()
	if m == nil {
		s.toCard(ctx, started, "Studio was still starting.")
		return
	}
	err := m.SendNext(ctx, n.EnvironmentID, n.ChatID, text(n), chat.FromNext{ID: n.ID, Title: n.Title})
	if errors.Is(err, ErrLevel) {
		s.level(ctx, started)
		return
	}
	if err != nil {
		s.log().Warn("starting a next step", "step", n.ID, "chat", n.ChatID, "err", err)
		s.toCard(ctx, started, "Studio couldn't start it: "+cut(err.Error(), 300))
		return
	}
	// The user may have changed the level while the computer or the agent started: a step that
	// still waits for its turn is dropped with the others.
	if tm, err := s.Store.Teammate(ctx, n.EnvironmentID, n.TeammateID); err == nil && tm.OnItsOwn != store.OwnActs {
		s.Changed(ctx, n.EnvironmentID, n.TeammateID)
	}
}

// claim checks once more that the step may start by itself, counts its turn and marks it started.
func (s *Service) claim(ctx context.Context, n store.NextStep, before store.ChatTurn) (store.NextStep, bool) {
	s.starting.Lock()
	defer s.starting.Unlock()
	tm, err := s.Store.Teammate(ctx, n.EnvironmentID, n.TeammateID)
	if err != nil {
		s.log().Warn("starting a next step", "step", n.ID, "err", err)
		return n, false
	}
	switch {
	case tm.OnItsOwn == store.OwnOff:
		s.drop(ctx, n, "working on its own was turned off", Off)
		return n, false
	case tm.OnItsOwn != store.OwnActs:
		s.toCard(ctx, n, "")
		return n, false
	case before.StopReason == acp.StopCancelled:
		s.toCard(ctx, n, "The turn before it was stopped.")
		return n, false
	case before.StopReason != acp.StopEndTurn:
		s.toCard(ctx, n, "The turn before it didn't finish.")
		return n, false
	}
	used, err := s.Used(ctx, tm.ID)
	var why string
	if err == nil {
		why, err = s.holds(ctx, tm, n, used)
	}
	if err == nil && why == "" && s.Budget != nil {
		var sb store.Sandbox
		if sb, err = s.Store.Sandbox(ctx, n.EnvironmentID, n.SandboxID); err == nil {
			var v budget.Verdict
			if v, err = s.Budget.Spend(ctx, sb, budget.Next); err == nil && !v.OK {
				why = v.Reason + "."
			}
		}
	}
	if err != nil {
		s.log().Warn("counting a next step's turn", "step", n.ID, "err", err)
		why = "Studio couldn't count its turn."
	}
	if why != "" {
		s.toCard(ctx, n, why)
		return n, false
	}
	started, err := s.Store.MoveNextStep(ctx, n.ID, store.StepQueued, store.StepStarted, "", true, s.now())
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("starting a next step", "step", n.ID, "err", err)
		}
		return n, false
	}
	return started, true
}

// text is a step's message: its title and brief.
func text(n store.NextStep) string {
	if n.Brief == "" {
		return n.Title
	}
	return n.Title + "\n\n" + n.Brief
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Changed settles a teammate's steps after its level changed, wherever it was changed: off drops
// the ones that wait, and suggests makes cards of the ones that were to start.
func (s *Service) Changed(ctx context.Context, envID, teammateID string) {
	tm, err := s.Store.Teammate(ctx, envID, teammateID)
	if err != nil || tm.OnItsOwn == store.OwnActs {
		return
	}
	list, err := s.Store.LiveNextSteps(ctx, teammateID, "")
	if err != nil {
		s.log().Warn("settling a teammate's next steps", "teammate", teammateID, "err", err)
		return
	}
	if m := s.chats(); m != nil {
		for _, f := range m.UnqueueNext(ctx, envID, teammateID) {
			if n, err := s.Store.NextStep(ctx, f.ID); err == nil && n.State == store.StepStarted {
				list = append(list, n)
			}
		}
	}
	for _, n := range list {
		s.level(ctx, n)
	}
}

// level settles a step that waits as its teammate's level says, below acts.
func (s *Service) level(ctx context.Context, n store.NextStep) {
	tm, err := s.Store.Teammate(ctx, n.EnvironmentID, n.TeammateID)
	switch {
	case err != nil:
		s.log().Warn("settling a next step", "step", n.ID, "err", err)
	case tm.OnItsOwn == store.OwnOff:
		s.drop(ctx, n, "working on its own was turned off", Off)
	case n.State != store.StepProposed:
		s.toCard(ctx, n, "")
	}
}

// ChangedIn is Changed for every teammate of an environment, after settings landed from a file.
func (s *Service) ChangedIn(ctx context.Context, envID string) {
	list, err := s.Store.Teammates(ctx, envID)
	if err != nil {
		s.log().Warn("settling next steps", "env", envID, "err", err)
		return
	}
	for _, tm := range list {
		s.Changed(ctx, envID, tm.ID)
	}
}

// Sweep settles what a restart, a deleted chat or a change made elsewhere, such as in the
// teammate's files, left: a step that was to start after a turn that is over becomes a card, one
// of a teammate that is off now ends, and a card whose chat is gone closes.
func (s *Service) Sweep(ctx context.Context) error {
	list, err := s.Store.LiveNextSteps(ctx, "", "")
	if err != nil {
		return err
	}
	for _, n := range list {
		if s.isBusy(n.ID) {
			continue
		}
		tm, err := s.Store.Teammate(ctx, n.EnvironmentID, n.TeammateID)
		if errors.Is(err, store.ErrNotFound) {
			s.drop(ctx, n, "its teammate is gone", Dismissed)
			continue
		}
		if err != nil {
			return err
		}
		if tm.OnItsOwn == store.OwnOff {
			s.drop(ctx, n, "working on its own was turned off", Off)
			continue
		}
		if n.State == store.StepProposed {
			a, err := s.Store.Approval(ctx, n.EnvironmentID, n.ApprovalID)
			switch {
			case errors.Is(err, store.ErrNotFound) && s.now().Sub(n.CreatedAt) > time.Minute:
				if _, err := s.propose(ctx, n); err != nil {
					return err
				}
			case err == nil && a.Status != store.StatusPending:
				s.drop(ctx, n, "its card was closed", Dismissed)
			}
			continue
		}
		c, err := s.Store.Chat(ctx, n.EnvironmentID, n.ChatID)
		if err == nil && (c.State != store.ChatRunning || tm.OnItsOwn != store.OwnActs) && !s.isBusy(n.ID) {
			s.toCard(ctx, n, "The turn before it was interrupted.")
		}
	}
	cards, err := s.Store.ApprovalsByKind(ctx, Kind, store.StatusPending, 500)
	if err != nil {
		return err
	}
	for _, a := range cards {
		p, err := Read(a)
		if err != nil {
			continue
		}
		if _, err := s.Store.NextStep(ctx, p.StepID); errors.Is(err, store.ErrNotFound) {
			s.closeAs(ctx, a, Dismissed)
		}
	}
	return nil
}

// decide settles a step's card: Apply starts it, as the user's turn; deny declines it, and the
// user's note goes to its chat; dismiss closes it.
func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	p, err := Read(a)
	if err != nil {
		return err
	}
	status, state := store.StatusApproved, store.StepStarted
	switch d.Action {
	case integrations.Allow:
		p.State = Applied
		if s.chats() == nil {
			return errors.New("Studio is still starting")
		}
		c, err := s.Store.Chat(ctx, a.EnvironmentID, p.ChatID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return chat.Conflict("the chat of this step was deleted")
		case err != nil:
			return err
		case c.State == store.ChatTerminal:
			return chat.Conflict("the chat is open in the terminal; continue in chat first")
		case c.State == store.ChatOrphaned:
			return chat.Conflict("the agent's session of this chat is gone; start a new chat")
		}
	case integrations.Deny:
		status, state = store.StatusDenied, store.StepDeclined
		p.State, p.Note = Declined, strings.TrimSpace(d.Note)
	case integrations.Dismiss:
		status, state, p.State = store.StatusDismissed, store.StepDropped, Dismissed
	default:
		return fmt.Errorf("%w %q", integrations.ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
		return s.settled(ctx, a, err)
	}
	n, err := s.Store.MoveNextStep(ctx, p.StepID, store.StepProposed, state, "", false, s.now())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	s.publish(a.EnvironmentID, a.ID)
	switch {
	case p.State == Applied && err == nil:
		s.background(func(ctx context.Context, m Messenger) {
			if err := m.SendNext(ctx, n.EnvironmentID, n.ChatID, text(n), chat.FromNext{ID: n.ID, Title: n.Title, Applied: true}); err != nil {
				s.log().Warn("starting an applied next step", "step", n.ID, "chat", n.ChatID, "err", err)
				s.toCard(ctx, n, "You applied it, but Studio couldn't start it: "+cut(err.Error(), 300))
			}
		})
	case p.State == Declined && p.Note != "":
		s.background(func(ctx context.Context, m Messenger) {
			if err := m.SendNote(ctx, a.EnvironmentID, p.ChatID, p.Note, chat.FromSuggestion{ID: a.ID, Title: p.Title, Next: true}); err != nil {
				s.log().Warn("sending a declined next step's note", "approval", a.ID, "chat", p.ChatID, "err", err)
			}
		})
	}
	return nil
}

func (s *Service) background(fn func(ctx context.Context, m Messenger)) {
	m := s.chats()
	if m == nil {
		return
	}
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendFor)
		defer cancel()
		fn(ctx, m)
	})
}

// settled says why a decision found nothing to decide.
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

// outcome is what became of a step's card, for `studio wait`.
func (s *Service) outcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := Read(a)
	if err != nil {
		return nil, false, err
	}
	if p.State == "" {
		return nil, false, nil
	}
	v := map[string]any{"status": p.State, "step": p.Title}
	switch p.State {
	case Applied:
		v["message"] = "The user applied your step: it comes to its chat as a turn of its own."
	case Declined:
		v["message"] = "The user declined your step."
		if p.Note != "" {
			v["note"] = p.Note
		}
	case Off:
		v["message"] = "The user turned off that you work on your own, so the step was dropped."
	case store.ApprovalReplaced:
		v["message"] = "A newer step of yours took its place."
	default:
		v["message"] = "The user closed your step without starting it."
	}
	return v, true, nil
}

// proposed is the frame every proposal's card has. A step changes no configuration, so it names no
// place in the environment file.
func (s *Service) proposed(_ context.Context, a store.Approval) (*approvals.ProposedChange, error) {
	p, err := Read(a)
	if err != nil {
		return nil, err
	}
	return &approvals.ProposedChange{What: "Next step", Verb: approvals.Adds, By: p.TeammateName, On: p.SandboxName}, nil
}
