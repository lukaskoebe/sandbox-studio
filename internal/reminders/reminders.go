// Package reminders keeps the reminders agents set for themselves with `studio remind`: Studio
// writes the note into the same chat once, at its time, as its own message ("Reminder you set
// at 14:05: check the deploy"), never as the user's (docs/design/scheduled-tasks.md#reminders).
//
// It is a timed watch: like an MCP watch's news, a reminder goes after the turn that runs,
// starting the computer if it is off, and counts toward the teammate's turns of the day. A
// chat has one pending reminder at most, between a minute and 7 days ahead; a chat deleted or
// handed to the terminal drops it.
package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lukaskoebe/sandbox-studio/internal/agentcall"
	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/budget"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Kind records what became of a reminder, for Activity: set, then sent, cancelled, dropped
// or failed.
const Kind = "chat.reminder"

// The bounds of a reminder's time, from when it is set, and of its note.
const (
	MinAhead = time.Minute
	MaxAhead = 7 * 24 * time.Hour
	MaxNote  = 1000
)

// The events Activity records of a reminder.
const (
	SetEv = "set"
	// The others are its end states: store.ReminderSent and the rest.
)

// sendFor bounds one delivery: starting the computer and the turn ahead of it.
const sendFor = 20 * time.Minute

// keepFor is how long reminders that ended stay listed.
const keepFor = 7 * 24 * time.Hour

// Messenger writes a reminder into its chat: after the turn that runs, starting the computer if
// it is off, as an MCP watch's news goes. Once the chat can take the message, and right before
// it queues it, it calls claim, which marks the reminder sent: an error from claim, such as
// for a reminder cancelled while the computer started, queues nothing and is returned.
type Messenger interface {
	SendReminder(ctx context.Context, env, chatID, text string, from chat.FromReminder, claim func(context.Context) error) error
}

// ErrTerminal is a Messenger's answer for a chat handed to the terminal, which drops the
// reminder instead of failing it.
var ErrTerminal = errors.New("the chat runs in a terminal, so Studio can't write in it")

// errEnded is claim's answer for a reminder that ended before its message was queued:
// cancelled, replaced or dropped meanwhile.
var errEnded = errors.New("the reminder ended before Studio could write it into its chat")

// Record is what Activity shows of a reminder.
type Record struct {
	ID        string    `json:"id"`
	Event     string    `json:"event" enum:"set,sent,cancelled,dropped,failed"`
	Note      string    `json:"note"`
	ChatID    string    `json:"chatId"`
	Chat      string    `json:"chat" doc:"The chat's title"`
	Computer  string    `json:"computer"`
	Teammate  string    `json:"teammate,omitempty"`
	SetAt     time.Time `json:"setAt"`
	DueAt     time.Time `json:"dueAt"`
	Reason    string    `json:"reason,omitempty" doc:"Why it ended, when it wasn't sent"`
	Cancelled string    `json:"cancelled,omitempty" enum:"user,agent,replaced" doc:"Who cancelled it"`
}

// ReadRecord decodes a chat.reminder record.
func ReadRecord(a store.Approval) (*Record, error) {
	var r Record
	if err := json.Unmarshal(a.Payload, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Service sets, delivers and ends reminders.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// Budget counts a reminder's turn toward its teammate's turns of the day; nil counts none.
	Budget budget.Spender
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Every is how often due reminders are looked for; 0 is 15 s.
	Every time.Duration

	messenger Messenger
	mu        sync.Mutex
	sending   map[string]bool
	wg        sync.WaitGroup
}

var _ integrations.Integration = (*Service)(nil)

func (s *Service) ID() string                    { return "reminders" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Tools() []integrations.Tool {
	return []integrations.Tool{{Def: agentcall.RemindTool, Handle: s.remind}}
}

func (s *Service) Jobs() []integrations.Job {
	every := s.Every
	if every <= 0 {
		every = 15 * time.Second
	}
	return []integrations.Job{
		{Name: "send due reminders", Every: every, Run: s.sendDue},
		{Name: "prune ended reminders", Every: 6 * time.Hour, Run: func(ctx context.Context) error {
			return s.Store.PruneReminders(ctx, s.now().Add(-keepFor))
		}},
	}
}

// ApprovalKinds: the records Activity shows; nothing waits on them.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: Kind, NoWait: true, Decide: func(context.Context, store.Approval, integrations.Decision) error {
		return errors.New("a reminder's record has nothing to decide")
	}}}
}

// SetMessenger gives the service what writes into chats, once the API server is up.
func (s *Service) SetMessenger(m Messenger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messenger = m
}

// Wait waits for the deliveries under way, for tests and shutdown.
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

// remindIn is the remind tool's arguments.
type remindIn struct {
	Note   string `json:"note"`
	In     string `json:"in"`
	At     string `json:"at"`
	Cancel bool   `json:"cancel"`
}

// remindOut is the remind tool's answer, in the order `studio remind` prints it.
type remindOut struct {
	Reminder string `json:"reminder,omitempty"`
	Due      string `json:"due,omitempty" doc:"Studio's local time"`
	DueAt    string `json:"dueAt,omitempty"`
	Note     string `json:"note,omitempty"`
	Replaced string `json:"replaced,omitempty"`
	Message  string `json:"message"`
}

// remind is the remind tool: it sets the calling chat's reminder, cancels it, or says what is
// set.
func (s *Service) remind(ctx context.Context, sb store.Sandbox, params json.RawMessage) (any, error) {
	var in remindIn
	if len(params) > 0 {
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, integrations.ToolError("invalid arguments: %v", err)
		}
	}
	chatID := agentproto.CallerChat(ctx)
	if chatID == "" {
		return nil, integrations.ToolError("studio remind wakes the chat that sets it, and this call came from no chat Studio runs " +
			"(a terminal, or a command outside one); it can't set a reminder")
	}
	c, err := s.Store.Chat(ctx, sb.EnvironmentID, chatID)
	if errors.Is(err, store.ErrNotFound) || err == nil && c.SandboxID != sb.ID {
		return nil, integrations.ToolError("this computer has no chat %q", chatID)
	}
	if err != nil {
		return nil, err
	}
	in.Note, in.In, in.At = strings.TrimSpace(in.Note), strings.TrimSpace(in.In), strings.TrimSpace(in.At)
	pending, err := s.pending(ctx, c)
	if err != nil {
		return nil, err
	}
	now := s.now()
	switch {
	case in.Cancel:
		if in.Note != "" || in.In != "" || in.At != "" {
			return nil, integrations.ToolError("--cancel takes nothing else")
		}
		if pending == nil {
			return remindOut{Message: "This chat has no reminder to cancel."}, nil
		}
		r, ended, err := s.Store.EndReminder(ctx, c.EnvironmentID, pending.ID, store.ReminderCancelled, "", now)
		if err != nil {
			return nil, err
		}
		if ended {
			s.ended(ctx, r, "agent")
		}
		return remindOut{Reminder: r.ID, Note: r.Note, Message: "Cancelled the reminder of " + Clock(r.DueAt, now) + "."}, nil
	case in.Note == "" && in.In == "" && in.At == "":
		if pending == nil {
			return remindOut{Message: "This chat has no reminder. `studio remind --in 20m \"<note>\"` sets one."}, nil
		}
		return remindOut{Reminder: pending.ID, Due: Clock(pending.DueAt, now), DueAt: pending.DueAt.Format(time.RFC3339), Note: pending.Note,
			Message: "Studio writes it into this chat then."}, nil
	}
	if c.State == store.ChatTerminal {
		return nil, integrations.ToolError("this chat runs in a terminal, where Studio can't write; it can't set a reminder")
	}
	if in.Note == "" {
		return nil, integrations.ToolError("a reminder needs a note: what to remind yourself of")
	}
	if n := utf8.RuneCountInString(in.Note); n > MaxNote {
		return nil, integrations.ToolError("the note is %d characters long; it may be %d", n, MaxNote)
	}
	due, err := When(in.In, in.At, now)
	if err != nil {
		return nil, integrations.ToolError("%v", err)
	}
	r, replaced, err := s.Store.SetReminder(ctx, store.Reminder{ID: store.NewID(), EnvironmentID: c.EnvironmentID, SandboxID: c.SandboxID,
		ChatID: c.ID, Note: in.Note, CreatedAt: now, DueAt: due})
	if err != nil {
		return nil, err
	}
	if replaced != nil {
		s.ended(ctx, *replaced, "replaced")
	}
	s.record(ctx, r, SetEv, "")
	s.publish(r)
	out := remindOut{Reminder: r.ID, Due: Clock(due, now), DueAt: due.Format(time.RFC3339), Note: r.Note,
		Message: fmt.Sprintf("Studio writes %q into this chat then, after a turn that runs, starting the computer if it is off.",
			chat.ReminderText(r.Note, now, due))}
	if replaced != nil {
		out.Replaced = fmt.Sprintf("the reminder of %s: %s", Clock(replaced.DueAt, now), replaced.Note)
	}
	return out, nil
}

// pending is the chat's pending reminder, nil for none.
func (s *Service) pending(ctx context.Context, c store.Chat) (*store.Reminder, error) {
	list, err := s.Store.Reminders(ctx, c.EnvironmentID, store.ReminderFilter{ChatID: c.ID, Live: true}, 1)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// When resolves a reminder's time from in (20m, 2h, 1h30m, 3d) or at (RFC 3339, or HH:MM for
// the next such time in Studio's local time), and checks its bounds.
func When(in, at string, now time.Time) (time.Time, error) {
	var due time.Time
	switch {
	case in != "" && at != "":
		return due, errors.New("give in or at, not both")
	case in != "":
		d, err := parseIn(in)
		if err != nil {
			return due, err
		}
		due = now.Add(d)
	case at != "":
		var err error
		if due, err = parseAt(at, now); err != nil {
			return due, err
		}
	default:
		return due, errors.New("say when: --in 20m, or --at 14:30 or an RFC 3339 time")
	}
	switch ahead := due.Sub(now); {
	case ahead < MinAhead:
		return due, fmt.Errorf("%s is less than a minute ahead; a reminder is at least a minute ahead", Clock(due, now))
	case ahead > MaxAhead:
		return due, fmt.Errorf("%s is more than 7 days ahead; a reminder is at most 7 days ahead", Clock(due, now))
	}
	return due.Truncate(time.Second), nil
}

// parseIn reads a span: a Go duration (20m, 1h30m), with days before it (3d, 1d12h).
func parseIn(in string) (time.Duration, error) {
	bad := fmt.Errorf("%q is no span of time: say 20m, 2h, 1h30m or 3d", in)
	var days time.Duration
	rest := in
	if i := strings.IndexByte(in, 'd'); i >= 0 {
		n, err := strconv.Atoi(in[:i])
		if err != nil || n < 0 || n > 30 {
			return 0, bad
		}
		days, rest = time.Duration(n)*24*time.Hour, in[i+1:]
	}
	if rest == "" {
		return days, nil
	}
	d, err := time.ParseDuration(rest)
	if err != nil || d < 0 {
		return 0, bad
	}
	return days + d, nil
}

// parseAt reads a time: RFC 3339, or HH:MM for the next such time in Studio's local time.
func parseAt(at string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("15:04", at, time.Local); err == nil {
		local := now.In(time.Local)
		due := time.Date(local.Year(), local.Month(), local.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
		if !due.After(now) {
			due = due.AddDate(0, 0, 1)
		}
		return due, nil
	}
	return time.Time{}, fmt.Errorf("%q is no time: say 14:30 (Studio's local time) or 2026-10-19T14:30:00+02:00", at)
}

// Clock is a reminder's time in Studio's local time, as the agent and the user read it: "14:25
// (CET)" today, with the day otherwise.
func Clock(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	zone, _ := t.Zone()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return fmt.Sprintf("%s (%s)", t.Format("15:04"), zone)
	}
	return fmt.Sprintf("%s (%s)", t.Format("Mon 2 Jan 15:04"), zone)
}

// Cancel cancels a pending reminder for the user.
func (s *Service) Cancel(ctx context.Context, envID, id string) (store.Reminder, error) {
	r, ended, err := s.Store.EndReminder(ctx, envID, id, store.ReminderCancelled, "", s.now())
	if err != nil {
		return r, err
	}
	if ended {
		s.ended(ctx, r, "user")
	}
	return r, nil
}

// DropChat drops a chat's pending reminder, as it went to the terminal.
func (s *Service) DropChat(ctx context.Context, c store.Chat) {
	list, err := s.Store.Reminders(ctx, c.EnvironmentID, store.ReminderFilter{ChatID: c.ID, Live: true}, 10)
	if err != nil {
		s.log().Warn("dropping a chat's reminder", "chat", c.ID, "err", err)
		return
	}
	for _, r := range list {
		s.end(ctx, r, store.ReminderDropped, "Its chat went to the terminal, where Studio can't write.")
	}
}

// sendDue starts the delivery of each reminder whose time came.
func (s *Service) sendDue(ctx context.Context) error {
	s.mu.Lock()
	m := s.messenger
	s.mu.Unlock()
	if m == nil {
		return nil
	}
	list, err := s.Store.DueReminders(ctx, s.now())
	if err != nil {
		return err
	}
	for _, r := range list {
		s.mu.Lock()
		busy := s.sending[r.ID]
		if !busy {
			if s.sending == nil {
				s.sending = map[string]bool{}
			}
			s.sending[r.ID] = true
		}
		s.mu.Unlock()
		if busy {
			continue
		}
		s.wg.Go(func() {
			defer func() {
				s.mu.Lock()
				delete(s.sending, r.ID)
				s.mu.Unlock()
			}()
			s.send(m, r)
		})
	}
	return nil
}

// send writes a due reminder into its chat. Past the teammate's turns of the day it waits for
// the user's answer on the budget's card, or while the card the user closed holds the turns,
// and stays pending, retried until it may go; Not today fails it. One cancelled
// or replaced before its message is queued, even while its computer starts, writes nothing.
func (s *Service) send(m Messenger, r store.Reminder) {
	ctx, cancel := context.WithTimeout(context.Background(), sendFor)
	defer cancel()
	// The reminder as it is now: one that ended since it was found due spends no turn.
	r, err := s.Store.Reminder(ctx, r.EnvironmentID, r.ID)
	if err != nil || !r.Live() {
		return
	}
	c, err := s.Store.Chat(ctx, r.EnvironmentID, r.ChatID)
	if errors.Is(err, store.ErrNotFound) {
		return // the chat went, and its reminders with it
	}
	if err != nil {
		s.log().Warn("sending a reminder", "reminder", r.ID, "err", err)
		return
	}
	if c.State == store.ChatTerminal {
		s.end(ctx, r, store.ReminderDropped, "Its chat went to the terminal, where Studio can't write.")
		return
	}
	if s.Budget != nil {
		sb, err := s.Store.Sandbox(ctx, r.EnvironmentID, r.SandboxID)
		if err != nil {
			s.log().Warn("sending a reminder", "reminder", r.ID, "err", err)
			return
		}
		v, err := s.Budget.Spend(ctx, sb, budget.Reminder)
		switch {
		case err != nil:
			s.log().Warn("counting a reminder's turn", "reminder", r.ID, "err", err)
			return
		case v.Refused:
			s.end(ctx, r, store.ReminderFailed, v.Reason)
			return
		case !v.OK:
			if r.Reason != v.Reason {
				if err := s.Store.SetReminderReason(ctx, r.ID, v.Reason); err == nil {
					s.publish(r)
				}
			}
			return
		}
	}
	// Starting the computer can take minutes, and the reminder may be cancelled meanwhile:
	// claim marks it sent right before its message is queued, only while it is pending, so a
	// cancel either wins and nothing is written, or comes too late and finds it sent.
	var claimed *store.Reminder
	claim := func(ctx context.Context) error {
		got, ok, err := s.Store.EndReminder(ctx, r.EnvironmentID, r.ID, store.ReminderSent, "", s.now())
		if err != nil {
			return err
		}
		if !ok {
			return errEnded
		}
		claimed = &got
		return nil
	}
	err = m.SendReminder(ctx, r.EnvironmentID, r.ChatID, chat.ReminderText(r.Note, r.CreatedAt, s.now()), chat.FromReminder{ID: r.ID, SetAt: r.CreatedAt}, claim)
	state, reason := store.ReminderSent, ""
	switch {
	case errors.Is(err, errEnded):
		return // its end is recorded already
	case errors.Is(err, ErrTerminal):
		state, reason = store.ReminderDropped, "Its chat went to the terminal, where Studio can't write."
	case err != nil:
		s.log().Warn("writing a reminder into its chat", "reminder", r.ID, "chat", r.ChatID, "err", err)
		state, reason = store.ReminderFailed, "Studio couldn't write into its chat: "+err.Error()
	}
	if claimed == nil {
		s.end(ctx, r, state, reason)
		return
	}
	if state != store.ReminderSent {
		// Claimed, and then not queued after all.
		got, err := s.Store.RetractReminder(context.WithoutCancel(ctx), r.EnvironmentID, r.ID, state, reason, s.now())
		if err != nil {
			s.log().Warn("ending a reminder", "reminder", r.ID, "err", err)
			return
		}
		claimed = &got
	}
	s.ended(ctx, *claimed, "")
}

// end ends a pending reminder as state, and records it once.
func (s *Service) end(ctx context.Context, r store.Reminder, state, reason string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	r, ended, err := s.Store.EndReminder(ctx, r.EnvironmentID, r.ID, state, reason, s.now())
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log().Warn("ending a reminder", "reminder", r.ID, "err", err)
		}
		return
	}
	if ended {
		s.ended(ctx, r, "")
	}
}

// ended records a reminder that ended, and tells the pages.
func (s *Service) ended(ctx context.Context, r store.Reminder, by string) {
	s.record(ctx, r, r.State, by)
	s.publish(r)
}

// record records a reminder's event for Activity.
func (s *Service) record(ctx context.Context, r store.Reminder, event, by string) {
	rec := Record{ID: r.ID, Event: event, Note: r.Note, ChatID: r.ChatID, Chat: r.Chat, Computer: r.Computer, SetAt: r.CreatedAt, DueAt: r.DueAt,
		Cancelled: by}
	if event != SetEv {
		rec.Reason = r.Reason
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if sb, err := s.Store.Sandbox(ctx, r.EnvironmentID, r.SandboxID); err == nil && sb.TeammateID != "" {
		if t, err := s.Store.Teammate(ctx, r.EnvironmentID, sb.TeammateID); err == nil {
			rec.Teammate = t.Name
		}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	status := store.StatusApproved
	switch event {
	case store.ReminderCancelled, store.ReminderDropped:
		status = store.StatusDismissed
	case store.ReminderFailed:
		status = store.StatusDenied
	}
	if _, err := s.Store.RecordDecided(ctx, store.Approval{EnvironmentID: r.EnvironmentID, SandboxID: r.SandboxID, Kind: Kind,
		Subject: r.ID + " " + event, Payload: raw}, status, ""); err != nil {
		s.log().Warn("recording a reminder", "reminder", r.ID, "err", err)
		return
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: r.EnvironmentID, SandboxID: r.SandboxID})
	}
}

// publish tells the pages a chat's reminders changed.
func (s *Service) publish(r store.Reminder) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicChats, EnvironmentID: r.EnvironmentID, ID: r.ChatID, SandboxID: r.SandboxID})
	}
}
