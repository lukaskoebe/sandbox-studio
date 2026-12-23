package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ConnectedStudio is another computer's Studio that this one connects to over SSH
// (internal/connected).
type ConnectedStudio struct {
	ID        string // the name in its address, studio-<id>.localhost; it never changes
	Name      string
	Host      string // what ssh is given
	Port      int
	Program   string // the studio command there; empty finds it
	CreatedAt time.Time
}

// ConnectedStudios are the other Studios, in the order they were added.
func (s *Store) ConnectedStudios(ctx context.Context) ([]ConnectedStudio, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, name, host, port, program, created_at FROM studios ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConnectedStudio
	for rows.Next() {
		var c ConnectedStudio
		var created int64
		if err := rows.Scan(&c.ID, &c.Name, &c.Host, &c.Port, &c.Program, &created); err != nil {
			return nil, err
		}
		c.CreatedAt = time.Unix(created, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddConnectedStudio keeps another Studio; ErrExists when its ID or its host is there already.
func (s *Store) AddConnectedStudio(ctx context.Context, c ConnectedStudio) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	switch err := tx.QueryRowContext(ctx, "SELECT name FROM studios WHERE id = ? OR host = ?", c.ID, c.Host).Scan(&name); {
	case err == nil:
		return fmt.Errorf("the Studio on %s is there as %q: %w", c.Host, name, ErrExists)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO studios (id, name, host, port, program, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		c.ID, c.Name, c.Host, c.Port, c.Program, c.CreatedAt.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// RenameConnectedStudio changes the name it is shown by; its address stays.
func (s *Store) RenameConnectedStudio(ctx context.Context, id, name string) error {
	return s.oneStudio(s.db.ExecContext(ctx, "UPDATE studios SET name = ? WHERE id = ?", name, id))
}

// DeleteConnectedStudio forgets another Studio.
func (s *Store) DeleteConnectedStudio(ctx context.Context, id string) error {
	return s.oneStudio(s.db.ExecContext(ctx, "DELETE FROM studios WHERE id = ?", id))
}

func (s *Store) oneStudio(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
