package heartbeat

import (
	"context"
	"errors"
	"slices"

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
		// An agent that still works in the background, on an earlier run's task or the user's,
		// keeps its session: the run goes on in it.
		switch err := s.Chats.NewSession(ctx, env, c.ID); {
		case errors.Is(err, chat.ErrBusy):
			fresh = false
		case err != nil:
			return skip("the thread could not start a new session: %v", err), nil
		}
	}
	if fresh {
		from.Fresh = true
		var err error
		if last, err = s.lastRunMessage(ctx, env, c.ID); err != nil {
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

// lastRunMessage returns the final message of the agent's in the turn of the last run that
// went into a chat: what the run reported. "" for none.
func (s *Service) lastRunMessage(ctx context.Context, env, chatID string) (string, error) {
	run, err := s.Store.LastTaskRunOfChat(ctx, env, chatID)
	if errors.Is(err, store.ErrNotFound) || err == nil && run.TurnSeq == 0 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	it, err := s.Store.LastChatItemOfTurn(ctx, chatID, chat.KindAgent, run.TurnSeq)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if v := chat.ItemView(it); v.Text != nil {
		return v.Text.Text, nil
	}
	return "", nil
}

// sendInto sends run from into chat chatID, the task's thread, where a turn runs: into the
// turn of its last run, or, when that turn isn't a run's (the user works in the thread) or
// doesn't take messages now, into the thread's queue, to go as the next turn with the whole
// run's message. A queued run is logged queued until it goes (settleQueued).
func (s *Service) sendInto(ctx context.Context, env, chatID string, launch chat.Launch, t store.Task, from *chat.FromRun) (verdict, error) {
	running, err := s.Store.LastChatTurn(ctx, chatID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return verdict{}, err
	}
	last, err := s.Store.LastTaskRunOfChat(ctx, env, chatID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return verdict{}, err
	}
	if err == nil && running.Seq > 0 && last.TurnSeq == running.Seq {
		steered := *from
		steered.Steered = true
		ok, err := s.Chats.SteerRunning(ctx, env, chatID, chat.Prompt{Text: SteerMessage, Run: &steered})
		if err != nil {
			return skip("the run could not be sent into the last one: %v", err), nil
		}
		if ok {
			*from = steered
			return verdict{outcome: store.BeatStarted, chat: chatID, turn: running.Seq}, nil
		}
		// The turn doesn't take messages now, or just ended: the run waits for the chat.
	}
	envID, runID := env, from.RunID
	sent := func() { s.settleQueued(context.Background(), envID, chatID, runID) }
	_, queued, err := s.Chats.Enqueue(ctx, env, chatID, launch, chat.Prompt{Text: runMessage(t, resumed, ""), Run: from}, sent)
	if err != nil {
		return skip("the run could not be sent into its thread: %v", err), nil
	}
	v := verdict{outcome: store.BeatStarted, chat: chatID, queued: queued}
	if !queued {
		if tr, err := s.Store.LastChatTurn(ctx, chatID); err == nil {
			v.turn = tr.Seq
		}
	}
	return v, nil
}

// lostRun is why a run that waited in its thread's queue was skipped.
const lostRun = "the run waited in its thread's queue and didn't go: it was taken off the queue, or Studio restarted"

// settleQueued settles run runID, which waited in the queue of its thread chatID: started in
// the turn its message went into, else, once it is in the queue no more, skipped.
func (s *Service) settleQueued(ctx context.Context, env, chatID, runID string) {
	seq, err := s.Store.RunMessageTurn(ctx, chatID, runID)
	switch {
	case err == nil:
		err = s.Store.SetTaskRunTurn(ctx, env, runID, seq)
	case errors.Is(err, store.ErrNotFound):
		if slices.ContainsFunc(s.Chats.Queued(chatID), func(q chat.QueuedPrompt) bool { return q.RunID == runID }) {
			return
		}
		_, err = s.Store.SkipQueuedTaskRun(ctx, env, runID, lostRun)
	}
	if err != nil {
		s.log().Warn("task runs: settle a queued run", "chat", chatID, "run", runID, "err", err)
		return
	}
	s.publish(env)
}

// settleQueuedRuns settles the runs logged queued: each tick, so a run taken off its thread's
// queue, or lost as Studio stopped, is logged skipped with why.
func (s *Service) settleQueuedRuns(ctx context.Context) {
	runs, err := s.Store.QueuedTaskRuns(ctx)
	if err != nil {
		s.log().Warn("task runs: list queued runs", "err", err)
		return
	}
	for _, r := range runs {
		s.settleQueued(ctx, r.EnvironmentID, r.ChatID, r.ID)
	}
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
func (s *Service) compact(ctx context.Context, c store.Chat, t store.ChatTurn, run chat.FromRun) {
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
	// Only right after the run: a message of the user's waiting, or a turn since, is the user's
	// conversation, which a compaction would cut into. The next run starts a new session then.
	if len(s.Chats.Queued(c.ID)) > 0 {
		return
	}
	if last, err := s.Store.LastChatTurn(ctx, c.ID); err != nil || last.Seq != t.Seq {
		return
	}
	from := &chat.FromRun{TaskID: task.ID, RunID: run.RunID, DueAt: run.DueAt, At: s.now(), Compact: true}
	if _, _, err := s.Chats.Enqueue(ctx, c.EnvironmentID, c.ID, launch, chat.Prompt{Text: CompactPrompt, Run: from, First: true}, nil); err != nil {
		s.log().Warn("task runs: compact the thread", "chat", c.ID, "err", err)
	}
}
