package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// SettingsApplied is what Studio last applied of a teammate's settings files in its Studio
// repository (docs/design/studio-repository.md#settings-as-files).
type SettingsApplied struct {
	// Commit is main's commit Studio applied; empty before the first.
	Commit string `json:"commit"`
	// Pending are the files of it Studio couldn't apply, which it applies again with every
	// change of main and at start.
	Pending []string `json:"pending"`
	// Problem says why they didn't apply.
	Problem string `json:"problem,omitempty"`
	// Bases are, for the environment's files that didn't apply, the commit whose version of
	// each Studio last applied: trying again applies what changed from there.
	Bases map[string]string `json:"-"`
}

// SettingsAppliedOf returns what Studio last applied of the teammate's settings files; the
// zero value before anything was.
func (s *Store) SettingsAppliedOf(ctx context.Context, envID, teammateID string) (SettingsApplied, error) {
	var a SettingsApplied
	var pending, bases string
	err := s.db.QueryRowContext(ctx, "SELECT commit_hash, pending, problem, bases FROM settings_repo_applied WHERE environment_id = ? AND teammate_id = ?",
		envID, teammateID).Scan(&a.Commit, &pending, &a.Problem, &bases)
	if errors.Is(err, sql.ErrNoRows) {
		return SettingsApplied{Pending: []string{}}, nil
	}
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal([]byte(pending), &a.Pending); err != nil || a.Pending == nil {
		a.Pending = []string{}
	}
	_ = json.Unmarshal([]byte(bases), &a.Bases)
	return a, nil
}

// SetSettingsApplied records what Studio applied of the teammate's settings files.
func (s *Store) SetSettingsApplied(ctx context.Context, envID, teammateID string, a SettingsApplied) error {
	if a.Pending == nil {
		a.Pending = []string{}
	}
	pending, err := json.Marshal(a.Pending)
	if err != nil {
		return err
	}
	if a.Bases == nil {
		a.Bases = map[string]string{}
	}
	bases, err := json.Marshal(a.Bases)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings_repo_applied (environment_id, teammate_id, commit_hash, pending, problem, bases, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (environment_id, teammate_id) DO UPDATE SET commit_hash = excluded.commit_hash, pending = excluded.pending, problem = excluded.problem,
			bases = excluded.bases, updated_at = excluded.updated_at`,
		envID, teammateID, a.Commit, string(pending), a.Problem, string(bases), now())
	return err
}

// SetEnvironmentSettingsStorage moves where an environment's settings live: SettingsInDatabase
// or SettingsInRepository.
func (s *Store) SetEnvironmentSettingsStorage(ctx context.Context, envID, storage string) (Environment, error) {
	if storage != SettingsInDatabase && storage != SettingsInRepository {
		return Environment{}, fmt.Errorf("settings live in the database or the repository, not %q", storage)
	}
	res, err := s.db.ExecContext(ctx, "UPDATE environments SET settings_storage = ? WHERE id = ?", storage, envID)
	if err != nil {
		return Environment{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Environment{}, ErrNotFound
	}
	return s.Environment(ctx, envID)
}
