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

// InUseError refuses to delete a record that others still reference. It is an
// ErrConflict with a readable message.
type InUseError struct{ msg string }

func (e InUseError) Error() string      { return e.msg }
func (InUseError) Is(target error) bool { return target == ErrConflict }

// --- providers ------------------------------------------------------------------------

// Provider is an environment's LLM access. API-key providers own a vault secret holding
// the key; the joined secret fields describe it without its value.
type Provider struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	Name          string    `json:"name"`
	Kind          string    `json:"kind" enum:"anthropic_api,openai_api,openai_compatible,claude_subscription,chatgpt_subscription,claude_terminal"`
	BaseURL       string    `json:"baseUrl,omitempty" doc:"openai_compatible only"`
	Model         string    `json:"model,omitempty" doc:"openai_compatible only: the endpoint's single model"`
	Images        bool      `json:"images,omitempty" doc:"openai_compatible only: the model takes images. The models of the other kinds all do."`
	ContextWindow int       `json:"contextWindow,omitempty" doc:"openai_compatible only: the models' context window in tokens; 0 when unknown, and then the agent can't compact a conversation or say how full it is"`
	SecretID      string    `json:"secretId,omitempty" doc:"The vault secret holding the key"`
	SecretName    string    `json:"secretName,omitempty"`
	Placeholder   string    `json:"placeholder,omitempty" doc:"What guests see instead of the key"`
	Hosts         []string  `json:"hosts,omitempty" doc:"Hosts the key is sent to"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

const providerSelect = `SELECT p.id, p.environment_id, p.name, p.kind, p.base_url, p.model, p.images, p.context_window, IFNULL(p.secret_id, ''),
	IFNULL(s.name, ''), IFNULL(s.placeholder, ''), IFNULL(s.hosts, ''), p.created_at, p.updated_at
	FROM providers p LEFT JOIN secrets s ON s.id = p.secret_id`

func scanProvider(row interface{ Scan(...any) error }) (Provider, error) {
	var p Provider
	var hosts string
	var created, updated int64
	err := row.Scan(&p.ID, &p.EnvironmentID, &p.Name, &p.Kind, &p.BaseURL, &p.Model, &p.Images, &p.ContextWindow, &p.SecretID,
		&p.SecretName, &p.Placeholder, &hosts, &created, &updated)
	if hosts != "" {
		p.Hosts = strings.Split(hosts, ",")
	}
	p.CreatedAt, p.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return p, err
}

// CreateProvider inserts p and, for API-key providers, its secret in one transaction.
// The caller seals the secret and picks both IDs.
func (s *Store) CreateProvider(ctx context.Context, p Provider, sec *Secret) (Provider, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	t := now()
	p.SecretID = ""
	if sec != nil {
		if err := insertSecret(ctx, tx, p.EnvironmentID, *sec, t); err != nil {
			return p, err
		}
		p.SecretID = sec.ID
	}
	if err := insertProvider(ctx, tx, p, t); err != nil {
		return p, err
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	return s.Provider(ctx, p.EnvironmentID, p.ID)
}

// insertSecret writes a sealed secret of environment envID.
func insertSecret(ctx context.Context, q execer, envID string, sec Secret, t int64) error {
	_, err := q.ExecContext(ctx, "INSERT INTO secrets ("+secretCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		sec.ID, envID, sec.Name, sec.Sealed, strings.Join(sec.Hosts, ","), sec.Placeholder, sec.Note, t, t)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("a secret named %q: %w", sec.Name, ErrExists)
	}
	return err
}

// insertProvider writes a provider row; its key, if any, must already be in the table.
func insertProvider(ctx context.Context, q execer, p Provider, t int64) error {
	_, err := q.ExecContext(ctx, "INSERT INTO providers (id, environment_id, name, kind, base_url, model, images, context_window, secret_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		p.ID, p.EnvironmentID, p.Name, p.Kind, p.BaseURL, p.Model, p.Images, p.ContextWindow, nullable(p.SecretID), t, t)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("a provider named %q: %w", p.Name, ErrExists)
	}
	return err
}

// AttachProviderSecret gives an API-key provider that has no key yet its key, in one
// transaction. A provider that has one is refused with ErrConflict: it is rotated instead.
func (s *Store) AttachProviderSecret(ctx context.Context, envID, id string, sec Secret) (Provider, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Provider{}, err
	}
	defer tx.Rollback()
	var secretID string
	err = tx.QueryRowContext(ctx, "SELECT IFNULL(secret_id, '') FROM providers WHERE environment_id = ? AND id = ?", envID, id).Scan(&secretID)
	if errors.Is(err, sql.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, err
	}
	if secretID != "" {
		return Provider{}, fmt.Errorf("the provider already has a key: %w", ErrConflict)
	}
	t := now()
	if err := insertSecret(ctx, tx, envID, sec, t); err != nil {
		return Provider{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE providers SET secret_id = ?, updated_at = ? WHERE environment_id = ? AND id = ?", sec.ID, t, envID, id); err != nil {
		return Provider{}, err
	}
	if err := tx.Commit(); err != nil {
		return Provider{}, err
	}
	return s.Provider(ctx, envID, id)
}

// DetachProviderSecret removes a provider's key: the provider keeps working without one, as
// a local model server does.
func (s *Store) DetachProviderSecret(ctx context.Context, envID, id string) (Provider, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Provider{}, err
	}
	defer tx.Rollback()
	var secretID string
	err = tx.QueryRowContext(ctx, "SELECT IFNULL(secret_id, '') FROM providers WHERE environment_id = ? AND id = ?", envID, id).Scan(&secretID)
	if errors.Is(err, sql.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, err
	}
	if secretID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE providers SET secret_id = NULL, updated_at = ? WHERE environment_id = ? AND id = ?", now(), envID, id); err != nil {
			return Provider{}, err
		}
		if err := deleteOwnedSecret(ctx, tx, envID, secretID); err != nil {
			return Provider{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Provider{}, err
	}
	return s.Provider(ctx, envID, id)
}

// ProviderUpdate changes a provider. Nil fields keep their values.
type ProviderUpdate struct {
	BaseURL *string
	Model   *string
	Images  *bool
	Context *int     // a new context window
	Sealed  []byte   // a new sealed key
	Hosts   []string // new hosts of the key
}

// UpdateProvider applies u to a provider and its secret in one transaction.
func (s *Store) UpdateProvider(ctx context.Context, envID, id string, u ProviderUpdate) (Provider, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Provider{}, err
	}
	defer tx.Rollback()
	p, err := scanProvider(tx.QueryRowContext(ctx, providerSelect+" WHERE p.environment_id = ? AND p.id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	t := now()
	if u.BaseURL != nil {
		p.BaseURL = *u.BaseURL
	}
	if u.Model != nil {
		p.Model = *u.Model
	}
	if u.Images != nil {
		p.Images = *u.Images
	}
	if u.Context != nil {
		p.ContextWindow = *u.Context
	}
	if _, err := tx.ExecContext(ctx, "UPDATE providers SET base_url = ?, model = ?, images = ?, context_window = ?, updated_at = ? WHERE id = ?",
		p.BaseURL, p.Model, p.Images, p.ContextWindow, t, id); err != nil {
		return p, err
	}
	if p.SecretID != "" && (u.Sealed != nil || u.Hosts != nil) {
		var value any
		if u.Sealed != nil {
			value = u.Sealed
		}
		hosts := strings.Join(p.Hosts, ",")
		if u.Hosts != nil {
			hosts = strings.Join(u.Hosts, ",")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE secrets SET value = COALESCE(?, value), hosts = ?, updated_at = ? WHERE environment_id = ? AND id = ?",
			value, hosts, t, envID, p.SecretID); err != nil {
			return p, err
		}
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	return s.Provider(ctx, envID, id)
}

// Provider returns one provider of an environment.
func (s *Store) Provider(ctx context.Context, envID, id string) (Provider, error) {
	p, err := scanProvider(s.db.QueryRowContext(ctx, providerSelect+" WHERE p.environment_id = ? AND p.id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// Providers lists the providers of an environment by name.
func (s *Store) Providers(ctx context.Context, envID string) ([]Provider, error) {
	rows, err := s.db.QueryContext(ctx, providerSelect+" WHERE p.environment_id = ? ORDER BY p.name", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Provider{}
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteProvider removes a provider and its secret. It refuses while a teammate uses it.
func (s *Store) DeleteProvider(ctx context.Context, envID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var secretID string
	err = tx.QueryRowContext(ctx, "SELECT IFNULL(secret_id, '') FROM providers WHERE environment_id = ? AND id = ?", envID, id).Scan(&secretID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if names, err := names(ctx, tx, `SELECT name FROM teammates WHERE environment_id = ?
		AND (provider_id = ? OR id IN (SELECT teammate_id FROM teammate_harnesses WHERE provider_id = ?)) ORDER BY name`, envID, id, id); err != nil {
		return err
	} else if len(names) > 0 {
		return InUseError{fmt.Sprintf("the provider is used by %s; change or delete them first", describeNames("teammate", names))}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM providers WHERE environment_id = ? AND id = ?", envID, id); err != nil {
		return err
	}
	if secretID != "" {
		if err := deleteOwnedSecret(ctx, tx, envID, secretID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SwitchToTerminal turns a Claude subscription whose sign-in Studio holds into one that signs
// in on the computer (teammates.KindClaudeTerminal): the provider keeps its ID, name and
// teammates, and its sign-in secret is deleted. ErrNotFound if there is no such provider.
func (s *Store) SwitchToTerminal(ctx context.Context, envID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var secretID string
	err = tx.QueryRowContext(ctx, "SELECT IFNULL(secret_id, '') FROM providers WHERE environment_id = ? AND id = ? AND kind = 'claude_subscription'", envID, id).Scan(&secretID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE providers SET kind = 'claude_terminal', secret_id = NULL, updated_at = ? WHERE environment_id = ? AND id = ?", now(), envID, id); err != nil {
		return err
	}
	if secretID != "" {
		if err := deleteOwnedSecret(ctx, tx, envID, secretID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SecretProvider returns the name of the provider that owns a secret, or "" if none does.
func (s *Store) SecretProvider(ctx context.Context, envID, secretID string) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, "SELECT name FROM providers WHERE environment_id = ? AND secret_id = ?", envID, secretID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// --- teammates -------------------------------------------------------------------------

// Teammate is a named agent identity of an environment.
type Teammate struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environmentId"`
	Name          string `json:"name"`
	Role          string `json:"role"`
	Avatar        string `json:"avatar" doc:"One emoji, sprite:<name> for a drawn sprite, shape:<name> for a generated shape, initials, or empty for a sprite picked from the name"`
	ApprovalScope string `json:"approvalScope" enum:"sandbox,teammate,environment" doc:"The scope the approval cards for this teammate's sandboxes preselect for new rules"`
	// ApprovalPattern is the host pattern level the teammate last chose, which its next card
	// preselects. It is kept by the policy, not edited.
	ApprovalPattern string `json:"-"`
	Soul            string `json:"soul" doc:"Personality and working rules, as markdown"`
	Harness         string `json:"harness" enum:"opencode,claude,codex"`
	ProviderID      string `json:"providerId" doc:"Empty while a copied teammate has no provider of its kind in this environment"`
	Model           string `json:"model" doc:"The default model: new chats, the terminal, check-ins and scheduled runs use it. Empty lets the harness pick"`
	// Models are offered in chats besides Model, which a chat switches to.
	Models []string `json:"models" doc:"The models also offered in chats, besides the default"`
	// Harnesses are what it also runs on, which a chat picks (On).
	Harnesses []TeammateHarness `json:"harnesses" doc:"What the teammate also runs on: each an agent with its provider and models, which a chat picks. Its own harness, provider and model stay the default, which the terminal, check-ins, scheduled runs and other teammates' questions use"`
	// Effort is how long its agents think (harness.Efforts); empty is the model's own default.
	Effort   string `json:"effort" enum:",low,medium,high,xhigh,max" doc:"How long its agents think before they answer; empty is the model's own default. A model without the level takes the nearest lower one it has"`
	GitName  string `json:"gitName"`
	GitEmail string `json:"gitEmail"`
	// UseHostGitIdentity commits as the user Studio runs as: their git config --global
	// identity, read when a session starts. GitName and GitEmail stay as the fallback.
	UseHostGitIdentity bool      `json:"useHostGitIdentity" doc:"Sessions commit with the git identity of the user Studio runs as; gitName and gitEmail are used when the host has none"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
	// SecurityLevel overrides the environment's network security level for this teammate's
	// sandboxes; empty means the environment's.
	SecurityLevel string `json:"securityLevel" enum:",locked,guarded,assisted,open" doc:"The network security level of this teammate's sandboxes; empty means the environment's"`
	// BrowserStealth runs the teammate's browser in stealth mode (docs/browser.md#stealth-mode).
	BrowserStealth bool `json:"browserStealth" doc:"The teammate's browser runs in stealth mode: a desktop Chrome user agent, no automation flag, a desktop screen and human pointer movement"`
	// BrowserSharePages tells the teammate's agents, after the user hands the browser back,
	// which pages it was on while the user drove (docs/browser.md).
	BrowserSharePages bool `json:"browserSharePages" doc:"After the user hands the browser back, agents hear which pages it was on while the user drove"`
	// BrowserOwnTab lets the teammate's agents open a tab of their own: a throwaway session
	// that starts with a copy of the profile's logins, also while the user drives the browser
	// (docs/browser.md#tabs-of-their-own).
	BrowserOwnTab bool `json:"browserOwnTab" doc:"Agents may open a tab of their own with a copy of the browser's logins, also while the user drives it"`
	// BrowserOwnLocalhost lets the teammate's agents click and type on their own computer's
	// localhost without asking (docs/browser.md#localhost).
	BrowserOwnLocalhost bool `json:"browserOwnLocalhost" doc:"Agents click, fill, type, press and select on their own computer's localhost without asking: a page at a port Studio forwarded from the computer that drives the browser"`
	// BrowserWebGPU runs the teammate's browser with WebGPU on a software adapter
	// (docs/browser.md#webgpu).
	BrowserWebGPU bool `json:"browserWebgpu" doc:"The teammate's browser has WebGPU, computed in software on the CPU"`
	// MemoryLearn extracts facts from the teammate's chats and sessions into its memory.
	MemoryLearn bool `json:"memoryLearn" doc:"Facts are learned from the teammate's chats and sessions; off, its memory only grows by facts it saves itself or you add"`
	// MemoryDream consolidates the teammate's memory every night and after many new facts.
	MemoryDream bool `json:"memoryDream" doc:"The teammate's memory is consolidated every night and after 25 new facts; Dream now works either way"`
	// StudioRepo keeps a git repository for the teammate, cloned at ~/studio in its computers
	// (docs/design/studio-repository.md). Phase 0: nothing reads its files yet.
	StudioRepo bool `json:"studioRepo" doc:"The teammate has a Studio repository, cloned at ~/studio when its computers start (experimental)"`
	// MemoryStorage is where the teammate's memory lives: the database, or the memory/ files
	// of its Studio repository (docs/design/studio-repository.md#memory-as-files).
	MemoryStorage string `json:"memoryStorage" enum:"database,repository" doc:"Where the teammate's memory lives: the database, or the memory/ files of its Studio repository"`
	// SettingsStorage is where the teammate's settings live: the database, or soul.md,
	// teammate.yaml, tasks/ and network/rules.yaml in its Studio repository
	// (docs/design/studio-repository.md#settings-as-files).
	SettingsStorage string `json:"settingsStorage" enum:"database,repository" doc:"Where the teammate's settings live: the database, or the files of its Studio repository (soul.md, teammate.yaml, tasks/, network/rules.yaml), which Studio applies as they change on main"`
	// AlwaysApproveTasks lets the teammate change the title and brief of a task the user made
	// without a proposal, where its settings live in its Studio repository: each change is still
	// recorded, as an approved proposal (docs/design/studio-repository.md#the-users-tasks).
	AlwaysApproveTasks bool `json:"alwaysApproveTasks" doc:"Where its settings live in its Studio repository: the teammate's changes to the title and brief of tasks you made land without asking you, each still recorded in the activity; off, each is a proposal you approve"`
	// OnItsOwn is how far the teammate's agents go without the user (internal/nextstep).
	OnItsOwn string `json:"onItsOwn" enum:",suggests,acts" doc:"What its agents may do without you: empty, nothing on their own; suggests, propose their next step, which you apply; acts, start it themselves, up to ownTurns a day, and what no rule allows while nobody is there is refused at once"`
	// OwnTurns is how many such steps it starts in a day at acts; more are proposed.
	OwnTurns int `json:"ownTurns" doc:"At acts: how many next steps it starts by itself in a day; the ones after it are proposed"`
	// Heartbeat is the check-in schedule; nil while it is off.
	Heartbeat *Heartbeat `json:"heartbeat,omitempty"`
	// HeartbeatAt is the last check-in of any outcome, which the schedule counts from.
	HeartbeatAt time.Time `json:"-"`
	// HeartbeatChatID is the thread the check-ins continue, for check-ins whose thread is same;
	// empty until the first check-in opens it, and once the chat is deleted.
	HeartbeatChatID string `json:"-"`
}

// teammateCols selects a teammate; provider_id reads as "" for a teammate without a provider.
const teammateCols = "id, environment_id, name, role, avatar, approval_scope, approval_pattern, soul, harness, IFNULL(provider_id, ''), model, models, git_name, git_email, created_at, updated_at, security_level, heartbeat_every, heartbeat_from, heartbeat_to, heartbeat_model, heartbeat_at, heartbeat_thread, heartbeat_quiet, IFNULL(heartbeat_chat_id, ''), browser_stealth, browser_share_pages, browser_own_tab, browser_own_localhost, browser_webgpu, use_host_git_identity, memory_learn, memory_dream, studio_repo, memory_storage, settings_storage, always_approve_tasks, effort, on_its_own, own_turns, " + harnessesJSON

func scanTeammate(row interface{ Scan(...any) error }) (Teammate, error) {
	var p Teammate
	var created, updated, beat int64
	var every, from, to int
	var models, harnesses, beatModel, beatThread string
	var beatQuiet bool
	err := row.Scan(&p.ID, &p.EnvironmentID, &p.Name, &p.Role, &p.Avatar, &p.ApprovalScope, &p.ApprovalPattern, &p.Soul, &p.Harness, &p.ProviderID, &p.Model, &models, &p.GitName, &p.GitEmail, &created, &updated, &p.SecurityLevel, &every, &from, &to, &beatModel, &beat, &beatThread, &beatQuiet, &p.HeartbeatChatID, &p.BrowserStealth, &p.BrowserSharePages, &p.BrowserOwnTab, &p.BrowserOwnLocalhost, &p.BrowserWebGPU, &p.UseHostGitIdentity, &p.MemoryLearn, &p.MemoryDream, &p.StudioRepo, &p.MemoryStorage, &p.SettingsStorage, &p.AlwaysApproveTasks, &p.Effort, &p.OnItsOwn, &p.OwnTurns, &harnesses)
	p.Models = []string{}
	if err == nil {
		err = json.Unmarshal([]byte(models), &p.Models)
	}
	p.Harnesses = []TeammateHarness{}
	if err == nil {
		err = json.Unmarshal([]byte(harnesses), &p.Harnesses)
	}
	if every > 0 {
		p.Heartbeat = &Heartbeat{EveryHours: every, FromHour: from, ToHour: to, Model: beatModel, Thread: beatThread, Quiet: beatQuiet}
	}
	p.CreatedAt, p.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	p.HeartbeatAt = time.Unix(beat, 0)
	return p, err
}

func teammateExists(err error, name string) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("a teammate named %q: %w", name, ErrExists)
	}
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY") {
		return fmt.Errorf("provider: %w", ErrNotFound)
	}
	return err
}

// CreateTeammate inserts p, assigning its times and, if it has none, its ID. Its provider
// must be in the same environment.
func (s *Store) CreateTeammate(ctx context.Context, p Teammate) (Teammate, error) {
	t := now()
	if p.ID == "" {
		p.ID = NewID()
	}
	if p.ApprovalScope == "" {
		p.ApprovalScope = "environment"
	}
	p.OwnTurns = ownTurns(p)
	p.CreatedAt, p.UpdatedAt = time.Unix(t, 0), time.Unix(t, 0)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if err := teammateExists(insertTeammate(ctx, tx, p, t), p.Name); err != nil {
		return p, err
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	return s.Teammate(ctx, p.EnvironmentID, p.ID)
}

// insertTeammate writes a teammate row, with a NULL provider when it has none, and what it also
// runs on.
func insertTeammate(ctx context.Context, q execQueryRower, p Teammate, t int64) error {
	_, err := q.ExecContext(ctx, `INSERT INTO teammates (id, environment_id, name, role, avatar, approval_scope, approval_pattern, soul, harness,
		provider_id, model, models, effort, git_name, git_email, use_host_git_identity, on_its_own, own_turns, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.EnvironmentID, p.Name, p.Role, p.Avatar, p.ApprovalScope, p.ApprovalPattern, p.Soul, p.Harness, nullable(p.ProviderID), p.Model, modelsJSON(p.Models), p.Effort, p.GitName, p.GitEmail, p.UseHostGitIdentity, p.OnItsOwn, ownTurns(p), t, t)
	if err != nil {
		return err
	}
	return setHarnesses(ctx, q, p.ID, p.Harnesses)
}

// ownTurns is how many steps of its own a new teammate starts in a day.
func ownTurns(p Teammate) int {
	if p.OwnTurns <= 0 {
		return DefaultOwnTurns
	}
	return p.OwnTurns
}

// modelsJSON is a teammate's models as the models column keeps them.
func modelsJSON(models []string) string {
	if len(models) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(models)
	return string(b)
}

// Offers says whether the teammate offers model in chats: its default or one of its models.
func (p Teammate) Offers(model string) bool {
	return model == p.Model || slices.Contains(p.Models, model)
}

// SetTeammateBrowserStealth turns stealth mode of the teammate's browser on or off. The
// browser picks it up with its next command.
func (s *Store) SetTeammateBrowserStealth(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET browser_stealth = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateBrowserWebGPU turns WebGPU in the teammate's browser on or off. The browser
// picks it up with its next command.
func (s *Store) SetTeammateBrowserWebGPU(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET browser_webgpu = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateStudioRepo turns the teammate's Studio repository on or off. Off keeps the
// repository on the host; its computers keep their clones.
func (s *Store) SetTeammateStudioRepo(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET studio_repo = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// Memory storages of a teammate; its settings take the same two.
const (
	MemoryInDatabase   = "database"
	MemoryInRepository = "repository"
)

// Settings storages of a teammate.
const (
	SettingsInDatabase   = "database"
	SettingsInRepository = "repository"
)

// SetTeammateMemoryStorage records where the teammate's memory lives. Moving it is
// internal/memrepo's: this only flips the column.
func (s *Store) SetTeammateMemoryStorage(ctx context.Context, envID, id, storage string) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET memory_storage = ?, updated_at = ? WHERE environment_id = ? AND id = ?", storage, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateSettingsStorage records where the teammate's settings live. Moving them is
// internal/configrepo's: this only flips the column.
func (s *Store) SetTeammateSettingsStorage(ctx context.Context, envID, id, storage string) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET settings_storage = ?, updated_at = ? WHERE environment_id = ? AND id = ?", storage, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateRepoSettings writes the settings a teammate's repository keeps (soul.md and
// teammate.yaml, studiorepo.Settings) from p, as they landed on main.
func (s *Store) SetTeammateRepoSettings(ctx context.Context, p Teammate) (Teammate, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Teammate{}, err
	}
	defer tx.Rollback()
	if err := endFallbackFor(ctx, tx, p); err != nil {
		return Teammate{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE teammates SET role = ?, soul = ?, model = ?, models = ?, security_level = ?, browser_stealth = ?,
		browser_share_pages = ?, browser_own_tab = ?, browser_own_localhost = ?, browser_webgpu = ?, memory_learn = ?, memory_dream = ?, git_name = ?, git_email = ?,
		use_host_git_identity = ?, always_approve_tasks = ?, effort = ?, on_its_own = ?, updated_at = ? WHERE environment_id = ? AND id = ?`,
		p.Role, p.Soul, p.Model, modelsJSON(p.Models), p.SecurityLevel, p.BrowserStealth, p.BrowserSharePages, p.BrowserOwnTab, p.BrowserOwnLocalhost, p.BrowserWebGPU,
		p.MemoryLearn, p.MemoryDream, p.GitName, p.GitEmail, p.UseHostGitIdentity, p.AlwaysApproveTasks, p.Effort, p.OnItsOwn, now(), p.EnvironmentID, p.ID)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return Teammate{}, err
	}
	return s.Teammate(ctx, p.EnvironmentID, p.ID)
}

// SetTeammateMemory sets what the teammate's memory does on its own; a nil switch stays.
func (s *Store) SetTeammateMemory(ctx context.Context, envID, id string, learn, dream *bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE teammates SET memory_learn = COALESCE(?, memory_learn), memory_dream = COALESCE(?, memory_dream),
		updated_at = ? WHERE environment_id = ? AND id = ?`, learn, dream, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateBrowserSharePages sets whether the teammate's agents hear, after a handback,
// which pages the browser was on while the user drove.
func (s *Store) SetTeammateBrowserSharePages(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET browser_share_pages = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateBrowserOwnTab sets whether the teammate's agents may open a tab of their own with
// a copy of the browser's logins.
func (s *Store) SetTeammateBrowserOwnTab(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET browser_own_tab = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateAlwaysApproveTasks sets whether the teammate's changes to the title and brief of
// the user's tasks land without a proposal.
func (s *Store) SetTeammateAlwaysApproveTasks(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET always_approve_tasks = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateOnItsOwn sets how far the teammate's agents go without the user (OwnOff, OwnSuggests
// or OwnActs), and how many steps of its own it starts in a day; a nil one stays.
func (s *Store) SetTeammateOnItsOwn(ctx context.Context, envID, id string, level *string, turns *int) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE teammates SET on_its_own = COALESCE(?, on_its_own), own_turns = COALESCE(?, own_turns),
		updated_at = ? WHERE environment_id = ? AND id = ?`, level, turns, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateEffort sets how long the teammate's agents think; "" leaves it to the model.
func (s *Store) SetTeammateEffort(ctx context.Context, envID, id, effort string) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET effort = ?, updated_at = ? WHERE environment_id = ? AND id = ?", effort, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateBrowserOwnLocalhost sets whether the teammate's agents click and type on their
// own computer's localhost without asking.
func (s *Store) SetTeammateBrowserOwnLocalhost(ctx context.Context, envID, id string, on bool) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET browser_own_localhost = ?, updated_at = ? WHERE environment_id = ? AND id = ?", on, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetTeammateSecurityLevel sets a teammate's security level override; "" hands the teammate back
// to the environment's level.
func (s *Store) SetTeammateSecurityLevel(ctx context.Context, envID, id, level string) (Teammate, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE teammates SET security_level = ?, updated_at = ? WHERE environment_id = ? AND id = ?", level, now(), envID, id)
	if err != nil {
		return Teammate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Teammate{}, ErrNotFound
	}
	return s.Teammate(ctx, envID, id)
}

// SetApprovalPattern remembers the host pattern level a teammate's approval was decided with.
func (s *Store) SetApprovalPattern(ctx context.Context, envID, id, level string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE teammates SET approval_pattern = ? WHERE environment_id = ? AND id = ?", level, envID, id)
	return err
}

// UpdateTeammate replaces the editable fields of a teammate. Nil Harnesses stay as they are.
func (s *Store) UpdateTeammate(ctx context.Context, p Teammate) (Teammate, error) {
	if p.ApprovalScope == "" {
		p.ApprovalScope = "environment"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if err := endFallbackFor(ctx, tx, p); err != nil {
		return p, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE teammates SET name = ?, role = ?, avatar = ?, approval_scope = ?, soul = ?, harness = ?, provider_id = ?, model = ?, models = ?,
		git_name = ?, git_email = ?, use_host_git_identity = ?, updated_at = ? WHERE environment_id = ? AND id = ?`,
		p.Name, p.Role, p.Avatar, p.ApprovalScope, p.Soul, p.Harness, nullable(p.ProviderID), p.Model, modelsJSON(p.Models), p.GitName, p.GitEmail, p.UseHostGitIdentity, now(), p.EnvironmentID, p.ID)
	if err := teammateExists(err, p.Name); err != nil {
		return p, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return p, ErrNotFound
	}
	if p.Harnesses != nil {
		if err := setHarnesses(ctx, tx, p.ID, p.Harnesses); err != nil {
			return p, teammateExists(err, p.Name)
		}
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	return s.Teammate(ctx, p.EnvironmentID, p.ID)
}

// ApproveTeammateSoul saves a teammate's soul as the user approved it from a proposal, with the
// approval moved to approved and its payload replaced, in one transaction: the soul changes only
// while the approval is pending, and an approval isn't marked approved for a soul that wasn't
// saved. Only the soul changes, so an edit of the teammate's other fields isn't undone. It
// returns ErrNotFound if the approval isn't pending or the teammate is gone.
func (s *Store) ApproveTeammateSoul(ctx context.Context, envID, approvalID, teammateID, soul string, payload []byte) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := decideApprovalPayloadTx(ctx, tx, envID, approvalID, StatusApproved, payload); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "UPDATE teammates SET soul = ?, updated_at = ? WHERE environment_id = ? AND id = ?", soul, now(), envID, teammateID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// Teammate returns one teammate of an environment.
func (s *Store) Teammate(ctx context.Context, envID, id string) (Teammate, error) {
	p, err := scanTeammate(s.db.QueryRowContext(ctx, "SELECT "+teammateCols+" FROM teammates WHERE environment_id = ? AND id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// Teammates lists the teammates of an environment by name.
func (s *Store) Teammates(ctx context.Context, envID string) ([]Teammate, error) {
	return s.teammates(ctx, "SELECT "+teammateCols+" FROM teammates WHERE environment_id = ? ORDER BY name", envID)
}

// HeartbeatTeammates lists the teammates of every environment whose check-in schedule is on.
func (s *Store) HeartbeatTeammates(ctx context.Context) ([]Teammate, error) {
	return s.teammates(ctx, "SELECT "+teammateCols+" FROM teammates WHERE heartbeat_every > 0 ORDER BY environment_id, name")
}

func (s *Store) teammates(ctx context.Context, query string, args ...any) ([]Teammate, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Teammate{}
	for rows.Next() {
		p, err := scanTeammate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteTeammate removes a teammate and the rules scoped to it. It refuses while the
// teammate owns sandboxes.
func (s *Store) DeleteTeammate(ctx context.Context, envID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if names, err := names(ctx, tx, "SELECT name FROM sandboxes WHERE environment_id = ? AND teammate_id = ? ORDER BY name", envID, id); err != nil {
		return err
	} else if len(names) > 0 {
		return InUseError{fmt.Sprintf("the teammate owns %s; delete them first", describeNames("sandbox", names))}
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM teammates WHERE environment_id = ? AND id = ?", envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM settings_repo_applied WHERE environment_id = ? AND teammate_id = ?", envID, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SandboxTeammates maps the sandboxes of an environment that a teammate owns to it.
func (s *Store) SandboxTeammates(ctx context.Context, envID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, teammate_id FROM sandboxes WHERE environment_id = ? AND teammate_id IS NOT NULL", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var sb, p string
		if err := rows.Scan(&sb, &p); err != nil {
			return nil, err
		}
		out[sb] = p
	}
	return out, rows.Err()
}

func names(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// describeNames reads "teammate Ada" or "3 teammates (Ada, Bob, Cy)".
func describeNames(noun string, names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("%s %q", noun, names[0])
	}
	plural := noun + "s"
	if strings.HasSuffix(noun, "x") {
		plural = noun + "es"
	}
	shown := names
	if len(shown) > 5 {
		shown = shown[:5]
	}
	list := strings.Join(shown, ", ")
	if len(names) > len(shown) {
		list += ", …"
	}
	return fmt.Sprintf("%d %s (%s)", len(names), plural, list)
}
