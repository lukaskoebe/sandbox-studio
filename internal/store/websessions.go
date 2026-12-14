package store

import (
	"context"
	"strings"
	"time"
)

// WebSession is a session of Studio's own web UI on loopback (internal/webauth): what a login
// link gives a browser, the desktop app, the terminal UI or the studio command. Its cookie
// holds its ID and a secret, of which only the hash is kept.
type WebSession struct {
	ID         string
	SecretHash []byte
	Host       string
	UserAgent  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	// LastUsedAt is when a request last came with it, kept at most every 10 minutes; zero
	// for none since migration 117.
	LastUsedAt time.Time
}

// WebSessions returns the sessions that haven't expired at now, oldest first.
func (s *Store) WebSessions(ctx context.Context, now time.Time) ([]WebSession, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, secret_hash, host, user_agent, created_at, expires_at, last_used_at FROM web_sessions WHERE expires_at > ? ORDER BY created_at, id",
		now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebSession
	for rows.Next() {
		var w WebSession
		var created, expires, used int64
		if err := rows.Scan(&w.ID, &w.SecretHash, &w.Host, &w.UserAgent, &created, &expires, &used); err != nil {
			return nil, err
		}
		w.CreatedAt, w.ExpiresAt, w.LastUsedAt = time.Unix(created, 0), time.Unix(expires, 0), unixOrZero(used)
		out = append(out, w)
	}
	return out, rows.Err()
}

// AddWebSession records a new session.
func (s *Store) AddWebSession(ctx context.Context, w WebSession) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO web_sessions (id, secret_hash, host, user_agent, created_at, expires_at, last_used_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		w.ID, w.SecretHash, w.Host, w.UserAgent, w.CreatedAt.Unix(), w.ExpiresAt.Unix(), zeroOrUnix(w.LastUsedAt))
	return err
}

// TouchWebSession records that a session was used at at.
func (s *Store) TouchWebSession(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE web_sessions SET last_used_at = ? WHERE id = ?", at.Unix(), id)
	return err
}

// DeleteWebSessions ends the sessions named, or every session without ids.
func (s *Store) DeleteWebSessions(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		_, err := s.db.ExecContext(ctx, "DELETE FROM web_sessions")
		return err
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE id IN (?"+strings.Repeat(", ?", len(ids)-1)+")", args...)
	return err
}

// DeleteExpiredWebSessions removes the sessions that expired by now.
func (s *Store) DeleteExpiredWebSessions(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE expires_at <= ?", now.Unix())
	return err
}
