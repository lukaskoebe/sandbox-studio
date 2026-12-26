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
	// Companions are the programs that run next to a package server's processes in its broker
	// VM.
	Companions []MCPCompanion `json:"companions" doc:"Programs that run next to a package server's processes in its broker VM, such as a daemon the server is a client of; empty for a remote server"`
	// Scripting lets agents call the server's tools as `studio mcp` commands and watch them,
	// with higher limits (docs/design/mcp-scripting.md).
	Scripting bool `json:"scripting" doc:"Agents may call the server's tools as studio mcp commands and watch them, with higher limits"`
	// Limits override the default rate limits of the server's scripting state; 0 is the default.
	Limits MCPLimits `json:"limits" doc:"The rate limits on each computer's calls to the server, where the user set them; 0 is the default of the server's scripting state"`
	// StopIdleMinutes is how long a package server's broker VM may sit idle before Studio stops
	// it: 0 is the default, 10 minutes; -1 never stops it.
	StopIdleMinutes int `json:"stopIdleMinutes" minimum:"-1" maximum:"1440" doc:"A package server's broker VM stops after this many minutes without a call: 0 is the default, 10; -1 keeps it running once it started"`
	// Extras are settings its server.json doesn't declare, which the user added. They belong to
	// the server, not to the server.json, and stay through a reinstall.
	Extras []MCPExtra `json:"extras" doc:"Settings the server.json doesn't declare, which the user added: environment variables of a package server's processes, or headers Studio sends a remote server. Each one's value is the field env:<NAME> or header:<Name>, in fieldValues or, when secret, in secrets"`
	// BrokerID is a package server's broker VM row, once Studio made it.
	BrokerID  string    `json:"-"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Kinds of MCPExtra.
const (
	MCPExtraEnv    = "env"
	MCPExtraHeader = "header"
)

// MCPExtra is a setting of a server that its server.json doesn't declare: an environment
// variable of a package server's processes, or a header Studio sends a remote server
// (docs/mcp.md#extra-settings). Its value is the field <kind>:<name>, a name no declared field
// can have.
type MCPExtra struct {
	Kind   string `json:"kind" enum:"env,header" doc:"env: an environment variable of a package server's processes; header: a header Studio sends a remote server"`
	Name   string `json:"name" minLength:"1" maxLength:"128"`
	Secret bool   `json:"secret" doc:"Its value is a studio-only secret, as a declared secret field's, and is never shown again; otherwise it is a plain value, shown"`
}

// Field is the name of the field that holds the setting's value.
func (e MCPExtra) Field() string { return e.Kind + ":" + e.Name }

// MCPLimits are a server's own rate limits, per computer; 0 is the default.
type MCPLimits struct {
	Reads  int `json:"reads" minimum:"0" maximum:"10000" doc:"Calls of read-only tools a minute; 0 is the default"`
	Writes int `json:"writes" minimum:"0" maximum:"10000" doc:"Calls of other tools a minute; 0 is the default"`
	Day    int `json:"day" minimum:"0" maximum:"1000000" doc:"Calls a day, Studio's local date; 0 is the default"`
}

// MCPInstall is a package server's install: the package pinned at setup, and what installing it
// in the broker VM left (docs/mcp.md#local-servers).
type MCPInstall struct {
	Registry string `json:"registry" enum:"npm,pypi,oci"`
	Package  string `json:"package" doc:"The package's name; a container image's full one, such as ghcr.io/acme/mcp"`
	Version  string `json:"version" doc:"The exact version, pinned at setup. A container image's tag, which only says where the pinned digest came from; empty for an image named by its digest"`
	// Bin is the program of the package that runs; empty is the package's own.
	Bin string `json:"bin,omitempty" doc:"The program of the package Studio runs; absent for the one named like the package"`
	// RequiresPython and Python are a PyPI release's requires-python and the CPython Studio
	// picked for it, which uv downloads; Python is empty for the image's own.
	RequiresPython string `json:"requiresPython,omitempty" doc:"A PyPI release's requires-python, as PyPI has it"`
	Python         string `json:"python,omitempty" doc:"The CPython the package's venv runs, which uv downloads during the install because the image's Python doesn't satisfy requiresPython; absent for the image's"`
	// Path, Integrity and At are empty until the first install worked.
	Path      string    `json:"path,omitempty" doc:"The program in the broker VM, as the install left it"`
	Integrity string    `json:"integrity,omitempty" doc:"Pinned at the first install: npm's integrity of the package, or the SHA-256 hashes of its PyPI files. A reinstall must match it. A container image's digest, which Studio runs, pinned when it looked the tag up"`
	At        time.Time `json:"at,omitzero" doc:"When the last install finished"`
	// Size, Created and Volumes are a container image's, as its registry described it.
	Size    int64     `json:"size,omitempty" doc:"What pulling the container image downloads, in bytes"`
	Created time.Time `json:"created,omitzero" doc:"When the container image was built, as it says"`
	Volumes []string  `json:"volumes,omitempty" doc:"The folders the container image declares it keeps data in"`
	// Companions are the companions the last install made, with the hashes Studio pinned.
	Companions []MCPCompanionPin `json:"companions,omitempty" doc:"The companion programs as the install made them, each with the source it installed and the hash Studio pinned for a download"`
}

// Companion run modes.
const (
	CompanionWithServer = "server" // runs while the broker VM runs, which stops when idle
	CompanionKeep       = "keep"   // keeps the broker VM running, and starts again with Studio
)

// MCPCompanionSource is where a companion's program comes from: a program of the server's
// package, or a download.
type MCPCompanionSource struct {
	Program string `json:"program,omitempty" doc:"Another program of the server's package: a bin of the npm package, or a script in the PyPI package's venv"`
	URL     string `json:"url,omitempty" doc:"A download, https; {arch} stands for amd64 or arm64 and {os} for linux"`
	SHA256  string `json:"sha256,omitempty" doc:"The download's SHA-256, hex. Without it and checksumUrl, Studio pins the hash of the first install's download"`
	// ChecksumURL lists the download's hash, as `<hash>  <file>` lines.
	ChecksumURL string `json:"checksumUrl,omitempty" doc:"A file that lists the download's SHA-256, such as a release's .sha256 file; {arch} and {os} as in url"`
	Path        string `json:"path,omitempty" doc:"The program inside a .tar.gz or .zip download"`
}

// MCPCompanion is a program that runs next to a package server's processes in its broker VM
// (docs/mcp.md#companion-programs).
type MCPCompanion struct {
	Name        string            `json:"name" doc:"Lower-case letters, digits and dashes"`
	Program     string            `json:"program,omitempty" doc:"Another program of the server's package: a bin of the npm package, or a script in the PyPI package's venv"`
	URL         string            `json:"url,omitempty" doc:"A download, https; {arch} stands for amd64 or arm64 and {os} for linux"`
	SHA256      string            `json:"sha256,omitempty" doc:"The download's SHA-256, hex. Without it and checksumUrl, Studio pins the hash of the first install's download"`
	ChecksumURL string            `json:"checksumUrl,omitempty" doc:"A file that lists the download's SHA-256, such as a release's .sha256 file; {arch} and {os} as in url"`
	Path        string            `json:"path,omitempty" doc:"The program inside a .tar.gz or .zip download"`
	Args        []string          `json:"args" doc:"The program's arguments. Never a secret: put secrets in secrets"`
	Env         map[string]string `json:"env" doc:"Environment variables with literal values"`
	// Secrets name the secret each environment variable takes its value from.
	Secrets map[string]string `json:"secrets" doc:"Environment variables that take their value from a secret of the environment, by name: a secret ID"`
	// Values are new secret values for variables, which Studio keeps in secrets of its own
	// for the companion. Never stored or returned.
	Values map[string]string `json:"values,omitempty" writeOnly:"true" doc:"Environment variables that take a new secret value, by name: Studio keeps each in a studio-only secret of its own, which no computer sees, and puts its ID in secrets. With the ID of a secret Studio keeps for this variable in secrets, the value replaces that secret's. Never returned"`
	// Kept names the variables whose secret is studio-only, one Studio keeps for the server.
	Kept         []string `json:"kept,omitempty" doc:"The variables in secrets whose secret is studio-only, as one Studio keeps for the server from a value given to it. Ignored on writes"`
	ReadyPort    int      `json:"readyPort,omitempty" doc:"A port on 127.0.0.1 the program listens on once it is ready: the server's processes start only after it answers" minimum:"0" maximum:"65535"`
	ReadyTimeout int      `json:"readyTimeout,omitempty" doc:"How long the server's processes wait for readyPort, in seconds; 60 when absent" minimum:"0" maximum:"600"`
	Mode         string   `json:"mode" enum:"server,keep" doc:"server: it runs while the broker VM does, which stops when idle. keep: Studio keeps the broker VM running for it, and starts it again after Studio restarts"`
}

// Source is where the companion's program comes from.
func (c MCPCompanion) Source() MCPCompanionSource {
	return MCPCompanionSource{Program: c.Program, URL: c.URL, SHA256: c.SHA256, ChecksumURL: c.ChecksumURL, Path: c.Path}
}

// MCPCompanionPin is a companion as an install made it.
type MCPCompanionPin struct {
	Name   string             `json:"name"`
	Source MCPCompanionSource `json:"source" doc:"The source it was installed from: a change to it needs a reinstall"`
	// Installed is the program in the broker VM.
	Installed string `json:"installed" doc:"The program in the broker VM"`
	// SHA256 is the download's hash, which a reinstall from the same source must match.
	SHA256 string `json:"sha256,omitempty" doc:"The download's SHA-256, pinned: a reinstall from the same source must find it"`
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
	// TreatAsRead is the user's word that the tool only reads though the server doesn't mark
	// it read-only: agents may watch it, and its calls count as reads. A new definition clears
	// it.
	TreatAsRead bool `json:"treatAsRead" doc:"The user treats the tool as a read though the server doesn't mark it read-only: agents may watch it, and its calls count against the reads' limit. A new definition clears it"`
	// PolicySource is who set the policy: MCPPolicyManual, MCPPolicyApproval, or empty for the
	// one the tool was pinned with. PolicyAt is when, zero for the pinned one.
	PolicySource string    `json:"policySource,omitempty" enum:"manual,approval" doc:"Read-only: who set the policy: manual for the server's page or a suggestion, approval for an answer to a call's card. Absent for the policy the tool was pinned with"`
	PolicyAt     time.Time `json:"-"`
	// PolicyUntil, for allow, is when the tool is at review again; nil is never. A tool whose
	// time is up reads as at review.
	PolicyUntil *time.Time `json:"policyUntil,omitempty" doc:"Read-only: for allow that an answer gave for a time, when the tool is at review again"`
	// Note is the user's note on the tool, which Studio adds to its description wherever an
	// agent lists the server's tools. Only a person writes it; a new definition keeps it.
	Note string `json:"note,omitempty" doc:"The user's note on the tool, such as always create tickets in English: Studio adds it to the tool's description wherever an agent lists the server's tools. Plain text, at most 300 characters; set with setMCPToolNote"`
	// NoteSource is how the note came: MCPNoteManual, MCPNoteDenial or MCPNoteSuggestion.
	NoteSource string     `json:"noteSource,omitempty" enum:"manual,denial,suggestion" doc:"Read-only: how the note came: manual on the server's page, denial when the user kept a denied call's note, suggestion when they applied an agent's suggestion"`
	NoteAt     *time.Time `json:"noteAt,omitempty" doc:"Read-only: when the note was last set"`
}

// How a tool's note came (MCPTool.NoteSource).
const (
	MCPNoteManual     = "manual"
	MCPNoteDenial     = "denial"
	MCPNoteSuggestion = "suggestion"
)

// MCP tool policy sources.
const (
	MCPPolicyManual   = "manual"
	MCPPolicyApproval = "approval"
)

// MCPCall is a tool call an agent made through Studio.
type MCPCall struct {
	ID         string    `json:"id"`
	MCPID      string    `json:"-"`
	SandboxID  string    `json:"sandboxId,omitempty"`
	ChatID     string    `json:"chatId,omitempty"`
	Tool       string    `json:"tool"`
	ArgsHash   string    `json:"argsHash"`
	DecidedBy  string    `json:"decidedBy" enum:"policy,user,rule,limit,watch,you,notify" doc:"Who let the call through: the tool's policy, the user on its card, a rule, Studio's limit (refused), a watch, you: the user's own call from the server's page, or notify: Studio's own call that tells the user something elsewhere"`
	Status     string    `json:"status" enum:"ok,error,denied,off,queued,limited"`
	ApprovalID string    `json:"approvalId,omitempty"`
	Ms         int64     `json:"ms"`
	At         time.Time `json:"at"`
	// Count is how many calls the row stands for: a limit's refusals of a computer's calls
	// of a tool in one minute share a row, its time the last one's.
	Count int `json:"count" minimum:"1"`
	// Edited is a call the user changed on its card before allowing it: ArgsHash is the hash
	// of the arguments it ran with.
	Edited bool `json:"edited,omitempty" doc:"The user edited the call's arguments on its card before it ran; argsHash is of the arguments it ran with"`
}

const mcpServerCols = "id, environment_id, slug, title, source, server_json, target, field_values, auth, assign_all, status, status_note, artifact, broker_id, created_at, updated_at, companions, " +
	"scripting, limit_reads, limit_writes, limit_day, stop_idle_min, extras"

func scanMCPServer(row interface{ Scan(...any) error }) (MCPServer, error) {
	var m MCPServer
	var serverJSON, fields, install, companions, extras string
	var created, updated int64
	err := row.Scan(&m.ID, &m.EnvironmentID, &m.Slug, &m.Title, &m.Source, &serverJSON, &m.Target, &fields, &m.Auth, &m.AssignAll,
		&m.Status, &m.StatusNote, &install, &m.BrokerID, &created, &updated, &companions, &m.Scripting, &m.Limits.Reads, &m.Limits.Writes, &m.Limits.Day,
		&m.StopIdleMinutes, &extras)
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
	if err := json.Unmarshal([]byte(companions), &m.Companions); err != nil {
		return m, fmt.Errorf("mcp server %s: companions: %w", m.ID, err)
	}
	if m.Companions == nil {
		m.Companions = []MCPCompanion{}
	}
	for i := range m.Companions {
		m.Companions[i].Secrets = map[string]string{}
	}
	if err := json.Unmarshal([]byte(extras), &m.Extras); err != nil {
		return m, fmt.Errorf("mcp server %s: extras: %w", m.ID, err)
	}
	if m.Extras == nil {
		m.Extras = []MCPExtra{}
	}
	m.Secrets, m.PlaceholderHosts, m.Placeholders = map[string]string{}, map[string][]string{}, map[string]string{}
	m.CreatedAt, m.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return m, nil
}

func extrasJSON(list []MCPExtra) (string, error) {
	if list == nil {
		list = []MCPExtra{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

// companionsJSON is the companions column: their secrets are rows of mcp_companion_secrets.
func companionsJSON(list []MCPCompanion) (string, error) {
	out := make([]MCPCompanion, len(list))
	for i, c := range list {
		c.Secrets, c.Values, c.Kept = nil, nil, nil
		if c.Args == nil {
			c.Args = []string{}
		}
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		out[i] = c
	}
	b, err := json.Marshal(out)
	return string(b), err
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
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	crows, err := s.db.QueryContext(ctx, `SELECT c.mcp_id, c.companion, c.name, c.secret_id, COALESCE(s.studio_only, 0)
		FROM mcp_companion_secrets c LEFT JOIN secrets s ON s.id = c.secret_id
		WHERE c.mcp_id IN (?`+strings.Repeat(", ?", len(list)-1)+`) ORDER BY c.name`, args...)
	if err != nil {
		return err
	}
	defer crows.Close()
	for crows.Next() {
		var id, companion, name, secret string
		var kept bool
		if err := crows.Scan(&id, &companion, &name, &secret, &kept); err != nil {
			return err
		}
		m := &list[at[id]]
		for i := range m.Companions {
			if m.Companions[i].Name == companion {
				m.Companions[i].Secrets[name] = secret
				if kept {
					m.Companions[i].Kept = append(m.Companions[i].Kept, name)
				}
			}
		}
	}
	return crows.Err()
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
	companions, err := companionsJSON(m.Companions)
	if err != nil {
		return m, err
	}
	if m.Extras == nil {
		m.Extras = []MCPExtra{}
	}
	extras, err := extrasJSON(m.Extras)
	if err != nil {
		return m, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mcp_servers (id, environment_id, slug, title, source, server_json, target, field_values, auth,
		assign_all, status, status_note, artifact, companions, extras, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.EnvironmentID, m.Slug, m.Title, m.Source, string(m.ServerJSON), m.Target, string(fields), m.Auth, m.AssignAll,
		m.Status, m.StatusNote, install, companions, extras, t, t)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return m, fmt.Errorf("an MCP server named %q: %w", m.Slug, ErrExists)
	}
	if err != nil {
		return m, err
	}
	if err := setSecretRefsTx(ctx, tx, m); err != nil {
		return m, err
	}
	if err := setCompanionSecretsTx(ctx, tx, m); err != nil {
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
	if m.Companions == nil {
		m.Companions = []MCPCompanion{}
	}
	return m, nil
}

// setCompanionSecretsTx records which secrets the companions' environments take, which must be
// of the server's environment.
func setCompanionSecretsTx(ctx context.Context, tx *sql.Tx, m MCPServer) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM mcp_companion_secrets WHERE mcp_id = ?", m.ID); err != nil {
		return err
	}
	for _, c := range m.Companions {
		for _, name := range slices.Sorted(maps.Keys(c.Secrets)) {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM secrets WHERE id = ? AND environment_id = ?", c.Secrets[name], m.EnvironmentID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("the secret of companion %s's %s: %w", c.Name, name, ErrNotFound)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO mcp_companion_secrets (mcp_id, companion, name, secret_id) VALUES (?, ?, ?, ?)",
				m.ID, c.Name, name, c.Secrets[name]); err != nil {
				return err
			}
		}
	}
	return nil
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

// UpdateMCPServer saves a server's title, fields, secret references, companions, extras, auth
// and status.
func (s *Store) UpdateMCPServer(ctx context.Context, m MCPServer) (MCPServer, error) {
	fields, err := json.Marshal(m.FieldValues)
	if err != nil {
		return m, err
	}
	companions, err := companionsJSON(m.Companions)
	if err != nil {
		return m, err
	}
	extras, err := extrasJSON(m.Extras)
	if err != nil {
		return m, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET title = ?, server_json = ?, target = ?, field_values = ?, auth = ?, status = ?, status_note = ?, companions = ?,
		extras = ?, updated_at = ? WHERE environment_id = ? AND id = ?`, m.Title, string(m.ServerJSON), m.Target, string(fields), m.Auth, m.Status, m.StatusNote,
		companions, extras, now(), m.EnvironmentID, m.ID)
	if err != nil {
		return m, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return m, ErrNotFound
	}
	if err := setSecretRefsTx(ctx, tx, m); err != nil {
		return m, err
	}
	if err := setCompanionSecretsTx(ctx, tx, m); err != nil {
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

// SetMCPVersion records the version a package server moved to: its server.json, its install and
// the install's output, at once.
func (s *Store) SetMCPVersion(ctx context.Context, envID, id string, serverJSON json.RawMessage, in *MCPInstall, log string) error {
	install, err := installJSON(in)
	if err != nil {
		return err
	}
	if len(log) > maxInstallLog {
		log = log[len(log)-maxInstallLog:]
	}
	res, err := s.db.ExecContext(ctx, "UPDATE mcp_servers SET server_json = ?, artifact = ?, install_log = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
		string(serverJSON), install, log, now(), envID, id)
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

// secretUsersQuery names the servers whose field or companion takes a secret, by slug.
const secretUsersQuery = `SELECT m.slug FROM mcp_servers m WHERE m.environment_id = ? AND m.id IN (
		SELECT mcp_id FROM mcp_secret_refs WHERE secret_id = ? UNION SELECT mcp_id FROM mcp_companion_secrets WHERE secret_id = ?)
		ORDER BY m.slug LIMIT 1`

// SecretMCPServer names the server whose field or companion takes a secret, if any, for
// refusing its delete.
func (s *Store) SecretMCPServer(ctx context.Context, envID, secretID string) (string, error) {
	var slug string
	err := s.db.QueryRowContext(ctx, secretUsersQuery, envID, secretID, secretID).Scan(&slug)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return slug, err
}

// deleteOwnedSecret deletes a secret a provider or forge owned, in tx, unless an MCP server's
// field uses it (ErrConflict): the server would lose its value without anybody knowing.
func deleteOwnedSecret(ctx context.Context, tx *sql.Tx, envID, secretID string) error {
	var slug string
	err := tx.QueryRowContext(ctx, secretUsersQuery, envID, secretID, secretID).Scan(&slug)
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

const mcpToolCols = "mcp_id, name, def, def_hash, prev_def, policy, state, seen_at, changed_at, treat_as_read, policy_source, policy_at, policy_until, note, note_source, note_at"

func scanMCPTool(row interface{ Scan(...any) error }) (MCPTool, error) {
	var t MCPTool
	var def, prev string
	var seen, changed, policyAt, noteAt int64
	var until sql.NullInt64
	err := row.Scan(&t.MCPID, &t.Name, &def, &t.Hash, &prev, &t.Policy, &t.State, &seen, &changed, &t.TreatAsRead, &t.PolicySource, &policyAt, &until,
		&t.Note, &t.NoteSource, &noteAt)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if noteAt != 0 && t.Note != "" {
		at := time.Unix(noteAt, 0).UTC()
		t.NoteAt = &at
	}
	if policyAt != 0 {
		t.PolicyAt = time.Unix(policyAt, 0)
	}
	// An allow for a time that is up: the tool is at review, as before the answer.
	if t.PolicyUntil = unixPtr(until); t.PolicyUntil != nil && (t.Policy != MCPAllow || !t.PolicyUntil.After(time.Now())) {
		if t.Policy == MCPAllow {
			t.Policy, t.PolicySource, t.PolicyAt = MCPReview, "", time.Time{}
		}
		t.PolicyUntil = nil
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
	// The user's Treat as read is for the definition they saw: a new one clears it. Who set
	// the policy, and until when, stays with a policy that stays.
	_, err := tx.ExecContext(ctx, `INSERT INTO mcp_tools (mcp_id, name, def, def_hash, prev_def, policy, state, seen_at, changed_at, treat_as_read)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (mcp_id, name) DO UPDATE SET def = excluded.def, def_hash = excluded.def_hash, prev_def = excluded.prev_def,
			policy_source = CASE WHEN mcp_tools.policy = excluded.policy THEN mcp_tools.policy_source ELSE '' END,
			policy_at = CASE WHEN mcp_tools.policy = excluded.policy THEN mcp_tools.policy_at ELSE 0 END,
			policy_until = CASE WHEN mcp_tools.policy = excluded.policy THEN mcp_tools.policy_until ELSE NULL END,
			policy = excluded.policy, state = excluded.state, seen_at = excluded.seen_at, changed_at = excluded.changed_at,
			treat_as_read = CASE WHEN mcp_tools.def_hash = excluded.def_hash THEN mcp_tools.treat_as_read ELSE 0 END`,
		t.MCPID, t.Name, string(t.Def), t.Hash, string(t.PrevDef), t.Policy, t.State, seen, changed, t.TreatAsRead)
	return err
}

// SetMCPToolTreatAsRead sets whether the user treats a tool as a read (MCPTool.TreatAsRead).
// ErrNotFound if the server has no such tool.
func (s *Store) SetMCPToolTreatAsRead(ctx context.Context, mcpID, name string, read bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_tools SET treat_as_read = ? WHERE mcp_id = ? AND name = ?`, read, mcpID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetMCPToolNoteTx sets a tool's note (MCPTool.Note) inside tx, as source says it came; an
// empty note clears it. The caller checks the note (internal/mcp.CleanNote). ErrNotFound if the
// server has no such tool.
func SetMCPToolNoteTx(ctx context.Context, tx Tx, mcpID, name, note, source string) error {
	if note == "" {
		source = ""
	}
	res, err := tx.ExecContext(ctx, `UPDATE mcp_tools SET note = ?, note_source = ?, note_at = ? WHERE mcp_id = ? AND name = ?`,
		note, source, now(), mcpID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetMCPToolNote is SetMCPToolNoteTx on its own.
func (s *Store) SetMCPToolNote(ctx context.Context, mcpID, name, note, source string) error {
	return SetMCPToolNoteTx(ctx, s.db, mcpID, name, note, source)
}

// SetMCPToolPolicy sets one tool's policy. Setting it takes note of a change: a changed tool
// is seen from then on, as deciding its card would make it. ErrNotFound if the server has no
// such tool.
func (s *Store) SetMCPToolPolicy(ctx context.Context, mcpID, name, policy string) error {
	return SetMCPToolPolicyTx(ctx, s.db, mcpID, name, policy)
}

// MCPToolTx is MCPTool inside tx.
func MCPToolTx(ctx context.Context, tx Tx, mcpID, name string) (MCPTool, error) {
	return scanMCPTool(tx.QueryRowContext(ctx, "SELECT "+mcpToolCols+" FROM mcp_tools WHERE mcp_id = ? AND name = ?", mcpID, name))
}

// SetMCPToolPolicyTx is SetMCPToolPolicy inside tx. The policy is a person's, and for good.
func SetMCPToolPolicyTx(ctx context.Context, tx Tx, mcpID, name, policy string) error {
	res, err := tx.ExecContext(ctx, `UPDATE mcp_tools SET policy = ?, policy_source = ?, policy_at = ?, policy_until = NULL,
		prev_def = CASE WHEN state = 'changed' THEN '' ELSE prev_def END,
		state = CASE WHEN state = 'changed' THEN 'seen' ELSE state END
		WHERE mcp_id = ? AND name = ?`, policy, MCPPolicyManual, now(), mcpID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AllowMCPToolAsSeen allows a tool from now on, as "Always allow" on a call's card does, or
// until a time (until, nil for good), but only while its definition is still the one the card
// was made against (hash): a tool that changed since keeps its policy and its own card.
// ErrNotFound if the tool is gone or changed.
func (s *Store) AllowMCPToolAsSeen(ctx context.Context, mcpID, name, hash string, until *time.Time) error {
	// A tool already allowed for good, or for longer, stays so: an answer for an hour doesn't
	// cut it short. standing is that case; an allow whose time is up doesn't stand.
	const standing = "(policy = 'allow' AND (policy_until IS NULL OR policy_until > @now) AND @until IS NOT NULL AND (policy_until IS NULL OR policy_until >= @until))"
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_tools SET policy = 'allow',
		policy_source = CASE WHEN `+standing+` THEN policy_source ELSE @source END,
		policy_at = CASE WHEN `+standing+` THEN policy_at ELSE @now END,
		policy_until = CASE WHEN `+standing+` THEN policy_until ELSE @until END,
		prev_def = CASE WHEN state = 'changed' THEN '' ELSE prev_def END,
		state = CASE WHEN state = 'changed' THEN 'seen' ELSE state END
		WHERE mcp_id = @mcp AND name = @name AND def_hash = @hash`,
		sql.Named("source", MCPPolicyApproval), sql.Named("now", now()), sql.Named("until", unixOrNil(until)),
		sql.Named("mcp", mcpID), sql.Named("name", name), sql.Named("hash", hash))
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
	_, err := s.db.ExecContext(ctx, `INSERT INTO mcp_calls (id, mcp_id, sandbox_id, chat_id, tool, args_hash, decided_by, status, approval_id, ms, at, edited)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, c.MCPID, c.SandboxID, c.ChatID, c.Tool, c.ArgsHash, c.DecidedBy, c.Status, c.ApprovalID, c.Ms, at, c.Edited)
	return err
}

// AddMCPLimitedCall records a call a limit refused: as one more on the row of the computer's
// refused calls of the tool in the same minute, where there is one, else a row of its own.
func (s *Store) AddMCPLimitedCall(ctx context.Context, c MCPCall) error {
	at := now()
	if !c.At.IsZero() {
		at = c.At.Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE mcp_calls SET count = count + 1, at = MAX(at, ?) WHERE rowid = (
		SELECT rowid FROM mcp_calls WHERE mcp_id = ? AND sandbox_id = ? AND tool = ? AND status = 'limited' AND at >= ?
		ORDER BY at DESC, rowid DESC LIMIT 1)`, at, c.MCPID, c.SandboxID, c.Tool, at-at%60)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	c.Status = "limited"
	return s.AddMCPCall(ctx, c)
}

// MCPCalls lists a server's newest calls first, at most limit.
func (s *Store) MCPCalls(ctx context.Context, mcpID string, limit int) ([]MCPCall, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, mcp_id, sandbox_id, chat_id, tool, args_hash, decided_by, status, approval_id, ms, at, count, edited
		FROM mcp_calls WHERE mcp_id = ? ORDER BY at DESC, rowid DESC LIMIT ?`, mcpID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPCall{}
	for rows.Next() {
		var c MCPCall
		var at int64
		if err := rows.Scan(&c.ID, &c.MCPID, &c.SandboxID, &c.ChatID, &c.Tool, &c.ArgsHash, &c.DecidedBy, &c.Status, &c.ApprovalID, &c.Ms, &at, &c.Count, &c.Edited); err != nil {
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
