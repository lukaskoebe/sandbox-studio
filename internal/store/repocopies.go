package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// RepoCopy is where Studio keeps a copy of an environment's repositories, its own and its
// teammates', off this computer: a repository on one of the environment's forges.
type RepoCopy struct {
	EnvironmentID string
	ForgeID       string
	Repository    string
	CreatedAt     time.Time
}

// RepoCopyBranch is the branch of the copy that one repository's main is pushed to.
type RepoCopyBranch struct {
	EnvironmentID string
	Source        string // the teammate's ID; empty for the environment's own repository
	Branch        string
	Commit        string // the commit last pushed; empty before the first
	PushedAt      *time.Time
	Error         string // why the last try failed; empty when it didn't
	FailingSince  *time.Time
}

// SetRepoCopy sets where the environment's copy goes, and forgets what was pushed to another.
func (s *Store) SetRepoCopy(ctx context.Context, c RepoCopy) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM forges WHERE environment_id = ? AND id = ?)", c.EnvironmentID, c.ForgeID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM repo_copies WHERE environment_id = ?", c.EnvironmentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO repo_copies (environment_id, forge_id, repository, created_at) VALUES (?, ?, ?, ?)",
		c.EnvironmentID, c.ForgeID, c.Repository, now()); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteRepoCopy ends the environment's copy. What was pushed stays where it is.
func (s *Store) DeleteRepoCopy(ctx context.Context, envID string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM repo_copies WHERE environment_id = ?", envID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const repoCopyCols = "environment_id, forge_id, repository, created_at"

func scanRepoCopy(row interface{ Scan(...any) error }) (RepoCopy, error) {
	var c RepoCopy
	var created int64
	err := row.Scan(&c.EnvironmentID, &c.ForgeID, &c.Repository, &created)
	c.CreatedAt = time.Unix(created, 0)
	return c, err
}

// RepoCopy is the environment's copy, ErrNotFound without one.
func (s *Store) RepoCopy(ctx context.Context, envID string) (RepoCopy, error) {
	c, err := scanRepoCopy(s.db.QueryRowContext(ctx, "SELECT "+repoCopyCols+" FROM repo_copies WHERE environment_id = ?", envID))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// RepoCopies are every environment's.
func (s *Store) RepoCopies(ctx context.Context) ([]RepoCopy, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+repoCopyCols+" FROM repo_copies ORDER BY environment_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RepoCopy
	for rows.Next() {
		c, err := scanRepoCopy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RepoCopyBranches are the branches of the environment's copy, by source.
func (s *Store) RepoCopyBranches(ctx context.Context, envID string) (map[string]RepoCopyBranch, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT source, branch, pushed_commit, pushed_at, error, failing_since FROM repo_copy_branches WHERE environment_id = ?", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RepoCopyBranch{}
	for rows.Next() {
		b := RepoCopyBranch{EnvironmentID: envID}
		var pushed, failing sql.NullInt64
		if err := rows.Scan(&b.Source, &b.Branch, &b.Commit, &pushed, &b.Error, &failing); err != nil {
			return nil, err
		}
		if pushed.Valid {
			t := time.Unix(pushed.Int64, 0)
			b.PushedAt = &t
		}
		if failing.Valid {
			t := time.Unix(failing.Int64, 0)
			b.FailingSince = &t
		}
		out[b.Source] = b
	}
	return out, rows.Err()
}

// RepoCopyPushed records that b.Commit is on b.Branch of the copy at forgeID and repository. A
// copy that goes elsewhere by now is left alone.
func (s *Store) RepoCopyPushed(ctx context.Context, c RepoCopy, b RepoCopyBranch) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO repo_copy_branches (environment_id, source, branch, pushed_commit, pushed_at)
		SELECT environment_id, ?, ?, ?, ? FROM repo_copies WHERE environment_id = ? AND forge_id = ? AND repository = ?
		ON CONFLICT (environment_id, source) DO UPDATE SET branch = excluded.branch, pushed_commit = excluded.pushed_commit,
			pushed_at = excluded.pushed_at, error = '', failing_since = NULL`,
		b.Source, b.Branch, b.Commit, now(), c.EnvironmentID, c.ForgeID, c.Repository)
	return err
}

// RepoCopyFailed records why b wasn't pushed, keeping what was and since when it fails.
func (s *Store) RepoCopyFailed(ctx context.Context, c RepoCopy, b RepoCopyBranch, why string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO repo_copy_branches (environment_id, source, branch, error, failing_since)
		SELECT environment_id, ?, ?, ?, ? FROM repo_copies WHERE environment_id = ? AND forge_id = ? AND repository = ?
		ON CONFLICT (environment_id, source) DO UPDATE SET error = excluded.error,
			failing_since = IFNULL(failing_since, excluded.failing_since)`,
		b.Source, b.Branch, why, now(), c.EnvironmentID, c.ForgeID, c.Repository)
	return err
}

// errForgeKeepsCopy refuses to remove a forge the environment's copy goes to.
func errForgeKeepsCopy(repository string) error {
	return fmt.Errorf("%w: the copy of the Studio repositories goes to %s on this forge; stop it first, under Settings → Name and file", ErrConflict, repository)
}
