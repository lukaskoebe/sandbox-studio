// Package retry tries a turn again that nobody is behind (a scheduled run, a check-in, a reminder,
// the news of a job or a watch) when its model was at a limit or down
// (docs/design/scheduled-tasks.md#tried-again). The user's own messages are theirs to send again.
package retry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/fallback"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/tasks"
)

const (
	// MaxTries is how often a turn is tried again.
	MaxTries = 6
	// every is how often Run looks for due retries.
	every = 30 * time.Second
	// margin is how long after a limit's reset a turn goes, as clocks differ.
	margin = time.Minute
	// spread is how much later than its time a try goes at most, at random: the chats that met the
	// same limit or outage don't all come back in the same minute.
	spread = 5 * time.Minute
	// busyFor is how long a due retry waits while another chat works on the computer.
	busyFor = time.Hour
	// sendFor bounds one try: the computer may have to start.
	sendFor = 20 * time.Minute
)

// GoOn is the message of a try whose turn had begun its work, while the chat did nothing else since.
const GoOn = "This message is from Sandbox Studio, not the user. Your last request to the model failed, as its provider was at a limit or down, " +
	"and it is tried again now. Go on with the last message where you stopped. What you finished is done: don't do it twice."

// goOnWith begins the message of a try whose turn had begun its work before others: it names the
// message, which isn't the chat's last any more.
const goOnWith = "This message is from Sandbox Studio, not the user. Your request to the model for the message below failed earlier, as its provider was at a limit or down, " +
	"and it is tried again now. Go on with it where you stopped. What you finished is done: don't do it twice.\n\n"

// NotNow keeps a try back until a time, without counting it, as when the teammate used its turns of
// the day.
type NotNow struct {
	Until  time.Time
	Reason string
}

func (e NotNow) Error() string { return e.Reason }

// Never ends a retry, as when the teammate may not do that by itself any more.
type Never struct{ Reason string }

func (e Never) Error() string { return e.Reason }

// Chats is the part of the chat service retries use.
type Chats interface {
	AddRetryMarker(ctx context.Context, envID, chatID, text string) error
}

// Service keeps the turns to try again and sends them.
type Service struct {
	Store *store.Store
	Chats Chats
	// Why tells whether a chat's turn that failed with text failed for its provider's limit or
	// outage, and for how long to leave it alone.
	Why func(ctx context.Context, c store.Chat, text string) (fallback.Failure, bool)
	// Send writes a prompt into a chat, starting its computer if it is off. claim runs once the
	// computer is ready, right before: its error keeps the prompt back.
	Send func(ctx context.Context, envID, chatID string, p chat.Prompt, claim func(context.Context) error) error
	Log  *slog.Logger
	Now  func() time.Time // time.Now when nil
	// Random is a random time below most; rand.N when nil.
	Random func(most time.Duration) time.Duration

	mu      sync.Mutex
	sending map[string]bool // by sandbox
	wg      sync.WaitGroup
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// spreadOut is t, up to spread later, or up to half of wait when that is less.
func (s *Service) spreadOut(t time.Time, wait time.Duration) time.Time {
	most := min(spread, wait/2)
	if most <= 0 {
		return t
	}
	if s.Random != nil {
		return t.Add(s.Random(most))
	}
	return t.Add(rand.N(most))
}

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Run sends the due retries until ctx ends, and returns once the tries under way have ended too.
func (s *Service) Run(ctx context.Context) {
	defer s.Wait()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.sendDue(ctx)
		}
	}
}

// Recover runs at startup, after the chats': a try that Studio's stop kept from its chat goes again.
// One whose turn began was cut off like any other turn, which the chat says.
func (s *Service) Recover(ctx context.Context) error {
	list, err := s.Store.RunningTurnRetries(ctx)
	if err != nil {
		return err
	}
	for _, r := range list {
		turns, err := s.Store.ChatTurnsFrom(ctx, r.ChatID, r.TrySeq)
		if err != nil {
			return err
		}
		if len(turns) > 0 {
			err = s.Store.ClearTurnRetry(ctx, r.ChatID, r.TurnSeq)
		} else {
			r.DueAt, r.TrySeq = s.now(), 0
			err = s.Store.SetTurnRetry(ctx, r)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Use gives the service what it needs of the API server, which is made after the chats.
func (s *Service) Use(chats Chats, why func(context.Context, store.Chat, string) (fallback.Failure, bool),
	send func(context.Context, string, string, chat.Prompt, func(context.Context) error) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Chats, s.Why, s.Send = chats, why, send
}

// ready reports whether Use was called.
func (s *Service) ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Why != nil
}

// Wait waits for the tries under way.
func (s *Service) Wait() { s.wg.Wait() }

// TurnEnded is told that a turn of a chat ended (chat.Service.OnTurnEnd). One nobody is behind that
// failed for its model is kept to be tried again. The end of one with a message of the user's
// forgets the chat's retries.
func (s *Service) TurnEnded(c store.Chat, t store.ChatTurn) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.turnEnded(ctx, c, t); err != nil {
		s.log().Warn("retry: a turn's end", "chat", c.ID, "err", err)
	}
}

func (s *Service) turnEnded(ctx context.Context, c store.Chat, t store.ChatTurn) error {
	if !t.Alone {
		return s.Store.ClearTurnRetries(ctx, c.ID)
	}
	list, err := s.Store.TurnRetries(ctx, c.ID)
	if err != nil {
		return err
	}
	// The retry whose try ended, or a new one of this turn.
	r, had := store.TurnRetry{ChatID: c.ID, EnvironmentID: c.EnvironmentID, TurnSeq: t.Seq}, false
	for _, o := range list {
		switch {
		case !o.DueAt.IsZero() || o.TrySeq > t.Seq:
		case o.TrySeq == t.Seq:
			r, had = o, true
		default: // its try's end passed Studio by
			if err := s.Store.ClearTurnRetry(ctx, c.ID, o.TurnSeq); err != nil {
				return err
			}
		}
	}
	forget := func() error {
		if !had {
			return nil
		}
		return s.Store.ClearTurnRetry(ctx, c.ID, r.TurnSeq)
	}
	if t.StopReason != chat.StopInterrupted || !s.ready() {
		return forget()
	}
	it, err := s.Store.LastChatItemOfTurn(ctx, c.ID, chat.KindMarker, t.Seq)
	if errors.Is(err, store.ErrNotFound) {
		return forget()
	}
	if err != nil {
		return err
	}
	m := chat.ItemView(it).Marker
	if m == nil || m.Kind != chat.MarkerError {
		return forget() // Studio or the agent went away, which says nothing of the model
	}
	why, ok := s.Why(ctx, c, m.Text)
	if !ok {
		return forget()
	}
	p, over, err := s.prompt(ctx, r)
	if err != nil || over || p.Text == "" || p.Peer != nil || p.Run != nil && p.Run.Compact {
		// Nothing was sent, as when the harness went on by itself; the teammate who asked hears at
		// once that there is no answer; and Studio's /compact is no work.
		return errors.Join(err, forget())
	}
	r.Tries, r.TrySeq = r.Tries+1, 0
	if r.Tries > MaxTries {
		return errors.Join(forget(), s.Chats.AddRetryMarker(ctx, c.EnvironmentID, c.ID,
			fmt.Sprintf("Studio tried this again %d times and leaves it now.", MaxTries)))
	}
	now := s.now()
	due := s.spreadOut(now.Add(why.For+margin), 2*spread)
	if !why.Limit {
		// An outage: 5 minutes, then 10, 20 … up to an hour.
		wait := min(5*time.Minute<<(r.Tries-1), time.Hour)
		due = s.spreadOut(now.Add(wait), wait)
	}
	next, on, err := s.nextRun(ctx, c, p, now)
	if err != nil {
		return err
	}
	if !on || !next.IsZero() && !next.After(due) {
		return forget() // the routine's next run comes first, and does its work
	}
	r.DueAt = due
	if err := s.Store.SetTurnRetry(ctx, r); err != nil {
		return err
	}
	return s.Chats.AddRetryMarker(ctx, c.EnvironmentID, c.ID, fmt.Sprintf("Studio tries this again at %s, unless you write here first.", clock(due, now)))
}

// clock is t in Studio's time, with the day when it isn't today.
func clock(t, now time.Time) string {
	t, now = t.In(time.Local), now.In(time.Local)
	if t.Format(time.DateOnly) != now.Format(time.DateOnly) {
		return t.Format("Mon 2 Jan 15:04")
	}
	return t.Format("15:04")
}

// nextRun is when the routine whose run p is runs next by itself; zero for none, and for a prompt
// that is no run, such as a job's news in the routine's chat. on is false once the user paused or
// ended the routine.
func (s *Service) nextRun(ctx context.Context, c store.Chat, p chat.Prompt, now time.Time) (next time.Time, on bool, err error) {
	switch {
	case p.Run == nil:
	case c.TaskID != "":
		t, err := s.Store.Task(ctx, c.EnvironmentID, c.TaskID)
		if errors.Is(err, store.ErrNotFound) {
			return next, false, nil
		}
		if err != nil {
			return next, false, err
		}
		if t.Schedule == nil || t.Schedule.Paused || t.Status == store.TaskDone {
			return next, false, nil
		}
		if t.NextRunAt != nil {
			next = *t.NextRunAt
		}
	case c.Heartbeat:
		tm, err := s.Store.Teammate(ctx, c.EnvironmentID, c.TeammateID)
		if errors.Is(err, store.ErrNotFound) || err == nil && tm.Heartbeat == nil {
			return next, false, nil
		}
		if err != nil {
			return next, false, err
		}
		next = tasks.NextCheckIn(*tm.Heartbeat, tm.ID, tm.HeartbeatAt, now.In(time.Local))
	}
	return next, true, nil
}

// prompt is what a failed turn is tried again with: its own message while the agent had done
// nothing since, else GoOn, or the message under goOnWith when the chat went on with others. over is
// set once there is nothing to try again: the user wrote in the chat or undid the turn, or the
// routine ran again since.
func (s *Service) prompt(ctx context.Context, r store.TurnRetry) (p chat.Prompt, over bool, err error) {
	turns, err := s.Store.ChatTurnsFrom(ctx, r.ChatID, r.TurnSeq)
	if err != nil {
		return p, false, err
	}
	if len(turns) == 0 || turns[0].Seq != r.TurnSeq || turns[0].UndoneAt != nil {
		return p, true, nil
	}
	begun, others := false, false
	for i, t := range turns {
		if !t.Alone {
			return p, true, nil
		}
		said, worked, err := s.turn(ctx, t)
		if err != nil {
			return p, false, err
		}
		begun = begun || worked
		if i == 0 {
			p = said
			continue
		}
		if p.Run != nil && said.Run != nil && !said.Run.Compact && said.Run.RunID != p.Run.RunID {
			return p, true, nil
		}
		// A try has the message itself, or one of the two that go on with it.
		others = others || said.Text != p.Text && said.Text != GoOn && !strings.HasPrefix(said.Text, goOnWith)
	}
	switch {
	case p.Text == "" || !begun:
	case others:
		p.Text = goOnWith + p.Text
	default:
		p.Text = GoOn
	}
	return p, false, nil
}

// turn is the message a turn began with, and whether the agent did anything in it.
func (s *Service) turn(ctx context.Context, t store.ChatTurn) (p chat.Prompt, worked bool, err error) {
	items, err := s.Store.ChatItems(ctx, t.ChatID, t.ID)
	if err != nil {
		return p, false, err
	}
	failure := ""
	for _, it := range items {
		if m := chat.ItemView(it).Marker; m != nil && m.Kind == chat.MarkerError {
			failure = m.Text
		}
	}
	for _, it := range items {
		switch v := chat.ItemView(it); {
		case v.User != nil && p.Text == "":
			p = v.User.Prompt()
		case v.Tool != nil:
			worked = true
		case it.Kind == chat.KindAgent && v.Text != nil:
			// Some agents also write the failure as their message.
			said := strings.TrimSpace(v.Text.Text)
			worked = worked || said != "" && !strings.Contains(failure, said)
		}
	}
	return p, worked, nil
}

var (
	// errOver keeps a try back for good: the user wrote in the chat, say.
	errOver = errors.New("the chat went on")
	// errLater keeps it back until the chat's own turn ended.
	errLater = errors.New("the chat works on something else")
)

// sendDue starts the tries that are due, one at a time on each computer.
func (s *Service) sendDue(ctx context.Context) {
	now := s.now()
	list, err := s.Store.DueTurnRetries(ctx, now)
	if err != nil {
		s.log().Warn("retry: list due retries", "err", err)
		return
	}
	for _, r := range list {
		c, p, err := s.next(ctx, r)
		if errors.Is(err, errOver) {
			err = s.Store.ClearTurnRetry(ctx, r.ChatID, r.TurnSeq)
			if err == nil {
				continue
			}
		}
		if err != nil {
			if !errors.Is(err, errLater) {
				s.log().Warn("retry: a due retry", "chat", r.ChatID, "err", err)
			}
			continue
		}
		if !s.enter(c.SandboxID) {
			continue
		}
		if busy, err := s.busy(ctx, c); err != nil || busy && now.Sub(r.DueAt) < busyFor {
			s.leave(c.SandboxID)
			continue
		}
		s.wg.Go(func() {
			defer s.leave(c.SandboxID)
			ctx, cancel := context.WithTimeout(ctx, sendFor)
			defer cancel()
			if err := s.send(ctx, r, p); err != nil {
				s.log().Warn("retry: try a turn again", "chat", r.ChatID, "err", err)
			}
		})
	}
}

// next is the chat a due retry goes to and its message; errOver when it isn't to go any more, as
// its routine was paused or the chat takes no prompts, and errLater while a turn runs in the chat.
func (s *Service) next(ctx context.Context, r store.TurnRetry) (c store.Chat, p chat.Prompt, err error) {
	c, err = s.Store.Chat(ctx, r.EnvironmentID, r.ChatID)
	if errors.Is(err, store.ErrNotFound) {
		return c, p, errOver
	}
	if err != nil {
		return c, p, err
	}
	if c.State != store.ChatIdle && c.State != store.ChatRunning {
		return c, p, errOver
	}
	p, over, err := s.prompt(ctx, r)
	if err != nil {
		return c, p, err
	}
	if over || p.Text == "" {
		return c, p, errOver
	}
	_, on, err := s.nextRun(ctx, c, p, s.now())
	if err != nil {
		return c, p, err
	}
	if !on {
		return c, p, errOver
	}
	if c.State == store.ChatRunning {
		return c, p, errLater
	}
	return c, p, nil
}

// busy reports whether another chat works on c's computer: the try waits for it, as a run does.
func (s *Service) busy(ctx context.Context, c store.Chat) (bool, error) {
	chats, err := s.Store.Chats(ctx, c.EnvironmentID, c.SandboxID)
	if err != nil {
		return false, err
	}
	for _, o := range chats {
		if o.State == store.ChatRunning {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) send(ctx context.Context, r store.TurnRetry, p chat.Prompt) error {
	try := 0 // the turn of the try, once it was about to go
	err := s.Send(ctx, r.EnvironmentID, r.ChatID, p, func(ctx context.Context) error {
		// Starting the computer may have taken minutes.
		_, again, err := s.next(ctx, r)
		if err != nil {
			return err
		}
		if again.Text != p.Text {
			return errLater // the chat went on: the next round has the message for that
		}
		last, err := s.Store.LastChatTurn(ctx, r.ChatID)
		if err != nil {
			return err
		}
		tried := r
		tried.DueAt, tried.TrySeq = time.Time{}, last.Seq+1 // its end says what comes next
		if err := s.Store.SetTurnRetry(ctx, tried); err != nil {
			return err
		}
		try = tried.TrySeq
		return nil
	})
	var later NotNow
	var never Never
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errLater):
		return nil // it stays due
	case errors.Is(err, errOver):
		return s.Store.ClearTurnRetry(ctx, r.ChatID, r.TurnSeq)
	case errors.As(err, &never):
		return errors.Join(s.Store.ClearTurnRetry(ctx, r.ChatID, r.TurnSeq),
			s.Chats.AddRetryMarker(ctx, r.EnvironmentID, r.ChatID, "Studio doesn't try this again: "+never.Reason))
	case errors.As(err, &later):
		r.DueAt = s.spreadOut(later.Until, 2*spread) // the teammate's other chats wait for the same time
		return s.Store.SetTurnRetry(ctx, r)
	case errors.Is(ctx.Err(), context.Canceled):
		return err // Studio stops, and its next start goes on (Recover)
	}
	// It didn't go, as when the computer didn't start: another try later, within the same count.
	ctx = context.WithoutCancel(ctx)
	if try > 0 {
		if last, lerr := s.Store.LastChatTurn(ctx, r.ChatID); lerr == nil && last.Seq >= try {
			return err // a turn began after all, whose end decides
		}
	}
	if r.Tries++; r.Tries > MaxTries {
		return errors.Join(err, s.Store.ClearTurnRetry(ctx, r.ChatID, r.TurnSeq), s.Chats.AddRetryMarker(ctx, r.EnvironmentID, r.ChatID,
			"Studio couldn't try this again: "+err.Error()))
	}
	r.DueAt = s.spreadOut(s.now().Add(5*time.Minute), 5*time.Minute)
	return errors.Join(err, s.Store.SetTurnRetry(ctx, r))
}

func (s *Service) enter(sandboxID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sending[sandboxID] {
		return false
	}
	if s.sending == nil {
		s.sending = map[string]bool{}
	}
	s.sending[sandboxID] = true
	return true
}

func (s *Service) leave(sandboxID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sending, sandboxID)
}
