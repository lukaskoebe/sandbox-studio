package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// What a rule does with the calls it covers (MCPRule.Effect).
const (
	MCPRuleAllow = "allow"
	MCPRuleAsk   = "ask"
	MCPRuleDeny  = "deny"
)

// MCPCondition is what a rule says of one argument of a call (docs/mcp.md#rules-by-argument).
type MCPCondition struct {
	Arg string `json:"arg" minLength:"1" maxLength:"256" doc:"The argument, by its name in the tool's input schema"`
	Op  string `json:"op" enum:"is,matches,empty,set,any,atMost,moreThan" doc:"is: one of values, for a list each of its items (in an ask or a deny, any item). matches: as is, with patterns: in an allow, * stands for letters, digits and . _ + - and ** for anything; in an ask or a deny * stands for anything. empty: not given, or an empty text, list or object. set: given and not empty. any: anything, or not given; only in an allow, which covers no argument it doesn't name. atMost and moreThan: a number, compared with the one in values"`
	// Values are JSON values: what is and matches compare with, or the one number of atMost and
	// moreThan.
	Values   []json.RawMessage `json:"values,omitempty" maxItems:"100" doc:"For is, JSON values; for matches, patterns; for atMost and moreThan, one number"`
	Optional bool              `json:"optional,omitempty" doc:"In an allow, with is, matches, atMost or moreThan: a call that leaves the argument out is covered too"`
}

// MCPRule is the user's answer to the calls of a tool whose arguments its conditions all fit.
type MCPRule struct {
	ID    string `json:"id"`
	MCPID string `json:"-"`
	Tool  string `json:"tool"`
	// ToolHash is the definition the user made the rule for, or confirmed it for.
	ToolHash   string         `json:"-"`
	Effect     string         `json:"effect" enum:"allow,ask,deny"`
	Conditions []MCPCondition `json:"conditions"`
	Origin     string         `json:"origin" enum:"manual,approval" doc:"manual on the server's page, approval from a call's card"`
	CreatedAt  time.Time      `json:"createdAt"`
	Hits       int            `json:"hits" doc:"Calls it decided"`
	LastHitAt  *time.Time     `json:"lastHitAt,omitempty"`
}

const mcpRuleCols = "id, mcp_id, tool, tool_hash, effect, conditions, origin, created_at, hits, last_hit_at"

func scanMCPRule(row interface{ Scan(...any) error }) (MCPRule, error) {
	var r MCPRule
	var conditions string
	var created int64
	var last sql.NullInt64
	err := row.Scan(&r.ID, &r.MCPID, &r.Tool, &r.ToolHash, &r.Effect, &conditions, &r.Origin, &created, &r.Hits, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.CreatedAt, r.LastHitAt = time.Unix(created, 0), unixPtr(last)
	if err := json.Unmarshal([]byte(conditions), &r.Conditions); err != nil {
		return r, fmt.Errorf("conditions of MCP rule %s: %w", r.ID, err)
	}
	return r, nil
}

// MCPRules lists a server's rules, or those of one of its tools, oldest first.
func (s *Store) MCPRules(ctx context.Context, mcpID, tool string) ([]MCPRule, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+mcpRuleCols+` FROM mcp_tool_rules WHERE mcp_id = ? AND (? = '' OR tool = ?)
		ORDER BY tool, created_at, rowid`, mcpID, tool, tool)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPRule{}
	for rows.Next() {
		r, err := scanMCPRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MCPRule returns one rule of a server.
func (s *Store) MCPRule(ctx context.Context, mcpID, id string) (MCPRule, error) {
	return scanMCPRule(s.db.QueryRowContext(ctx, "SELECT "+mcpRuleCols+" FROM mcp_tool_rules WHERE mcp_id = ? AND id = ?", mcpID, id))
}

// AddMCPRule saves a new rule, and returns it with its ID.
func (s *Store) AddMCPRule(ctx context.Context, r MCPRule) (MCPRule, error) {
	conditions, err := json.Marshal(r.Conditions)
	if err != nil {
		return r, err
	}
	r.ID, r.CreatedAt = NewID(), time.Unix(now(), 0)
	_, err = s.db.ExecContext(ctx, `INSERT INTO mcp_tool_rules (id, mcp_id, tool, tool_hash, effect, conditions, origin, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.MCPID, r.Tool, r.ToolHash, r.Effect, string(conditions), r.Origin, r.CreatedAt.Unix())
	return r, err
}

// SetMCPRule changes a rule's effect, conditions and the definition it is for.
func (s *Store) SetMCPRule(ctx context.Context, r MCPRule) error {
	conditions, err := json.Marshal(r.Conditions)
	if err != nil {
		return err
	}
	return s.oneMCPRule(s.db.ExecContext(ctx, `UPDATE mcp_tool_rules SET effect = ?, conditions = ?, tool_hash = ? WHERE mcp_id = ? AND id = ?`,
		r.Effect, string(conditions), r.ToolHash, r.MCPID, r.ID))
}

// DeleteMCPRule removes a rule.
func (s *Store) DeleteMCPRule(ctx context.Context, mcpID, id string) error {
	return s.oneMCPRule(s.db.ExecContext(ctx, `DELETE FROM mcp_tool_rules WHERE mcp_id = ? AND id = ?`, mcpID, id))
}

func (*Store) oneMCPRule(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// HitMCPRule counts a call a rule decided.
func (s *Store) HitMCPRule(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE mcp_tool_rules SET hits = hits + 1, last_hit_at = ? WHERE id = ?`, now(), id)
	return err
}
