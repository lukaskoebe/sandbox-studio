// Package retry tries a turn again that nobody is behind (a scheduled run, a check-in, a reminder,
// the news of a job or a watch) when its model was at a limit or down
// (docs/design/scheduled-tasks.md#tried-again). The user's own messages are theirs to send again.
package retry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	// busyFor is how long a due retry waits while another chat works on the computer.
	busyFor = time.Hour
	// sendFor bounds one try: the computer may have to start.
	sendFor = 20 * time.Minute
)

// GoOn is the message of a try whose turn had begun its work.
const GoOn = "This message is from Sandbox Studio, not the user. Your last request to the model failed, as its provider was at a limit or down, " +
	"and it is tried again now. Go on with the last message where you stopped. What you finished is done: don't do it twice."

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

func (s *Service) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// Run sends the due retries until ctx ends.
func (s *Service) Run(ctx context.Context) {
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
// failed for its model is kept to be tried again; any other end forgets the chat's retry.
func (s *Service) TurnEnded(c store.Chat, t store.ChatTurn) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.turnEnded(ctx, c, t); err != nil {
		s.log().Warn("retry: a turn's end", "chat", c.ID, "err", err)
	}
}

func (s *Service) turnEnded(ctx context.Context, c store.Chat, t store.ChatTurn) error {
	had, err := s.Store.TurnRetry(ctx, c.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	forget := func() error {
		if had.ChatID == "" {
			return nil
		}
		return s.Store.ClearTurnRetry(ctx, c.ID)
	}
	if !t.Alone || t.StopReason != chat.StopInterrupted || !s.ready() {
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
	if p, err := s.prompt(ctx, c.ID, t); err != nil || p.Text == "" || p.Peer != nil || p.Run != nil && p.Run.Compact {
		// Nothing was sent, as when the harness went on by itself; the teammate who asked hears at
		// once that there is no answer; and Studio's /compact is no work.
		return errors.Join(err, forget())
	}
	tries := 1
	if had.DueAt.IsZero() && t.Seq == had.TurnSeq+1 { // the end of a try, not of another run meanwhile
		tries = had.Tries + 1
	}
	if tries > MaxTries {
		return errors.Join(forget(), s.Chats.AddRetryMarker(ctx, c.EnvironmentID, c.ID,
			fmt.Sprintf("Studio tried this again %d times and leaves it now.", MaxTries)))
	}
	now := s.now()
	due := now.Add(why.For + margin)
	if !why.Limit {
		// An outage: 5 minutes, then 10, 20 … up to an hour.
		due = now.Add(min(5*time.Minute<<(tries-1), time.Hour))
	}
	next, on, err := s.nextRun(ctx, c, now)
	if err != nil {
		return err
	}
	if !on || !next.IsZero() && !next.After(due) {
		return forget() // the routine's next run comes first, and does its work
	}
	if err := s.Store.SetTurnRetry(ctx, store.TurnRetry{ChatID: c.ID, EnvironmentID: c.EnvironmentID, TurnSeq: t.Seq, Tries: tries, DueAt: due}); err != nil {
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

// nextRun is when the routine whose chat c is runs next by itself; zero for none, and for any other
// chat. on is false once the user paused or ended the routine.
func (s *Service) nextRun(ctx context.Context, c store.Chat, now time.Time) (next time.Time, on bool, err error) {
	switch {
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
// nothing, else GoOn, as the agent's session has the message.
func (s *Service) prompt(ctx context.Context, chatID string, t store.ChatTurn) (p chat.Prompt, err error) {
	items, err := s.Store.ChatItems(ctx, chatID, t.ID)
	if err != nil {
		return p, err
	}
	failure, begun := "", false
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
			begun = true
		case it.Kind == chat.KindAgent && v.Text != nil:
			// Some agents also write the failure as their message.
			said := strings.TrimSpace(v.Text.Text)
			begun = begun || said != "" && !strings.Contains(failure, said)
		}
	}
	if begun && p.Text != "" {
		p.Text = GoOn
	}
	return p, nil
}

// errOver keeps a try back whose turn isn't the chat's last any more.
var errOver = errors.New("the chat went on")

// sendDue starts the tries that are due, one at a time on each computer.
func (s *Service) sendDue(ctx context.Context) {
	now := s.now()
	list, err := s.Store.DueTurnRetries(ctx, now)
	if err != nil {
		s.log().Warn("retry: list due retries", "err", err)
		return
	}
	for _, r := range list {
		c, ok, err := s.stands(ctx, r)
		if err == nil && !ok {
			err = s.Store.ClearTurnRetry(ctx, r.ChatID)
		}
		if err != nil {
			s.log().Warn("retry: a due retry", "chat", r.ChatID, "err", err)
			continue
		}
		if !ok || !s.enter(c.SandboxID) {
			continue
		}
		if busy, err := s.busy(ctx, c); err != nil || busy && now.Sub(r.DueAt) < busyFor {
			s.leave(c.SandboxID)
			continue
		}
		s.wg.Go(func() {
			defer s.leave(c.SandboxID)
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendFor)
			defer cancel()
			if err := s.send(ctx, r); err != nil {
				s.log().Warn("retry: try a turn again", "chat", r.ChatID, "err", err)
			}
		})
	}
}

// stands reports whether a retry is still to go: its turn is the chat's last, the chat takes
// prompts, and its routine wasn't paused or ended.
func (s *Service) stands(ctx context.Context, r store.TurnRetry) (store.Chat, bool, error) {
	c, err := s.Store.Chat(ctx, r.EnvironmentID, r.ChatID)
	if errors.Is(err, store.ErrNotFound) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	last, err := s.Store.LastChatTurn(ctx, r.ChatID)
	if err != nil {
		return c, false, err
	}
	if c.State != store.ChatIdle || last.Seq != r.TurnSeq || last.UndoneAt != nil {
		return c, false, nil
	}
	_, on, err := s.nextRun(ctx, c, s.now())
	return c, on, err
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

func (s *Service) send(ctx context.Context, r store.TurnRetry) error {
	last, err := s.Store.LastChatTurn(ctx, r.ChatID)
	if err != nil {
		return err
	}
	p, err := s.prompt(ctx, r.ChatID, last)
	if err != nil {
		return err
	}
	claimed := false
	err = s.Send(ctx, r.EnvironmentID, r.ChatID, p, func(ctx context.Context) error {
		// Starting the computer may have taken minutes.
		if _, ok, err := s.stands(ctx, r); err != nil || !ok {
			return errors.Join(err, errOver)
		}
		claimed = true
		tried := r
		tried.DueAt = time.Time{} // its end says what comes next
		return s.Store.SetTurnRetry(ctx, tried)
	})
	if err == nil {
		return nil
	}
	if errors.Is(err, errOver) {
		return s.Store.ClearTurnRetry(ctx, r.ChatID)
	}
	// It didn't go, as when the computer didn't start: another try later, within the same count.
	ctx = context.WithoutCancel(ctx)
	if r.Tries++; r.Tries > MaxTries {
		return errors.Join(err, s.Store.ClearTurnRetry(ctx, r.ChatID), s.Chats.AddRetryMarker(ctx, r.EnvironmentID, r.ChatID,
			"Studio couldn't try this again: "+err.Error()))
	}
	if claimed {
		if last, lerr := s.Store.LastChatTurn(ctx, r.ChatID); lerr == nil && last.Seq != r.TurnSeq {
			return err // a turn began after all, whose end decides
		}
	}
	r.DueAt = s.now().Add(5 * time.Minute)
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
