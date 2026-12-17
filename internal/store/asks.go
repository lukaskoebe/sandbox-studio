package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Ask is a question one teammate's agent asked another's (internal/peers).
type Ask struct {
	ID            string
	EnvironmentID string
	FromTeammate  string
	FromChat      string
	ToTeammate    string
	ToChat        string // the chat it was written into, "" before
	ParentID      string // the question FromChat was answering when it asked
	Question      string
	State         string
	ApprovalID    string // the card it waited on, "" when none was needed
	Answer        string // or why there is none
	Told          bool   // FromChat has the answer
	CreatedAt     time.Time
	SentAt        time.Time
	EndedAt       time.Time
}

// What a question waits for, and how it ended.
const (
	AskWaiting  = "waiting"  // for the user's answer to its card
	AskQueued   = "queued"   // to be written into the other teammate's chat
	AskSent     = "sent"     // for the turn it is in to end
	AskAnswered = "answered" //
	AskFailed   = "failed"   // Answer says why
	AskDenied   = "denied"   // the user said no
)

const askCols = "id, environment_id, from_teammate, from_chat, to_teammate, to_chat, parent_id, question, state, approval_id, answer, told, created_at, IFNULL(sent_at, 0), IFNULL(ended_at, 0)"

func scanAsk(row interface{ Scan(...any) error }) (Ask, error) {
	var a Ask
	var created, sent, ended int64
	err := row.Scan(&a.ID, &a.EnvironmentID, &a.FromTeammate, &a.FromChat, &a.ToTeammate, &a.ToChat, &a.ParentID, &a.Question, &a.State, &a.ApprovalID,
		&a.Answer, &a.Told, &created, &sent, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	a.CreatedAt = time.Unix(created, 0)
	if sent != 0 {
		a.SentAt = time.Unix(sent, 0)
	}
	if ended != 0 {
		a.EndedAt = time.Unix(ended, 0)
	}
	return a, err
}

func (s *Store) asks(ctx context.Context, where string, args ...any) ([]Ask, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+askCols+" FROM teammate_asks WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateAsk records a question.
func (s *Store) CreateAsk(ctx context.Context, a Ask) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO teammate_asks (id, environment_id, from_teammate, from_chat, to_teammate, to_chat, parent_id, question, state, approval_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.ID, a.EnvironmentID, a.FromTeammate, a.FromChat, a.ToTeammate, a.ToChat, a.ParentID, a.Question, a.State, a.ApprovalID, a.CreatedAt.Unix())
	return err
}

// Ask returns a question.
func (s *Store) Ask(ctx context.Context, id string) (Ask, error) {
	return scanAsk(s.db.QueryRowContext(ctx, "SELECT "+askCols+" FROM teammate_asks WHERE id = ?", id))
}

// OpenAsks lists the questions something is still to happen to, oldest first.
func (s *Store) OpenAsks(ctx context.Context) ([]Ask, error) {
	return s.asks(ctx, "told = 0 ORDER BY created_at, rowid")
}

// AsksFrom lists the questions a teammate asked since since, newest first.
func (s *Store) AsksFrom(ctx context.Context, teammateID string, since time.Time) ([]Ask, error) {
	return s.asks(ctx, "from_teammate = ? AND created_at >= ? ORDER BY created_at DESC, rowid DESC", teammateID, since.Unix())
}

// AskOfChat returns the last question written into a chat: the one it answers.
func (s *Store) AskOfChat(ctx context.Context, chatID string) (Ask, error) {
	return scanAsk(s.db.QueryRowContext(ctx, "SELECT "+askCols+" FROM teammate_asks WHERE to_chat = ? AND to_chat <> '' ORDER BY created_at DESC, rowid DESC LIMIT 1", chatID))
}

// MoveAsk takes a question from state to to's, with to's chat, answer and times. False: it was in
// another state by now.
func (s *Store) MoveAsk(ctx context.Context, from string, to Ask) (bool, error) {
	when := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.Unix()
	}
	r, err := s.db.ExecContext(ctx, "UPDATE teammate_asks SET state = ?, to_chat = ?, answer = ?, sent_at = ?, ended_at = ? WHERE id = ? AND state = ?",
		to.State, to.ToChat, to.Answer, when(to.SentAt), when(to.EndedAt), to.ID, from)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// AskTold records that the asking chat has a question's answer, or that nothing can tell it.
func (s *Store) AskTold(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_asks SET told = 1 WHERE id = ?", id)
	return err
}

// PruneAsks forgets the questions that ended before before.
func (s *Store) PruneAsks(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM teammate_asks WHERE told = 1 AND ended_at < ?", before.Unix())
	return err
}

// AskTurn finds the turn a question was written into, and what the agent last said in it after
// the question. ErrNotFound while the question waits for the chat.
func (s *Store) AskTurn(ctx context.Context, chatID, askID string) (turn ChatTurn, answer string, err error) {
	var seq int64
	var ended sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT t.id, t.stop_reason, t.ended_at, i.seq FROM chat_items i JOIN chat_turns t ON t.id = i.turn_id
		WHERE i.chat_id = ? AND i.kind = 'user' AND json_extract(CAST(i.body AS TEXT), '$.peer.id') = ? ORDER BY i.seq DESC LIMIT 1`, chatID, askID).
		Scan(&turn.ID, &turn.StopReason, &ended, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		return turn, "", ErrNotFound
	}
	if err != nil {
		return turn, "", err
	}
	turn.ChatID = chatID
	if ended.Valid {
		at := time.Unix(ended.Int64, 0)
		turn.EndedAt = &at
	}
	err = s.db.QueryRowContext(ctx, `SELECT IFNULL(json_extract(CAST(body AS TEXT), '$.text'), '') FROM chat_items
		WHERE turn_id = ? AND kind = 'agent' AND seq > ? ORDER BY seq DESC LIMIT 1`, turn.ID, seq).Scan(&answer)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return turn, answer, err
}

// AskedChat finds the chat a's question was written into, of the teammate it is for.
func (s *Store) AskedChat(ctx context.Context, a Ask) (chatID string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT i.chat_id FROM chats c JOIN chat_items i ON i.chat_id = c.id
		WHERE c.environment_id = ? AND c.teammate_id = ? AND i.kind = 'user' AND i.updated_at >= ?
			AND json_extract(CAST(i.body AS TEXT), '$.peer.id') = ? AND json_extract(CAST(i.body AS TEXT), '$.peer.event') = 'question' LIMIT 1`,
		a.EnvironmentID, a.ToTeammate, a.CreatedAt.Unix(), a.ID).Scan(&chatID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return chatID, err
}

// AskPair is a teammate that may ask another without the user's answer to each question.
type AskPair struct {
	FromTeammate string
	ToTeammate   string
	CreatedAt    time.Time
}

// AllowAskPair keeps the user's answer that from may ask to.
func (s *Store) AllowAskPair(ctx context.Context, envID, from, to string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO teammate_ask_pairs (environment_id, from_teammate, to_teammate, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING",
		envID, from, to, now())
	return err
}

// RemoveAskPair takes it back. ErrNotFound if there is none.
func (s *Store) RemoveAskPair(ctx context.Context, envID, from, to string) error {
	r, err := s.db.ExecContext(ctx, "DELETE FROM teammate_ask_pairs WHERE environment_id = ? AND from_teammate = ? AND to_teammate = ?", envID, from, to)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AskPairs lists an environment's pairs.
func (s *Store) AskPairs(ctx context.Context, envID string) ([]AskPair, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT from_teammate, to_teammate, created_at FROM teammate_ask_pairs WHERE environment_id = ? ORDER BY created_at, rowid", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AskPair
	for rows.Next() {
		var p AskPair
		var at int64
		if err := rows.Scan(&p.FromTeammate, &p.ToTeammate, &at); err != nil {
			return nil, err
		}
		p.CreatedAt = time.Unix(at, 0)
		out = append(out, p)
	}
	return out, rows.Err()
}
