package store

import (
	"context"
	"database/sql"
	"time"
)

// CredentialGrant is a user's "always", or "for a time", for the credentials of a secret (a
// secret with a Kind): they are issued to SandboxID, or to every sandbox TeammateID owns,
// without asking. Exactly one of the two is set.
type CredentialGrant struct {
	EnvironmentID string
	SecretID      string
	SandboxID     string
	TeammateID    string
	// ExpiresAt is when the grant stops holding; nil is never.
	ExpiresAt *time.Time
	CreatedAt time.Time
}

// GrantCredential records g. Granting again keeps the one grant, which holds for the longer
// of the two: an answer for an hour doesn't cut one for good short.
func (s *Store) GrantCredential(ctx context.Context, g CredentialGrant) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO credential_grants (environment_id, secret_id, sandbox_id, teammate_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (secret_id, sandbox_id, teammate_id) DO UPDATE SET
			created_at = CASE WHEN credential_grants.expires_at IS NOT NULL AND credential_grants.expires_at <= excluded.created_at THEN excluded.created_at ELSE credential_grants.created_at END,
			expires_at = CASE WHEN credential_grants.expires_at IS NULL OR excluded.expires_at IS NULL THEN NULL ELSE MAX(credential_grants.expires_at, excluded.expires_at) END`,
		g.EnvironmentID, g.SecretID, g.SandboxID, g.TeammateID, now(), unixOrNil(g.ExpiresAt))
	return err
}

// CredentialGranted reports whether a grant that still holds covers the secret's credentials
// for the sandbox sandboxID owned by teammateID.
func (s *Store) CredentialGranted(ctx context.Context, envID, secretID, sandboxID, teammateID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM credential_grants WHERE environment_id = ? AND secret_id = ?
		AND (sandbox_id = ? OR (teammate_id <> '' AND teammate_id = ?)) AND `+notExpired, envID, secretID, sandboxID, teammateID, now()).Scan(&n)
	return n > 0, err
}

// CredentialGrants lists an environment's grants that still hold, oldest first.
func (s *Store) CredentialGrants(ctx context.Context, envID string) ([]CredentialGrant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT environment_id, secret_id, sandbox_id, teammate_id, created_at, expires_at FROM credential_grants
		WHERE environment_id = ? AND `+notExpired+` ORDER BY created_at, secret_id, sandbox_id, teammate_id`, envID, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CredentialGrant{}
	for rows.Next() {
		var g CredentialGrant
		var created int64
		var expires sql.NullInt64
		if err := rows.Scan(&g.EnvironmentID, &g.SecretID, &g.SandboxID, &g.TeammateID, &created, &expires); err != nil {
			return nil, err
		}
		g.CreatedAt, g.ExpiresAt = time.Unix(created, 0), unixPtr(expires)
		out = append(out, g)
	}
	return out, rows.Err()
}

// RevokeCredentialGrant removes one grant, so the secret's credentials are asked for again
// by what it covered. ErrNotFound if there is none.
func (s *Store) RevokeCredentialGrant(ctx context.Context, g CredentialGrant) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM credential_grants WHERE environment_id = ? AND secret_id = ? AND sandbox_id = ? AND teammate_id = ?",
		g.EnvironmentID, g.SecretID, g.SandboxID, g.TeammateID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeCredentialGrants removes every grant of a secret, so its credentials are asked for
// again.
func (s *Store) RevokeCredentialGrants(ctx context.Context, envID, secretID string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM credential_grants WHERE environment_id = ? AND secret_id = ?", envID, secretID)
	return err
}
