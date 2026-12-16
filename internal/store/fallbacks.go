package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Fallback is what a teammate's chats go on with while its own provider is at a limit or down
// (internal/fallback).
type Fallback struct {
	ProviderID string
	Model      string    // "" for the provider's own
	Until      time.Time // in use until then; zero when it isn't
	Reason     string    // why it is in use
}

// Active reports whether the fallback is in use at now.
func (f Fallback) Active(now time.Time) bool { return f.ProviderID != "" && now.Before(f.Until) }

// TeammateFallback returns a teammate's fallback, the zero one when it has none.
func (s *Store) TeammateFallback(ctx context.Context, envID, teammateID string) (Fallback, error) {
	var f Fallback
	var until sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT f.provider_id, f.model, f.until, f.reason FROM teammate_fallbacks f JOIN teammates t ON t.id = f.teammate_id
		WHERE t.id = ? AND t.environment_id = ?`, teammateID, envID).Scan(&f.ProviderID, &f.Model, &until, &f.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return Fallback{}, nil
	}
	if until.Valid {
		f.Until = time.Unix(until.Int64, 0)
	}
	return f, err
}

// SetTeammateFallback sets a teammate's fallback, not in use, or takes it away with an empty
// ProviderID.
func (s *Store) SetTeammateFallback(ctx context.Context, teammateID string, f Fallback) error {
	if f.ProviderID == "" {
		_, err := s.db.ExecContext(ctx, "DELETE FROM teammate_fallbacks WHERE teammate_id = ?", teammateID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO teammate_fallbacks (teammate_id, provider_id, model) VALUES (?, ?, ?)
		ON CONFLICT (teammate_id) DO UPDATE SET provider_id = excluded.provider_id, model = excluded.model, until = NULL, reason = ''`, teammateID, f.ProviderID, f.Model)
	return err
}

// UseTeammateFallback puts a teammate's fallback in use until until, or ends that with the zero
// time.
func (s *Store) UseTeammateFallback(ctx context.Context, teammateID string, until time.Time, reason string) error {
	var at any
	if !until.IsZero() {
		at = until.Unix()
	}
	_, err := s.db.ExecContext(ctx, "UPDATE teammate_fallbacks SET until = ?, reason = ? WHERE teammate_id = ?", at, reason, teammateID)
	return err
}

// endFallbackFor ends the use of p's fallback when p changes its provider or model: it stands in
// for the model that failed, so another one is tried at once. It runs before p is saved.
func endFallbackFor(ctx context.Context, tx *sql.Tx, p Teammate) error {
	_, err := tx.ExecContext(ctx, `UPDATE teammate_fallbacks SET until = NULL, reason = '' WHERE teammate_id = ? AND EXISTS (SELECT 1 FROM teammates
		WHERE environment_id = ? AND id = ? AND (IFNULL(provider_id, '') <> ? OR model <> ?))`, p.ID, p.EnvironmentID, p.ID, p.ProviderID, p.Model)
	return err
}

// SetTurnModel records the model a turn went on with.
func (s *Store) SetTurnModel(ctx context.Context, turnID, model string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE chat_turns SET model = ? WHERE id = ?", model, turnID)
	return err
}

// ChatOnFallback reports whether a chat's session was last put on its teammate's fallback.
func (s *Store) ChatOnFallback(ctx context.Context, chatID string) (bool, error) {
	var on bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM chat_fallbacks WHERE chat_id = ?)", chatID).Scan(&on)
	return on, err
}

// SetChatOnFallback records that a chat's session is on its teammate's fallback, or back.
func (s *Store) SetChatOnFallback(ctx context.Context, chatID string, on bool) error {
	q := "DELETE FROM chat_fallbacks WHERE chat_id = ?"
	if on {
		q = "INSERT INTO chat_fallbacks (chat_id) VALUES (?) ON CONFLICT DO NOTHING"
	}
	_, err := s.db.ExecContext(ctx, q, chatID)
	return err
}
