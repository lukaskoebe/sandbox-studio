package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// SandboxKindMCPBroker marks the broker VM of a local MCP server that Studio owns: it installs
// the server's package and runs a process of it for each computer that calls it (internal/mcp,
// docs/mcp.md#local-servers). It isn't a computer and isn't a system kind: no security level
// applies to it, and it reaches only the hosts the user allowed for it.
const SandboxKindMCPBroker = "mcp-broker"

// CreateBrokerSandbox inserts the broker VM row of an MCP server and records it on the server.
// A server has at most one; a second one is ErrExists.
func (s *Store) CreateBrokerSandbox(ctx context.Context, sb Sandbox, mcpID string) (Sandbox, error) {
	sb.Kind, sb.TemplateID, sb.TeammateID = SandboxKindMCPBroker, "", ""
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sb, err
	}
	defer tx.Rollback()
	var broker string
	err = tx.QueryRowContext(ctx, "SELECT broker_id FROM mcp_servers WHERE environment_id = ? AND id = ?", sb.EnvironmentID, mcpID).Scan(&broker)
	if errors.Is(err, sql.ErrNoRows) {
		return sb, fmt.Errorf("MCP server %s: %w", mcpID, ErrNotFound)
	}
	if err != nil {
		return sb, err
	}
	if broker != "" {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sandboxes WHERE id = ?", broker).Scan(&n); err != nil {
			return sb, err
		}
		if n > 0 {
			return sb, fmt.Errorf("the MCP server's broker: %w", ErrExists)
		}
	}
	if sb, err = insertSandbox(ctx, tx, sb); err != nil {
		return sb, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE mcp_servers SET broker_id = ? WHERE id = ?", sb.ID, mcpID); err != nil {
		return sb, err
	}
	return sb, tx.Commit()
}

// BrokerSandbox returns the broker VM row of an MCP server.
func (s *Store) BrokerSandbox(ctx context.Context, envID, mcpID string) (Sandbox, error) {
	sb, err := scanSandbox(s.db.QueryRowContext(ctx, "SELECT "+sandboxCols+` FROM sandboxes WHERE kind = 'mcp-broker' AND environment_id = ?
		AND id = (SELECT broker_id FROM mcp_servers WHERE environment_id = ? AND id = ?)`, envID, envID, mcpID))
	if errors.Is(err, sql.ErrNoRows) {
		return sb, ErrNotFound
	}
	return sb, err
}

// BrokerSandboxes lists every broker VM row, of every environment.
func (s *Store) BrokerSandboxes(ctx context.Context) ([]Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE kind = 'mcp-broker' ORDER BY created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Sandbox{}
	for rows.Next() {
		sb, err := scanSandbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sb)
	}
	return out, rows.Err()
}

// BrokerServer returns the MCP server whose broker VM is the sandbox brokerID.
func (s *Store) BrokerServer(ctx context.Context, envID, brokerID string) (MCPServer, error) {
	return s.oneMCPServer(ctx, "SELECT "+mcpServerCols+" FROM mcp_servers WHERE environment_id = ? AND broker_id = ?", envID, brokerID)
}

// BrokerSecret is a secret field of an MCP server in placeholder mode, as its broker VM's
// connections use it: the gateway swaps the placeholder for the secret's value in requests to
// Hosts.
type BrokerSecret struct {
	SecretID    string
	Field       string
	Placeholder string
	Hosts       []string
}

// BrokerSecrets lists the secret fields in placeholder mode of the server whose broker VM is
// brokerID.
func (s *Store) BrokerSecrets(ctx context.Context, envID, brokerID string) ([]BrokerSecret, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.secret_id, r.field, r.placeholder, r.hosts FROM mcp_secret_refs r JOIN mcp_servers m ON m.id = r.mcp_id
		WHERE m.environment_id = ? AND m.broker_id = ? AND r.placeholder <> '' ORDER BY r.field`, envID, brokerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrokerSecret{}
	for rows.Next() {
		var b BrokerSecret
		var hosts string
		if err := rows.Scan(&b.SecretID, &b.Field, &b.Placeholder, &hosts); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(hosts), &b.Hosts); err != nil {
			return nil, fmt.Errorf("hosts of field %s: %w", b.Field, err)
		}
		if len(b.Hosts) > 0 {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}

// ClearBroker forgets an MCP server's broker VM row, once it was removed.
func (s *Store) ClearBroker(ctx context.Context, envID, mcpID string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE mcp_servers SET broker_id = '' WHERE environment_id = ? AND id = ?", envID, mcpID)
	return err
}
