package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ProviderWeek is how much of its week a subscription has used, by whomever.
type ProviderWeek struct {
	Used     float64 // percent
	ResetsAt time.Time
	SeenAt   time.Time
}

// ProviderWeek returns a subscription's week as last seen; ErrNotFound before its first.
func (s *Store) ProviderWeek(ctx context.Context, providerID string) (ProviderWeek, error) {
	var w ProviderWeek
	var resets, seen int64
	err := s.db.QueryRowContext(ctx, "SELECT used, resets_at, seen_at FROM provider_weeks WHERE provider_id = ?", providerID).Scan(&w.Used, &resets, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	w.ResetsAt, w.SeenAt = time.Unix(resets, 0), time.Unix(seen, 0)
	return w, err
}

// SetProviderWeek keeps a subscription's week, and counts part percent of it as teammateID's.
func (s *Store) SetProviderWeek(ctx context.Context, providerID string, w ProviderWeek, teammateID string, part float64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO provider_weeks (provider_id, used, resets_at, seen_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (provider_id) DO UPDATE SET used = excluded.used, resets_at = excluded.resets_at, seen_at = excluded.seen_at`,
		providerID, w.Used, w.ResetsAt.Unix(), w.SeenAt.Unix()); err != nil {
		return err
	}
	if part > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO teammate_weeks (teammate_id, provider_id, resets_at, used) VALUES (?, ?, ?, ?)
			ON CONFLICT (teammate_id, provider_id) DO UPDATE SET
				used = excluded.used + CASE WHEN resets_at = excluded.resets_at THEN used ELSE 0 END, resets_at = excluded.resets_at`,
			teammateID, providerID, w.ResetsAt.Unix(), part); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TeammateWeek is a teammate's share of its subscription's week.
type TeammateWeek struct {
	Share int     // the percent it may use without the user; 0 for no limit
	Used  float64 // the percent it used, estimated
	// Provider is the whole subscription's week; its zero value when nothing was seen of it, or
	// the week it was seen in is over.
	Provider ProviderWeek
	// Kind is its provider's kind.
	Kind string
}

// TeammateWeek returns a teammate's share of the week of the subscription it runs on by default.
func (s *Store) TeammateWeek(ctx context.Context, envID, teammateID string, now time.Time) (TeammateWeek, error) {
	return s.TeammateWeekOn(ctx, envID, teammateID, "", now)
}

// TeammateWeekOn is TeammateWeek of another provider the teammate runs on; "" is its default's.
func (s *Store) TeammateWeekOn(ctx context.Context, envID, teammateID, on string, now time.Time) (TeammateWeek, error) {
	var w TeammateWeek
	var providerID string
	err := s.db.QueryRowContext(ctx, `SELECT t.week_share, IFNULL(p.id, ''), IFNULL(p.kind, '') FROM teammates t
		LEFT JOIN providers p ON p.id = IIF(? = '', t.provider_id, ?) AND p.environment_id = t.environment_id
		WHERE t.environment_id = ? AND t.id = ?`, on, on, envID, teammateID).Scan(&w.Share, &providerID, &w.Kind)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	if err != nil || providerID == "" {
		return w, err
	}
	p, err := s.ProviderWeek(ctx, providerID)
	if errors.Is(err, ErrNotFound) || err == nil && !p.ResetsAt.After(now) {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	w.Provider = p
	err = s.db.QueryRowContext(ctx, "SELECT used FROM teammate_weeks WHERE teammate_id = ? AND provider_id = ? AND resets_at = ?",
		teammateID, providerID, p.ResetsAt.Unix()).Scan(&w.Used)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return w, err
}

// SetTeammateWeekShare sets the percent of its subscription's week a teammate may use without the
// user; 0 is no limit.
func (s *Store) SetTeammateWeekShare(ctx context.Context, envID, teammateID string, share int) error {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET week_share = ?, updated_at = ? WHERE environment_id = ? AND id = ?", share, now(), envID, teammateID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
