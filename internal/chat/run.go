package chat

import (
	"context"
	"errors"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// FromRun says which scheduled run of a task, or which check-in of a teammate's, a message
// starts: Studio writes it into the task's thread, or the check-in thread, at the run's time
// (docs/teammates.md#scheduled-tasks). The chat shows a divider for the run above it, and folds
// a quiet run to that divider.
type FromRun struct {
	TaskID string `json:"taskId" doc:"The task the run is of; empty for a check-in"`
	// CheckIn marks a check-in of the teammate's: RunID names it in the check-ins' log.
	CheckIn bool       `json:"checkIn,omitempty" doc:"The run is a check-in of the teammate's, not a task's run"`
	RunID   string     `json:"runId"`
	DueAt   *time.Time `json:"dueAt,omitempty" doc:"The run's scheduled time; absent for Run now"`
	At      time.Time  `json:"at" doc:"When the run started"`
	// Fresh says the run began a new session of the agent's in a thread that had one: the last
	// run's context was too full to go on, and was not compacted.
	Fresh bool `json:"fresh,omitempty" doc:"The run started a new session of the agent's: it has the last run's final message and the task's notes, not the conversation before"`
	// Compact marks Studio's /compact after a run whose context was half full: it belongs to the
	// run before it, and is no run of its own.
	Compact bool `json:"compact,omitempty" doc:"Studio's /compact after the run, as the context was half full; no run of its own"`
	// Steered marks a run that was due while the last one still worked, sent into its turn.
	Steered bool `json:"steered,omitempty" doc:"The run was due while the last one still worked, and was sent into it"`
	Quiet   bool `json:"quiet,omitempty" doc:"The run changed nothing: the chat folds it to its divider"`
}

// NewSession makes the chat's next message start a new session of the agent's, in the same
// thread: Studio stops the chat's agent and forgets its session, so the agent starts without
// the conversation before. The thread's items stay. Only an idle chat can, whose agent rests:
// one that waits on an answer or still runs something in the background is ErrBusy.
func (s *Service) NewSession(ctx context.Context, envID, chatID string) error {
	c, err := s.Store.Chat(ctx, envID, chatID)
	if err != nil {
		return err
	}
	if c.State != store.ChatIdle {
		return stateConflict(c.State)
	}
	if l := s.get(chatID); l != nil {
		// Held as retire holds it, so no turn starts while the agent stops.
		if _, err := s.Store.SetChatState(ctx, envID, chatID, store.ChatRunning, store.ChatIdle); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return ErrBusy
			}
			return err
		}
		defer func() {
			if _, err := s.Store.SetChatState(context.WithoutCancel(ctx), envID, chatID, store.ChatIdle, store.ChatRunning); err == nil {
				go s.sendQueued(chatID)
			}
		}()
		if !l.resting() {
			return ErrBusy
		}
		l.shutdown(ctx)
	}
	return s.Store.SetChatSession(ctx, chatID, "")
}

// MarkRuns marks the runs that went into a chat quiet, or not, with their messages and the
// chat, and tells the chat's followers.
func (s *Service) MarkRuns(ctx context.Context, envID, chatID string, runIDs []string, quiet bool) error {
	if err := s.Store.SetRunsQuiet(ctx, envID, chatID, runIDs, quiet); err != nil {
		return err
	}
	s.changed(envID, chatID, true)
	return nil
}
