package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// Chat states.
const (
	ChatIdle     = "idle"
	ChatRunning  = "running"
	ChatTerminal = "terminal" // handed over to the harness's TUI in a tmux session
	ChatOrphaned = "orphaned" // the agent's session is gone; read-only
)

// Chat turn origins.
const (
	OriginChat     = "chat"
	OriginTerminal = "terminal"
)

// Chat is a conversation with the owner teammate's harness in one sandbox, over ACP.
type Chat struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environmentId"`
	SandboxID     string `json:"sandboxId"`
	TeammateID    string `json:"teammateId"`
	Harness       string `json:"harness"`
	// HarnessID is which of the things its teammate also runs on the chat uses
	// (TeammateHarness); empty is the teammate's default.
	HarnessID string `json:"harnessId,omitempty" doc:"Which of the teammate's harnesses the chat runs on; absent for its default"`
	// ACPSessionID is the harness's own session ID, also what its TUI resumes.
	ACPSessionID string    `json:"acpSessionId,omitempty"`
	Title        string    `json:"title"`
	State        string    `json:"state" enum:"idle,running,terminal,orphaned"`
	Rev          int64     `json:"rev" doc:"The chat's change counter: every change to the chat, its turns or its items raises it"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	// Heartbeat marks a chat a heartbeat opened (heartbeats.go).
	Heartbeat bool `json:"heartbeat"`
	// TaskID marks a chat a scheduled run of that task opened (tasks.go).
	TaskID string `json:"taskId,omitempty" doc:"The task whose scheduled run opened the chat"`
	// Model is the model the chat runs on, one its teammate offers; empty is the teammate's
	// default.
	Model string `json:"model,omitempty" doc:"The model the chat runs on from its next message; empty is the teammate's default"`
	// Effort is how long the chat's agent thinks (harness.Efforts); empty is the teammate's.
	Effort string `json:"effort,omitempty" enum:"low,medium,high,xhigh,max" doc:"How long the chat's agent thinks from its next message; absent for the teammate's level"`
	// TitleSet marks a title the user gave the chat, or Studio gave a routine's thread (a task's
	// or a teammate's check-ins'), which the agent's titles don't replace.
	TitleSet bool `json:"titleSet,omitempty" doc:"The user named the chat, or it is a routine's thread, a task's or a teammate's check-ins'; the agent's titles no longer replace it"`
	// Quiet marks the chat of a scheduled run that changed nothing the user must see, of a
	// schedule that only tells the user when something changed (scheduled-tasks.md).
	Quiet bool `json:"quiet,omitempty" doc:"A quiet scheduled run: it raised no card, made no write call, pushed nothing and changed no files, so it isn't news"`
	// NewsRev is, while the chat is quiet, the rev up to which it had news before its quiet
	// runs, so a quiet run doesn't hide what the user hasn't seen; 0 for none.
	NewsRev int64 `json:"newsRev,omitempty" doc:"While the chat is quiet: the rev of its last news before the quiet runs, which a viewer who saw an older rev hasn't seen; absent for none"`
	// Background is no column: the API's chat lists count it, for the lists that mark a chat
	// whose turn is over while something it started still runs.
	Background int `json:"background,omitempty" doc:"The jobs and harness background tasks running for the chat now; only the chat lists say"`
}

// ChatTurn is one prompt and everything the agent did for it.
type ChatTurn struct {
	ID         string          `json:"id"`
	ChatID     string          `json:"chatId"`
	Seq        int             `json:"seq"`
	Snapshot   string          `json:"-"`
	StopReason string          `json:"stopReason,omitempty"`
	Usage      json.RawMessage `json:"-"`
	Changes    json.RawMessage `json:"-"`
	Origin     string          `json:"origin" enum:"chat,terminal"`
	Model      string          `json:"model,omitempty" doc:"The model the turn was sent with; empty when Studio doesn't know it, such as in the terminal"`
	Harness    string          `json:"harness,omitempty" doc:"The harness the turn ran on"`
	UndoneAt   *time.Time      `json:"undoneAt,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	EndedAt    *time.Time      `json:"endedAt,omitempty"`
	Rev        int64           `json:"rev"`
	// Alone marks a turn nobody started, and which no message of the user's joined since
	// (internal/approvals.Asks).
	Alone bool `json:"-"`
}

// ChatItem is one thing shown in a chat: a message, a tool call, a plan, a question.
type ChatItem struct {
	ID         string          `json:"id"`
	ChatID     string          `json:"chatId"`
	TurnID     string          `json:"turnId"`
	Seq        int             `json:"seq"`
	Kind       string          `json:"kind"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	Status     string          `json:"status,omitempty"`
	ApprovalID string          `json:"approvalId,omitempty"`
	Body       json.RawMessage `json:"-"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	Rev        int64           `json:"rev"`
}

const chatCols = "id, environment_id, sandbox_id, teammate_id, harness, acp_session_id, title, state, rev, created_at, updated_at, heartbeat, task_id, model, title_set, quiet, news_rev, effort, harness_id"

func scanChat(row interface{ Scan(...any) error }) (Chat, error) {
	var c Chat
	var created, updated int64
	err := row.Scan(&c.ID, &c.EnvironmentID, &c.SandboxID, &c.TeammateID, &c.Harness, &c.ACPSessionID, &c.Title, &c.State, &c.Rev, &created, &updated, &c.Heartbeat, &c.TaskID, &c.Model, &c.TitleSet, &c.Quiet, &c.NewsRev, &c.Effort, &c.HarnessID)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	c.CreatedAt, c.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return c, err
}

const chatTurnCols = "id, chat_id, seq, snapshot, stop_reason, usage, changes, origin, undone_at, started_at, ended_at, rev, model, alone, harness"

func scanChatTurn(row interface{ Scan(...any) error }) (ChatTurn, error) {
	var t ChatTurn
	var usage, changes []byte
	var undone, ended sql.NullInt64
	var started int64
	err := row.Scan(&t.ID, &t.ChatID, &t.Seq, &t.Snapshot, &t.StopReason, &usage, &changes, &t.Origin, &undone, &started, &ended, &t.Rev, &t.Model, &t.Alone, &t.Harness)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	t.Usage, t.Changes = usage, changes
	t.StartedAt = time.Unix(started, 0)
	if undone.Valid {
		u := time.Unix(undone.Int64, 0)
		t.UndoneAt = &u
	}
	if ended.Valid {
		e := time.Unix(ended.Int64, 0)
		t.EndedAt = &e
	}
	return t, err
}

const chatItemCols = "id, chat_id, turn_id, seq, kind, tool_call_id, status, approval_id, body, updated_at, rev"

func scanChatItem(row interface{ Scan(...any) error }) (ChatItem, error) {
	var it ChatItem
	var body []byte
	var updated int64
	err := row.Scan(&it.ID, &it.ChatID, &it.TurnID, &it.Seq, &it.Kind, &it.ToolCallID, &it.Status, &it.ApprovalID, &body, &updated, &it.Rev)
	if errors.Is(err, sql.ErrNoRows) {
		return it, ErrNotFound
	}
	it.Body = body
	it.UpdatedAt = time.Unix(updated, 0)
	return it, err
}

type execQuerier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// nextChatRev takes the chat's next rev, for something new in it: updated_at, which orders the
// chats, is now.
func nextChatRev(ctx context.Context, q execQuerier, chatID string) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, "UPDATE chats SET rev = rev + 1, updated_at = ? WHERE id = ? RETURNING rev", now(), chatID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return rev, err
}

// inChatTx runs fn in a transaction with the chat's next rev.
func (s *Store) inChatTx(ctx context.Context, chatID string, fn func(tx *sql.Tx, rev int64) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rev, err := nextChatRev(ctx, tx, chatID)
	if err != nil {
		return err
	}
	if err := fn(tx, rev); err != nil {
		return err
	}
	return tx.Commit()
}

// inQuietChatTx is inChatTx for what isn't news, such as an idle agent that is put away: the chat
// keeps its place among the others.
func (s *Store) inQuietChatTx(ctx context.Context, chatID string, fn func(tx *sql.Tx, rev int64) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rev int64
	err = tx.QueryRowContext(ctx, "UPDATE chats SET rev = rev + 1 WHERE id = ? RETURNING rev", chatID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := fn(tx, rev); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateChat inserts c, an idle chat; the store picks its ID unless c has one. With TitleSet,
// its title stays as the harness names the chat.
func (s *Store) CreateChat(ctx context.Context, c Chat) (Chat, error) {
	if c.ID == "" {
		c.ID = NewID()
	}
	t := now()
	_, err := s.db.ExecContext(ctx, "INSERT INTO chats (id, environment_id, sandbox_id, teammate_id, harness, title, state, rev, created_at, updated_at, heartbeat, task_id, model, title_set, harness_id) VALUES (?, ?, ?, ?, ?, ?, 'idle', 1, ?, ?, ?, ?, ?, ?, ?)",
		c.ID, c.EnvironmentID, c.SandboxID, c.TeammateID, c.Harness, c.Title, t, t, c.Heartbeat, c.TaskID, c.Model, c.TitleSet, c.HarnessID)
	if err != nil {
		return c, err
	}
	return s.Chat(ctx, c.EnvironmentID, c.ID)
}

// Chat returns one chat of an environment.
func (s *Store) Chat(ctx context.Context, envID, id string) (Chat, error) {
	return scanChat(s.db.QueryRowContext(ctx, "SELECT "+chatCols+" FROM chats WHERE environment_id = ? AND id = ?", envID, id))
}

// Chats lists an environment's chats, or one sandbox's if sandboxID is set, most
// recently active first.
func (s *Store) Chats(ctx context.Context, envID, sandboxID string) ([]Chat, error) {
	return s.chats(ctx, "SELECT "+chatCols+" FROM chats WHERE environment_id = ? AND (? = '' OR sandbox_id = ?) ORDER BY updated_at DESC, rev DESC",
		envID, sandboxID, sandboxID)
}

// ChatsInState lists the chats of every environment in a state.
func (s *Store) ChatsInState(ctx context.Context, state string) ([]Chat, error) {
	return s.chats(ctx, "SELECT "+chatCols+" FROM chats WHERE state = ?", state)
}

// ChatsToRemember lists up to limit idle chats of teammates, check-ins' and scheduled runs' aside
// (a routine's thread is the user's chat too: Chat.RoutineThread), with items
// after their memory cursor: the chats memory extraction hasn't read to the end. A chat counts
// if it changed between since and idleBefore, and isn't put off past now; the oldest come first.
func (s *Store) ChatsToRemember(ctx context.Context, since, idleBefore, now time.Time, limit int) ([]Chat, error) {
	return s.chats(ctx, "SELECT "+chatCols+` FROM chats c WHERE state = ? AND (heartbeat = 0 AND task_id = '' OR title_set = 1) AND teammate_id != ''
		AND updated_at >= ? AND updated_at <= ? AND memory_retry_at <= ?
		AND (SELECT IFNULL(MAX(seq), 0) FROM chat_items i WHERE i.chat_id = c.id) > memory_seq ORDER BY updated_at LIMIT ?`,
		ChatIdle, since.Unix(), idleBefore.Unix(), now.Unix(), limit)
}

// ChatMemorySeq is the seq of the last item memory extraction read; items after it are new.
func (s *Store) ChatMemorySeq(ctx context.Context, chatID string) (int, error) {
	var seq int
	err := s.db.QueryRowContext(ctx, "SELECT memory_seq FROM chats WHERE id = ?", chatID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return seq, err
}

// SetChatMemorySeq moves the memory cursor and clears what PostponeChatMemory set. It doesn't
// count as a change of the chat.
func (s *Store) SetChatMemorySeq(ctx context.Context, chatID string, seq int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chats SET memory_seq = ?, memory_retry_at = 0, memory_attempts = 0 WHERE id = ?", seq, chatID)
	return err
}

// PostponeChatMemory keeps ChatsToRemember from listing the chat before until; its cursor stays.
func (s *Store) PostponeChatMemory(ctx context.Context, chatID string, until time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chats SET memory_retry_at = ? WHERE id = ?", until.Unix(), chatID)
	return err
}

// ChatMemoryFailed counts a failed extraction of the chat's turns after its cursor, and returns
// how many failed since the cursor last moved.
func (s *Store) ChatMemoryFailed(ctx context.Context, chatID string) (int, error) {
	var attempts int
	err := s.db.QueryRowContext(ctx, "UPDATE chats SET memory_attempts = memory_attempts + 1 WHERE id = ? RETURNING memory_attempts", chatID).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return attempts, err
}

// ChatItemsAfter lists a chat's last limit items after seq, in order: the newest, so a long
// stretch is read in bounded memory.
func (s *Store) ChatItemsAfter(ctx context.Context, chatID string, seq, limit int) ([]ChatItem, error) {
	return s.chatItems(ctx, "SELECT "+chatItemCols+" FROM (SELECT * FROM chat_items WHERE chat_id = ? AND seq > ? ORDER BY seq DESC LIMIT ?) ORDER BY seq", chatID, seq, limit)
}

// ChatBySession finds a sandbox's chat by its harness session ID, also of a harness it left.
func (s *Store) ChatBySession(ctx context.Context, sandboxID, sessionID string) (Chat, error) {
	return scanChat(s.db.QueryRowContext(ctx, "SELECT "+chatCols+` FROM chats WHERE sandbox_id = ?
		AND (acp_session_id = ? OR id IN (SELECT chat_id FROM chat_sessions WHERE session_id = ?))`, sandboxID, sessionID, sessionID))
}

func (s *Store) chats(ctx context.Context, query string, args ...any) ([]Chat, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Chat{}
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetChatState moves a chat to state if it is in one of from (any state if from is
// empty), or fails with ErrConflict.
func (s *Store) SetChatState(ctx context.Context, envID, id, state string, from ...string) (Chat, error) {
	return s.setChatState(ctx, s.inChatTx, envID, id, state, from)
}

// HoldChatState is SetChatState for holding a chat while Studio puts its agent away, and letting
// go of it: nothing happened in the chat, so it keeps its place among the others.
func (s *Store) HoldChatState(ctx context.Context, envID, id, state string, from ...string) (Chat, error) {
	return s.setChatState(ctx, s.inQuietChatTx, envID, id, state, from)
}

func (s *Store) setChatState(ctx context.Context, in func(context.Context, string, func(*sql.Tx, int64) error) error, envID, id, state string, from []string) (Chat, error) {
	c, err := s.Chat(ctx, envID, id)
	if err != nil {
		return c, err
	}
	err = in(ctx, id, func(tx *sql.Tx, _ int64) error {
		var cur string
		if err := tx.QueryRowContext(ctx, "SELECT state FROM chats WHERE id = ?", id).Scan(&cur); err != nil {
			return err
		}
		if len(from) > 0 && !slices.Contains(from, cur) {
			return ErrConflict
		}
		_, err := tx.ExecContext(ctx, "UPDATE chats SET state = ? WHERE id = ?", state, id)
		return err
	})
	if err != nil {
		return c, err
	}
	return s.Chat(ctx, envID, id)
}

// SetChatSession records the harness's session ID.
func (s *Store) SetChatSession(ctx context.Context, chatID, sessionID string) error {
	return s.StartChatSession(ctx, chatID, sessionID, false)
}

// SetChatTitle names a chat after its prompt or the agent's title, unless the user named it.
func (s *Store) SetChatTitle(ctx context.Context, chatID, title string) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, "UPDATE chats SET title = ? WHERE id = ? AND title_set = 0", title, chatID)
		return err
	})
}

// RenameChat gives a chat the user's title, which the agent's no longer replace.
func (s *Store) RenameChat(ctx context.Context, envID, chatID, title string) (Chat, error) {
	if _, err := s.Chat(ctx, envID, chatID); err != nil {
		return Chat{}, err
	}
	err := s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, "UPDATE chats SET title = ?, title_set = 1 WHERE id = ?", title, chatID)
		return err
	})
	if err != nil {
		return Chat{}, err
	}
	return s.Chat(ctx, envID, chatID)
}

// SetChatModel sets the model a chat runs on from its next message; "" is the teammate's default.
func (s *Store) SetChatModel(ctx context.Context, chatID, model string) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, "UPDATE chats SET model = ? WHERE id = ?", model, chatID)
		return err
	})
}

// SetChatEffort sets how long a chat's agent thinks from its next message; "" is the teammate's.
func (s *Store) SetChatEffort(ctx context.Context, chatID, effort string) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		_, err := tx.ExecContext(ctx, "UPDATE chats SET effort = ? WHERE id = ?", effort, chatID)
		return err
	})
}

// DeleteChat removes a chat with its turns and items.
func (s *Store) DeleteChat(ctx context.Context, envID, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM chats WHERE environment_id = ? AND id = ?", envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- turns ----------------------------------------------------------------------------

// StartChatTurn opens the chat's next turn.
func (s *Store) StartChatTurn(ctx context.Context, chatID, origin, snapshot string) (ChatTurn, error) {
	return s.StartChatTurnOn(ctx, chatID, origin, snapshot, "")
}

// StartChatTurnOn opens the chat's next turn, sent with model.
func (s *Store) StartChatTurnOn(ctx context.Context, chatID, origin, snapshot, model string) (ChatTurn, error) {
	return s.startChatTurn(ctx, chatID, origin, snapshot, model, false)
}

// StartChatTurnAlone opens the chat's next turn, one that nobody started (ChatTurn.Alone).
func (s *Store) StartChatTurnAlone(ctx context.Context, chatID, origin, snapshot, model string) (ChatTurn, error) {
	return s.startChatTurn(ctx, chatID, origin, snapshot, model, true)
}

// JoinChatTurn notes that a message of the user's went into a turn: it is no longer one that
// nobody started.
func (s *Store) JoinChatTurn(ctx context.Context, chatID, turnID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chat_turns SET alone = 0 WHERE chat_id = ? AND id = ?", chatID, turnID)
	return err
}

// WorkingChat is a chat whose agent works now, or that is in the terminal.
type WorkingChat struct {
	ID    string
	State string // ChatRunning or ChatTerminal
	// Known says that the chat has an open turn: one whose agent still starts has none.
	// Alone is ChatTurn.Alone of it, false when any of several is the user's.
	Known, Alone bool
}

// WorksAlone reports whether the chat runs turns nobody started, and no other.
func (c WorkingChat) WorksAlone() bool { return c.State == ChatRunning && c.Known && c.Alone }

// WorkingChats lists the chats of a computer, or with teammateID of all of a teammate's, that
// run a turn now or are in the terminal.
func (s *Store) WorkingChats(ctx context.Context, envID, sandboxID, teammateID string) ([]WorkingChat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.id, c.state, COUNT(t.id) > 0, IFNULL(MIN(t.alone), 0)
		FROM chats c LEFT JOIN chat_turns t ON t.chat_id = c.id AND t.ended_at IS NULL
		WHERE c.environment_id = ? AND (c.sandbox_id = ? OR ? <> '' AND c.teammate_id = ?) AND c.state IN ('running', 'terminal')
		GROUP BY c.id, c.state`, envID, sandboxID, teammateID, teammateID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkingChat
	for rows.Next() {
		var c WorkingChat
		if err := rows.Scan(&c.ID, &c.State, &c.Known, &c.Alone); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) startChatTurn(ctx context.Context, chatID, origin, snapshot, model string, alone bool) (ChatTurn, error) {
	var t ChatTurn
	err := s.inChatTx(ctx, chatID, func(tx *sql.Tx, rev int64) error {
		var err error
		t, err = scanChatTurn(tx.QueryRowContext(ctx, `INSERT INTO chat_turns (id, chat_id, seq, snapshot, origin, model, started_at, rev, alone, harness)
			VALUES (?, ?, (SELECT IFNULL(MAX(seq), 0) + 1 FROM chat_turns WHERE chat_id = ?), ?, ?, ?, ?, ?, ?, (SELECT harness FROM chats WHERE id = ?)) RETURNING `+chatTurnCols,
			NewID(), chatID, chatID, snapshot, origin, model, now(), rev, alone, chatID))
		return err
	})
	return t, err
}

// EndChatTurn closes an open turn; ErrNotFound if it is not open.
func (s *Store) EndChatTurn(ctx context.Context, chatID, turnID, stopReason string, usage []byte) (ChatTurn, error) {
	return s.updateChatTurn(ctx, chatID, turnID, "stop_reason = ?, usage = ?, ended_at = ? WHERE id = ? AND chat_id = ? AND ended_at IS NULL",
		stopReason, nullBytes(usage), now())
}

// SetChatTurnSnapshot records the snapshot taken before a turn.
func (s *Store) SetChatTurnSnapshot(ctx context.Context, chatID, turnID, snapshot string) (ChatTurn, error) {
	return s.updateChatTurn(ctx, chatID, turnID, "snapshot = ? WHERE id = ? AND chat_id = ?", snapshot)
}

// SetChatTurnChanges records the files a turn changed.
func (s *Store) SetChatTurnChanges(ctx context.Context, chatID, turnID string, changes []byte) (ChatTurn, error) {
	return s.updateChatTurn(ctx, chatID, turnID, "changes = ? WHERE id = ? AND chat_id = ?", nullBytes(changes))
}

func (s *Store) updateChatTurn(ctx context.Context, chatID, turnID, set string, args ...any) (ChatTurn, error) {
	var t ChatTurn
	err := s.inChatTx(ctx, chatID, func(tx *sql.Tx, rev int64) error {
		var err error
		t, err = scanChatTurn(tx.QueryRowContext(ctx, "UPDATE chat_turns SET rev = ?, "+set+" RETURNING "+chatTurnCols,
			append(append([]any{rev}, args...), turnID, chatID)...))
		return err
	})
	return t, err
}

// UndoChatTurns marks the turns from seq on as undone and drops their snapshots, which
// a later restore must not use: the workspace is back before turn seq.
func (s *Store) UndoChatTurns(ctx context.Context, chatID string, seq int) ([]ChatTurn, error) {
	var out []ChatTurn
	err := s.inChatTx(ctx, chatID, func(tx *sql.Tx, rev int64) error {
		rows, err := tx.QueryContext(ctx, "UPDATE chat_turns SET undone_at = ?, rev = ? WHERE chat_id = ? AND seq >= ? AND undone_at IS NULL RETURNING "+chatTurnCols,
			now(), rev, chatID, seq)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanChatTurn(rows)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// ChatTurn returns one turn.
func (s *Store) ChatTurn(ctx context.Context, chatID, turnID string) (ChatTurn, error) {
	return scanChatTurn(s.db.QueryRowContext(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE chat_id = ? AND id = ?", chatID, turnID))
}

// ChatTurns lists a chat's turns in order.
func (s *Store) ChatTurns(ctx context.Context, chatID string) ([]ChatTurn, error) {
	return s.chatTurns(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE chat_id = ? ORDER BY seq", chatID)
}

// ChatTurnsFrom lists a chat's turns from the one with seq on, in order.
func (s *Store) ChatTurnsFrom(ctx context.Context, chatID string, seq int) ([]ChatTurn, error) {
	return s.chatTurns(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE chat_id = ? AND seq >= ? ORDER BY seq", chatID, seq)
}

// LastChatTurn returns a chat's latest turn.
func (s *Store) LastChatTurn(ctx context.Context, chatID string) (ChatTurn, error) {
	return scanChatTurn(s.db.QueryRowContext(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE chat_id = ? ORDER BY seq DESC LIMIT 1", chatID))
}

// OpenChatTurns lists the turns of every chat that never ended.
func (s *Store) OpenChatTurns(ctx context.Context) ([]ChatTurn, error) {
	return s.chatTurns(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE ended_at IS NULL ORDER BY chat_id, seq")
}

func (s *Store) chatTurns(ctx context.Context, query string, args ...any) ([]ChatTurn, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatTurn{}
	for rows.Next() {
		t, err := scanChatTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- items ----------------------------------------------------------------------------

// AddChatItem appends it to its chat; the store picks the ID unless it has one, the
// seq and the rev.
func (s *Store) AddChatItem(ctx context.Context, it ChatItem) (ChatItem, error) {
	return s.addChatItem(ctx, s.inChatTx, it)
}

// AddQuietChatItem is AddChatItem for a line that isn't news, such as that the user stopped a job:
// the chat keeps its place among the others.
func (s *Store) AddQuietChatItem(ctx context.Context, it ChatItem) (ChatItem, error) {
	return s.addChatItem(ctx, s.inQuietChatTx, it)
}

func (s *Store) addChatItem(ctx context.Context, in func(context.Context, string, func(*sql.Tx, int64) error) error, it ChatItem) (ChatItem, error) {
	if it.ID == "" {
		it.ID = NewID()
	}
	err := in(ctx, it.ChatID, func(tx *sql.Tx, rev int64) error {
		var err error
		it, err = scanChatItem(tx.QueryRowContext(ctx, `INSERT INTO chat_items (id, chat_id, turn_id, seq, kind, tool_call_id, status, approval_id, body, updated_at, rev)
			VALUES (?, ?, ?, (SELECT IFNULL(MAX(seq), 0) + 1 FROM chat_items WHERE chat_id = ?), ?, ?, ?, ?, ?, ?, ?) RETURNING `+chatItemCols,
			it.ID, it.ChatID, it.TurnID, it.ChatID, it.Kind, it.ToolCallID, it.Status, it.ApprovalID, []byte(it.Body), now(), rev))
		return err
	})
	return it, err
}

// UpdateChatItem stores an item's status, approval and body.
func (s *Store) UpdateChatItem(ctx context.Context, it ChatItem) (ChatItem, error) {
	err := s.inChatTx(ctx, it.ChatID, func(tx *sql.Tx, rev int64) error {
		var err error
		it, err = updateChatItemTx(ctx, tx, rev, it)
		return err
	})
	return it, err
}

func updateChatItemTx(ctx context.Context, tx *sql.Tx, rev int64, it ChatItem) (ChatItem, error) {
	return scanChatItem(tx.QueryRowContext(ctx, `UPDATE chat_items SET tool_call_id = ?, status = ?, approval_id = ?, body = ?, updated_at = ?, rev = ?
		WHERE chat_id = ? AND id = ? RETURNING `+chatItemCols,
		it.ToolCallID, it.Status, it.ApprovalID, []byte(it.Body), now(), rev, it.ChatID, it.ID))
}

// ChatItem returns one item.
func (s *Store) ChatItem(ctx context.Context, chatID, id string) (ChatItem, error) {
	return scanChatItem(s.db.QueryRowContext(ctx, "SELECT "+chatItemCols+" FROM chat_items WHERE chat_id = ? AND id = ?", chatID, id))
}

// LastChatItem returns a chat's latest item of a kind, such as the agent's last message.
func (s *Store) LastChatItem(ctx context.Context, chatID, kind string) (ChatItem, error) {
	return scanChatItem(s.db.QueryRowContext(ctx, "SELECT "+chatItemCols+" FROM chat_items WHERE chat_id = ? AND kind = ? ORDER BY seq DESC LIMIT 1", chatID, kind))
}

// LastChatItemOfTurn returns the last item of a kind in turn seq of a chat.
func (s *Store) LastChatItemOfTurn(ctx context.Context, chatID, kind string, seq int) (ChatItem, error) {
	return scanChatItem(s.db.QueryRowContext(ctx, "SELECT "+chatItemCols+` FROM chat_items WHERE chat_id = ? AND kind = ?
		AND turn_id = (SELECT id FROM chat_turns WHERE chat_id = ? AND seq = ?) ORDER BY seq DESC LIMIT 1`, chatID, kind, chatID, seq))
}

// LastChatTurnWithUsage returns a chat's latest turn whose usage names how full the context
// was (usage.contextSize), of those its agent now ran: one it was moved from had a context of its
// own. ErrNotFound when none does.
func (s *Store) LastChatTurnWithUsage(ctx context.Context, chatID string) (ChatTurn, error) {
	return scanChatTurn(s.db.QueryRowContext(ctx, "SELECT "+chatTurnCols+` FROM chat_turns WHERE chat_id = ? AND usage IS NOT NULL
		AND json_valid(CAST(usage AS TEXT)) AND json_extract(CAST(usage AS TEXT), '$.contextSize') > 0
		AND harness = (SELECT harness FROM chats WHERE id = ?) ORDER BY seq DESC LIMIT 1`, chatID, chatID))
}

// ChatItemByApproval returns the item an approval belongs to.
func (s *Store) ChatItemByApproval(ctx context.Context, approvalID string) (ChatItem, error) {
	return scanChatItem(s.db.QueryRowContext(ctx, "SELECT "+chatItemCols+" FROM chat_items WHERE approval_id = ?", approvalID))
}

// ChatItems lists a chat's items in order; turnID narrows them to one turn.
func (s *Store) ChatItems(ctx context.Context, chatID, turnID string) ([]ChatItem, error) {
	return s.chatItems(ctx, "SELECT "+chatItemCols+" FROM chat_items WHERE chat_id = ? AND (? = '' OR turn_id = ?) ORDER BY seq", chatID, turnID, turnID)
}

func (s *Store) chatItems(ctx context.Context, query string, args ...any) ([]ChatItem, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatItem{}
	for rows.Next() {
		it, err := scanChatItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ChatChanges returns the chat and the turns and items that changed after rev, in the
// order they changed, read together so nothing between them is missed.
func (s *Store) ChatChanges(ctx context.Context, envID, chatID string, after int64) (Chat, []ChatTurn, []ChatItem, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Chat{}, nil, nil, err
	}
	defer tx.Rollback()
	c, err := scanChat(tx.QueryRowContext(ctx, "SELECT "+chatCols+" FROM chats WHERE environment_id = ? AND id = ?", envID, chatID))
	if err != nil {
		return c, nil, nil, err
	}
	turns := []ChatTurn{}
	rows, err := tx.QueryContext(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE chat_id = ? AND rev > ? ORDER BY rev, seq", chatID, after)
	if err != nil {
		return c, nil, nil, err
	}
	for rows.Next() {
		t, err := scanChatTurn(rows)
		if err != nil {
			rows.Close()
			return c, nil, nil, err
		}
		turns = append(turns, t)
	}
	rows.Close()
	items := []ChatItem{}
	rows, err = tx.QueryContext(ctx, "SELECT "+chatItemCols+" FROM chat_items WHERE chat_id = ? AND rev > ? ORDER BY rev, seq", chatID, after)
	if err != nil {
		return c, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		it, err := scanChatItem(rows)
		if err != nil {
			return c, nil, nil, err
		}
		items = append(items, it)
	}
	return c, turns, items, rows.Err()
}

func nullBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

// LastUserPrompt returns the text of the newest prompt a sandbox's chats received, which is what
// its current task is: "" if none was sent. The network reviewer reads it (docs/network.md).
func (s *Store) LastUserPrompt(ctx context.Context, envID, sandboxID string) (string, error) {
	var body []byte
	err := s.db.QueryRowContext(ctx, `SELECT i.body FROM chat_items i JOIN chats c ON c.id = i.chat_id
		WHERE c.environment_id = ? AND c.sandbox_id = ? AND i.kind = 'user' ORDER BY i.rowid DESC LIMIT 1`, envID, sandboxID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var prompt struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &prompt); err != nil {
		return "", err
	}
	return prompt.Text, nil
}

// TurnDigest is a turn as a teammate's timeline shows it: the prompt, the answer and the
// tool calls by title, without their content.
type TurnDigest struct {
	ChatID     string
	ChatTitle  string
	SandboxID  string
	Heartbeat  bool   // a check-in's turn: not the user's in the check-in thread
	TaskID     string // the task whose run the turn is: not the user's turn in the task's thread
	TurnID     string
	Origin     string
	StartedAt  time.Time
	EndedAt    *time.Time
	Prompt     string
	Answer     []string
	Tools      []ToolDigest
	Marker     string
	MarkerText string
}

// ToolDigest is a tool call of a turn: its title, kind and status.
type ToolDigest struct {
	Title  string
	Kind   string
	Status string
}

// TeammateTurns digests the latest turns of a teammate's chats since since, newest first, at
// most limit; turns undone are left out. Bodies are read only for the fields shown.
func (s *Store) TeammateTurns(ctx context.Context, envID, teammateID string, since time.Time, limit int) ([]TurnDigest, error) {
	return s.digestTurns(ctx, "c.teammate_id = ? AND t.started_at >= ?", envID, teammateID, since.Unix(), limit)
}

// ChatTurnDigests digests the latest turns of a chat, as TeammateTurns does a teammate's.
func (s *Store) ChatTurnDigests(ctx context.Context, envID, chatID string, limit int) ([]TurnDigest, error) {
	return s.digestTurns(ctx, "c.id = ?", envID, chatID, limit)
}

// digestTurns digests an environment's turns that where picks; args are the environment, where's
// and the limit.
func (s *Store) digestTurns(ctx context.Context, where string, args ...any) ([]TurnDigest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.chat_id, c.title, c.sandbox_id, c.heartbeat = 1 AND `+runsTurn+`,
		CASE WHEN `+runsTurn+` THEN c.task_id ELSE '' END, t.origin, t.started_at, t.ended_at
		FROM chat_turns t JOIN chats c ON c.id = t.chat_id
		WHERE c.environment_id = ? AND `+where+` AND t.undone_at IS NULL
		ORDER BY t.started_at DESC, t.seq DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	var out []TurnDigest
	index := map[string]int{}
	for rows.Next() {
		var d TurnDigest
		var started int64
		var ended sql.NullInt64
		if err := rows.Scan(&d.TurnID, &d.ChatID, &d.ChatTitle, &d.SandboxID, &d.Heartbeat, &d.TaskID, &d.Origin, &started, &ended); err != nil {
			rows.Close()
			return nil, err
		}
		d.StartedAt = time.Unix(started, 0)
		if ended.Valid {
			at := time.Unix(ended.Int64, 0)
			d.EndedAt = &at
		}
		index[d.TurnID] = len(out)
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	ids := make([]any, 0, len(out))
	for _, d := range out {
		ids = append(ids, d.TurnID)
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
	items, err := s.db.QueryContext(ctx, `SELECT turn_id, kind,
		IFNULL(json_extract(CAST(body AS TEXT), '$.text'), ''), IFNULL(json_extract(CAST(body AS TEXT), '$.title'), ''),
		IFNULL(json_extract(CAST(body AS TEXT), '$.kind'), ''), IFNULL(json_extract(CAST(body AS TEXT), '$.status'), status)
		FROM chat_items WHERE turn_id IN (`+marks+`) AND kind IN ('user', 'agent', 'tool', 'marker') ORDER BY seq`, ids...)
	if err != nil {
		return nil, err
	}
	defer items.Close()
	for items.Next() {
		var turn, kind, text, title, sub, status string
		if err := items.Scan(&turn, &kind, &text, &title, &sub, &status); err != nil {
			return nil, err
		}
		d := &out[index[turn]]
		switch kind {
		case "user":
			if d.Prompt == "" {
				d.Prompt = text
			}
		case "agent":
			if strings.TrimSpace(text) != "" {
				d.Answer = append(d.Answer, text)
			}
		case "tool":
			d.Tools = append(d.Tools, ToolDigest{Title: title, Kind: sub, Status: status})
		case "marker":
			if sub == "retry" { // it follows the failure, which stays how the turn ended
				d.MarkerText = strings.TrimSpace(d.MarkerText + " " + text)
				continue
			}
			d.Marker, d.MarkerText = sub, text
		}
	}
	return out, items.Err()
}

// ChatPage is a chat with every turn and the items of some of them; see ChatPage.
type ChatPage struct {
	Chat  Chat
	Turns []ChatTurn
	// Items are those of the turns from seq From up to, not including, the page's before.
	Items []ChatItem
	// Prompts are the text of each turn's first user message, by turn ID.
	Prompts map[string]string
	// From is the seq of the first turn whose items the page has: before when it has none.
	From int
}

// ChatPage returns a chat with every turn, the first message of each, and the items of the
// last turns before turn seq before (0: of the last turns). It takes at most last turns and,
// past the first, no turn that would bring the page past maxItems items, read together so the
// chat's rev covers all of it.
func (s *Store) ChatPage(ctx context.Context, envID, chatID string, last, before, maxItems int) (ChatPage, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ChatPage{}, err
	}
	defer tx.Rollback()
	var p ChatPage
	if p.Chat, err = scanChat(tx.QueryRowContext(ctx, "SELECT "+chatCols+" FROM chats WHERE environment_id = ? AND id = ?", envID, chatID)); err != nil {
		return p, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+chatTurnCols+" FROM chat_turns WHERE chat_id = ? ORDER BY seq", chatID)
	if err != nil {
		return p, err
	}
	p.Turns = []ChatTurn{}
	for rows.Next() {
		t, err := scanChatTurn(rows)
		if err != nil {
			rows.Close()
			return p, err
		}
		p.Turns = append(p.Turns, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, err
	}
	counts := map[string]int{}
	p.Prompts = map[string]string{}
	rows, err = tx.QueryContext(ctx, `SELECT turn_id, COUNT(*) FROM chat_items WHERE chat_id = ? GROUP BY turn_id`, chatID)
	if err != nil {
		return p, err
	}
	for rows.Next() {
		var turn string
		var n int
		if err := rows.Scan(&turn, &n); err != nil {
			rows.Close()
			return p, err
		}
		counts[turn] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, err
	}
	p.From = pageFrom(p.Turns, counts, last, before, maxItems)
	rows, err = tx.QueryContext(ctx, `SELECT turn_id, IFNULL(json_extract(CAST(body AS TEXT), '$.text'), '') FROM chat_items
		WHERE chat_id = ? AND kind = 'user' ORDER BY seq`, chatID)
	if err != nil {
		return p, err
	}
	for rows.Next() {
		var turn, text string
		if err := rows.Scan(&turn, &text); err != nil {
			rows.Close()
			return p, err
		}
		if _, ok := p.Prompts[turn]; !ok {
			p.Prompts[turn] = text
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, err
	}
	p.Items = []ChatItem{}
	if p.From == before && before > 0 {
		return p, nil
	}
	rows, err = tx.QueryContext(ctx, "SELECT "+chatItemCols+` FROM chat_items WHERE chat_id = ? AND turn_id IN
		(SELECT id FROM chat_turns WHERE chat_id = ? AND seq >= ? AND (? = 0 OR seq < ?)) ORDER BY seq`, chatID, chatID, p.From, before, before)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		it, err := scanChatItem(rows)
		if err != nil {
			return p, err
		}
		p.Items = append(p.Items, it)
	}
	return p, rows.Err()
}

// pageFrom picks the first turn of a page: going back from the last turn before before (0:
// the last turn), at most last turns, and past the first no turn that would bring the page's
// items, by turn ID in counts, past maxItems. It returns before, or 0, when no turn is before.
func pageFrom(turns []ChatTurn, counts map[string]int, last, before, maxItems int) int {
	from, n, items := before, 0, 0
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if before > 0 && t.Seq >= before {
			continue
		}
		if n == last || (n > 0 && items+counts[t.ID] > maxItems) {
			break
		}
		from, n, items = t.Seq, n+1, items+counts[t.ID]
	}
	return from
}
