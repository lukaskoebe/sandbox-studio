package heartbeat

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/chat"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TurnEnded is told that a turn of a chat ended, before the chat is idle again
// (chat.Service.OnTurnEnd); changed says whether it changed the sandbox's files, or may have.
// It reports whether the turn is news the user is told of: a quiet run or check-in and Studio's
// own /compact aren't.
//
// Quiet is judged per run: the turn a scheduled run of a quiet schedule, or a check-in of quiet
// check-ins, started is quiet when Studio's own records show it did nothing the user must see:
// it ended normally, raised no card, called no MCP tool that doesn't only read, pushed nothing
// and changed no files. The agent's word doesn't count. Its run, its message in the thread and
// the thread are marked quiet; a thread is as quiet as its latest run. A later turn of the
// user's or the agent's own in the thread ends the quiet. A run that left the context at least
// half full is followed by Studio's /compact (thread.go).
func (s *Service) TurnEnded(c store.Chat, t store.ChatTurn, changed bool) bool {
	if c.TaskID == "" && !c.Heartbeat {
		return true
	}
	ctx := context.Background()
	runs, first, compact, user, err := s.turnRuns(ctx, c, t)
	if err != nil {
		s.log().Warn("task runs: the runs of a turn", "chat", c.ID, "err", err)
		return true
	}
	if compact && !user {
		return false // Studio's own, after the run
	}
	if len(runs) == 0 {
		// The user's turn, or the agent's own, in the thread: its latest run isn't quiet now.
		if c.Quiet {
			if last, err := s.Store.LastRunOfChat(ctx, c.EnvironmentID, c.ID); err == nil {
				s.markRuns(ctx, c, []string{last.ID}, false)
			}
		}
		return true
	}
	// The runs are judged from their messages, not their log: the agent may answer before
	// Studio logged the run that sent it (it logs a run once its message went), and the log
	// takes the run's quiet from its message then (store.AddTaskRun).
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.RunID
		if err := s.Store.SetRunTurn(ctx, c.EnvironmentID, r.RunID, t.Seq); err != nil {
			s.log().Warn("task runs: record a run's turn", "chat", c.ID, "err", err)
		}
	}
	quiet := false
	if first && !user { // a turn someone wrote in is theirs too
		if quiet, err = s.quiet(ctx, c, t, changed, runs); err != nil {
			s.log().Warn("task runs: was the run quiet", "chat", c.ID, "err", err)
		}
	}
	if quiet || c.Quiet {
		s.markRuns(ctx, c, ids, quiet)
	}
	s.compact(ctx, c, t, runs[len(runs)-1])
	return !quiet
}

// turnRuns reads the runs whose messages went into turn t of chat c, from the messages: first
// says the turn's own message is a run's, compact that it is Studio's /compact, and user that
// a message in it is no run's: someone wrote in the turn.
func (s *Service) turnRuns(ctx context.Context, c store.Chat, t store.ChatTurn) (runs []chat.FromRun, first, compact, user bool, err error) {
	items, err := s.Store.ChatItems(ctx, c.ID, t.ID)
	if err != nil {
		return nil, false, false, false, err
	}
	seen := false
	for _, it := range items {
		if it.Kind != chat.KindUser {
			continue
		}
		u := chat.ItemView(it).User
		own := !seen
		seen = true
		if u == nil || u.Run == nil {
			user = true
			continue
		}
		if u.Run.Compact {
			compact = compact || own
			continue
		}
		first = first || own
		runs = append(runs, *u.Run)
	}
	return runs, first, compact, user, nil
}

func (s *Service) markRuns(ctx context.Context, c store.Chat, ids []string, quiet bool) {
	if err := s.Chats.MarkRuns(ctx, c.EnvironmentID, c.ID, ids, quiet); err != nil {
		s.log().Warn("runs: mark runs quiet", "chat", c.ID, "quiet", quiet, "err", err)
		return
	}
	s.publish(c.EnvironmentID)
}

// quiet decides whether turn t of chat c, which runs started, was quiet: each is a scheduled
// run of a quiet schedule, or a check-in of quiet check-ins (Run now is the user's ask, so it is
// news), and the turn did nothing the user must see.
func (s *Service) quiet(ctx context.Context, c store.Chat, t store.ChatTurn, changed bool, runs []chat.FromRun) (bool, error) {
	if changed || t.StopReason != acp.StopEndTurn {
		return false, nil
	}
	for _, r := range runs {
		if r.DueAt == nil {
			return false, nil
		}
	}
	if quiet, err := s.quietRoutine(ctx, c, runs[0]); err != nil || !quiet {
		return false, err
	}
	to := s.now()
	if t.EndedAt != nil && t.EndedAt.After(to) {
		to = *t.EndedAt
	}
	facts, err := s.Store.RunFacts(ctx, c.EnvironmentID, c.SandboxID, t.StartedAt, to)
	return err == nil && !facts.Any(), err
}

// quietRoutine reports whether run's routine tells the user only when something changed: the
// task's schedule, or the teammate's check-ins.
func (s *Service) quietRoutine(ctx context.Context, c store.Chat, run chat.FromRun) (bool, error) {
	if run.CheckIn {
		tm, err := s.Store.Teammate(ctx, c.EnvironmentID, c.TeammateID)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil && tm.Heartbeat != nil && tm.Heartbeat.Quiet, err
	}
	task, err := s.Store.Task(ctx, c.EnvironmentID, run.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && task.Schedule != nil && task.Schedule.Quiet, err
}
