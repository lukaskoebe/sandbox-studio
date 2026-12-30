package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// --- settings -------------------------------------------------------------------------

// Secret returns the install-wide random value stored under key, creating it on first use.
func (s *Store) Secret(ctx context.Context, key string, size int) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v = make([]byte, size)
	rand.Read(v)
	if _, err := s.db.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT DO NOTHING", key, v); err != nil {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	return v, err
}

// Setting returns the value stored under key, or ErrNotFound.
func (s *Store) Setting(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// SetSetting stores value under key, replacing any previous value.
func (s *Store) SetSetting(ctx context.Context, key string, value []byte) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// --- rules ----------------------------------------------------------------------------

// Rule actions.
const (
	ActionAllow = "allow" // splice the connection through untouched
	ActionProxy = "proxy" // terminate TLS with the Studio CA and rewrite requests
	ActionCaddy = "caddy" // terminate TLS and hand requests to a Caddyfile snippet
	ActionDeny  = "deny"
)

// Rule origins: how a rule came to exist.
const (
	OriginManual   = "manual"   // written on the Rules page or through the API
	OriginApproval = "approval" // created by approving a network request
	OriginCurated  = "curated"  // reserved for the curated list
	OriginReviewer = "reviewer" // reserved for the AI reviewer
)

// Security levels, from the most closed to the most open (docs/network.md). They decide what
// happens to a request that no rule covers.
const (
	LevelLocked   = "locked"   // ask for everything
	LevelGuarded  = "guarded"  // allow the curated list, ask for the rest
	LevelAssisted = "assisted" // like guarded, then an AI reviewer decides the rest
	LevelOpen     = "open"     // allow public addresses, and log it
)

// Levels lists the security levels, from the most closed to the most open.
var Levels = []string{LevelLocked, LevelGuarded, LevelAssisted, LevelOpen}

// Rule decides what happens to connections to Host. SandboxID and TeammateID are empty for
// rules that cover the whole environment; at most one of them is set.
type Rule struct {
	ID            string      `json:"id"`
	EnvironmentID string      `json:"environmentId"`
	SandboxID     string      `json:"sandboxId,omitempty"`
	TeammateID    string      `json:"teammateId,omitempty" doc:"Set for rules that apply to every sandbox of one teammate"`
	Host          string      `json:"host" doc:"example.com, *.example.com (includes example.com), or an IP address"`
	Ports         []int       `json:"ports" doc:"Empty means any port, unless portRanges names some"`
	PortRanges    []PortRange `json:"portRanges,omitempty" doc:"Ranges of ports the rule covers besides ports, such as 8000 to 8100. A rule with neither covers any port"`
	Action        string      `json:"action" enum:"allow,proxy,caddy,deny"`
	Config        RuleConfig  `json:"config"`
	Note          string      `json:"note"`
	Origin        string      `json:"origin" enum:"manual,approval,curated,reviewer" doc:"Where the rule came from. Read-only: set when the rule is created"`
	Method        string      `json:"method,omitempty" doc:"Allow and deny rules only: the request method the rule covers, such as GET; empty covers any method"`
	PathPrefix    string      `json:"pathPrefix,omitempty" doc:"Allow and deny rules only: the request paths the rule covers, a prefix ending in * such as /repos/*; empty covers any path"`
	BrowserOnly   bool        `json:"browserOnly,omitempty" doc:"The rule covers only the requests of the environment's browser VMs, not the connections the sandboxes make themselves"`
	ExpiresAt     *time.Time  `json:"expiresAt,omitempty" doc:"When the rule stops matching; empty means it never expires"`
	Hits          int         `json:"hits" doc:"Connections the rule decided, as of the last write, which happens about once a minute"`
	LastHitAt     *time.Time  `json:"lastHitAt,omitempty" doc:"When the rule last decided a connection, as of the last write"`
	CreatedAt     time.Time   `json:"createdAt"`
	// Unreachable is filled in by the API, never stored.
	Unreachable string `json:"unreachable,omitempty" doc:"Read-only: why no sandbox can make the connections the rule allows, such as an address of this computer; empty when it can or Studio can't tell"`
	// Helper is filled in by the API, never stored.
	Helper *RuleHelper `json:"helper,omitempty" doc:"Read-only: set when sandboxId names one of Studio's own VMs rather than a computer: an MCP server's broker VM or a teammate's browser VM"`
}

// RuleHelper says which of Studio's own VMs a rule's sandbox is.
type RuleHelper struct {
	Kind        string `json:"kind" enum:"mcp-server,browser"`
	Name        string `json:"name" doc:"The MCP server's title, or the name of the teammate whose browser it is"`
	MCPServerID string `json:"mcpServerId,omitempty" doc:"The MCP server, for kind mcp-server"`
	TeammateID  string `json:"teammateId,omitempty" doc:"The browser's teammate, for kind browser"`
}

// RuleConfig holds the settings of proxy and caddy rules.
type RuleConfig struct {
	// Headers are set on every request; values may reference secrets as {secret.NAME}.
	Headers map[string]string `json:"headers,omitempty"`
	// Caddyfile is the site block body used by caddy rules.
	Caddyfile string `json:"caddyfile,omitempty"`
	// Upstream, HostHeader, SNI and CA change where a proxy rule sends its requests. Upstream is
	// a host or host:port to send them to instead of the rule's host; HostHeader and SNI replace
	// the Host header and the TLS server name, which otherwise follow the request and the
	// upstream; CA holds PEM certificates trusted for the upstream, besides the system's.
	Upstream   string `json:"upstream,omitempty"`
	HostHeader string `json:"hostHeader,omitempty"`
	SNI        string `json:"sni,omitempty"`
	CA         string `json:"ca,omitempty"`
}

const ruleCols = "id, environment_id, IFNULL(sandbox_id, ''), IFNULL(teammate_id, ''), host, ports, action, config, note, origin, expires_at, hits, last_hit_at, created_at, method, path_prefix, browser_only"

func scanRule(row interface{ Scan(...any) error }) (Rule, error) {
	var r Rule
	var ports, config string
	var expires, lastHit sql.NullInt64
	var created int64
	if err := row.Scan(&r.ID, &r.EnvironmentID, &r.SandboxID, &r.TeammateID, &r.Host, &ports, &r.Action, &config, &r.Note, &r.Origin, &expires, &r.Hits, &lastHit, &created, &r.Method, &r.PathPrefix, &r.BrowserOnly); err != nil {
		return r, err
	}
	r.Ports, r.PortRanges = splitPorts(ports)
	if expires.Valid {
		t := time.Unix(expires.Int64, 0)
		r.ExpiresAt = &t
	}
	if lastHit.Valid {
		t := time.Unix(lastHit.Int64, 0)
		r.LastHitAt = &t
	}
	r.CreatedAt = time.Unix(created, 0)
	return r, json.Unmarshal([]byte(config), &r.Config)
}

// PortRange is a range of ports a rule covers, both ends included.
type PortRange struct {
	From int `json:"from" minimum:"1" maximum:"65535"`
	To   int `json:"to" minimum:"1" maximum:"65535" doc:"At least from"`
}

// String is the range as rules write it, such as 8000-8100.
func (p PortRange) String() string { return strconv.Itoa(p.From) + "-" + strconv.Itoa(p.To) }

// HasPorts reports whether the rule names ports: without any it covers every port.
func (r Rule) HasPorts() bool { return len(r.Ports) > 0 || len(r.PortRanges) > 0 }

// CoversPort reports whether the rule covers port: any port when it names none, else one of its
// ports or ranges.
func (r Rule) CoversPort(port int) bool {
	if !r.HasPorts() || slices.Contains(r.Ports, port) {
		return true
	}
	return slices.ContainsFunc(r.PortRanges, func(p PortRange) bool { return p.From <= port && port <= p.To })
}

// PortsText is the ports a rule names as people read them, such as "80, 443, 8000-8100"; empty
// when it names none.
func (r Rule) PortsText() string {
	parts := make([]string, 0, len(r.Ports)+len(r.PortRanges))
	for _, p := range r.Ports {
		parts = append(parts, strconv.Itoa(p))
	}
	for _, p := range r.PortRanges {
		parts = append(parts, p.String())
	}
	return strings.Join(parts, ", ")
}

// joinPorts is the ports column: the ports, then the ranges, such as "80,443,8000-8100". The
// ranges share the column, so a rule stays one row. A Studio from before ranges would read a
// range as no port, which is any port; it can't open this database, as its migrations stop at
// 099 (ErrNewerSchema).
func joinPorts(ports []int, ranges []PortRange) string {
	parts := make([]string, 0, len(ports)+len(ranges))
	for _, p := range ports {
		parts = append(parts, strconv.Itoa(p))
	}
	for _, p := range ranges {
		parts = append(parts, p.String())
	}
	return strings.Join(parts, ",")
}

// splitPorts reads the ports column joinPorts wrote.
func splitPorts(col string) ([]int, []PortRange) {
	ports := []int{}
	var ranges []PortRange
	for _, part := range strings.Split(col, ",") {
		if from, to, ok := strings.Cut(part, "-"); ok {
			f, err1 := strconv.Atoi(from)
			t, err2 := strconv.Atoi(to)
			if err1 == nil && err2 == nil {
				ranges = append(ranges, PortRange{From: f, To: t})
			}
			continue
		}
		if n, err := strconv.Atoi(part); err == nil {
			ports = append(ports, n)
		}
	}
	return ports, ranges
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// CreateRule inserts r, assigning its ID, creation time and, unless set, the manual origin.
func (s *Store) CreateRule(ctx context.Context, r Rule) (Rule, error) {
	r = NewRule(r)
	return r, insertRule(ctx, s.db, r)
}

// NewRule is r as CreateRule writes it: with a new ID, the creation time and, unless set, the
// manual origin.
func NewRule(r Rule) Rule {
	r.ID, r.CreatedAt = NewID(), time.Unix(now(), 0)
	if r.Ports == nil {
		r.Ports = []int{}
	}
	if r.Origin == "" {
		r.Origin = OriginManual
	}
	return r
}

// InsertRuleTx is CreateRule's write inside tx, for r as NewRule made it.
func InsertRuleTx(ctx context.Context, tx Tx, r Rule) error {
	return insertRule(ctx, tx, r)
}

// insertRule writes a rule with the ID and creation time it has. A rule without an origin
// was made by hand.
func insertRule(ctx context.Context, q execer, r Rule) error {
	if r.Origin == "" {
		r.Origin = OriginManual
	}
	config, err := json.Marshal(r.Config)
	if err != nil {
		return err
	}
	var expires any // NULL: the rule never expires
	if r.ExpiresAt != nil {
		expires = r.ExpiresAt.Unix()
	}
	_, err = q.ExecContext(ctx, "INSERT INTO rules (id, environment_id, sandbox_id, teammate_id, host, ports, action, config, note, origin, expires_at, created_at, method, path_prefix, browser_only) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		r.ID, r.EnvironmentID, nullable(r.SandboxID), nullable(r.TeammateID), r.Host, joinPorts(r.Ports, r.PortRanges), r.Action, string(config), r.Note, r.Origin, expires, r.CreatedAt.Unix(), r.Method, r.PathPrefix, r.BrowserOnly)
	return err
}

// UpdateRule replaces the editable fields of a rule.
func (s *Store) UpdateRule(ctx context.Context, r Rule) (Rule, error) {
	if err := UpdateRuleTx(ctx, s.db, r); err != nil {
		return r, err
	}
	return s.Rule(ctx, r.EnvironmentID, r.ID)
}

// UpdateRuleTx is UpdateRule's write inside tx.
func UpdateRuleTx(ctx context.Context, tx Tx, r Rule) error {
	config, err := json.Marshal(r.Config)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "UPDATE rules SET sandbox_id = ?, teammate_id = ?, host = ?, ports = ?, action = ?, config = ?, note = ?, method = ?, path_prefix = ?, browser_only = ? WHERE environment_id = ? AND id = ?",
		nullable(r.SandboxID), nullable(r.TeammateID), r.Host, joinPorts(r.Ports, r.PortRanges), r.Action, string(config), r.Note, r.Method, r.PathPrefix, r.BrowserOnly, r.EnvironmentID, r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Rule returns one rule of an environment.
func (s *Store) Rule(ctx context.Context, envID, id string) (Rule, error) {
	r, err := scanRule(s.db.QueryRowContext(ctx, "SELECT "+ruleCols+" FROM rules WHERE environment_id = ? AND id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// Rules lists the rules of an environment, including sandbox-scoped ones.
func (s *Store) Rules(ctx context.Context, envID string) ([]Rule, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+ruleCols+" FROM rules WHERE environment_id = ? ORDER BY host, created_at", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRule removes a rule.
func (s *Store) DeleteRule(ctx context.Context, envID, id string) error {
	return DeleteRuleTx(ctx, s.db, envID, id)
}

// RulesOfHostTx lists the rules of an environment for one host pattern, as written, inside tx.
func RulesOfHostTx(ctx context.Context, tx Tx, envID, host string) ([]Rule, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+ruleCols+" FROM rules WHERE environment_id = ? AND host = ? ORDER BY created_at, id", envID, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RulesOfHost is RulesOfHostTx on its own.
func (s *Store) RulesOfHost(ctx context.Context, envID, host string) ([]Rule, error) {
	return RulesOfHostTx(ctx, s.db, envID, host)
}

// DeleteRuleTx is DeleteRule inside tx.
func DeleteRuleTx(ctx context.Context, tx Tx, envID, id string) error {
	res, err := tx.ExecContext(ctx, "DELETE FROM rules WHERE environment_id = ? AND id = ?", envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteExpiredRules deletes the rules that expired at or before now. It returns the IDs of
// the environments they belonged to, each once.
func (s *Store) DeleteExpiredRules(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "DELETE FROM rules WHERE expires_at IS NOT NULL AND expires_at <= ? RETURNING environment_id", now.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var envs []string
	for rows.Next() {
		var env string
		if err := rows.Scan(&env); err != nil {
			return nil, err
		}
		if !slices.Contains(envs, env) {
			envs = append(envs, env)
		}
	}
	return envs, rows.Err()
}

// RuleHit is the connections a rule decided since the policy last wrote its hits.
type RuleHit struct {
	ID    string
	Count int
	Last  time.Time // when the last of them was decided
}

// AddRuleHits adds batched hits to their rules, in one transaction. Hits for rules deleted
// in the meantime are dropped.
func (s *Store) AddRuleHits(ctx context.Context, hits []RuleHit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, h := range hits {
		if _, err := tx.ExecContext(ctx, "UPDATE rules SET hits = hits + ?, last_hit_at = MAX(IFNULL(last_hit_at, 0), ?) WHERE id = ?", h.Count, h.Last.Unix(), h.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// --- approvals ------------------------------------------------------------------------

// Approval statuses.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusDenied    = "denied"
	StatusDismissed = "dismissed"
)

// Approval is a request for a decision. Repeated identical requests (same Subject) while
// one is pending raise Attempts instead of creating new rows.
type Approval struct {
	ID            string          `json:"id"`
	EnvironmentID string          `json:"environmentId"`
	SandboxID     string          `json:"sandboxId,omitempty"`
	Kind          string          `json:"kind"`
	Subject       string          `json:"subject"`
	Payload       json.RawMessage `json:"-"`
	Attempts      int             `json:"attempts"`
	Status        string          `json:"status" enum:"pending,approved,denied,dismissed"`
	RuleID        string          `json:"ruleId,omitempty"`
	Once          bool            `json:"once,omitempty" doc:"Set when a network request was decided for its one connection, without a rule"`
	Reverted      bool            `json:"reverted,omitempty" doc:"Set when the user undid an AI reviewer's decision and its rule was deleted"`
	// Alone marks a request Studio refused at once, as its teammate worked on its own with nobody
	// there to ask (internal/approvals.Asks). A later attempt with the user there clears it.
	Alone     bool      `json:"alone,omitempty" doc:"Refused at once, as the teammate worked on its own and nobody was there to ask: it waits for you without a notification"`
	ByRule    bool      `json:"byRule,omitempty" doc:"A rule of its repository answered it (docs/git-review.md#what-agents-may-do): nobody was asked"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

const approvalCols = "id, environment_id, IFNULL(sandbox_id, ''), kind, subject, payload, attempts, status, IFNULL(rule_id, ''), created_at, updated_at, once, reverted, alone, by_rule"

func scanApproval(row interface{ Scan(...any) error }) (Approval, error) {
	var a Approval
	var payload string
	var created, updated int64
	err := row.Scan(&a.ID, &a.EnvironmentID, &a.SandboxID, &a.Kind, &a.Subject, &payload, &a.Attempts, &a.Status, &a.RuleID, &created, &updated, &a.Once, &a.Reverted, &a.Alone, &a.ByRule)
	a.Payload = json.RawMessage(payload)
	a.CreatedAt, a.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return a, err
}

// RequestApproval records a pending request, or counts another attempt of the pending
// request with the same subject. created reports whether a new row was inserted.
func (s *Store) RequestApproval(ctx context.Context, a Approval) (out Approval, created bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return a, false, err
	}
	defer tx.Rollback()
	out, created, err = requestApprovalTx(ctx, tx, a)
	if err != nil {
		return out, created, err
	}
	return out, created, tx.Commit()
}

// RequestExactApproval is RequestApproval for a request whose payload says what an Allow lets
// run. A pending request with the same subject and another payload is dismissed and replaced,
// so that a card always shows what it allows, and one the user is about to answer can't change
// under them: an answer to the old card finds it gone. An identical request counts an attempt.
func (s *Store) RequestExactApproval(ctx context.Context, a Approval) (out Approval, created bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return a, false, err
	}
	defer tx.Rollback()
	t := now()
	_, err = tx.ExecContext(ctx, `UPDATE approvals SET status = ?, decided_at = ?, updated_at = ?
		WHERE environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind = ? AND subject = ? AND status = 'pending' AND payload <> ?`,
		StatusDismissed, t, t, a.EnvironmentID, a.SandboxID, a.Kind, a.Subject, string(a.Payload))
	if err != nil {
		return a, false, err
	}
	out, created, err = requestApprovalTx(ctx, tx, a)
	if err != nil {
		return out, created, err
	}
	return out, created, tx.Commit()
}

// ApprovalReplaced is the payload state RequestApprovalInstead gives the requests it dismisses.
const ApprovalReplaced = "replaced"

// ErrApprovalReplaced is a decision on a request that a newer one took the place of
// (RequestApprovalInstead): nothing was done.
var ErrApprovalReplaced = errors.New("a newer request took this one's place, so nothing was done")

// ErrApprovalDecided is a decision on a request that was decided already.
var ErrApprovalDecided = errors.New("the approval was already decided")

// Replaced reports whether a newer request took the place of a (RequestApprovalInstead).
func Replaced(a Approval) bool {
	var p struct {
		State string `json:"state"`
	}
	return a.Status == StatusDismissed && json.Unmarshal(a.Payload, &p) == nil && p.State == ApprovalReplaced
}

// ErrTooManyRequests refuses a request made in place of others (Instead) when Instead.Max of
// them were made within Instead.Within.
var ErrTooManyRequests = errors.New("too many such requests were made recently")

// Instead says which pending requests RequestApprovalInstead takes the place of: those of the
// kind whose payload holds Value at Field.
type Instead struct {
	Field, Value string
	// Max, if set, is how many such requests may be made within Within; past it a new one is
	// refused with ErrTooManyRequests, and the one waiting stays.
	Max    int
	Within time.Duration
	// Keep, if set, is how many of the dismissed ones stay, the newest, besides those Max still
	// counts: replaced or closed requests are history, not something to keep forever.
	Keep int
}

// RequestApprovalInstead records a pending request in place of the environment's pending
// requests of the same kind that in names, from any sandbox, as one proposal per teammate does:
// in the same transaction those are dismissed with their payload's state set to
// ApprovalReplaced, so only the newest waits and an answer to an old card finds it gone. An
// identical request from the same sandbox counts an attempt instead, even past in.Max.
func (s *Store) RequestApprovalInstead(ctx context.Context, a Approval, in Instead) (out Approval, created bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return a, false, err
	}
	defer tx.Rollback()
	t := now()
	const same = `environment_id = ? AND kind = ? AND CASE WHEN json_valid(payload) THEN json_extract(payload, '$.' || ?) END = ?`
	recent := t // requests made after it count against in.Max
	if in.Max > 0 {
		recent = t - int64(in.Within/time.Second)
	}
	_, err = tx.ExecContext(ctx, `UPDATE approvals SET status = ?, payload = json_set(payload, '$.state', ?), decided_at = ?, updated_at = ?
		WHERE `+same+` AND status = 'pending' AND NOT (IFNULL(sandbox_id, '') = ? AND subject = ? AND payload = ?)`,
		StatusDismissed, ApprovalReplaced, t, t, a.EnvironmentID, a.Kind, in.Field, in.Value, a.SandboxID, a.Subject, string(a.Payload))
	if err != nil {
		return a, false, err
	}
	if in.Max > 0 {
		// What is still pending from this sandbox with this subject is the identical request,
		// which only counts an attempt; anything else is a new one, which the cap counts. The
		// update above took the write lock, so two requests can't both slip under it.
		var identical, made int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM approvals WHERE environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind = ? AND subject = ? AND status = 'pending'",
			a.EnvironmentID, a.SandboxID, a.Kind, a.Subject).Scan(&identical); err != nil {
			return a, false, err
		}
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM approvals WHERE "+same+" AND created_at > ?",
			a.EnvironmentID, a.Kind, in.Field, in.Value, recent).Scan(&made); err != nil {
			return a, false, err
		}
		if identical == 0 && made >= in.Max {
			return a, false, ErrTooManyRequests
		}
	}
	out, created, err = requestApprovalTx(ctx, tx, a)
	if err != nil {
		return out, created, err
	}
	if in.Keep > 0 {
		if _, err := tx.ExecContext(ctx, "DELETE FROM approvals WHERE "+same+" AND status = 'dismissed' AND created_at <= ? AND id NOT IN (SELECT id FROM approvals WHERE "+same+
			" AND status = 'dismissed' ORDER BY decided_at DESC, rowid DESC LIMIT ?)",
			a.EnvironmentID, a.Kind, in.Field, in.Value, recent, a.EnvironmentID, a.Kind, in.Field, in.Value, in.Keep); err != nil {
			return out, created, err
		}
	}
	return out, created, tx.Commit()
}

// RequestApprovalAndUpdateChatItem creates an approval and links it to its chat item in
// the same transaction. A permission approval is not visible without its item link.
func (s *Store) RequestApprovalAndUpdateChatItem(ctx context.Context, a Approval, it ChatItem) (out Approval, updated ChatItem, created bool, err error) {
	err = s.inChatTx(ctx, it.ChatID, func(tx *sql.Tx, rev int64) error {
		var chatEnvironmentID, chatSandboxID string
		if err := tx.QueryRowContext(ctx, "SELECT environment_id, IFNULL(sandbox_id, '') FROM chats WHERE id = ?", it.ChatID).
			Scan(&chatEnvironmentID, &chatSandboxID); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if it.ID == "" || it.Kind != "permission" || a.Kind != "chat.permission" ||
			a.EnvironmentID != chatEnvironmentID || a.SandboxID != chatSandboxID ||
			a.Subject != "chat/"+it.ChatID+"/"+it.ID {
			return ErrConflict
		}
		var requestErr error
		out, created, requestErr = requestApprovalTx(ctx, tx, a)
		if requestErr != nil {
			return requestErr
		}
		it.ApprovalID = out.ID
		updated, requestErr = updateChatItemTx(ctx, tx, rev, it)
		return requestErr
	})
	return out, updated, created, err
}

// DecideApprovalAndUpdateChatItem changes an approval and its chat item atomically.
func (s *Store) DecideApprovalAndUpdateChatItem(ctx context.Context, envID, id, status, ruleID string, it ChatItem) (updated ChatItem, err error) {
	err = s.inChatTx(ctx, it.ChatID, func(tx *sql.Tx, rev int64) error {
		var chatEnvironmentID, chatSandboxID string
		if err := tx.QueryRowContext(ctx, "SELECT environment_id, IFNULL(sandbox_id, '') FROM chats WHERE id = ?", it.ChatID).
			Scan(&chatEnvironmentID, &chatSandboxID); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		var approvalSandboxID, approvalSubject, approvalKind string
		if err := tx.QueryRowContext(ctx, "SELECT IFNULL(sandbox_id, ''), subject, kind FROM approvals WHERE environment_id = ? AND id = ?", envID, id).
			Scan(&approvalSandboxID, &approvalSubject, &approvalKind); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if envID != chatEnvironmentID || approvalSandboxID != chatSandboxID || approvalKind != "chat.permission" ||
			it.Kind != "permission" || it.ApprovalID != id || approvalSubject != "chat/"+it.ChatID+"/"+it.ID {
			return ErrConflict
		}
		if err := DecideApprovalTx(ctx, tx, envID, id, status, ruleID); err != nil {
			return err
		}
		var updateErr error
		updated, updateErr = updateChatItemTx(ctx, tx, rev, it)
		return updateErr
	})
	return updated, err
}

type approvalQuerier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// MaxWaitingNetwork is how many network cards one sandbox may have waiting at once.
const MaxWaitingNetwork = 100

// ErrTooManyAsks refuses a new network card while the sandbox has MaxWaitingNetwork waiting. A
// sandbox reaches new hosts as fast as it likes, and each one would be a card of its own: past
// the cap its requests to new hosts are refused until the user answers some. One it already
// asked about still counts an attempt.
var ErrTooManyAsks = errors.New("too many network requests are waiting for approval")

func requestApprovalTx(ctx context.Context, tx approvalQuerier, a Approval) (out Approval, created bool, err error) {
	t := now()
	const match = "environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind = ? AND subject = ? AND status = 'pending'"
	res, err := tx.ExecContext(ctx, "UPDATE approvals SET attempts = attempts + 1, alone = MIN(alone, ?), updated_at = ? WHERE "+match,
		a.Alone, t, a.EnvironmentID, a.SandboxID, a.Kind, a.Subject)
	if err != nil {
		return a, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if networkKinds[a.Kind] && a.SandboxID != "" {
			// Counted over the pending-subject index: the environment, the sandbox and the kind.
			var waiting int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM approvals WHERE environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind IN ('network', 'network.request') AND status = 'pending'",
				a.EnvironmentID, a.SandboxID).Scan(&waiting); err != nil {
				return a, false, err
			}
			if waiting >= MaxWaitingNetwork {
				return a, false, ErrTooManyAsks
			}
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO approvals (id, environment_id, sandbox_id, kind, subject, payload, alone, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			NewID(), a.EnvironmentID, nullable(a.SandboxID), a.Kind, a.Subject, string(a.Payload), a.Alone, t, t)
		if err != nil {
			return a, false, err
		}
		created = true
	}
	out, err = scanApproval(tx.QueryRowContext(ctx, "SELECT "+approvalCols+" FROM approvals WHERE "+match,
		a.EnvironmentID, a.SandboxID, a.Kind, a.Subject))
	if err != nil {
		return a, false, err
	}
	return out, created, nil
}

// Approval returns one approval of an environment.
func (s *Store) Approval(ctx context.Context, envID, id string) (Approval, error) {
	a, err := scanApproval(s.db.QueryRowContext(ctx, "SELECT "+approvalCols+" FROM approvals WHERE environment_id = ? AND id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// ApprovalByKey returns a sandbox's newest approval of a kind made with the agent's idempotency
// key, which the approval's payload keeps as idempotencyKey.
func (s *Store) ApprovalByKey(ctx context.Context, envID, sandboxID, kind, key string) (Approval, error) {
	a, err := scanApproval(s.db.QueryRowContext(ctx, "SELECT "+approvalCols+` FROM approvals
		WHERE environment_id = ? AND sandbox_id = ? AND kind = ? AND CASE WHEN json_valid(payload) THEN json_extract(payload, '$.idempotencyKey') END = ?
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, envID, sandboxID, kind, key))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// Approvals lists approvals, newest first. An empty envID lists all environments, for
// the inbox that pops up wherever the user is; an empty status lists every status.
func (s *Store) Approvals(ctx context.Context, envID, status string, limit int) ([]Approval, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+approvalCols+` FROM approvals
		WHERE (? = '' OR environment_id = ?) AND (? = '' OR status = ?)
		ORDER BY updated_at DESC LIMIT ?`, envID, envID, status, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ApprovalsByKind lists approvals of one kind, newest first.
func (s *Store) ApprovalsByKind(ctx context.Context, kind, status string, limit int) ([]Approval, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+approvalCols+` FROM approvals
		WHERE kind = ? AND (? = '' OR status = ?)
		ORDER BY updated_at DESC LIMIT ?`, kind, status, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DecideApproval moves a pending approval to status. It returns ErrNotFound if the
// approval does not exist or was already decided.
func (s *Store) DecideApproval(ctx context.Context, envID, id, status, ruleID string) error {
	return DecideApprovalTx(ctx, s.db, envID, id, status, ruleID)
}

// DecideApprovalPayload moves a pending approval to status and replaces its payload with what
// the decision made of it, together. It returns ErrNotFound if the approval does not exist or
// was already decided.
func (s *Store) DecideApprovalPayload(ctx context.Context, envID, id, status string, payload []byte) error {
	return decideApprovalPayloadTx(ctx, s.db, envID, id, status, payload)
}

// SetPendingApprovalPayload replaces the payload of an approval that still waits. It returns
// ErrNotFound if the approval does not exist or was decided.
func (s *Store) SetPendingApprovalPayload(ctx context.Context, envID, id string, payload []byte) error {
	res, err := s.db.ExecContext(ctx, "UPDATE approvals SET payload = ?, updated_at = ? WHERE environment_id = ? AND id = ? AND status = 'pending'",
		string(payload), now(), envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func decideApprovalPayloadTx(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, envID, id, status string, payload []byte) error {
	t := now()
	res, err := tx.ExecContext(ctx, `UPDATE approvals SET status = ?, payload = ?, decided_at = ?, updated_at = ?
		WHERE environment_id = ? AND id = ? AND status = 'pending'`, status, string(payload), t, t, envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ApprovedWithoutState lists the approved approvals of a kind, across environments, whose
// payload records no state: what they asked for was never done, or never recorded as done.
func (s *Store) ApprovedWithoutState(ctx context.Context, kind string) ([]Approval, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+approvalCols+` FROM approvals
		WHERE kind = ? AND status = 'approved' AND IFNULL(json_extract(CAST(payload AS TEXT), '$.state'), '') = ''
		ORDER BY created_at, rowid`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DecideApprovalOnce moves a pending network request to status for its one connection: no
// rule is involved, and the decision is recorded as once. It returns ErrNotFound if the
// approval is not pending.
func (s *Store) DecideApprovalOnce(ctx context.Context, envID, id, status string) error {
	t := now()
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = ?, once = 1, decided_at = ?, updated_at = ?
		WHERE environment_id = ? AND id = ? AND status = 'pending'`, status, t, t, envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DecideApprovalTx is DecideApproval inside tx, a transaction on the catalog database, so
// that the decision commits together with what it causes or not at all.
func DecideApprovalTx(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, envID, id, status, ruleID string) error {
	t := now()
	res, err := tx.ExecContext(ctx, `UPDATE approvals SET status = ?, rule_id = ?, decided_at = ?, updated_at = ?
		WHERE environment_id = ? AND id = ? AND status = 'pending'`, status, nullable(ruleID), t, t, envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- tracker blocking -----------------------------------------------------------------

// SetBlockTrackers sets whether the environment's browser VMs are denied the tracker list.
func (s *Store) SetBlockTrackers(ctx context.Context, envID string, on bool) error {
	res, err := s.db.ExecContext(ctx, "UPDATE environments SET block_trackers = ? WHERE id = ?", on, envID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordDenied records a request refused without asking as a decided approval, so the Activity
// list shows it. A record of the same subject, decided the same way, counts the attempt again
// instead of adding a row.
func (s *Store) RecordDenied(ctx context.Context, a Approval) error {
	_, err := s.RecordDecided(ctx, a, StatusDenied, "")
	return err
}

// RecordDecided records a request decided without asking (a denial, or an allow by a level, the
// curated list or the reviewer) as a decided approval with the rule it made, if any. A record of
// the same subject, decided the same way with the same rule, counts the attempt again instead of
// adding a row. added reports whether a row was added.
func (s *Store) RecordDecided(ctx context.Context, a Approval, status, ruleID string) (added bool, err error) {
	t := now()
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET attempts = attempts + 1, updated_at = ?, decided_at = ?
		WHERE environment_id = ? AND IFNULL(sandbox_id, '') = ? AND kind = ? AND subject = ? AND status = ? AND IFNULL(rule_id, '') = ?
		AND once = 0 AND reverted = 0`,
		t, t, a.EnvironmentID, a.SandboxID, a.Kind, a.Subject, status, ruleID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO approvals (id, environment_id, sandbox_id, kind, subject, payload, status, rule_id, created_at, updated_at, decided_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		NewID(), a.EnvironmentID, nullable(a.SandboxID), a.Kind, a.Subject, string(a.Payload), status, nullable(ruleID), t, t, t)
	return err == nil, err
}

// ReopenApproval puts a decided approval back as it was before, a: pending, with its payload
// and rule, and without the activity row its decision took. It is for a decision whose change
// didn't stick (the environment's repository refused it), so the card still waits.
func (s *Store) ReopenApproval(ctx context.Context, a Approval) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.ExecContext(ctx, `UPDATE approvals SET status = 'pending', payload = ?, rule_id = ?, once = ?, decided_at = NULL, updated_at = ?
		WHERE environment_id = ? AND id = ? AND status <> 'pending'`, string(a.Payload), nullable(a.RuleID), a.Once, t, a.EnvironmentID, a.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM activity_pending WHERE approval_id = ?", a.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RevertApproval marks a decided approval as reverted: its rule, if any, is deleted by the caller.
// It returns ErrNotFound if the approval is not there or was reverted already.
func (s *Store) RevertApproval(ctx context.Context, envID, id string) error {
	t := now()
	res, err := s.db.ExecContext(ctx, "UPDATE approvals SET reverted = 1, updated_at = ? WHERE environment_id = ? AND id = ? AND reverted = 0", t, envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- security levels ------------------------------------------------------------------

// SetSecurityLevel sets the environment's security level.
func (s *Store) SetSecurityLevel(ctx context.Context, envID, level string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE environments SET security_level = ? WHERE id = ?", level, envID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUnknown sets what the environment does with a request nothing has answered: UnknownAsk
// or UnknownDeny.
func (s *Store) SetUnknown(ctx context.Context, envID, unknown string) error {
	if unknown != UnknownAsk && unknown != UnknownDeny {
		return errors.New("what becomes of an unanswered request is ask or deny")
	}
	res, err := s.db.ExecContext(ctx, "UPDATE environments SET unknown = ? WHERE id = ?", unknown, envID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetCuratedOff replaces the curated list entries the environment has turned off.
func (s *Store) SetCuratedOff(ctx context.Context, envID string, ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, "UPDATE environments SET curated_off = ? WHERE id = ?", string(raw), envID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
