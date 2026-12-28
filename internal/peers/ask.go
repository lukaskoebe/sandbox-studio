package peers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/approvals"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Questions between teammates (docs/teammates.md#questions-between-teammates). An agent's
// `studio ask` writes a question into a chat of the other teammate's, and what that teammate says
// last in the turn comes back into the chat that asked. Both are marked as another agent's: they
// carry none of the user's authority. The user allows each pair once; a teammate whose network
// level is freer than the asker's is asked only with the user's answer to each question, or a
// locked-down teammate would reach through it what it may not itself.

// KindAsk is the card for a question the user is to allow.
const KindAsk = "teammate.ask"

const (
	maxQuestion = 8000  // characters
	maxAnswer   = 16000 // bytes of an answer
	// maxOpen is how many questions a chat may have open, and maxPerDay a teammate ask in 24 hours.
	maxOpen   = 3
	maxPerDay = 30
	// maxChain is how many teammates a question passes through: asked, they may ask another.
	maxChain = 3
	// answerWithin is when a question nobody answered ends.
	answerWithin = 24 * time.Hour
	// deniedFor is how long the user's no to a pair stands.
	deniedFor = 24 * time.Hour
	// lostAfter is when a question that is in no turn of an idle chat is taken for lost, as a
	// queue is when Studio restarts.
	lostAfter = 10 * time.Minute
	keepAsks  = 30 * 24 * time.Hour
	// retryEvery is how soon a message that couldn't be written is tried again, twice as long
	// each time up to retryMost: each try may use one of the teammate's turns of the day.
	retryEvery = time.Minute
	retryMost  = time.Hour
)

// Messenger writes questions and answers into chats, after the turn that runs, starting the
// computer if it is off. Each starts a turn without the user, which counts toward its teammate's
// turns of the day.
type Messenger interface {
	// Ask writes a question into chatID, or a new chat called title on the computer.
	Ask(ctx context.Context, env, sandboxID, chatID, title, text string, from chat.FromPeer) (string, error)
	// Tell writes an answer. It may wait in the chat's queue, which is gone when Studio stops:
	// sent is called once it is in a turn, or the user took it off.
	Tell(ctx context.Context, env, chatID, text string, from chat.FromPeer, sent func()) error
}

// AskPayload is what a teammate.ask card shows.
type AskPayload struct {
	AskID      string `json:"askId"`
	FromID     string `json:"fromId"`
	From       string `json:"from" doc:"The teammate that asks"`
	ToID       string `json:"toId"`
	To         string `json:"to" doc:"The teammate it asks"`
	ToRole     string `json:"toRole,omitempty"`
	Question   string `json:"question"`
	ChatID     string `json:"chatId" doc:"The chat that asks"`
	Chat       string `json:"chat" doc:"Its title"`
	Computer   string `json:"computer"`
	Each       bool   `json:"each,omitempty" doc:"Allow lets this one question through: the other teammate's network level is freer, so each asks"`
	FromLevel  string `json:"fromLevel,omitempty" doc:"With each: the asking teammate's network level"`
	ToLevel    string `json:"toLevel,omitempty" doc:"With each: the other's"`
	Remembered bool   `json:"remembered,omitempty" doc:"The user's Allow lets the teammate ask the other from now on"`
	Note       string `json:"note,omitempty" doc:"The user's note on denying it"`
}

// ReadAsk decodes a teammate.ask card.
func ReadAsk(a store.Approval) (*AskPayload, error) {
	var p AskPayload
	if err := json.Unmarshal(a.Payload, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// SetMessenger gives the service what writes into chats, once the API server is up.
func (s *Service) SetMessenger(m Messenger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messenger = m
}

// Wait waits for the messages under way.
func (s *Service) Wait() { s.wg.Wait() }

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// askable is a teammate the caller could ask.
type askable struct {
	Teammate string `json:"teammate"`
	Role     string `json:"role,omitempty"`
	Allowed  string `json:"allowed"`
}

type openAsk struct {
	Teammate string `json:"teammate"`
	Question string `json:"question"`
	State    string `json:"state"`
	Asked    string `json:"asked"`
}

type askOut struct {
	Status    string    `json:"status,omitempty"`
	Approval  string    `json:"approval,omitempty"`
	Message   string    `json:"message"`
	Teammates []askable `json:"teammates,omitempty"`
	Open      []openAsk `json:"open,omitempty"`
}

// ask is ask_teammate.
func (s *Service) ask(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in struct {
		Teammate string `json:"teammate"`
		Question string `json:"question"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, integrations.ToolError("bad arguments: %v", err)
		}
	}
	self, chatID, err := s.caller(ctx, sb)
	if err != nil {
		return nil, err
	}
	env := sb.EnvironmentID
	mates, err := s.Store.Teammates(ctx, env)
	if err != nil {
		return nil, err
	}
	in.Teammate, in.Question = strings.TrimSpace(in.Teammate), strings.TrimSpace(in.Question)
	var from, to store.Teammate
	var names []string
	for _, t := range mates {
		switch {
		case t.ID == self:
			from = t
		case t.ID == in.Teammate || strings.EqualFold(t.Name, in.Teammate):
			to = t
		}
		if t.ID != self {
			names = append(names, t.Name)
		}
	}
	if in.Teammate == "" && in.Question == "" {
		return s.askables(ctx, env, from, chatID, mates)
	}
	switch {
	case strings.EqualFold(from.Name, in.Teammate):
		return nil, integrations.ToolError("that's you: `studio chats` shows what your other chats do")
	case to.ID == "" && len(names) == 0:
		return nil, integrations.ToolError("there is no other teammate here")
	case to.ID == "":
		return nil, integrations.ToolError("no teammate is called %q; there are %s", in.Teammate, strings.Join(names, ", "))
	case in.Question == "":
		return nil, integrations.ToolError("what do you want to ask %s? `studio ask %q \"<question>\"`", to.Name, to.Name)
	case utf8.RuneCountInString(in.Question) > maxQuestion:
		return nil, integrations.ToolError("the question is %d characters long; it may be %d", utf8.RuneCountInString(in.Question), maxQuestion)
	case chatID == "":
		return nil, integrations.ToolError("the answer goes into the chat that asks, and this call came from none (a terminal, or a command outside one)")
	}
	c, err := s.Store.Chat(ctx, env, chatID)
	if err != nil {
		return nil, err
	}
	if c.State == store.ChatTerminal {
		return nil, integrations.ToolError("this chat runs in a terminal, where Studio can't write the answer")
	}
	if _, err := s.Store.TeammateSandbox(ctx, env, to.ID); errors.Is(err, store.ErrNotFound) {
		return nil, integrations.ToolError("%s has no computer to work on", to.Name)
	} else if err != nil {
		return nil, err
	}
	parent, err := s.mayAsk(ctx, from, to, c)
	if err != nil {
		return nil, err
	}

	a := store.Ask{ID: store.NewID(), EnvironmentID: env, FromTeammate: from.ID, FromChat: c.ID, ToTeammate: to.ID, ParentID: parent,
		Question: in.Question, State: store.AskQueued, CreatedAt: s.now()}
	allowed, fromLevel, toLevel, err := s.allowed(ctx, from, to)
	if err != nil {
		return nil, err
	}
	if allowed {
		if err := s.Store.CreateAsk(ctx, a); err != nil {
			return nil, err
		}
		s.later(a.ID)
		return askOut{Status: "sent", Message: fmt.Sprintf("%s gets your question, after a turn of its own that may run. Studio writes the answer into this chat as a message: "+
			"go on with other work or end your turn, and don't ask again.", to.Name)}, nil
	}
	p := AskPayload{AskID: a.ID, FromID: from.ID, From: from.Name, ToID: to.ID, To: to.Name, ToRole: to.Role, Question: in.Question,
		ChatID: c.ID, Chat: cmp.Or(c.Title, "New chat"), Computer: sb.Name}
	if freer(fromLevel, toLevel) {
		p.Each, p.FromLevel, p.ToLevel = true, fromLevel, toLevel
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	asks := approvals.Asks(ctx, s.Store, s.Presence, approvals.From{Environment: env, Sandbox: sb.ID, Chat: c.ID})
	card, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: env, SandboxID: sb.ID, Kind: KindAsk, Subject: "question " + a.ID, Payload: raw,
		Alone: asks == approvals.Alone})
	if err != nil {
		return nil, err
	}
	a.State, a.ApprovalID = store.AskWaiting, card.ID
	if err := s.Store.CreateAsk(ctx, a); err != nil {
		return nil, err
	}
	if created {
		s.publishCard(card)
	}
	s.later(a.ID) // the card may be decided by now
	msg := fmt.Sprintf("The user is asked whether you may ask %s. Once they say yes, %s gets your question, and Studio writes the answer into this chat as a message; "+
		"it says so too if they say no. Go on with other work or end your turn, and don't ask again.", to.Name, to.Name)
	if asks != approvals.Ask {
		msg = asks.Refusal("Asking " + to.Name)
	}
	return askOut{Status: "awaiting approval", Approval: card.ID, Message: msg}, nil
}

// mayAsk checks the limits that keep agents from asking each other in circles, and returns the
// question the chat itself answers, if it does.
func (s *Service) mayAsk(ctx context.Context, from, to store.Teammate, c store.Chat) (parent string, err error) {
	// Back as far as they are kept: a card may wait for days.
	asked, err := s.Store.AsksFrom(ctx, from.ID, s.now().Add(-keepAsks))
	if err != nil {
		return "", err
	}
	open, today, denied := 0, 0, false
	for _, a := range asked {
		if s.now().Sub(a.CreatedAt) < 24*time.Hour {
			today++
		}
		live := a.State == store.AskWaiting || a.State == store.AskQueued || a.State == store.AskSent
		if live && a.FromChat == c.ID {
			open++
		}
		if a.State == store.AskWaiting && a.ToTeammate == to.ID {
			return "", integrations.ToolError("the user hasn't answered yet whether you may ask %s (`studio wait %s` waits for it)", to.Name, a.ApprovalID)
		}
		if a.ToTeammate == to.ID && a.State == store.AskDenied && s.now().Sub(a.EndedAt) < deniedFor {
			denied = true
		}
	}
	pairs, err := s.Store.AskPairs(ctx, from.EnvironmentID)
	if err != nil {
		return "", err
	}
	for _, p := range pairs {
		if p.FromTeammate == from.ID && p.ToTeammate == to.ID {
			denied = false // allowed since
		}
	}
	switch {
	case denied:
		return "", integrations.ToolError("the user said no when you wanted to ask %s in the last day: do without, or tell the user what you need from it", to.Name)
	case open >= maxOpen:
		return "", integrations.ToolError("this chat has %d questions open already; wait for their answers", open)
	case today >= maxPerDay:
		return "", integrations.ToolError("you asked other teammates %d questions in 24 hours, the most you may; tell the user what you still need", today)
	}
	// A question passed on: not back to a teammate that waits for this answer, nor far.
	at, err := s.Store.AskOfChat(ctx, c.ID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if at.State != store.AskSent { // answered: the chat's turns since are its own
		return "", nil
	}
	parent = at.ID
	for n := 1; ; n++ {
		if at.FromTeammate == to.ID && at.State == store.AskSent {
			return "", integrations.ToolError("this chat answers a question that came from %s: put what you need to know in your answer, and it can ask again", to.Name)
		}
		if n >= maxChain {
			return "", integrations.ToolError("this question went through %d teammates already: answer with what you know, and say what is missing", n)
		}
		if at.ParentID == "" {
			return parent, nil
		}
		if at, err = s.Store.Ask(ctx, at.ParentID); errors.Is(err, store.ErrNotFound) {
			return parent, nil
		} else if err != nil {
			return "", err
		}
	}
}

// allowed reports whether from may ask to without a card: the user allowed the pair, and to's
// network level isn't freer than from's. It returns both levels.
func (s *Service) allowed(ctx context.Context, from, to store.Teammate) (ok bool, fromLevel, toLevel string, err error) {
	if s.Level != nil {
		if fromLevel, err = s.Level(ctx, from.EnvironmentID, from.ID); err != nil {
			return false, "", "", err
		}
		if toLevel, err = s.Level(ctx, to.EnvironmentID, to.ID); err != nil {
			return false, "", "", err
		}
	}
	if freer(fromLevel, toLevel) {
		return false, fromLevel, toLevel, nil
	}
	pairs, err := s.Store.AskPairs(ctx, from.EnvironmentID)
	for _, p := range pairs {
		ok = ok || p.FromTeammate == from.ID && p.ToTeammate == to.ID
	}
	return ok, fromLevel, toLevel, err
}

// freer reports whether network level b lets more through than a.
func freer(a, b string) bool {
	rank := map[string]int{store.LevelLocked: 0, store.LevelGuarded: 1, store.LevelAssisted: 2, store.LevelOpen: 3}
	return rank[b] > rank[a]
}

// askables answers ask_teammate without arguments.
func (s *Service) askables(ctx context.Context, env string, from store.Teammate, chatID string, mates []store.Teammate) (any, error) {
	out := askOut{Message: "`studio ask <teammate> \"<question>\"` asks one; its answer comes into this chat as a message."}
	names := map[string]string{}
	for _, t := range mates {
		if names[t.ID] = t.Name; t.ID == from.ID {
			continue
		}
		v := askable{Teammate: t.Name, Role: cut(t.Role, 300), Allowed: "once the user says yes"}
		if _, err := s.Store.TeammateSandbox(ctx, env, t.ID); err != nil {
			v.Allowed = "no: it has no computer"
		} else if ok, a, b, err := s.allowed(ctx, from, t); err != nil {
			return nil, err
		} else if ok {
			v.Allowed = "yes"
		} else if freer(a, b) {
			v.Allowed = "each question once the user says yes"
		}
		out.Teammates = append(out.Teammates, v)
	}
	if len(out.Teammates) == 0 {
		out.Message = "There is no other teammate here."
	}
	recent, err := s.Store.AsksFrom(ctx, from.ID, s.now().Add(-answerWithin-time.Hour))
	if err != nil {
		return nil, err
	}
	states := map[string]string{store.AskWaiting: "waits for the user's yes", store.AskQueued: "on its way", store.AskSent: "asked"}
	for _, a := range recent {
		if state := states[a.State]; state != "" && a.FromChat == chatID && chatID != "" {
			out.Open = append(out.Open, openAsk{Teammate: names[a.ToTeammate], Question: cut(a.Question, maxAsked), State: state, Asked: agentcall.ClockAt(a.CreatedAt, s.now())})
		}
	}
	return out, nil
}

// decide answers a teammate.ask card. Allow keeps the pair, unless each of its questions asks.
func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	p, err := ReadAsk(a)
	if err != nil {
		return fmt.Errorf("%s card: %w", KindAsk, err)
	}
	status := store.StatusDismissed
	switch d.Action {
	case integrations.Allow:
		status = store.StatusApproved
		// As the levels are now: one may have changed since the card was made.
		from, err := s.Store.Teammate(ctx, a.EnvironmentID, p.FromID)
		if err != nil {
			return err
		}
		to, err := s.Store.Teammate(ctx, a.EnvironmentID, p.ToID)
		if err != nil {
			return err
		}
		_, x, y, err := s.allowed(ctx, from, to)
		if err != nil {
			return err
		}
		p.Remembered = !p.Each && !freer(x, y)
	case integrations.Deny:
		status, p.Note = store.StatusDenied, strings.TrimSpace(d.Note)
	case integrations.Dismiss:
	default:
		return fmt.Errorf("%w: %s", integrations.ErrAction, d.Action)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.Store.DecideApprovalPayload(ctx, a.EnvironmentID, a.ID, status, raw); err != nil {
		return err
	}
	if p.Remembered {
		if err := s.Store.AllowAskPair(ctx, a.EnvironmentID, p.FromID, p.ToID); err != nil {
			return err
		}
	}
	s.publishCard(a)
	s.Waiters.Changed(a.ID)
	s.later(p.AskID)
	return nil
}

func (s *Service) outcome(_ context.Context, a store.Approval) (map[string]any, bool, error) {
	p, err := ReadAsk(a)
	if err != nil || a.Status == store.StatusPending {
		return nil, false, err
	}
	out := map[string]any{"status": a.Status}
	switch a.Status {
	case store.StatusApproved:
		out["message"] = fmt.Sprintf("The user said yes: %s gets your question, and its answer comes into your chat as a message.", p.To)
	default:
		out["message"] = fmt.Sprintf("%s wasn't asked. %s", p.To, refusal(a.Status, p))
	}
	return out, true, nil
}

// refusal is what the asking chat reads of a card the user didn't allow.
func refusal(status string, p *AskPayload) string {
	if status != store.StatusDenied {
		return "The user closed the request without an answer."
	}
	if p.Note != "" {
		return "The user said no: " + p.Note
	}
	return "The user said no."
}

func (s *Service) publishCard(a store.Approval) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: a.EnvironmentID, ID: a.ID, SandboxID: a.SandboxID})
	}
}

// TurnEnded is told that a turn of a chat ended (chat.Service.OnTurnEnd): it may have answered a
// question.
func (s *Service) TurnEnded(c store.Chat) {
	if a, err := s.Store.AskOfChat(context.Background(), c.ID); err == nil && !a.Told {
		s.later(a.ID)
	}
}

// later takes a question further in the background.
func (s *Service) later(id string) {
	s.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute) // a computer may start, behind a turn
		defer cancel()
		s.step(ctx, id)
	})
}

// sweep takes every open question further: after a restart of Studio, and those a message
// couldn't be written for.
func (s *Service) sweep(ctx context.Context) error {
	list, err := s.Store.OpenAsks(ctx)
	if err != nil {
		return err
	}
	for _, a := range list {
		s.later(a.ID)
	}
	return nil
}

// step takes one question as far as it goes now, one step at a time for each.
func (s *Service) step(ctx context.Context, id string) {
	s.mu.Lock()
	if s.busy == nil {
		s.busy, s.again = map[string]bool{}, map[string]bool{}
	}
	if s.busy[id] {
		s.again[id] = true
		s.mu.Unlock()
		return
	}
	s.busy[id] = true
	m := s.messenger
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, id)
		again := s.again[id]
		delete(s.again, id)
		s.mu.Unlock()
		if again {
			s.later(id)
		}
	}()
	if m == nil {
		return // the API server isn't up yet: the sweep comes back to it
	}
	for range 6 { // there are no more states than that
		a, err := s.Store.Ask(ctx, id)
		if err != nil || a.Told {
			return
		}
		next := a
		switch a.State {
		case store.AskWaiting:
			next, err = s.answered(ctx, a)
		case store.AskQueued:
			next, err = s.send(ctx, m, a)
		case store.AskSent:
			next, err = s.settle(ctx, a)
		default:
			s.tell(ctx, m, a)
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				s.log().Warn("peers: a question between teammates", "ask", a.ID, "state", a.State, "err", err)
			}
			return
		}
		if next.State == a.State {
			return
		}
		// What was done is kept even when the time to do it just ran out.
		keep, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		ok, err := s.Store.MoveAsk(keep, a.State, next)
		cancel()
		if err != nil {
			s.log().Warn("peers: keeping where a question is", "ask", a.ID, "state", next.State, "err", err)
			return
		}
		s.mu.Lock()
		delete(s.wrote, id)
		s.mu.Unlock()
		if !ok {
			return
		}
	}
}

// answered takes a question whose card the user answered further.
func (s *Service) answered(ctx context.Context, a store.Ask) (store.Ask, error) {
	card, err := s.Store.Approval(ctx, a.EnvironmentID, a.ApprovalID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		a.State, a.Answer, a.EndedAt = store.AskFailed, "The request for the user's answer is gone.", s.now()
		return a, nil
	case err != nil || card.Status == store.StatusPending:
		return a, err
	case card.Status == store.StatusApproved:
		a.State = store.AskQueued
		return a, nil
	}
	p, err := ReadAsk(card)
	if err != nil {
		return a, err
	}
	a.State, a.Answer, a.EndedAt = store.AskFailed, refusal(card.Status, p), s.now()
	if card.Status == store.StatusDenied {
		a.State = store.AskDenied
	}
	return a, nil
}

func (s *Service) send(ctx context.Context, m Messenger, a store.Ask) (store.Ask, error) {
	fail := func(why string) (store.Ask, error) {
		a.State, a.Answer, a.EndedAt = store.AskFailed, why, s.now()
		return a, nil
	}
	from, err := s.Store.Teammate(ctx, a.EnvironmentID, a.FromTeammate)
	if err != nil {
		return a, err
	}
	to, err := s.Store.Teammate(ctx, a.EnvironmentID, a.ToTeammate)
	if err != nil {
		return a, err
	}
	if s.held(a.ID) {
		return a, nil
	}
	// It may have been written already, and only that it was isn't kept yet.
	s.mu.Lock()
	chatID := s.wrote[a.ID]
	s.mu.Unlock()
	if chatID == "" {
		if chatID, err = s.Store.AskedChat(ctx, a); err != nil && !errors.Is(err, store.ErrNotFound) {
			return a, err
		}
	}
	if chatID != "" {
		a.State, a.ToChat, a.SentAt = store.AskSent, chatID, s.now()
		return a, nil
	}
	sb, err := s.Store.TeammateSandbox(ctx, a.EnvironmentID, a.ToTeammate)
	if errors.Is(err, store.ErrNotFound) {
		return fail("It has no computer to work on.")
	}
	if err != nil {
		return a, err
	}
	// A follow-up goes where the chat's last question to this teammate went, if that chat can go on.
	asked, err := s.Store.AsksFrom(ctx, a.FromTeammate, s.now().Add(-keepAsks))
	if err != nil {
		return a, err
	}
	for _, b := range asked {
		if b.FromChat == a.FromChat && b.ToTeammate == a.ToTeammate && b.ToChat != "" {
			if c, err := s.Store.Chat(ctx, a.EnvironmentID, b.ToChat); err == nil && c.State != store.ChatTerminal && c.State != store.ChatOrphaned &&
				c.TeammateID == to.ID && c.Harness == to.Harness && c.HarnessID == "" {
				chatID = c.ID
			}
			break
		}
	}
	chatID, err = m.Ask(ctx, a.EnvironmentID, sb.ID, chatID, "Questions from "+from.Name, a.Question,
		chat.FromPeer{ID: a.ID, Event: "question", Teammate: from.Name, ChatID: a.FromChat})
	if err != nil {
		if s.now().Sub(a.CreatedAt) > answerWithin {
			return fail("Studio couldn't hand it the question in a day: " + err.Error())
		}
		s.hold(a.ID)
		return a, err
	}
	s.written(a.ID)
	s.mu.Lock()
	if s.wrote == nil {
		s.wrote = map[string]string{}
	}
	s.wrote[a.ID] = chatID
	s.mu.Unlock()
	a.State, a.ToChat, a.SentAt = store.AskSent, chatID, s.now()
	return a, nil
}

// settle looks whether the turn a question is in ended.
func (s *Service) settle(ctx context.Context, a store.Ask) (store.Ask, error) {
	fail := func(why string) (store.Ask, error) {
		a.State, a.Answer, a.EndedAt = store.AskFailed, why, s.now()
		return a, nil
	}
	c, err := s.Store.Chat(ctx, a.EnvironmentID, a.ToChat)
	if errors.Is(err, store.ErrNotFound) {
		return fail("The chat that had the question was deleted.")
	}
	if err != nil {
		return a, err
	}
	turn, answer, err := s.Store.AskTurn(ctx, a.ToChat, a.ID)
	since := s.now().Sub(a.SentAt)
	switch {
	case errors.Is(err, store.ErrNotFound):
		if since > lostAfter && c.State != store.ChatRunning || since > answerWithin {
			return fail("The question didn't reach it. Ask again if you still need the answer.")
		}
		return a, nil
	case err != nil:
		return a, err
	case turn.EndedAt == nil:
		if since > answerWithin {
			return fail("It didn't answer in a day.")
		}
		return a, nil
	case strings.TrimSpace(answer) == "":
		return fail("Its turn ended without an answer" + stopped(turn.StopReason) + ".")
	case stopped(turn.StopReason) != "":
		return fail("Its turn ended before it was done" + stopped(turn.StopReason) + ". The last it wrote:\n\n" + cut(answer, maxAnswer))
	}
	a.State, a.Answer, a.EndedAt = store.AskAnswered, cut(answer, maxAnswer), s.now()
	return a, nil
}

func stopped(reason string) string {
	if reason == "" || reason == "end_turn" {
		return ""
	}
	return " (" + strings.ReplaceAll(reason, "_", " ") + ")"
}

// tell writes a question's answer, or why there is none, into the chat that asked.
func (s *Service) tell(ctx context.Context, m Messenger, a store.Ask) {
	if s.held(a.ID) || !s.telling(a.ID, true) {
		return
	}
	// It may have gone between the read in step and the mark.
	if cur, err := s.Store.Ask(ctx, a.ID); err != nil || cur.Told {
		s.telling(a.ID, false)
		return
	}
	to, err := s.Store.Teammate(ctx, a.EnvironmentID, a.ToTeammate)
	if err != nil {
		s.telling(a.ID, false)
		return
	}
	told := func() {
		s.written(a.ID)
		if err := s.Store.AskTold(context.WithoutCancel(ctx), a.ID); err != nil {
			s.log().Warn("peers: recording an answer", "ask", a.ID, "err", err)
		}
		s.telling(a.ID, false)
	}
	from := chat.FromPeer{ID: a.ID, Event: "answer", Teammate: to.Name, ChatID: a.ToChat}
	text := a.Answer
	if a.State != store.AskAnswered {
		from.Event = "none"
		text = fmt.Sprintf("No answer from %s to “%s”. %s", to.Name, cut(a.Question, 200), a.Answer)
	}
	err = m.Tell(ctx, a.EnvironmentID, a.FromChat, text, from, told)
	switch {
	case err == nil: // told once it is in a turn
	case !errors.Is(err, store.ErrNotFound) && s.now().Sub(a.EndedAt) < answerWithin:
		s.log().Warn("peers: writing an answer into the chat that asked", "ask", a.ID, "chat", a.FromChat, "err", err)
		s.hold(a.ID)
		s.telling(a.ID, false)
	default:
		told() // nothing can tell it
	}
}

// telling marks that an answer is on its way into its chat, so that it goes once: false when it
// is already. With on false it no longer is.
func (s *Service) telling(id string, on bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !on {
		delete(s.told, id)
		return true
	}
	if s.told[id] {
		return false
	}
	if s.told == nil {
		s.told = map[string]bool{}
	}
	s.told[id] = true
	return true
}

// hold keeps a question whose message couldn't be written from being tried at every turn.
func (s *Service) hold(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tries == nil {
		s.tries = map[string]retry{}
	}
	wait := min(max(retryEvery, 2*s.tries[id].wait), retryMost)
	s.tries[id] = retry{s.now().Add(wait), wait}
}

// written forgets the tries of a message that went.
func (s *Service) written(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tries, id)
}

func (s *Service) held(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now().Before(s.tries[id].at)
}

// retry is when a message that couldn't be written is tried again.
type retry struct {
	at   time.Time
	wait time.Duration
}

// GrantSources are the pairs the user allowed (docs/approvals.md#standing-answers).
func (s *Service) GrantSources() []approvals.Source { return []approvals.Source{askGrants{s}} }

type askGrants struct{ s *Service }

func (askGrants) GrantSource() string { return "teammate-ask" }

func (g askGrants) Grants(ctx context.Context, envID string) ([]approvals.Grant, error) {
	pairs, err := g.s.Store.AskPairs(ctx, envID)
	if err != nil || len(pairs) == 0 {
		return nil, err
	}
	mates, err := g.s.Store.Teammates(ctx, envID)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, t := range mates {
		names[t.ID] = t.Name
	}
	var out []approvals.Grant
	for _, p := range pairs {
		out = append(out, approvals.Grant{ID: p.FromTeammate + "." + p.ToTeammate, Kind: KindAsk, Effect: store.ActionAllow, What: "asking " + names[p.ToTeammate],
			Scope: "teammate", TeammateID: p.FromTeammate, Lifetime: approvals.Always, Origin: store.OriginApproval, CreatedAt: &p.CreatedAt})
	}
	return out, nil
}

func (g askGrants) RevokeGrant(ctx context.Context, envID, id string) error {
	from, to, ok := strings.Cut(id, ".")
	if !ok {
		return store.ErrNotFound
	}
	return g.s.Store.RemoveAskPair(ctx, envID, from, to)
}
