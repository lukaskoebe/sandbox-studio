// Package budget keeps each teammate's turn budget: how many turns its agent may start in a
// day without the user (docs/design/scheduled-tasks.md#turn-budget). Every sender that wakes
// an agent on its own calls Spend first: scheduled runs, reminders, watch messages, job
// messages, and the harness's own turns. Past the budget, Spend raises a teammate.budget card
// ("Atlas has used its 48 turns of the day") whose Allow gives 24 more that day; until the
// user answers, what wanted a turn waits, and Not today refuses them until the next day.
//
// What the user starts doesn't count: their messages, Run now, and the check-ins they set.
package budget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/allowance"
	"github.com/lukaskoebe/sandbox-studio/internal/events"
	"github.com/lukaskoebe/sandbox-studio/internal/gateway"
	"github.com/lukaskoebe/sandbox-studio/internal/integrations"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Kind is the card a teammate raises once it has used its turns of the day.
const Kind = "teammate.budget"

// More is how many turns the card's Allow gives, for the rest of the day.
const More = 24

// MaxPerDay bounds the budget the user may set: a turn calls a model on their key.
const MaxPerDay = 1000

// notNowFor is how long a card the user closed without an answer holds the turns before
// Studio asks again.
const notNowFor = time.Hour

// The turns Spend counts, by who started them.
const (
	// ScheduleRun is a run of a scheduled task (internal/heartbeat).
	ScheduleRun = "schedule"
	// Reminder is a reminder the agent set with `studio remind` (internal/reminders).
	Reminder = "reminder"
	// Watch is the news of an MCP watch, written into its chat (internal/api/mcpwatch.go).
	Watch = "watch"
	// Job is a message from a job the agent started; the jobs service calls Spend with it.
	Job = "job"
	// Scan is Studio's word about a network scan it refused, when it starts a turn
	// (internal/api/scans.go); one that goes into the running turn spends none.
	Scan = "scan"
	// Ask is a question another teammate asked with `studio ask`, or the answer to the agent's
	// own (internal/peers).
	Ask = "ask"
	// Next is a next step the agent set itself with `studio next`, at Acts (internal/nextstep).
	Next = "next"
	// Retry is a turn tried again after its model's limit or outage (internal/retry).
	Retry = "retry"
	// Own is a turn the harness started by itself, such as Claude Code's once a command it
	// ran in the background ended (internal/chat claim).
	Own = "own"
)

// What became of a card, in its payload: the user's answer, or it closed as its day ended
// (expired) or the user raised the budget past the day's turns (raised).
const (
	Allowed   = "allowed"
	Refused   = "refused"
	Dismissed = "dismissed"
	Expired   = "expired"
	Raised    = "raised"
)

// TurnCard is what a teammate.budget card shows.
type TurnCard struct {
	TeammateID   string         `json:"teammateId"`
	TeammateName string         `json:"teammateName"`
	Day          string         `json:"day" doc:"Studio's local date"`
	Limit        int            `json:"limit" doc:"The teammate's turns a day"`
	Used         int            `json:"used" doc:"The turns it started that day when the card was raised, with the ones the user allowed past the budget"`
	Kinds        map[string]int `json:"kinds" doc:"Of those, how many of each kind: schedule, reminder, watch, job, scan, ask, next, own"`
	More         int            `json:"more" doc:"How many more turns Allow gives that day"`
	Week         *WeekUse       `json:"week,omitempty" doc:"Set when it used its share of the subscription's week rather than its turns"`
	State        string         `json:"state,omitempty" enum:"allowed,refused,dismissed,expired,raised" doc:"Empty while it waits"`
}

// WeekUse is a teammate's part of its subscription's week, estimated from what the provider says
// of the whole (internal/allowance).
type WeekUse struct {
	Share    int       `json:"share" doc:"The percent of the week it may use before it stops starting turns without you; 0 for no limit"`
	Used     float64   `json:"used" doc:"The percent of the week it used, estimated"`
	All      float64   `json:"all" doc:"The percent of the week used by everyone on the subscription, as the provider says"`
	ResetsAt time.Time `json:"resetsAt" doc:"When the week ends"`
}

func weekUse(w store.TeammateWeek) WeekUse {
	return WeekUse{Share: w.Share, Used: w.Used, All: w.Provider.Used, ResetsAt: w.Provider.ResetsAt}
}

// over reports whether the teammate used its share.
func over(w store.TeammateWeek) bool {
	return w.Share > 0 && !w.Provider.ResetsAt.IsZero() && w.Used >= float64(w.Share)
}

// subject is what a verdict or a card says the teammate used.
func subject(name string, d store.TurnDay, week *WeekUse) string {
	if week != nil {
		return WeekSubject(name, *week)
	}
	return Subject(name, d.Turns)
}

// WeekSubject is the subject of a card for a share of the week: "Atlas has used its 20% of the
// subscription's week".
func WeekSubject(name string, w WeekUse) string {
	return fmt.Sprintf("%s has used its %d%% of the subscription's week", name, w.Share)
}

// ReadCard decodes a teammate.budget card.
func ReadCard(a store.Approval) (*TurnCard, error) {
	var c TurnCard
	if err := json.Unmarshal(a.Payload, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Verdict is what Spend says of a turn.
type Verdict struct {
	// OK: the turn may start; it was counted.
	OK bool
	// Card is the teammate.budget card the turn waits for, while one asks.
	Card string
	// Refused: the user said not today, so nothing starts on its own until tomorrow.
	Refused bool
	// Until is set while the card the user closed without an answer holds the turns: the turn
	// waits, and Studio asks again then.
	Until time.Time
	// Reason says why a turn that isn't OK can't start, for logs, the agent and the user.
	Reason string
}

// Spender is Spend, for the services that call it.
type Spender interface {
	Spend(ctx context.Context, sb store.Sandbox, chatID, kind string) (Verdict, error)
}

// Service keeps the turn budgets and settles their cards.
type Service struct {
	Store *store.Store
	Bus   *events.Bus
	Log   *slog.Logger
	// Now is the clock the days count by; nil means time.Now.
	Now func() time.Time
}

var _ integrations.Integration = (*Service)(nil)
var _ Spender = (*Service)(nil)

func (s *Service) ID() string                    { return "budget" }
func (s *Service) Routes() []gateway.VirtualHost { return nil }
func (s *Service) Tools() []integrations.Tool    { return nil }
func (s *Service) Jobs() []integrations.Job {
	return []integrations.Job{{Name: "close past days' turn budget cards", Every: 10 * time.Minute, Run: s.closePast}}
}

// ApprovalKinds: the card holds no agent's call, so it doesn't hold up scheduled runs and
// check-ins; what it holds waits through Spend.
func (s *Service) ApprovalKinds() []integrations.ApprovalKind {
	return []integrations.ApprovalKind{{Kind: Kind, Decide: s.decide}}
}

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

// Day is Studio's local date at t, which a budget counts by.
func Day(t time.Time) string { return t.In(time.Local).Format(time.DateOnly) }

// Spend counts a turn of kind that sb's teammate's agent is about to start without the user, in
// chat chatID, whose subscription's week it uses; "" is one on what the teammate runs by default.
// OK means go on. Otherwise the turn must not start: it waits for the card named in the
// verdict (raised now if none asks yet), or until the card the user closed asks again, or the
// user refused more today. A computer without a teammate has no budget.
func (s *Service) Spend(ctx context.Context, sb store.Sandbox, chatID, kind string) (Verdict, error) {
	if sb.TeammateID == "" {
		return Verdict{OK: true}, nil
	}
	limit, err := s.Store.TeammateTurnBudget(ctx, sb.EnvironmentID, sb.TeammateID)
	if errors.Is(err, store.ErrNotFound) {
		return Verdict{OK: true}, nil
	}
	if err != nil {
		return Verdict{}, err
	}
	now := s.now()
	day := Day(now)
	on := ""
	if chatID != "" {
		if c, err := s.Store.Chat(ctx, sb.EnvironmentID, chatID); err == nil {
			if tm, err := s.Store.ChatTeammate(ctx, c); err == nil {
				on = tm.ProviderID
			}
		}
	}
	share, err := s.Store.TeammateWeekOn(ctx, sb.EnvironmentID, sb.TeammateID, on, now)
	if err != nil {
		return Verdict{}, err
	}
	var d store.TurnDay
	var week *WeekUse // what holds the turn, when that is the week rather than the day
	for try := 0; ; try++ {
		var ok bool
		if d, ok, err = s.Store.CountTeammateTurn(ctx, sb.EnvironmentID, sb.TeammateID, day, kind, limit, over(share)); err != nil {
			return Verdict{}, err
		}
		if week = nil; over(share) && d.Turns >= d.WeekUntil {
			u := weekUse(share)
			week = &u
		}
		if ok {
			if d.ApprovalID != "" {
				// A card asks for more, yet the turn went: the user raised the budget.
				s.closeCard(ctx, d, Raised)
			}
			return Verdict{OK: true}, nil
		}
		if d.Refused {
			return Verdict{Refused: true, Reason: subject(s.name(ctx, sb), d, week) + ", and the user said not today: " +
				"it starts no more turns on its own until tomorrow"}, nil
		}
		if d.ApprovalID == "" {
			break
		}
		a, err := s.Store.Approval(ctx, sb.EnvironmentID, d.ApprovalID)
		switch {
		case err == nil && a.Status == store.StatusPending:
			return s.waiting(ctx, sb, d, week, a.ID), nil
		case err == nil && a.Status == store.StatusDismissed && now.Sub(a.UpdatedAt) < notNowFor:
			if c, err := ReadCard(a); err == nil && c.State == Dismissed {
				// Closed without an answer: not now, which holds the turns rather than refusing them.
				until := a.UpdatedAt.Add(notNowFor)
				return Verdict{Until: until, Reason: fmt.Sprintf("%s, and the user closed the card asking for more; Studio asks again at %s",
					subject(s.name(ctx, sb), d, week), until.In(time.Local).Format("15:04"))}, nil
			}
		}
		if try > 0 {
			break
		}
		// The user answered the card since the count: count again.
	}
	// A card of a day before, still open, would take this one's place: close those first.
	if err := s.closePast(ctx); err != nil {
		return Verdict{}, err
	}
	tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID)
	if err != nil {
		return Verdict{}, err
	}
	raw, err := json.Marshal(TurnCard{TeammateID: tm.ID, TeammateName: tm.Name, Day: day, Limit: limit, Used: d.Turns, Kinds: d.Kinds, More: More, Week: week})
	if err != nil {
		return Verdict{}, err
	}
	a, created, err := s.Store.RequestApproval(ctx, store.Approval{EnvironmentID: sb.EnvironmentID, SandboxID: sb.ID, Kind: Kind,
		Subject: subject(tm.Name, d, week), Payload: raw})
	if err != nil {
		return Verdict{}, err
	}
	if err := s.Store.SetTurnDayApproval(ctx, tm.ID, day, a.ID); err != nil {
		return Verdict{}, err
	}
	if created {
		s.publish(sb.EnvironmentID, a.ID)
	}
	return s.waiting(ctx, sb, d, week, a.ID), nil
}

// OwnTurn spends a turn the harness started by itself, such as Claude Code waking on a
// background task's end (chat.Service.OnOwnTurn). False means stop it: the teammate used its
// turns of the day. When the budget can't be read the turn goes on.
func (s *Service) OwnTurn(c store.Chat) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sb, err := s.Store.Sandbox(ctx, c.EnvironmentID, c.SandboxID)
	if err != nil {
		s.log().Warn("counting an agent's own turn", "chat", c.ID, "err", err)
		return true
	}
	v, err := s.Spend(ctx, sb, c.ID, Own)
	if err != nil {
		s.log().Warn("counting an agent's own turn", "chat", c.ID, "err", err)
		return true
	}
	if !v.OK {
		s.log().Info("stopped an agent's own turn past its budget", "chat", c.ID, "reason", v.Reason)
	}
	return v.OK
}

// Subject is a card's subject: "Atlas has used its 48 turns of the day".
func Subject(name string, used int) string {
	if used == 1 {
		return name + " has used its 1 turn of the day"
	}
	return fmt.Sprintf("%s has used its %d turns of the day", name, used)
}

func (s *Service) waiting(ctx context.Context, sb store.Sandbox, d store.TurnDay, week *WeekUse, id string) Verdict {
	return Verdict{Card: id, Reason: subject(s.name(ctx, sb), d, week) + ", and the card that asks the user for more waits for an answer"}
}

// name is the teammate's name, for a verdict's words.
func (s *Service) name(ctx context.Context, sb store.Sandbox) string {
	if tm, err := s.Store.Teammate(ctx, sb.EnvironmentID, sb.TeammateID); err == nil {
		return tm.Name
	}
	return "The teammate"
}

// decide settles a card: Allow gives More turns that day, Deny (Not today) refuses the
// teammate's own turns until the next, and Dismiss closes the card, which holds them for an
// hour before Studio asks again.
func (s *Service) decide(ctx context.Context, a store.Approval, d integrations.Decision) error {
	c, err := ReadCard(a)
	if err != nil {
		return fmt.Errorf("teammate.budget card: %w", err)
	}
	var status string
	more, until, refused := 0, 0, false
	switch d.Action {
	case integrations.Allow:
		status, c.State, more = store.StatusApproved, Allowed, c.More
		if c.Week != nil {
			more, until = 0, c.Used+c.More
		}
	case integrations.Deny:
		status, c.State, refused = store.StatusDenied, Refused, true
	case integrations.Dismiss:
		status, c.State = store.StatusDismissed, Dismissed
	default:
		return fmt.Errorf("%w %q", integrations.ErrAction, d.Action)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	err = s.Store.DecideTurnCard(ctx, store.TurnAnswer{EnvironmentID: a.EnvironmentID, ApprovalID: a.ID, Status: status, Payload: raw,
		TeammateID: c.TeammateID, Day: c.Day, More: more, WeekUntil: until, Refused: refused})
	if errors.Is(err, store.ErrNotFound) {
		return store.ErrApprovalDecided
	}
	if err != nil {
		return err
	}
	s.publish(a.EnvironmentID, a.ID)
	return nil
}

// closeCard closes a day's card that no longer asks anything, as state says: its day ended
// (Expired), or the user raised the budget past the day's turns (Raised).
func (s *Service) closeCard(ctx context.Context, d store.TurnDay, state string) {
	a, err := s.Store.Approval(ctx, d.EnvironmentID, d.ApprovalID)
	if err == nil && a.Status == store.StatusPending {
		raw := a.Payload
		if c, err := ReadCard(a); err == nil {
			c.State = state
			if b, err := json.Marshal(c); err == nil {
				raw = b
			}
		}
		if err := s.Store.DecideApprovalPayload(ctx, d.EnvironmentID, a.ID, store.StatusDismissed, raw); err == nil {
			s.publish(d.EnvironmentID, a.ID)
		}
	}
	if err := s.Store.ForgetTurnDayApproval(ctx, d.TeammateID, d.Day, d.ApprovalID); err != nil {
		s.log().Warn("closing a turn budget card", "teammate", d.TeammateID, "err", err)
	}
}

// closePast closes the cards of the days before today, which no longer ask anything, and
// forgets those days.
func (s *Service) closePast(ctx context.Context) error {
	today := Day(s.now())
	list, err := s.Store.AskingTurnDays(ctx, today)
	if err != nil {
		return err
	}
	for _, d := range list {
		s.closeCard(ctx, d, Expired)
	}
	return s.Store.PruneTurnDays(ctx, today)
}

// Usage is a teammate's turn budget and its turns of today, for its settings.
type TurnBudget struct {
	PerDay int            `json:"perDay" minimum:"0" maximum:"1000" doc:"Turns a day the teammate's agent may start without you; 0 for no limit"`
	Day    string         `json:"day" doc:"Studio's local date"`
	Used   int            `json:"used" doc:"The turns it started today"`
	Kinds  map[string]int `json:"kinds" doc:"Of those, how many of each kind: schedule, reminder, watch, job, scan, ask, next, own"`
	Extra  int            `json:"extra" doc:"The turns you allowed past the budget today"`
	Card   string         `json:"card,omitempty" doc:"The card that asks you for more, while one does"`
	// Refused is set once you said not today.
	Refused bool `json:"refused,omitempty"`
	// Subscription is set for a provider whose week a share can be given of.
	Subscription bool     `json:"subscription,omitempty" doc:"Whether its provider is a subscription, so weekShare can limit it"`
	WeekShare    int      `json:"weekShare" minimum:"0" maximum:"100" doc:"The percent of the subscription's week it may use before its agent starts no more turns without you; 0 for no limit"`
	Week         *WeekUse `json:"week,omitempty" doc:"This week's use; absent until the provider said how much of it is used"`
}

// Usage returns a teammate's budget and today's turns.
func (s *Service) Usage(ctx context.Context, envID, teammateID string) (TurnBudget, error) {
	limit, err := s.Store.TeammateTurnBudget(ctx, envID, teammateID)
	if err != nil {
		return TurnBudget{}, err
	}
	u := TurnBudget{PerDay: limit, Day: Day(s.now()), Kinds: map[string]int{}}
	w, err := s.Store.TeammateWeek(ctx, envID, teammateID, s.now())
	if err != nil {
		return TurnBudget{}, err
	}
	u.Subscription, u.WeekShare = allowance.Subscription(w.Kind), w.Share
	if !w.Provider.ResetsAt.IsZero() {
		use := weekUse(w)
		u.Week = &use
	}
	d, err := s.Store.TeammateTurnDay(ctx, teammateID, u.Day)
	if errors.Is(err, store.ErrNotFound) {
		return u, nil
	}
	if err != nil {
		return u, err
	}
	u.Used, u.Kinds, u.Extra, u.Refused = d.Turns, d.Kinds, d.Extra, d.Refused
	if d.ApprovalID != "" {
		if a, err := s.Store.Approval(ctx, envID, d.ApprovalID); err == nil && a.Status == store.StatusPending {
			u.Card = a.ID
		}
	}
	return u, nil
}

// ErrInvalid refuses a budget out of range.
var ErrInvalid = errors.New("invalid turn budget")

// SetPerDay sets a teammate's turns a day, 0 for no limit. A pending card whose turns the new
// budget covers closes as raised at the next turn.
func (s *Service) SetPerDay(ctx context.Context, envID, teammateID string, n int) (TurnBudget, error) {
	if n < 0 || n > MaxPerDay {
		return TurnBudget{}, fmt.Errorf("%w: a teammate starts 0 (no limit) to %d turns a day on its own", ErrInvalid, MaxPerDay)
	}
	if err := s.Store.SetTeammateTurnBudget(ctx, envID, teammateID, n); err != nil {
		return TurnBudget{}, err
	}
	return s.raised(ctx, envID, teammateID)
}

// SetWeekShare sets the percent of its subscription's week a teammate may use before its agent
// starts no more turns without the user, 0 for no limit.
func (s *Service) SetWeekShare(ctx context.Context, envID, teammateID string, share int) (TurnBudget, error) {
	if share < 0 || share > 100 {
		return TurnBudget{}, fmt.Errorf("%w: a share of the week is 0 (no limit) to 100 percent", ErrInvalid)
	}
	if err := s.Store.SetTeammateWeekShare(ctx, envID, teammateID, share); err != nil {
		return TurnBudget{}, err
	}
	return s.raised(ctx, envID, teammateID)
}

// raised is the budget after a change of it, which closes a pending card it covers.
func (s *Service) raised(ctx context.Context, envID, teammateID string) (TurnBudget, error) {
	u, err := s.Usage(ctx, envID, teammateID)
	covered := (u.PerDay == 0 || u.Used < u.PerDay+u.Extra) && (u.Week == nil || u.WeekShare == 0 || u.Week.Used < float64(u.WeekShare))
	if err == nil && u.Card != "" && covered {
		s.closeCard(ctx, store.TurnDay{TeammateID: teammateID, EnvironmentID: envID, Day: u.Day, ApprovalID: u.Card}, Raised)
		u.Card = ""
	}
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicTeammates, EnvironmentID: envID, TeammateID: teammateID})
	}
	return u, err
}

func (s *Service) publish(envID, approvalID string) {
	if s.Bus != nil {
		s.Bus.Publish(events.Event{Topic: events.TopicApprovals, EnvironmentID: envID, ID: approvalID})
	}
}
