package store

import (
	"context"
	"database/sql"
	"errors"
)

// ChatSession is what the session of one of a chat's harnesses knows of the conversation, once the
// chat went from one harness to another.
type ChatSession struct {
	Harness   string
	SessionID string // as it was when the chat left it: the chat has the active one's
	// SeenSeq is the turn up to which it knows the conversation: its own turns, and those of the
	// others it was told of. 0 is a session that was told nothing yet.
	SeenSeq int
	// FirstSeq is the first turn that can be its own: a new session doesn't know the turns its
	// harness ran before in another.
	FirstSeq int
}

// Owns says whether the session itself ran turn t.
func (x ChatSession) Owns(t ChatTurn) bool { return t.Harness == x.Harness && t.Seq >= x.FirstSeq }

// Missed says whether the session doesn't know turn t, which it must be told of. An undone turn is
// left out.
func (x ChatSession) Missed(t ChatTurn) bool {
	return t.Seq > x.SeenSeq && !x.Owns(t) && t.UndoneAt == nil
}

// ChatSession returns what the session of the chat's harness knows; false for a chat that never
// went to another harness, whose one session has the whole conversation.
func (s *Store) ChatSession(ctx context.Context, chatID, harness string) (ChatSession, bool, error) {
	return chatSession(ctx, s.db, chatID, harness)
}

func chatSession(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, chatID, harness string) (ChatSession, bool, error) {
	x := ChatSession{Harness: harness}
	err := q.QueryRowContext(ctx, "SELECT session_id, seen_seq, first_seq FROM chat_sessions WHERE chat_id = ? AND harness = ?", chatID, harness).
		Scan(&x.SessionID, &x.SeenSeq, &x.FirstSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return x, false, nil
	}
	return x, err == nil, err
}

// lastSeq is the chat's last turn's.
const lastSeq = "(SELECT IFNULL(MAX(seq), 0) FROM chat_turns WHERE chat_id = ?)"

// SwitchChat moves a chat to another harness and model there, on the session it had with it, if
// any. The session it leaves is kept, and knows the conversation so far, unless it was never told
// what it missed itself.
func (s *Store) SwitchChat(ctx context.Context, chatID, harness, harnessID, model string) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		var from, session string
		if err := tx.QueryRowContext(ctx, "SELECT harness, acp_session_id FROM chats WHERE id = ?", chatID).Scan(&from, &session); err != nil {
			return err
		}
		if from == harness {
			_, err := tx.ExecContext(ctx, "UPDATE chats SET harness_id = ?, model = ? WHERE id = ?", harnessID, model, chatID)
			return err
		}
		// ChatSession.Missed, for a session with a row.
		if _, err := tx.ExecContext(ctx, `INSERT INTO chat_sessions (chat_id, harness, session_id, seen_seq, first_seq) VALUES (?, ?, ?, `+lastSeq+`, 1)
			ON CONFLICT (chat_id, harness) DO UPDATE SET session_id = excluded.session_id,
				seen_seq = IIF(EXISTS (SELECT 1 FROM chat_turns t WHERE t.chat_id = chat_sessions.chat_id AND t.seq > chat_sessions.seen_seq AND t.undone_at IS NULL
					AND NOT (t.harness = chat_sessions.harness AND t.seq >= chat_sessions.first_seq)), chat_sessions.seen_seq, excluded.seen_seq)`,
			chatID, from, session, chatID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO chat_sessions (chat_id, harness, first_seq) VALUES (?, ?, "+lastSeq+" + 1) ON CONFLICT (chat_id, harness) DO NOTHING",
			chatID, harness, chatID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE chats SET harness = ?, harness_id = ?, model = ?,
			acp_session_id = (SELECT session_id FROM chat_sessions WHERE chat_id = chats.id AND harness = ?) WHERE id = ?`, harness, harnessID, model, harness, chatID)
		return err
	})
}

// StartChatSession gives the chat a new session, which knows nothing of the conversation where the
// chat went from one harness to another: lost says that it takes the place of one that did. Without
// lost, the session doesn't miss what the one before it was told of.
func (s *Store) StartChatSession(ctx context.Context, chatID, sessionID string, lost bool) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		if _, err := tx.ExecContext(ctx, "UPDATE chat_sessions SET first_seq = "+lastSeq+" + 1, seen_seq = IIF(?, 0, seen_seq) WHERE chat_id = ? AND harness = (SELECT harness FROM chats WHERE id = ?)",
			chatID, lost, chatID, chatID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE chats SET acp_session_id = ? WHERE id = ?", sessionID, chatID)
		return err
	})
}

// ForgetChatSession has the chat's next message start a session without the conversation, which
// isn't told of it either.
func (s *Store) ForgetChatSession(ctx context.Context, chatID string) error {
	return s.inChatTx(ctx, chatID, func(tx *sql.Tx, _ int64) error {
		if _, err := tx.ExecContext(ctx, "UPDATE chat_sessions SET seen_seq = "+lastSeq+" WHERE chat_id = ? AND harness = (SELECT harness FROM chats WHERE id = ?)",
			chatID, chatID, chatID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE chats SET acp_session_id = '' WHERE id = ?", chatID)
		return err
	})
}

// ChatSessionSeen notes that the session of the chat's harness was told of the conversation up to
// turn seq.
func (s *Store) ChatSessionSeen(ctx context.Context, chatID, harness string, seq int) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chat_sessions SET seen_seq = MAX(seen_seq, ?) WHERE chat_id = ? AND harness = ?", seq, chatID, harness)
	return err
}

// OtherChatSessions lists the session IDs an environment's chats had with the harnesses they left.
func (s *Store) OtherChatSessions(ctx context.Context, envID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT x.session_id FROM chat_sessions x JOIN chats c ON c.id = x.chat_id WHERE c.environment_id = ? AND x.session_id != ''", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
