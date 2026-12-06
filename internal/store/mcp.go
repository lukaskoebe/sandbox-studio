package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// MCP tool policies (docs/mcp.md#tool-policies).
const (
	MCPAllow  = "allow"  // calls go through
	MCPReview = "review" // each call raises an mcp.call card
	MCPOff    = "off"    // left out of the list, and its calls refused
)

// MCP tool states.
const (
	MCPToolSeen    = "seen"    // as the user last saw it
	MCPToolChanged = "changed" // new or changed since: listed at review until its card is read
	MCPToolRemoved = "removed" // the server no longer lists it
)

// MCPServer is an MCP server that Studio owns: it serves the server to the computers it is
// assigned to and is the client towards it (internal/mcp).
type MCPServer struct {
	ID            string            `json:"id"`
	EnvironmentID string            `json:"environmentId"`
	Slug          string            `json:"slug" doc:"The server's name in the harnesses and its path under https://mcp.studio.internal/"`
	Title         string            `json:"title"`
	Source        string            `json:"source" enum:"custom,template,registry" doc:"What it was set up from"`
	ServerJSON    json.RawMessage   `json:"serverJson" doc:"The server.json it was set up from"`
	Target        string            `json:"target" doc:"Which of server.json's entries Studio uses: remote:<index> or package:<index>"`
	FieldValues   map[string]string `json:"fieldValues" doc:"The values of its fields that aren't secret, by name"`
	// Secrets name the secret each secret field takes its value from.
	Secrets map[string]string `json:"secrets" doc:"The secret each secret field takes its value from, by field: a secret ID"`
	// PlaceholderHosts are the secret fields in placeholder mode, a package server's only: its
	// broker holds a placeholder, which the gateway swaps for the value in requests to these hosts.
	PlaceholderHosts map[string][]string `json:"placeholderHosts" doc:"Secret fields in placeholder mode, by field: the broker VM holds a placeholder, which the gateway swaps for the value in its requests to these hosts. Other secret fields are in value mode"`
	// Placeholders are those fields' placeholders, by field.
	Placeholders map[string]string `json:"-"`
	Auth         string            `json:"auth" enum:"none,header,oauth" doc:"How Studio signs in to the server: none, headers with a secret, or OAuth (a sign-in in Studio)"`
	AssignAll    bool              `json:"assignAll" doc:"Every agent and plain computer of the environment has it, present and future"`
	Status       string            `json:"status" enum:"ready,failed,needs-login,off,installing"`
	// StatusNote says why it failed or needs a sign-in, or what an install is doing.
	StatusNote string `json:"statusNote,omitempty"`
	// Install is how Studio installed a package server; nil for a remote one.
	Install *MCPInstall `json:"install,omitempty" doc:"How Studio installs the package in the server's broker VM; absent for a remote server"`
	// BrokerID is a package server's broker VM row, once Studio made it.
	BrokerID  string    `json:"-"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// MCPInstall is a package server's install: the package pinned at setup, and what installing it
// in the broker VM left (docs/mcp.md#local-servers).
type MCPInstall struct {
	Registry string `json:"registry" enum:"npm,pypi"`
	Package  string `json:"package"`
	Version  string `json:"version" doc:"The exact version, pinned at setup"`
	// Bin is the program of the package that runs; empty is the package's own.
	Bin string `json:"bin,omitempty" doc:"The program of the package Studio runs; absent for the one named like the package"`
	// Path, Integrity and At are empty until the first install worked.
	Path      string    `json:"path,omitempty" doc:"The program in the broker VM, as the install left it"`
	Integrity string    `json:"integrity,omitempty" doc:"Pinned at the first install: npm's integrity of the package, or the SHA-256 hashes of its PyPI files. A reinstall must match it"`
	At        time.Time `json:"at,omitzero" doc:"When the last install finished"`
}

// MCPTool is one tool of a server, pinned by its definition's hash.
type MCPTool struct {
	MCPID string          `json:"-"`
	Name  string          `json:"name"`
	Def   json.RawMessage `json:"def" doc:"The tool's definition as the server listed it"`
	Hash  string          `json:"hash" doc:"The SHA-256 of the definition, canonical JSON"`
	// PrevDef is the definition the user saw before it changed; empty for a new tool and once
	// the change was read.
	PrevDef   json.RawMessage `json:"prevDef,omitempty" doc:"The definition before the change the user hasn't read yet; absent for a new tool"`
	Policy    string          `json:"policy" enum:"allow,review,off"`
	State     string          `json:"state" enum:"seen,changed,removed"`
	SeenAt    time.Time       `json:"seenAt"`
	ChangedAt time.Time       `json:"changedAt"`
}

// MCPCall is a tool call an agent made through Studio.
type MCPCall struct {
	ID         string    `json:"id"`
	MCPID      string    `json:"-"`
	SandboxID  string    `json:"sandboxId,omitempty"`
	ChatID     string    `json:"chatId,omitempty"`
	Tool       string    `json:"tool"`
	ArgsHash   string    `json:"argsHash"`
	DecidedBy  string    `json:"decidedBy" enum:"policy,user,rule"`
	Status     string    `json:"status" enum:"ok,error,denied,off,queued"`
	ApprovalID string    `json:"approvalId,omitempty"`
	Ms         int64     `json:"ms"`
	At         time.Time `json:"at"`
}

const mcpServerCols = "id, environment_id, slug, title, source, server_json, target, field_values, auth, assign_all, status, status_note, artifact, broker_id, created_at, updated_at"

func scanMCPServer(row interface{ Scan(...any) error }) (MCPServer, error) {
	var m MCPServer
	var serverJSON, fields, install string
	var created, updated int64
	err := row.Scan(&m.ID, &m.EnvironmentID, &m.Slug, &m.Title, &m.Source, &serverJSON, &m.Target, &fields, &m.Auth, &m.AssignAll,
		&m.Status, &m.StatusNote, &install, &m.BrokerID, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, err
	}
	m.ServerJSON = json.RawMessage(serverJSON)
	if err := json.Unmarshal([]byte(fields), &m.FieldValues); err != nil {
		return m, fmt.Errorf("mcp server %s: fields: %w", m.ID, err)
	}
	if m.FieldValues == nil {
		m.FieldValues = map[string]string{}
	}
	if install != "" {
		m.Install = &MCPInstall{}
		if err := json.Unmarshal([]byte(install), m.Install); err != nil {
			return m, fmt.Errorf("mcp server %s: install: %w", m.ID, err)
		}
	}
	m.Secrets, m.PlaceholderHosts, m.Placeholders = map[string]string{}, map[string][]string{}, map[string]string{}
	m.CreatedAt, m.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return m, nil
}

func installJSON(in *MCPInstall) (string, error) {
	if in == nil {
		return "", nil
	}
	b, err := json.Marshal(in)
	return string(b), err
}

// secretRefs adds each server's secret references.
func (s *Store) secretRefs(ctx context.Context, list []MCPServer) error {
	if len(list) == 0 {
		return nil
	}
	at := map[string]int{}
	args := make([]any, len(list))
	for i, m := range list {
		at[m.ID], args[i] = i, m.ID
	}
	rows, err := s.db.QueryContext(ctx, "SELECT mcp_id, field, secret_id, placeholder, hosts FROM mcp_secret_refs WHERE mcp_id IN (?"+strings.Repeat(", ?", len(list)-1)+")", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, field, secret, placeholder, hosts string
		if err := rows.Scan(&id, &field, &secret, &placeholder, &hosts); err != nil {
			return err
		}
		m := &list[at[id]]
		m.Secrets[field] = secret
		var hs []string
		if err := json.Unmarshal([]byte(hosts), &hs); err != nil {
			return fmt.Errorf("mcp server %s: hosts of field %s: %w", id, field, err)
		}
		if len(hs) > 0 && placeholder != "" {
			m.PlaceholderHosts[field], m.Placeholders[field] = hs, placeholder
		}
	}
	return rows.Err()
}

// CreateMCPServer stores a new server with its secret references and its first tools. The
// secrets must be of the server's environment. ErrExists if the slug is taken.
func (s *Store) CreateMCPServer(ctx context.Context, m MCPServer, tools []MCPTool) (MCPServer, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	t := now()
	m.ID = NewID()
	if m.FieldValues == nil {
		m.FieldValues = map[string]string{}
	}
	fields, err := json.Marshal(m.FieldValues)
	if err != nil {
		return m, err
	}
	install, err := installJSON(m.Install)
	if err != nil {
		return m, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mcp_servers (id, environment_id, slug, title, source, server_json, target, field_values, auth,
		assign_all, status, status_note, artifact, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.EnvironmentID, m.Slug, m.Title, m.Source, string(m.ServerJSON), m.Target, string(fields), m.Auth, m.AssignAll,
		m.Status, m.StatusNote, install, t, t)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return m, fmt.Errorf("an MCP server named %q: %w", m.Slug, ErrExists)
	}
	if err != nil {
		return m, err
	}
	if err := setSecretRefsTx(ctx, tx, m); err != nil {
		return m, err
	}
	for _, tool := range tools {
		tool.MCPID = m.ID
		if err := putMCPToolTx(ctx, tx, tool); err != nil {
			return m, err
		}
	}
	if err := tx.Commit(); err != nil {
		return m, err
	}
	m.CreatedAt, m.UpdatedAt = time.Unix(t, 0), time.Unix(t, 0)
	if m.Secrets == nil {
		m.Secrets = map[string]string{}
	}
	if m.PlaceholderHosts == nil {
		m.PlaceholderHosts, m.Placeholders = map[string][]string{}, map[string]string{}
	}
	return m, nil
}

func setSecretRefsTx(ctx context.Context, tx *sql.Tx, m MCPServer) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM mcp_secret_refs WHERE mcp_id = ?", m.ID); err != nil {
		return err
	}
	for _, field := range slices.Sorted(maps.Keys(m.Secrets)) {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM secrets WHERE id = ? AND environment_id = ?", m.Secrets[field], m.EnvironmentID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("the secret of field %s: %w", field, ErrNotFound)
		}
		hosts, placeholder := []string{}, ""
		if hs := m.PlaceholderHosts[field]; len(hs) > 0 {
			if m.Placeholders[field] == "" {
				return fmt.Errorf("field %s is in placeholder mode without a placeholder", field)
			}
			hosts, placeholder = hs, m.Placeholders[field]
		}
		hostsJSON, err := json.Marshal(hosts)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO mcp_secret_refs (mcp_id, field, secret_id, placeholder, hosts) VALUES (?, ?, ?, ?, ?)",
			m.ID, field, m.Secrets[field], placeholder, string(hostsJSON)); err != nil {
			return err
		}
	}
	return nil
}

// MCPServers lists an environment's servers by slug.
func (s *Store) MCPServers(ctx context.Context, envID string) ([]MCPServer, error) {
	return s.mcpServers(ctx, "SELECT "+mcpServerCols+" FROM mcp_servers WHERE environment_id = ? ORDER BY slug", envID)
}

func (s *Store) mcpServers(ctx context.Context, q string, args ...any) ([]MCPServer, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := []MCPServer{}
	for rows.Next() {
		m, err := scanMCPServer(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.secretRefs(ctx, out)
}

// MCPServer returns one server of an environment.
func (s *Store) MCPServer(ctx context.Context, envID, id string) (MCPServer, error) {
	return s.oneMCPServer(ctx, "SELECT "+mcpServerCols+" FROM mcp_servers WHERE environment_id = ? AND id = ?", envID, id)
}

// MCPServerBySlug returns the server of an environment with a slug.
func (s *Store) MCPServerBySlug(ctx context.Context, envID, slug string) (MCPServer, error) {
	return s.oneMCPServer(ctx, "SELECT "+mcpServerCols+" FROM mcp_servers WHERE environment_id = ? AND slug = ?", envID, slug)
}

func (s *Store) oneMCPServer(ctx context.Context, q string, args ...any) (MCPServer, error) {
	m, err := scanMCPServer(s.db.QueryRowContext(ctx, q, args...))
	if err != nil {
		return m, err
	}
	list := []MCPServer{m}
	err = s.secretRefs(ctx, list)
	return list[0], err
}

// UpdateMCPServer saves a server's title, fields, secret references, auth and status.
func (s *Store) UpdateMCPServer(ctx context.Context, m MCPServer) (MCPServer, error) {
	fields, err := json.Marshal(m.FieldValues)
	if err != nil {
		return m, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET title = ?, server_json = ?, target = ?, field_values = ?, auth = ?, status = ?, status_note = ?, updated_at = ?
		WHERE environment_id = ? AND id = ?`, m.Title, string(m.ServerJSON), m.Target, string(fields), m.Auth, m.Status, m.StatusNote, now(), m.EnvironmentID, m.ID)
	if err != nil {
		return m, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return m, ErrNotFound
	}
	if err := setSecretRefsTx(ctx, tx, m); err != nil {
		return m, err
	}
	if err := tx.Commit(); err != nil {
		return m, err
	}
	return s.MCPServer(ctx, m.EnvironmentID, m.ID)
}

// SetMCPServerStatus records a server's status and why, without touching the rest.
func (s *Store) SetMCPServerStatus(ctx context.Context, envID, id, status, note string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE mcp_servers SET status = ?, status_note = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		status, note, now(), envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// maxInstallLog is how much of an install's output the server keeps, its tail.
const maxInstallLog = 64 << 10

// SetMCPInstall records a package server's install and its output, which is cut to its tail.
func (s *Store) SetMCPInstall(ctx context.Context, envID, id string, in *MCPInstall, log string) error {
	install, err := installJSON(in)
	if err != nil {
		return err
	}
	if len(log) > maxInstallLog {
		log = log[len(log)-maxInstallLog:]
	}
	res, err := s.db.ExecContext(ctx, "UPDATE mcp_servers SET artifact = ?, install_log = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		install, log, now(), envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MCPInstallLog returns the output of a package server's last install.
func (s *Store) MCPInstallLog(ctx context.Context, envID, id string) (string, error) {
	var log string
	err := s.db.QueryRowContext(ctx, "SELECT install_log FROM mcp_servers WHERE environment_id = ? AND id = ?", envID, id).Scan(&log)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return log, err
}

// DeleteMCPServer removes a server with its tools, assignments and calls. The secrets it
// used stay.
func (s *Store) DeleteMCPServer(ctx context.Context, envID, id string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM mcp_servers WHERE environment_id = ? AND id = ?", envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SecretMCPServer names the server whose field a secret is, if any, for refusing its delete.
func (s *Store) SecretMCPServer(ctx context.Context, envID, secretID string) (string, error) {
	var slug string
	err := s.db.QueryRowContext(ctx, `SELECT m.slug FROM mcp_secret_refs r JOIN mcp_servers m ON m.id = r.mcp_id
		WHERE m.environment_id = ? AND r.secret_id = ? ORDER BY m.slug LIMIT 1`, envID, secretID).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return slug, err
}

// deleteOwnedSecret deletes a secret a provider or forge owned, in tx, unless an MCP server's
// field uses it (ErrConflict): the server would lose its value without anybody knowing.
func deleteOwnedSecret(ctx context.Context, tx *sql.Tx, envID, secretID string) error {
	var slug string
	err := tx.QueryRowContext(ctx, `SELECT m.slug FROM mcp_secret_refs r JOIN mcp_servers m ON m.id = r.mcp_id
		WHERE m.environment_id = ? AND r.secret_id = ? ORDER BY m.slug LIMIT 1`, envID, secretID).Scan(&slug)
	switch {
	case err == nil:
		return fmt.Errorf("%w: MCP server %s uses the secret; give it another in Settings → MCP servers first", ErrConflict, slug)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM secrets WHERE environment_id = ? AND id = ?", envID, secretID)
	return err
}

// SetMCPAssignments assigns a server to every agent and plain computer (all), or to the
// sandboxes listed, which must be of its environment.
func (s *Store) SetMCPAssignments(ctx context.Context, envID, id string, all bool, sandboxIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET assign_all = ?, updated_at = ? WHERE environment_id = ? AND id = ?", all, now(), envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM mcp_assignments WHERE mcp_id = ?", id); err != nil {
		return err
	}
	if !all {
		for _, sb := range sandboxIDs {
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO mcp_assignments (mcp_id, sandbox_id)
				SELECT ?, id FROM sandboxes WHERE id = ? AND environment_id = ?`, id, sb, envID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				var dup int
				if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM mcp_assignments WHERE mcp_id = ? AND sandbox_id = ?", id, sb).Scan(&dup); err != nil {
					return err
				}
				if dup == 0 {
					return fmt.Errorf("sandbox %s: %w", sb, ErrNotFound)
				}
			}
		}
	}
	return tx.Commit()
}

// MCPAssignments lists the sandboxes a server is assigned to while its AssignAll is off.
func (s *Store) MCPAssignments(ctx context.Context, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT sandbox_id FROM mcp_assignments WHERE mcp_id = ? ORDER BY sandbox_id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var sb string
		if err := rows.Scan(&sb); err != nil {
			return nil, err
		}
		out = append(out, sb)
	}
	return out, rows.Err()
}

// MCPServersFor lists the servers assigned to a sandbox, by slug: those of its environment
// for every computer, and those assigned to it alone. Servers that are off are left out.
// Whether the sandbox may have servers at all is the caller's to check.
func (s *Store) MCPServersFor(ctx context.Context, sb Sandbox) ([]MCPServer, error) {
	return s.mcpServers(ctx, "SELECT "+mcpServerCols+` FROM mcp_servers m WHERE environment_id = ? AND status <> 'off'
		AND (assign_all = 1 OR EXISTS (SELECT 1 FROM mcp_assignments a WHERE a.mcp_id = m.id AND a.sandbox_id = ?)) ORDER BY slug`,
		sb.EnvironmentID, sb.ID)
}

const mcpToolCols = "mcp_id, name, def, def_hash, prev_def, policy, state, seen_at, changed_at"

func scanMCPTool(row interface{ Scan(...any) error }) (MCPTool, error) {
	var t MCPTool
	var def, prev string
	var seen, changed int64
	err := row.Scan(&t.MCPID, &t.Name, &def, &t.Hash, &prev, &t.Policy, &t.State, &seen, &changed)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	t.Def = json.RawMessage(def)
	if prev != "" {
		t.PrevDef = json.RawMessage(prev)
	}
	t.SeenAt, t.ChangedAt = time.Unix(seen, 0), time.Unix(changed, 0)
	return t, err
}

// MCPTools lists a server's tools by name, removed ones included.
func (s *Store) MCPTools(ctx context.Context, mcpID string) ([]MCPTool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+mcpToolCols+" FROM mcp_tools WHERE mcp_id = ? ORDER BY name", mcpID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPTool{}
	for rows.Next() {
		t, err := scanMCPTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// MCPTool returns one tool of a server.
func (s *Store) MCPTool(ctx context.Context, mcpID, name string) (MCPTool, error) {
	return scanMCPTool(s.db.QueryRowContext(ctx, "SELECT "+mcpToolCols+" FROM mcp_tools WHERE mcp_id = ? AND name = ?", mcpID, name))
}

// PutMCPTools writes tools of a server as given, inserting or replacing each by name, in
// one transaction. internal/mcp decides what they hold.
func (s *Store) PutMCPTools(ctx context.Context, tools []MCPTool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range tools {
		if err := putMCPToolTx(ctx, tx, t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func putMCPToolTx(ctx context.Context, tx *sql.Tx, t MCPTool) error {
	seen, changed := t.SeenAt.Unix(), t.ChangedAt.Unix()
	if t.SeenAt.IsZero() {
		seen = now()
	}
	if t.ChangedAt.IsZero() {
		changed = seen
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO mcp_tools (mcp_id, name, def, def_hash, prev_def, policy, state, seen_at, changed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (mcp_id, name) DO UPDATE SET def = excluded.def, def_hash = excluded.def_hash, prev_def = excluded.prev_def,
			policy = excluded.policy, state = excluded.state, seen_at = excluded.seen_at, changed_at = excluded.changed_at`,
		t.MCPID, t.Name, string(t.Def), t.Hash, string(t.PrevDef), t.Policy, t.State, seen, changed)
	return err
}

// SetMCPToolPolicy sets one tool's policy. Setting it takes note of a change: a changed tool
// is seen from then on, as deciding its card would make it. ErrNotFound if the server has no
// such tool.
func (s *Store) SetMCPToolPolicy(ctx context.Context, mcpID, name, policy string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_tools SET policy = ?,
		prev_def = CASE WHEN state = 'changed' THEN '' ELSE prev_def END,
		state = CASE WHEN state = 'changed' THEN 'seen' ELSE state END
		WHERE mcp_id = ? AND name = ?`, policy, mcpID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AllowMCPToolAsSeen allows a tool from now on, as "Always allow" on a call's card does, but
// only while its definition is still the one the card was made against (hash): a tool that
// changed since keeps its policy and its own card. ErrNotFound if the tool is gone or changed.
func (s *Store) AllowMCPToolAsSeen(ctx context.Context, mcpID, name, hash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_tools SET policy = ?,
		prev_def = CASE WHEN state = 'changed' THEN '' ELSE prev_def END,
		state = CASE WHEN state = 'changed' THEN 'seen' ELSE state END
		WHERE mcp_id = ? AND name = ? AND def_hash = ?`, MCPAllow, mcpID, name, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddMCPCall records a call.
func (s *Store) AddMCPCall(ctx context.Context, c MCPCall) error {
	if c.ID == "" {
		c.ID = NewID()
	}
	at := now()
	if !c.At.IsZero() {
		at = c.At.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO mcp_calls (id, mcp_id, sandbox_id, chat_id, tool, args_hash, decided_by, status, approval_id, ms, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, c.MCPID, c.SandboxID, c.ChatID, c.Tool, c.ArgsHash, c.DecidedBy, c.Status, c.ApprovalID, c.Ms, at)
	return err
}

// MCPCalls lists a server's newest calls first, at most limit.
func (s *Store) MCPCalls(ctx context.Context, mcpID string, limit int) ([]MCPCall, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, mcp_id, sandbox_id, chat_id, tool, args_hash, decided_by, status, approval_id, ms, at
		FROM mcp_calls WHERE mcp_id = ? ORDER BY at DESC, rowid DESC LIMIT ?`, mcpID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPCall{}
	for rows.Next() {
		var c MCPCall
		var at int64
		if err := rows.Scan(&c.ID, &c.MCPID, &c.SandboxID, &c.ChatID, &c.Tool, &c.ArgsHash, &c.DecidedBy, &c.Status, &c.ApprovalID, &c.Ms, &at); err != nil {
			return nil, err
		}
		c.At = time.Unix(at, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// PruneMCPCalls deletes calls older than before, and past the newest keep of each server.
func (s *Store) PruneMCPCalls(ctx context.Context, before time.Time, keep int) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mcp_calls WHERE at < ? OR id IN (
		SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY mcp_id ORDER BY at DESC, rowid DESC) AS n FROM mcp_calls) WHERE n > ?)`,
		before.Unix(), keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
