package heartbeat

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/harness"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// A task's runs continue one thread (docs/teammates.md#scheduled-tasks), the chat
// teammate_tasks.run_chat_id names, unless its schedule's thread is new. The agent keeps the
// conversation from run to run: a run resumes its session. A run whose context ended at least
// half full is followed by Studio's /compact, where the harness compacts on request; a run
// that still finds the context that full, or doesn't know how full it is, starts a new session
// in the same thread, with the last run's final message and the path of the task's notes.

// lastRunBytes bounds the last run's message a run that starts a new session gets.
const lastRunBytes = 2 << 10

// CompactPrompt is what Studio sends to compact a thread's conversation: the command every
// harness's agent takes (harness.Compactor).
const CompactPrompt = "/compact"

// SteerMessage is the message of a run due while the task's last run still works, which goes
// into that turn.
const SteerMessage = "The next scheduled run of this task is due while you still work on the last one. " +
	"Finish that work; if this run's task still needs doing then, do it too. One short final report covers both."

// sendRun sends run from's prompt into the task's thread, or into a chat of its own for a
// schedule whose thread is new or a thread that is gone.
func (s *Service) sendRun(ctx context.Context, sb store.Sandbox, launch chat.Launch, model string, t store.Task, from *chat.FromRun) (verdict, error) {
	env := sb.EnvironmentID
	thread := !t.Schedule.NewThreads()
	var c store.Chat
	var made, fresh bool
	if thread {
		var ok bool
		var err error
		if c, ok, err = s.thread(ctx, t, sb, launch.Harness.Name()); err != nil {
			return verdict{}, err
		}
		if ok {
			if fresh, err = s.contextFull(ctx, c.ID); err != nil {
				return verdict{}, err
			}
		}
		made = !ok
	}
	if made || !thread {
		at := from.At
		if from.DueAt != nil {
			at = *from.DueAt
		}
		title := runTitle(t, at)
		if thread {
			title = clip(t.Title, 160) // the thread is the task's
		}
		var err error
		if c, err = s.Chats.CreateRun(ctx, sb, launch.Harness.Name(), t.ID, title, model); err != nil {
			return skip("the chat could not be made: %v", err), nil
		}
		if thread {
			if err := s.Store.SetTaskRunChat(ctx, env, t.ID, c.ID); err != nil {
				_ = s.Chats.Delete(context.WithoutCancel(ctx), env, c.ID)
				return verdict{}, err
			}
		}
	}
	last := ""
	if fresh {
		if err := s.Chats.NewSession(ctx, env, c.ID); err != nil {
			return skip("the thread could not start a new session: %v", err), nil
		}
		from.Fresh = true
		if it, err := s.Store.LastChatItem(ctx, c.ID, chat.KindAgent); err == nil {
			if v := chat.ItemView(it); v.Text != nil {
				last = v.Text.Text
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return verdict{}, err
		}
	}
	how := resumed
	switch {
	case !thread:
		how = ownChat
	case made:
		how = newThread
	case fresh:
		how = freshStart
	}
	turn, err := s.Chats.Send(ctx, env, c.ID, launch, chat.Prompt{Text: runMessage(t, how, last), Run: from})
	if err != nil {
		if made || !thread {
			_ = s.Chats.Delete(context.WithoutCancel(ctx), env, c.ID)
		}
		return skip("the chat did not start: %v", err), nil
	}
	return verdict{outcome: store.BeatStarted, chat: c.ID, turn: turn.Seq}, nil
}

// sendInto sends run from into chat chatID of the task, whose last run still works: into its
// turn, or, when that turn isn't a run's (the user works in the thread), as the next turn.
func (s *Service) sendInto(ctx context.Context, env, chatID string, launch chat.Launch, t store.Task, from *chat.FromRun) (verdict, error) {
	running, err := s.Store.LastChatTurn(ctx, chatID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return verdict{}, err
	}
	last, err := s.Store.LastTaskRunOfChat(ctx, env, chatID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return verdict{}, err
	}
	sent := func() {
		if tr, err := s.Store.LastChatTurn(context.Background(), chatID); err == nil {
			_ = s.Store.SetTaskRunTurn(context.Background(), env, from.RunID, tr.Seq)
		}
	}
	if err == nil && running.Seq > 0 && last.TurnSeq == running.Seq {
		from.Steered = true
		d, err := s.Chats.Steer(ctx, env, chatID, launch, chat.Prompt{Text: SteerMessage, Run: from}, nil)
		if err != nil {
			return skip("the run could not be sent into the last one: %v", err), nil
		}
		if d.Steered {
			return verdict{outcome: store.BeatStarted, chat: chatID, turn: running.Seq}, nil
		}
		// The turn ended meanwhile: the message waits for the chat, which it is now alone in.
		return verdict{outcome: store.BeatStarted, chat: chatID}, nil
	}
	how := resumed
	if t.Schedule.NewThreads() {
		how = ownChat
	}
	_, queued, err := s.Chats.Enqueue(ctx, env, chatID, launch, chat.Prompt{Text: runMessage(t, how, ""), Run: from}, sent)
	if err != nil {
		return skip("the run could not be sent into its thread: %v", err), nil
	}
	v := verdict{outcome: store.BeatStarted, chat: chatID}
	if !queued {
		if tr, err := s.Store.LastChatTurn(ctx, chatID); err == nil {
			v.turn = tr.Seq
		}
	}
	return v, nil
}

// thread returns the task's thread when a run can go on in it: it exists, is on the run's
// computer and harness, and is a chat, not the terminal's or one whose session is gone. A
// thread that can't is replaced.
func (s *Service) thread(ctx context.Context, t store.Task, sb store.Sandbox, harnessName string) (store.Chat, bool, error) {
	if t.RunChatID == "" {
		return store.Chat{}, false, nil
	}
	c, err := s.Store.Chat(ctx, t.EnvironmentID, t.RunChatID)
	if errors.Is(err, store.ErrNotFound) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	ok := c.SandboxID == sb.ID && c.Harness == harnessName && c.State == store.ChatIdle
	return c, ok, nil
}

// contextFull reports whether a thread's conversation is too full to go on in: its latest turn
// that said how full the context was had it at least half full, or no turn ever said.
func (s *Service) contextFull(ctx context.Context, chatID string) (bool, error) {
	t, err := s.Store.LastChatTurnWithUsage(ctx, chatID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return halfFull(chat.TurnView(t).Usage), nil
}

// halfFull reports whether a turn's usage has the context at least half full.
func halfFull(u *chat.TurnUsage) bool {
	return u != nil && u.ContextUsed != nil && u.ContextSize != nil && *u.ContextSize > 0 && 2**u.ContextUsed >= *u.ContextSize
}

// compact sends Studio's /compact into the task's thread c after the turn t of run, when t
// left the context at least half full and the harness compacts on request. It goes once the
// turn is over, before anything else waits for the chat.
func (s *Service) compact(ctx context.Context, c store.Chat, t store.ChatTurn, run store.TaskRun) {
	if !halfFull(chat.TurnView(t).Usage) || s.Plan == nil {
		return
	}
	task, err := s.Store.Task(ctx, c.EnvironmentID, c.TaskID)
	if err != nil || task.Schedule == nil || task.Schedule.NewThreads() || task.RunChatID != c.ID {
		return
	}
	sb, err := s.Store.Sandbox(ctx, c.EnvironmentID, c.SandboxID)
	if err != nil {
		return
	}
	launch, err := s.Plan(ctx, sb, c.Model)
	if err != nil || launch.Harness == nil || launch.Harness.Name() != c.Harness || !harness.CompactsOnRequest(launch.Harness) {
		return // the next run starts a new session
	}
	from := &chat.FromRun{TaskID: task.ID, RunID: run.ID, DueAt: run.DueAt, At: s.now(), Compact: true}
	if _, _, err := s.Chats.Enqueue(ctx, c.EnvironmentID, c.ID, launch, chat.Prompt{Text: CompactPrompt, Run: from}, nil); err != nil {
		s.log().Warn("task runs: compact the thread", "chat", c.ID, "err", err)
	}
}
