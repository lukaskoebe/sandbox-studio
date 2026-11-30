package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Secret is a named value sandboxes see as a placeholder environment variable. The value
// is sealed by the vault; the store only keeps the sealed bytes. A secret covers the
// environment, the sandboxes of some teammates or one sandbox; at most one of TeammateIDs and
// SandboxID is set. Its name and scope can change.
type Secret struct {
	ID            string   `json:"id"`
	EnvironmentID string   `json:"environmentId"`
	SandboxID     string   `json:"sandboxId,omitempty" doc:"Set for a secret only this sandbox sees"`
	TeammateIDs   []string `json:"teammateIds,omitempty" doc:"Set for a secret every sandbox of these teammates sees, sorted"`
	Name          string   `json:"name"`
	Sealed        []byte   `json:"-"`
	Hosts         []string `json:"hosts"`
	Placeholder   string   `json:"placeholder"`
	Note          string   `json:"note"`
	// StudioOnly secrets are used by Studio itself (a forge's token) and never reach
	// sandboxes: no placeholder, no substitution.
	StudioOnly bool `json:"studioOnly"`
	// BrowserOnly secrets are a teammate's browser logins: Studio fills them into pages of
	// their hosts and the gateway sends them to those hosts as Basic credentials with
	// Username. No sandbox sees them.
	BrowserOnly bool   `json:"browserOnly"`
	Username    string `json:"username,omitempty" doc:"A browser login's username, sent with it as HTTP Basic credentials"`
	AgentMayUse bool   `json:"agentMayUse" doc:"A browser login the teammate's agents fill, and send as Basic credentials, without asking the user"`
	// Kind names the credential recipe a secret is issued through (internal/credentials):
	// sandboxes get short-lived credentials made from it, through their tools' own helpers,
	// and no placeholder. Empty for a plain secret.
	Kind string `json:"kind,omitempty" doc:"The credential kind, such as aws: sandboxes get short-lived credentials made from the secret instead of a placeholder. Empty for a plain secret."`
	// Fields are a kind's fields other than the secret one, which is the sealed value.
	Fields    map[string]string `json:"fields,omitempty" doc:"The kind's fields other than its secret one, such as an AWS access key ID"`
	CreatedAt time.Time         `json:"createdAt"`
	UpdatedAt time.Time         `json:"updatedAt"`
	// teammates is set for a secret scoped to teammates, as stored: one whose list came back
	// empty is seen by no one rather than by the environment.
	teammates bool
}

// ForTeammates says whether sec is scoped to teammates.
func (sec Secret) ForTeammates() bool { return sec.teammates || len(sec.TeammateIDs) > 0 }

// ForTeammate says whether sec is scoped to teammates, teammateID among them.
func (sec Secret) ForTeammate(teammateID string) bool {
	return teammateID != "" && sec.ForTeammates() && slices.Contains(sec.TeammateIDs, teammateID)
}

// secretCols are the columns inserted; selects also read studio_only and the scope.
const secretCols = "id, environment_id, name, value, hosts, placeholder, note, created_at, updated_at"

const secretSelect = secretCols + ", studio_only, teammates, IFNULL((SELECT group_concat(teammate_id) FROM secret_teammates WHERE secret_id = secrets.id), ''), IFNULL(sandbox_id, ''), browser_only, username, agent_may_use, kind, fields"

func scanSecret(row interface{ Scan(...any) error }) (Secret, error) {
	var s Secret
	var hosts, fields, teammates string
	var created, updated int64
	err := row.Scan(&s.ID, &s.EnvironmentID, &s.Name, &s.Sealed, &hosts, &s.Placeholder, &s.Note, &created, &updated, &s.StudioOnly, &s.teammates, &teammates, &s.SandboxID, &s.BrowserOnly, &s.Username, &s.AgentMayUse, &s.Kind, &fields)
	if hosts != "" {
		s.Hosts = strings.Split(hosts, ",")
	}
	if teammates != "" {
		s.TeammateIDs = strings.Split(teammates, ",")
		slices.Sort(s.TeammateIDs)
	}
	if err == nil && fields != "" && fields != "{}" {
		err = json.Unmarshal([]byte(fields), &s.Fields)
	}
	s.CreatedAt, s.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return s, err
}

// CreateSecret inserts sec. The caller picks the ID because the sealed value is bound to it:
// it has to be sealed before the row exists.
func (s *Store) CreateSecret(ctx context.Context, sec Secret) (Secret, error) {
	t := now()
	sec.CreatedAt, sec.UpdatedAt = time.Unix(t, 0), time.Unix(t, 0)
	sec.TeammateIDs = teammateSet(sec.TeammateIDs)
	sec.teammates = len(sec.TeammateIDs) > 0
	fields, err := fieldsJSON(sec.Fields)
	if err != nil {
		return sec, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sec, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "INSERT INTO secrets ("+secretCols+", studio_only, teammates, sandbox_id, browser_only, username, agent_may_use, kind, fields) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		sec.ID, sec.EnvironmentID, sec.Name, sec.Sealed, strings.Join(sec.Hosts, ","), sec.Placeholder, sec.Note, t, t,
		sec.StudioOnly, sec.teammates, nullable(sec.SandboxID), sec.BrowserOnly, sec.Username, sec.AgentMayUse, sec.Kind, fields)
	if err == nil {
		err = addSecretTeammates(ctx, tx, sec.ID, sec.TeammateIDs)
	}
	if err == nil {
		err = tx.Commit()
	}
	return sec, secretNameTaken(err, sec.Name)
}

// SetSecretScope renames a secret and moves it to the sandboxes of teammateIDs, to the sandbox
// sandboxID, or, with neither, to the environment.
func (s *Store) SetSecretScope(ctx context.Context, envID, id, name string, teammateIDs []string, sandboxID string) (Secret, error) {
	teammateIDs = teammateSet(teammateIDs)
	if len(teammateIDs) > 0 && sandboxID != "" {
		return Secret{}, errors.New("a secret is scoped to teammates or to a sandbox, not both")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Secret{}, err
	}
	defer tx.Rollback()
	// The teammates go first: each one added below is checked for a secret of the new name.
	if _, err := tx.ExecContext(ctx, "DELETE FROM secret_teammates WHERE secret_id = ?", id); err != nil {
		return Secret{}, err
	}
	res, err := tx.ExecContext(ctx, "UPDATE secrets SET name = ?, teammates = ?, sandbox_id = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		name, len(teammateIDs) > 0, nullable(sandboxID), now(), envID, id)
	if err != nil {
		return Secret{}, secretNameTaken(err, name)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Secret{}, ErrNotFound
	}
	if err := addSecretTeammates(ctx, tx, id, teammateIDs); err != nil {
		return Secret{}, secretNameTaken(err, name)
	}
	if err := tx.Commit(); err != nil {
		return Secret{}, err
	}
	return s.SecretByID(ctx, envID, id)
}

// teammateSet is ids sorted, without duplicates or empty ones.
func teammateSet(ids []string) []string {
	out := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == "" })
	slices.Sort(out)
	return slices.Compact(out)
}

func addSecretTeammates(ctx context.Context, tx *sql.Tx, secretID string, teammateIDs []string) error {
	for _, tm := range teammateIDs {
		if _, err := tx.ExecContext(ctx, "INSERT INTO secret_teammates (secret_id, teammate_id) VALUES (?, ?)", secretID, tm); err != nil {
			return err
		}
	}
	return nil
}

// secretNameTaken turns a uniqueness failure into ErrExists.
func secretNameTaken(err error, name string) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("a secret named %q: %w", name, ErrExists)
	}
	return err
}

// fieldsJSON is a kind's fields as stored.
func fieldsJSON(fields map[string]string) (string, error) {
	if len(fields) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(fields)
	return string(b), err
}

// UpdateSecret replaces the hosts, note, username and fields of a secret. A nil Sealed keeps the
// stored value. SetSecretScope changes the name and scope; the kind and placeholder never change.
func (s *Store) UpdateSecret(ctx context.Context, sec Secret) (Secret, error) {
	var value any // an untyped nil binds as NULL, and COALESCE keeps the stored value then
	if sec.Sealed != nil {
		value = sec.Sealed
	}
	fields, err := fieldsJSON(sec.Fields)
	if err != nil {
		return sec, err
	}
	res, err := s.db.ExecContext(ctx, "UPDATE secrets SET value = COALESCE(?, value), hosts = ?, note = ?, username = ?, fields = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		value, strings.Join(sec.Hosts, ","), sec.Note, sec.Username, fields, now(), sec.EnvironmentID, sec.ID)
	if err != nil {
		return sec, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sec, ErrNotFound
	}
	return s.SecretByID(ctx, sec.EnvironmentID, sec.ID)
}

// SetAgentMayUse sets whether a browser login's agents use it without asking.
func (s *Store) SetAgentMayUse(ctx context.Context, envID, id string, on bool) (Secret, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE secrets SET agent_may_use = ?, updated_at = ? WHERE environment_id = ? AND id = ? AND browser_only = 1",
		on, now(), envID, id)
	if err != nil {
		return Secret{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Secret{}, ErrNotFound
	}
	return s.SecretByID(ctx, envID, id)
}

// SecretByID returns one secret of an environment.
func (s *Store) SecretByID(ctx context.Context, envID, id string) (Secret, error) {
	sec, err := scanSecret(s.db.QueryRowContext(ctx, "SELECT "+secretSelect+" FROM secrets WHERE environment_id = ? AND id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sec, ErrNotFound
	}
	return sec, err
}

// Secrets lists the secrets of an environment by name, sealed values included, whatever
// their scope.
func (s *Store) Secrets(ctx context.Context, envID string) ([]Secret, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+secretSelect+" FROM secrets WHERE environment_id = ? ORDER BY name", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Secret{}
	for rows.Next() {
		sec, err := scanSecret(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sec)
	}
	return out, rows.Err()
}

// DeleteSecret removes a secret.
func (s *Store) DeleteSecret(ctx context.Context, envID, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM secrets WHERE environment_id = ? AND id = ?", envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SecretRank tells how specific sec is for a sandbox sandboxID owned by teammateID: 3 for
// the sandbox's own secrets, 2 for its teammate's, 1 for the environment's, and 0 if the
// sandbox does not see it at all. Studio-only secrets and browser logins are never seen by
// sandboxes.
func SecretRank(sec Secret, sandboxID, teammateID string) int {
	switch {
	case sec.StudioOnly, sec.BrowserOnly:
		return 0
	case sec.SandboxID != "":
		if sec.SandboxID == sandboxID {
			return 3
		}
		return 0
	case sec.ForTeammates():
		if sec.ForTeammate(teammateID) {
			return 2
		}
		return 0
	}
	return 1
}

// BrowserLogins keeps the browser logins of teammateID, in the order of list.
func BrowserLogins(list []Secret, teammateID string) []Secret {
	out := []Secret{}
	for _, sec := range list {
		if sec.BrowserOnly && sec.ForTeammate(teammateID) {
			out = append(out, sec)
		}
	}
	return out
}

// VisibleSecrets keeps the secrets of an environment that a sandbox sandboxID owned by
// teammateID sees: the environment's, its teammate's and its own. Of secrets sharing a name
// only the most specific one is kept. The order of list is preserved.
func VisibleSecrets(list []Secret, sandboxID, teammateID string) []Secret {
	best := map[string]int{}
	for _, sec := range list {
		if r := SecretRank(sec, sandboxID, teammateID); r > best[sec.Name] {
			best[sec.Name] = r
		}
	}
	out := []Secret{}
	for _, sec := range list {
		if r := SecretRank(sec, sandboxID, teammateID); r > 0 && r == best[sec.Name] {
			out = append(out, sec)
		}
	}
	return out
}
