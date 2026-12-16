// Package reminders keeps the reminders agents set for themselves with `studio remind`: Studio
// writes the note into the same chat once, at its time, as its own message ("Reminder you set
// at 14:05: check the deploy"), never as the user's (docs/design/scheduled-tasks.md#reminders).
//
// It is a timed watch: like an MCP watch's news, a reminder goes after the turn that runs,
// starting the computer if it is off, and counts toward the teammate's turns of the day. A
// chat holds up to MaxPending pending reminders, each between a minute and 7 days ahead; the
// ones due together come in one message. A chat deleted or handed to the terminal drops them.
package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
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
	// MaxPending is how many pending reminders a chat may hold.
	MaxPending = 20
	// maxElsewhere is how many reminders of the teammate's other chats the answer names.
	maxElsewhere = 20
)

// The events Activity records of a reminder.
const (
	SetEv = "set"
	// The others are its end states: store.ReminderSent and the rest.
)

// OldGuestsBefore is the first release whose guests know a chat holds several reminders: the
// first after v0.45.0, whatever its number. A guest of a release before it, on a computer not
// restarted since the update, gets the old meaning of its calls: a new reminder replaces the
// chat's only pending one, and --cancel drops the chat's reminders.
const OldGuestsBefore = "v0.45.1"

// sendFor bounds one delivery: starting the computer and the turn ahead of it.
const sendFor = 20 * time.Minute

// keepFor is how long reminders that ended stay listed.
const keepFor = 7 * 24 * time.Hour

// Messenger writes reminders into their chat: after the turn that runs, starting the computer
// if it is off, as an MCP watch's news goes. Once the chat can take the message, and right
// before it queues it, it calls claim, which marks the reminders still pending sent and gives
// the message for them: an error from claim, such as for reminders all cancelled while the
// computer started, queues nothing and is returned.
type Messenger interface {
	SendReminder(ctx context.Context, env, chatID string, claim func(context.Context) (string, chat.FromReminder, error)) error
}

// ErrTerminal is a Messenger's answer for a chat handed to the terminal, which drops the
// reminder instead of failing it.
var ErrTerminal = errors.New("the chat runs in a terminal, so Studio can't write in it")

// errEnded is claim's answer for reminders that all ended before their message was queued:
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
	// OldGuest reports whether a computer's guest agent is a release from before a chat held
	// several reminders (OldGuestsBefore), whose `studio remind` still says a new reminder
	// replaces the chat's one; nil counts none old.
	OldGuest func(sandboxID string) bool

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

// remindIn is the remind tool's arguments. Cancel is a reminder's ID or "all"; true, from
// older guests, cancels the chat's one pending reminder.
type remindIn struct {
	Note    string          `json:"note"`
	In      string          `json:"in"`
	At      string          `json:"at"`
	Cancel  json.RawMessage `json:"cancel"`
	Replace string          `json:"replace"`
}

// remindOut is the remind tool's answer, in the order `studio remind` prints it.
type remindOut struct {
	Reminder string `json:"reminder,omitempty"`
	Due      string `json:"due,omitempty" doc:"Studio's local time"`
	DueAt    string `json:"dueAt,omitempty"`
	Note     string `json:"note,omitempty"`
	Replaced string `json:"replaced,omitempty"`
	Message  string `json:"message"`
	// Pending are the chat's pending reminders after the call, soonest first.
	Pending []pendingOut `json:"pending,omitempty"`
	// Elsewhere are the pending reminders of the teammate's other chats in this computer, at
	// most maxElsewhere: two chats that each remind themselves of the same errand do it twice.
	Elsewhere []pendingOut `json:"elsewhere,omitempty"`
}

// pendingOut is one of the chat's pending reminders.
type pendingOut struct {
	Reminder string `json:"reminder"`
	Due      string `json:"due" doc:"Studio's local time"`
	Note     string `json:"note"`
	Chat     string `json:"chat,omitempty" doc:"The chat it is written into, when that is another one"`
}

// remind is the remind tool: it adds a reminder to the calling chat, replaces or cancels one
// (or all), or lists the ones set.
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
	in.Note, in.In, in.At, in.Replace = strings.TrimSpace(in.Note), strings.TrimSpace(in.In), strings.TrimSpace(in.At), strings.TrimSpace(in.Replace)
	cancel, err := cancelArg(in.Cancel)
	if err != nil {
		return nil, err
	}
	pending, err := s.Store.Reminders(ctx, c.EnvironmentID, store.ReminderFilter{ChatID: c.ID, Live: true}, MaxPending+10)
	if err != nil {
		return nil, err
	}
	// A guest from before several reminders per chat (it can only send cancel: true, and
	// never replace) means what its tool text says: a new reminder replaces the chat's one,
	// and cancel drops the chat's reminders.
	if s.OldGuest != nil && s.OldGuest(sb.ID) && in.Replace == "" {
		switch {
		case cancel == "one":
			cancel = "all"
		case cancel == "" && in.Note != "" && len(pending) == 1:
			in.Replace = pending[0].ID
		}
	}
	now := s.now()
	switch {
	case cancel != "":
		if in.Note != "" || in.In != "" || in.At != "" || in.Replace != "" {
			return nil, integrations.ToolError("--cancel takes nothing else")
		}
		return s.cancel(ctx, c, cancel, pending, now)
	case in.Note == "" && in.In == "" && in.At == "" && in.Replace == "":
		out := remindOut{Pending: listOut(pending, now)}
		switch len(pending) {
		case 0:
			out.Message = "This chat has no reminder. `studio remind --in 20m \"<note>\"` sets one."
		case 1:
			out.Message = "This chat has 1 reminder; Studio writes it into this chat at its time."
		default:
			out.Message = fmt.Sprintf("This chat has %d reminders; Studio writes each into this chat at its time.", len(pending))
		}
		if out.Elsewhere, err = s.elsewhere(ctx, c, now); err != nil {
			return nil, err
		}
		return out, nil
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
	r, replaced, err := s.Store.AddReminder(ctx, store.Reminder{ID: store.NewID(), EnvironmentID: c.EnvironmentID, SandboxID: c.SandboxID,
		ChatID: c.ID, Note: in.Note, CreatedAt: now, DueAt: due}, in.Replace, MaxPending)
	switch {
	case errors.Is(err, store.ErrReminderLimit):
		return nil, integrations.ToolError("this chat holds %d pending reminders, the most it may; nothing was set. Cancel one "+
			"(`studio remind --cancel <id>`) or replace one (`--replace <id>`); `studio remind` lists them", MaxPending)
	case errors.Is(err, store.ErrNotFound) && in.Replace != "":
		return nil, integrations.ToolError("this chat has no pending reminder %q to replace; nothing was set. `studio remind` lists them", in.Replace)
	case err != nil:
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
		out.Replaced = fmt.Sprintf("the reminder %s of %s: %s", replaced.ID, Clock(replaced.DueAt, now), replaced.Note)
	}
	if out.Pending, err = s.pendingOut(ctx, c, now); err != nil {
		return nil, err
	}
	if out.Elsewhere, err = s.elsewhere(ctx, c, now); err != nil {
		return nil, err
	}
	if len(out.Elsewhere) > 0 {
		out.Message += " Your other chats have reminders too (elsewhere): if one is for the same thing, cancel this one, or it happens twice."
	}
	return out, nil
}

// elsewhere lists the pending reminders of the teammate's other chats in c's computer.
func (s *Service) elsewhere(ctx context.Context, c store.Chat, now time.Time) ([]pendingOut, error) {
	list, err := s.Store.Reminders(ctx, c.EnvironmentID, store.ReminderFilter{SandboxID: c.SandboxID, Live: true}, 200)
	if err != nil {
		return nil, err
	}
	var out []pendingOut
	for _, r := range list {
		if r.ChatID == c.ID {
			continue
		}
		o, err := s.Store.Chat(ctx, c.EnvironmentID, r.ChatID)
		if errors.Is(err, store.ErrNotFound) || err == nil && o.TeammateID != c.TeammateID {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, pendingOut{Reminder: r.ID, Due: Clock(r.DueAt, now), Note: r.Note, Chat: o.Title})
		if len(out) == maxElsewhere {
			break
		}
	}
	return out, nil
}

// cancelArg reads the remind tool's cancel: a reminder's ID, "all", or true (older guests),
// which comes back as "one".
func cancelArg(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		if b {
			return "one", nil
		}
		return "", nil
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return "", integrations.ToolError("cancel is a reminder's ID, or all")
	}
	return strings.TrimSpace(id), nil
}

// cancel cancels the chat's pending reminder of that ID, all of them, or ("one") its only one.
func (s *Service) cancel(ctx context.Context, c store.Chat, which string, pending []store.Reminder, now time.Time) (any, error) {
	var drop []store.Reminder
	switch which {
	case "all":
		drop = pending
	case "one":
		if len(pending) > 1 {
			return nil, integrations.ToolError("this chat has %d reminders; say which: `studio remind --cancel <id>`, or `--cancel all`. "+
				"`studio remind` lists them", len(pending))
		}
		drop = pending
	default:
		i := slices.IndexFunc(pending, func(r store.Reminder) bool { return r.ID == which })
		if i < 0 {
			return nil, integrations.ToolError("this chat has no pending reminder %q; `studio remind` lists them", which)
		}
		drop = pending[i : i+1]
	}
	if len(drop) == 0 {
		return remindOut{Message: "This chat has no reminder to cancel."}, nil
	}
	var done []string
	for _, p := range drop {
		r, ended, err := s.Store.EndReminder(ctx, c.EnvironmentID, p.ID, store.ReminderCancelled, "", now)
		if err != nil {
			return nil, err
		}
		if ended {
			s.ended(ctx, r, "agent")
			done = append(done, Clock(r.DueAt, now))
		}
	}
	out := remindOut{}
	switch len(done) {
	case 0:
		out.Message = "This chat has no reminder to cancel."
	case 1:
		out.Message = "Cancelled the reminder of " + done[0] + "."
		if len(drop) == 1 {
			out.Reminder, out.Note = drop[0].ID, drop[0].Note
		}
	default:
		out.Message = fmt.Sprintf("Cancelled %d reminders.", len(done))
	}
	var err error
	if out.Pending, err = s.pendingOut(ctx, c, now); err != nil {
		return nil, err
	}
	if len(out.Pending) > 0 {
		out.Message += " Still pending:"
	}
	return out, nil
}

// pendingOut lists the chat's pending reminders for the answer.
func (s *Service) pendingOut(ctx context.Context, c store.Chat, now time.Time) ([]pendingOut, error) {
	list, err := s.Store.Reminders(ctx, c.EnvironmentID, store.ReminderFilter{ChatID: c.ID, Live: true}, MaxPending+10)
	return listOut(list, now), err
}

func listOut(list []store.Reminder, now time.Time) []pendingOut {
	out := make([]pendingOut, 0, len(list))
	for _, r := range list {
		out = append(out, pendingOut{Reminder: r.ID, Due: Clock(r.DueAt, now), Note: r.Note})
	}
	return out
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

// DropChat drops a chat's pending reminders, as it went to the terminal.
func (s *Service) DropChat(ctx context.Context, c store.Chat) {
	list, err := s.Store.Reminders(ctx, c.EnvironmentID, store.ReminderFilter{ChatID: c.ID, Live: true}, MaxPending+10)
	if err != nil {
		s.log().Warn("dropping a chat's reminder", "chat", c.ID, "err", err)
		return
	}
	for _, r := range list {
		s.end(ctx, r, store.ReminderDropped, "Its chat went to the terminal, where Studio can't write.")
	}
}

// sendDue starts the delivery of the reminders whose time came: one per chat, with all of
// its due ones, so reminders due together wake their chat once.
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
	var chats []string
	byChat := map[string][]store.Reminder{}
	for _, r := range list {
		if _, ok := byChat[r.ChatID]; !ok {
			chats = append(chats, r.ChatID)
		}
		byChat[r.ChatID] = append(byChat[r.ChatID], r)
	}
	for _, chatID := range chats {
		s.mu.Lock()
		busy := s.sending[chatID]
		if !busy {
			if s.sending == nil {
				s.sending = map[string]bool{}
			}
			s.sending[chatID] = true
		}
		s.mu.Unlock()
		if busy {
			continue
		}
		due := byChat[chatID]
		s.wg.Go(func() {
			defer func() {
				s.mu.Lock()
				delete(s.sending, chatID)
				s.mu.Unlock()
			}()
			s.send(m, due)
		})
	}
	return nil
}

// send writes a chat's due reminders into it, in one message. Past the teammate's turns of the
// day they wait for the user's answer on the budget's card, or while the card the user closed
// holds the turns, and stay pending, retried until they may go; Not today fails them. One
// cancelled or replaced before the message is queued, even while its computer starts, isn't in
// it, and with none left nothing is written.
func (s *Service) send(m Messenger, due []store.Reminder) {
	ctx, cancel := context.WithTimeout(context.Background(), sendFor)
	defer cancel()
	// The reminders as they are now: ones that ended since they were found due spend no turn.
	var live []store.Reminder
	for _, r := range due {
		if r, err := s.Store.Reminder(ctx, r.EnvironmentID, r.ID); err == nil && r.Live() {
			live = append(live, r)
		}
	}
	if len(live) == 0 {
		return
	}
	first := live[0]
	endAll := func(state, reason string) {
		for _, r := range live {
			s.end(ctx, r, state, reason)
		}
	}
	c, err := s.Store.Chat(ctx, first.EnvironmentID, first.ChatID)
	if errors.Is(err, store.ErrNotFound) {
		return // the chat went, and its reminders with it
	}
	if err != nil {
		s.log().Warn("sending a reminder", "reminder", first.ID, "err", err)
		return
	}
	if c.State == store.ChatTerminal {
		endAll(store.ReminderDropped, "Its chat went to the terminal, where Studio can't write.")
		return
	}
	if s.Budget != nil {
		sb, err := s.Store.Sandbox(ctx, first.EnvironmentID, first.SandboxID)
		if err != nil {
			s.log().Warn("sending a reminder", "reminder", first.ID, "err", err)
			return
		}
		v, err := s.Budget.Spend(ctx, sb, budget.Reminder)
		switch {
		case err != nil:
			s.log().Warn("counting a reminder's turn", "reminder", first.ID, "err", err)
			return
		case v.Refused:
			endAll(store.ReminderFailed, v.Reason)
			return
		case !v.OK:
			for _, r := range live {
				if r.Reason != v.Reason {
					if err := s.Store.SetReminderReason(ctx, r.ID, v.Reason); err == nil {
						s.publish(r)
					}
				}
			}
			return
		}
	}
	// Starting the computer can take minutes, and a reminder may be cancelled meanwhile: claim
	// marks each sent right before the message is queued, only while it is pending, so a cancel
	// either wins and its note isn't written, or comes too late and finds it sent.
	var claimed []store.Reminder
	claim := func(ctx context.Context) (string, chat.FromReminder, error) {
		var notes []chat.DueReminder
		from := chat.FromReminder{}
		for _, r := range live {
			got, ok, err := s.Store.EndReminder(ctx, r.EnvironmentID, r.ID, store.ReminderSent, "", s.now())
			if err != nil {
				return "", from, err
			}
			if !ok {
				continue
			}
			claimed = append(claimed, got)
			notes = append(notes, chat.DueReminder{Note: got.Note, SetAt: got.CreatedAt})
			from.IDs = append(from.IDs, got.ID)
		}
		if len(claimed) == 0 {
			return "", from, errEnded
		}
		from.ID, from.SetAt = claimed[0].ID, claimed[0].CreatedAt
		if len(from.IDs) == 1 {
			from.IDs = nil
		}
		return chat.RemindersText(notes, s.now()), from, nil
	}
	err = m.SendReminder(ctx, first.EnvironmentID, first.ChatID, claim)
	state, reason := store.ReminderSent, ""
	switch {
	case errors.Is(err, errEnded):
		return // their ends are recorded already
	case errors.Is(err, ErrTerminal):
		state, reason = store.ReminderDropped, "Its chat went to the terminal, where Studio can't write."
	case err != nil:
		s.log().Warn("writing a reminder into its chat", "reminder", first.ID, "chat", first.ChatID, "err", err)
		state, reason = store.ReminderFailed, "Studio couldn't write into its chat: "+err.Error()
	}
	if len(claimed) == 0 {
		endAll(state, reason)
		return
	}
	for _, got := range claimed {
		if state != store.ReminderSent {
			// Claimed, and then not queued after all.
			var err error
			if got, err = s.Store.RetractReminder(context.WithoutCancel(ctx), got.EnvironmentID, got.ID, state, reason, s.now()); err != nil {
				s.log().Warn("ending a reminder", "reminder", got.ID, "err", err)
				continue
			}
		}
		s.ended(ctx, got, "")
	}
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
