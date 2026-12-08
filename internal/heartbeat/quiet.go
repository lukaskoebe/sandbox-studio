package heartbeat

import (
	"context"
	"errors"

	"github.com/lukaskoebe/sandbox-studio/internal/acp"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// TurnEnded is told that a turn of a chat ended, before the chat is idle again
// (chat.Service.OnTurnEnd); changed says whether it changed the sandbox's files, or may have.
// The first turn of a scheduled run of a quiet schedule marks the run and its chat quiet when
// Studio's own records show it did nothing the user must see: it ended normally, raised no card,
// called no MCP tool that doesn't only read, pushed nothing and changed no files. The agent's
// word doesn't count. A later turn of the chat, the user's or the agent's own, ends the quiet.
func (s *Service) TurnEnded(c store.Chat, t store.ChatTurn, changed bool) {
	if c.TaskID == "" {
		return
	}
	ctx := context.Background()
	if t.Seq > 1 {
		if c.Quiet {
			if err := s.Store.SetChatQuiet(ctx, c.ID, false); err != nil {
				s.log().Warn("task runs: unmark a quiet run", "chat", c.ID, "err", err)
			}
			s.publish(c.EnvironmentID)
		}
		return
	}
	quiet, err := s.quiet(ctx, c, t, changed)
	if err != nil {
		s.log().Warn("task runs: was the run quiet", "chat", c.ID, "err", err)
		return
	}
	if !quiet {
		return
	}
	if err := s.Store.SetChatQuiet(ctx, c.ID, true); err != nil {
		s.log().Warn("task runs: mark a quiet run", "chat", c.ID, "err", err)
		return
	}
	s.publish(c.EnvironmentID)
}

// quiet decides whether the first turn t of chat c, a task's run, was quiet.
func (s *Service) quiet(ctx context.Context, c store.Chat, t store.ChatTurn, changed bool) (bool, error) {
	if changed || t.StopReason != acp.StopEndTurn {
		return false, nil
	}
	run, err := s.Store.TaskRunOfChat(ctx, c.EnvironmentID, c.ID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || run.DueAt == nil {
		return false, err // Run now: the user asked for it, so it is news
	}
	task, err := s.Store.Task(ctx, c.EnvironmentID, run.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || task.Schedule == nil || !task.Schedule.Quiet {
		return false, err
	}
	to := s.now()
	if t.EndedAt != nil && t.EndedAt.After(to) {
		to = *t.EndedAt
	}
	facts, err := s.Store.RunFacts(ctx, c.EnvironmentID, c.SandboxID, t.StartedAt, to)
	return err == nil && !facts.Any(), err
}
