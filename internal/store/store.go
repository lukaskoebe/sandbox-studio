// Package store is the SQLite catalog. Every query that touches environment-owned
// data takes an environment ID, so rows can never leak across environments.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// migrationFS is the migrations Open applies; tests replace it with a few small ones.
var migrationFS fs.FS = migrations

// ErrNotFound is returned when a row does not exist in the given environment.
var ErrNotFound = errors.New("not found")

// ErrExists is returned when a name is already taken.
var ErrExists = errors.New("already exists")

// ErrNewerSchema is returned by Open for a database that a newer Studio has migrated: this
// binary doesn't know its tables, so it would misread or damage them.
var ErrNewerSchema = errors.New("the database is from a newer version of Studio")

// Store wraps the catalog database.
type Store struct {
	db                  *sql.DB
	buildWorkerLockPath string
	buildWorkerMu       sync.Mutex
	spansMu             sync.Mutex // serializes SyncSessionSpans
}

// Open opens (and migrates) the database at path. Use ":memory:" in tests.
func Open(ctx context.Context, path string) (*Store, error) {
	return open(ctx, path, nil)
}

// testPragmas are added to a file database's connection; the tests of the copies turn off
// syncing with them, which a busy disk makes slow.
var testPragmas string

func open(ctx context.Context, path string, b *Backups) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)" + testPragmas
	if path == ":memory:" {
		dsn = "file::memory:?_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(ctx, path, b); err != nil {
		db.Close()
		return nil, err
	}
	s.buildWorkerLockPath, err = buildWorkerLockPath(ctx, db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("resolve build worker lock path: %w", err)
	}
	return s, nil
}

// SchemaFits reports whether this binary can open the database at path, reading it only: an
// error wrapping ErrNewerSchema means a newer Studio migrated it, and names the copy in the
// folder backups (Backups.Dir) to go back to. A database that doesn't exist yet fits.
func SchemaFits(ctx context.Context, path, backups string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	var current int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	if current > len(names) {
		return newerSchema(current, len(names), backups, path)
	}
	return nil
}

// DB is the catalog connection, for packages that keep their own tables in it (memory).
func (s *Store) DB() *sql.DB { return s.db }

// Backup writes a consistent copy of the database to path, which must not exist (VACUUM INTO).
func (s *Store) Backup(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// Close closes the database without releasing an outstanding build worker lease.
func (s *Store) Close() error { return s.db.Close() }

// migrate applies the pending migrations. With b, it copies a database an older Studio made
// first, and the errors about the schema name the copy to go back to.
func (s *Store) migrate(ctx context.Context, path string, b *Backups) error {
	if b == nil || path == ":memory:" {
		return s.migrateTo(ctx, 0)
	}
	var current int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	known, err := migrationCount()
	if err != nil {
		return err
	}
	if current > known {
		return newerSchema(current, known, b.Dir, path)
	}
	// A new database has nothing to keep. One that an earlier start left partly migrated, as
	// each migration commits on its own, keeps the copy from before that start (upgradeMarker):
	// a copy of it now would be at a schema no released Studio knows.
	var backup string
	if current > 0 && current < known {
		if backup = earlierBackup(b.Dir, current, known); backup != "" {
			if b.Log != nil {
				b.Log.Info("the database was partly upgraded before; keeping the copy from before that", "copy", backup, "schema", current, "to", known)
			}
		} else if backup, err = s.backUp(ctx, b, current, known); err != nil {
			return fmt.Errorf("back up the database before upgrading it: %w", err)
		} else if b.Log != nil {
			b.Log.Info("backed up the database before upgrading it", "copy", backup, "schema", current, "to", known)
		}
	}
	if backup == "" {
		return s.migrateTo(ctx, 0)
	}
	markUpgrading(b.Dir, backup)
	if err := s.migrateTo(ctx, 0); err != nil {
		return fmt.Errorf("%w. %s", err, restoreHint(backup, path))
	}
	markUpgrading(b.Dir, "")
	return nil
}

// newerSchema is the error for a database at schema current, which a binary knowing schema
// known can't open; it names the copy in dir to go back to, if there is one.
func newerSchema(current, known int, dir, path string) error {
	err := fmt.Errorf("%w (schema %d; this one knows %d): run that version, or restore a backup of the database from before it", ErrNewerSchema, current, known)
	if backup := backupFor(dir, known); backup != "" {
		err = fmt.Errorf("%w. %s", err, restoreHint(backup, path))
	}
	return err
}

// migrateTo applies the migrations up to version last, or all of them if last is 0. Each
// runs in its own transaction with foreign keys off, as SQLite's ALTER TABLE procedure
// asks, so a table can be rebuilt without cascading deletes; the keys are checked before
// the commit.
func (s *Store) migrateTo(ctx context.Context, last int) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var current int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	if current > len(names) {
		return newerSchema(current, len(names), "", "")
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	err = applyMigrations(ctx, conn, names, current, last)
	// The connection goes back to the pool; Open closes the database if this fails.
	_, onErr := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON")
	return errors.Join(err, onErr)
}

func applyMigrations(ctx context.Context, conn *sql.Conn, names []string, current, last int) error {
	for i, name := range names {
		version := i + 1
		if version <= current || (last > 0 && version > last) {
			continue
		}
		body, err := fs.ReadFile(migrationFS, name)
		if err != nil {
			return err
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if err := foreignKeyCheck(ctx, tx); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// foreignKeyCheck fails if any row breaks a foreign key.
func foreignKeyCheck(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var fk int
		if err := rows.Scan(&table, &rowid, &parent, &fk); err != nil {
			return err
		}
		return fmt.Errorf("row %d of %s breaks its foreign key to %s", rowid.Int64, table, parent)
	}
	return rows.Err()
}

// NewID returns a short, lowercase, URL- and filename-safe random ID.
func NewID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return strings.ToLower(strings.TrimRight(base32.StdEncoding.EncodeToString(b), "="))
}

func now() int64 { return time.Now().Unix() }

// --- environments ---------------------------------------------------------------------

// Environment is an isolated set of teammates, sandboxes, rules, secrets and memory.
type Environment struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	// BlockTrackers: the browser VMs' requests to the tracker list are denied (docs/network.md).
	BlockTrackers bool `json:"blockTrackers"`
	// SecurityLevel decides what happens to a request no rule covers (docs/network.md).
	SecurityLevel string `json:"securityLevel" enum:"locked,guarded,assisted,open" doc:"What happens when no rule matches: locked asks, guarded allows the curated list and asks, assisted also asks an AI reviewer, open allows public addresses"`
	// CuratedOff lists the curated list entries the environment turned off.
	CuratedOff []string `json:"curatedOff" doc:"IDs of the curated list entries turned off in this environment"`
	// Unknown is what becomes of a request that nothing has answered, of any kind
	// (docs/approvals.md#nobody-to-ask): UnknownAsk or UnknownDeny.
	Unknown string `json:"unknown" enum:"ask,deny" doc:"What happens to a request that no standing answer, level or reviewer decides: ask holds the action and asks you; deny records the request and fails the action at once, for an environment nobody watches"`
	// SettingsStorage is where the environment's settings live: SettingsInDatabase, or
	// SettingsInRepository, its own repository (docs/design/studio-repository.md#phase-5).
	SettingsStorage string `json:"settingsStorage" enum:"database,repository" doc:"Where the environment's settings live: database, or repository, the environment's own repository whose files Studio applies (an experiment)"`
}

// What an environment does with a request nothing has answered.
const (
	UnknownAsk  = "ask"
	UnknownDeny = "deny"
)

// environmentCols selects an environment; scanEnvironment reads them in this order.
const environmentCols = "id, name, created_at, block_trackers, security_level, curated_off, unknown, settings_storage"

func scanEnvironment(row interface{ Scan(...any) error }) (Environment, error) {
	var e Environment
	var created int64
	var off string
	if err := row.Scan(&e.ID, &e.Name, &created, &e.BlockTrackers, &e.SecurityLevel, &off, &e.Unknown, &e.SettingsStorage); err != nil {
		return e, err
	}
	e.CreatedAt = time.Unix(created, 0)
	e.CuratedOff = []string{}
	return e, json.Unmarshal([]byte(off), &e.CuratedOff)
}

// CreateEnvironment inserts an environment, which starts at the guarded level.
func (s *Store) CreateEnvironment(ctx context.Context, name string) (Environment, error) {
	e := Environment{ID: NewID(), Name: name, CreatedAt: time.Unix(now(), 0), BlockTrackers: true, SecurityLevel: LevelGuarded, CuratedOff: []string{}, Unknown: UnknownAsk,
		SettingsStorage: SettingsInDatabase}
	_, err := s.db.ExecContext(ctx, "INSERT INTO environments (id, name, created_at, security_level) VALUES (?, ?, ?, ?)", e.ID, e.Name, e.CreatedAt.Unix(), e.SecurityLevel)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return e, fmt.Errorf("an environment named %q: %w", name, ErrExists)
	}
	return e, err
}

// RenameEnvironment gives an environment a new name. Names are unique.
func (s *Store) RenameEnvironment(ctx context.Context, id, name string) (Environment, error) {
	res, err := s.db.ExecContext(ctx, "UPDATE environments SET name = ? WHERE id = ?", name, id)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return Environment{}, fmt.Errorf("an environment named %q: %w", name, ErrExists)
	}
	if err != nil {
		return Environment{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Environment{}, ErrNotFound
	}
	return s.Environment(ctx, id)
}

// DeleteEnvironment removes an environment and everything recorded for it. The caller has
// removed its VMs and template images first. Most tables cascade from the environment, but
// templates and build jobs restrict it, and sandboxes, teammates, providers, secrets and
// forges point at each other without cascading, so the rows go in an order that leaves no
// restricted reference behind, with the other checks deferred to the commit.
func (s *Store) DeleteEnvironment(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM rebases WHERE environment_id = ?",
		"DELETE FROM sandboxes WHERE environment_id = ?",
		"DELETE FROM build_jobs WHERE environment_id = ?",
		"DELETE FROM templates WHERE environment_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM environments WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// Environments lists environments by creation time.
func (s *Store) Environments(ctx context.Context) ([]Environment, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+environmentCols+" FROM environments ORDER BY created_at, name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Environment{}
	for rows.Next() {
		e, err := scanEnvironment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Environment returns one environment.
func (s *Store) Environment(ctx context.Context, id string) (Environment, error) {
	e, err := scanEnvironment(s.db.QueryRowContext(ctx, "SELECT "+environmentCols+" FROM environments WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// --- sandboxes ------------------------------------------------------------------------

// Sandbox is the catalog record of a sandbox; runtime state lives in microsandbox.
type Sandbox struct {
	ID            string `json:"id"`
	EnvironmentID string `json:"environmentId"`
	BuildJobID    string `json:"-"`
	TemplateID    string `json:"templateId,omitempty"`
	TeammateID    string `json:"teammateId,omitempty" doc:"The teammate that owns the sandbox; empty for unowned sandboxes"`
	Name          string `json:"name"`
	Generation    int    `json:"generation"`
	CPUs          int    `json:"cpus"`
	MemoryMiB     int    `json:"memoryMiB"`
	MaxMemoryMiB  int    `json:"maxMemoryMiB"`
	// LiveCPUs and LiveMemoryMiB are what the running VM has while a resize waits for its next
	// start, which CPUs and MemoryMiB are; 0 when the VM has those.
	LiveCPUs      int `json:"liveCpus,omitempty" doc:"The CPUs the running VM has while a change waits for its next start; absent when it has cpus"`
	LiveMemoryMiB int `json:"liveMemoryMiB,omitempty" doc:"The memory the running VM has while a change waits for its next start; absent when it has memoryMiB"`
	WorkspaceMiB  int `json:"workspaceMiB"`
	DockerMiB     int `json:"dockerMiB"`
	HomeMiB       int `json:"homeMiB,omitempty" doc:"The size of the home disk at /home/agent; absent for a sandbox whose home is on its root disk, as with a template built before home disks"`
	RootMiB       int `json:"rootMiB,omitempty" doc:"The size of the root disk at /, which holds the system and what is installed there; absent for the 4096 it is made with, until it is enlarged"`
	// NestedVirt lets the VM run VMs of its own. msb sets it when it makes the VM, so only a
	// rebase changes it.
	NestedVirt bool      `json:"nestedVirt,omitempty" doc:"The VM can run VMs of its own (nested virtualization); changed by a rebase"`
	CreatedAt  time.Time `json:"createdAt"`
	DNSPort    int       `json:"-"` // loopback port of the sandbox's Studio resolver
	// Kind is empty for ordinary sandboxes, SandboxKindBrowser for a teammate's browser VM,
	// SandboxKindMCPBroker for an MCP server's broker VM (broker.go) and a system kind
	// (system.go) for the VMs of subscription logins. Studio drives those and never shows them
	// as sandboxes.
	Kind string `json:"-"`
	// ForkedFromID is the sandbox this one was forked from, at ForkedFromGeneration, at
	// ForkedAt; empty for sandboxes that weren't forked. There is no foreign key: the source
	// may be deleted, and its delete event keeps its name.
	ForkedFromID         string    `json:"-"`
	ForkedFromGeneration int       `json:"-"`
	ForkedAt             time.Time `json:"-"`
	// StartedAt is when the VM last started, nil before its first start after the column
	// was added. It stays after a stop: show it only while the sandbox runs.
	StartedAt *time.Time `json:"startedAt,omitempty"`
	// BaseImage is the OCI reference of the base the VM was made from: its template's base, or
	// the default image. BaseVersion is the Studio release that brought it, empty when unknown.
	// Both are empty for sandboxes whose base isn't known yet.
	BaseImage   string `json:"-"`
	BaseVersion string `json:"-"`
	// ForkDefaults makes the sandbox a base, a prepared sandbox new ones start from
	// (docs/sandboxes.md). A fork doesn't inherit it.
	ForkDefaults *ForkDefaults `json:"forkDefaults,omitempty" doc:"Set on a base: what its forks take unless a fork says otherwise"`
}

// ForkDefaults is what forks of a base do beyond copying the workspace and the home.
type ForkDefaults struct {
	Docker bool `json:"docker" doc:"Copy Docker's images, containers and volumes, which needs the base stopped"`
	Tools  bool `json:"tools" doc:"Copy the tools installed with mise use and the global mise config"`
	Script bool `json:"script" doc:"Run ~/.config/studio/on-fork.sh in a terminal of the fork once it is up"`
}

// SandboxKindBrowser marks a teammate's browser VM (internal/browser).
const SandboxKindBrowser = "browser"

const sandboxCols = "id, environment_id, IFNULL(build_job_id, ''), IFNULL(template_id, ''), name, generation, cpus, memory_mib, max_memory_mib, workspace_mib, docker_mib, created_at, dns_port, IFNULL(teammate_id, ''), kind, IFNULL(forked_from_sandbox_id, ''), IFNULL(forked_from_generation, 0), IFNULL(forked_at, 0), IFNULL(started_at, 0), live_cpus, live_memory_mib, base_image, base_version, home_mib, IFNULL(fork_defaults, ''), nested_virt, root_mib"

// firstDNSPort is where per-sandbox resolver ports start; each sandbox takes the lowest port no
// other sandbox has and nothing on the host listens on.
const firstDNSPort = 17100

func scanSandbox(row interface{ Scan(...any) error }) (Sandbox, error) {
	var sb Sandbox
	var created, forkedAt, startedAt int64
	var forkDefaults string
	err := row.Scan(&sb.ID, &sb.EnvironmentID, &sb.BuildJobID, &sb.TemplateID, &sb.Name, &sb.Generation, &sb.CPUs, &sb.MemoryMiB, &sb.MaxMemoryMiB, &sb.WorkspaceMiB, &sb.DockerMiB, &created, &sb.DNSPort, &sb.TeammateID, &sb.Kind,
		&sb.ForkedFromID, &sb.ForkedFromGeneration, &forkedAt, &startedAt, &sb.LiveCPUs, &sb.LiveMemoryMiB, &sb.BaseImage, &sb.BaseVersion, &sb.HomeMiB, &forkDefaults, &sb.NestedVirt, &sb.RootMiB)
	if err == nil && forkDefaults != "" {
		sb.ForkDefaults = new(ForkDefaults)
		err = json.Unmarshal([]byte(forkDefaults), sb.ForkDefaults)
	}
	sb.CreatedAt = time.Unix(created, 0)
	if forkedAt != 0 {
		sb.ForkedAt = time.Unix(forkedAt, 0)
	}
	if startedAt != 0 {
		started := time.Unix(startedAt, 0)
		sb.StartedAt = &started
	}
	return sb, err
}

// CreateSandbox inserts sb, assigning its ID, generation, DNS port and creation time.
func (s *Store) CreateSandbox(ctx context.Context, sb Sandbox) (Sandbox, error) {
	if sb.MaxMemoryMiB == 0 {
		sb.MaxMemoryMiB = sb.MemoryMiB
	}
	// Ordinary sandbox creation cannot claim build-job ownership. Build workers use
	// ReserveBuildSandbox, which validates the job and inserts both sides atomically.
	sb.BuildJobID = ""
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sb, err
	}
	defer tx.Rollback()
	sb, err = insertSandbox(ctx, tx, sb)
	if err != nil {
		return sb, err
	}
	if err := tx.Commit(); err != nil {
		return sb, err
	}
	return sb, nil
}

func insertSandbox(ctx context.Context, tx *sql.Tx, sb Sandbox) (Sandbox, error) {
	if sb.MaxMemoryMiB == 0 {
		sb.MaxMemoryMiB = sb.MemoryMiB
	}
	sb.BuildJobID = ""
	if sb.TemplateID != "" {
		// A template sandbox runs its template's base, whatever the caller says.
		var state string
		sb.BaseVersion = ""
		err := tx.QueryRowContext(ctx, "SELECT state, base_ref FROM templates WHERE environment_id = ? AND id = ?", sb.EnvironmentID, sb.TemplateID).Scan(&state, &sb.BaseImage)
		if errors.Is(err, sql.ErrNoRows) {
			return sb, ErrNotFound
		}
		if err != nil {
			return sb, err
		}
		if state != TemplateStateReady {
			return sb, ErrConflict
		}
	}
	if sb.TeammateID != "" {
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM teammates WHERE environment_id = ? AND id = ?", sb.EnvironmentID, sb.TeammateID).Scan(new(int))
		if errors.Is(err, sql.ErrNoRows) {
			return sb, fmt.Errorf("teammate %s: %w", sb.TeammateID, ErrNotFound)
		}
		if err != nil {
			return sb, err
		}
	}
	sb.ID, sb.Generation, sb.CreatedAt = NewID(), 1, time.Unix(now(), 0)
	if sb.ForkedFromID != "" {
		// A fork is made when its record is: the two times are the same.
		sb.ForkedAt = sb.CreatedAt
	}
	port, err := freeDNSPort(ctx, tx)
	if err != nil {
		return sb, err
	}
	sb.DNSPort = port
	_, err = tx.ExecContext(ctx, "INSERT INTO sandboxes (id, environment_id, build_job_id, template_id, name, generation, cpus, memory_mib, max_memory_mib, workspace_mib, docker_mib, created_at, dns_port, teammate_id, kind, forked_from_sandbox_id, forked_from_generation, forked_at, base_image, base_version, home_mib, nested_virt, root_mib) VALUES (?, ?, NULL, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, 0), NULLIF(?, 0), ?, ?, ?, ?, ?)",
		sb.ID, sb.EnvironmentID, sb.TemplateID, sb.Name, sb.Generation, sb.CPUs, sb.MemoryMiB, sb.MaxMemoryMiB, sb.WorkspaceMiB, sb.DockerMiB, sb.CreatedAt.Unix(), sb.DNSPort, sb.TeammateID, sb.Kind,
		sb.ForkedFromID, sb.ForkedFromGeneration, forkedAtUnix(sb.ForkedAt), sb.BaseImage, sb.BaseVersion, sb.HomeMiB, sb.NestedVirt, sb.RootMiB)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return sb, fmt.Errorf("a sandbox named %q: %w", sb.Name, ErrExists)
	}
	return sb, err
}

func forkedAtUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// Sandboxes lists the sandboxes of an environment.
func (s *Store) Sandboxes(ctx context.Context, envID string) ([]Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE environment_id = ? ORDER BY name", envID)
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

// AllSandboxes lists sandboxes across environments; only for startup reconciliation.
func (s *Store) AllSandboxes(ctx context.Context) ([]Sandbox, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes ORDER BY created_at")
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

// ReadSandboxes lists the sandboxes of the catalog at path across environments, reading it
// only: `studio doctor` runs beside a running Studio, and may be a newer build than the one
// that migrated the catalog.
func ReadSandboxes(ctx context.Context, path string) ([]Sandbox, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes ORDER BY created_at")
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

type dnsPortQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func freeDNSPort(ctx context.Context, q dnsPortQueryer) (int, error) {
	rows, err := q.QueryContext(ctx, "SELECT dns_port FROM sandboxes")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	taken := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return 0, err
		}
		taken[p] = true
	}
	port := firstDNSPort
	for taken[port] || !portFree(port) {
		port++
	}
	return port, rows.Err()
}

// portFree reports whether nothing on the host listens on the loopback port, over UDP or TCP.
// Another Studio on the same machine (a development one, say) numbers its sandboxes' resolvers
// from the same first port, and a resolver that can't bind fails its sandbox's start.
func portFree(port int) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	udp, err := net.ListenPacket("udp", addr)
	if err != nil {
		return false
	}
	_ = udp.Close()
	tcp, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = tcp.Close()
	return true
}

// LookupSandbox finds a sandbox in any environment. Only the gateway uses it, to identify
// a sandbox that has already authenticated with its own credentials.
func (s *Store) LookupSandbox(ctx context.Context, id string) (Sandbox, error) {
	sb, err := scanSandbox(s.db.QueryRowContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return sb, ErrNotFound
	}
	return sb, err
}

// Sandbox returns one sandbox of an environment.
func (s *Store) Sandbox(ctx context.Context, envID, id string) (Sandbox, error) {
	sb, err := scanSandbox(s.db.QueryRowContext(ctx, "SELECT "+sandboxCols+" FROM sandboxes WHERE environment_id = ? AND id = ?", envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sb, ErrNotFound
	}
	return sb, err
}

// MarkSandboxStarted records when a sandbox's VM last started. The VM has the CPUs and memory
// it was configured with, so a resize that waited for the start is done.
func (s *Store) MarkSandboxStarted(ctx context.Context, envID, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET started_at = ?, live_cpus = 0, live_memory_mib = 0 WHERE environment_id = ? AND id = ?", at.Unix(), envID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSandboxBase records the base image a sandbox runs, and the release that brought it, for a
// sandbox made before Studio recorded them.
func (s *Store) SetSandboxBase(ctx context.Context, envID, id, image, version string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET base_image = ?, base_version = ? WHERE environment_id = ? AND id = ?", image, version, envID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SandboxSize is what a resize records: the CPUs and memory a sandbox's VM starts with, its
// memory ceiling, and what the running VM has while the change waits for its next start (0
// when it has the former).
type SandboxSize struct {
	CPUs, MemoryMiB, MaxMemoryMiB int
	LiveCPUs, LiveMemoryMiB       int
}

// SetSandboxResources records a sandbox's size.
func (s *Store) SetSandboxResources(ctx context.Context, envID, id string, size SandboxSize) error {
	res, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET cpus = ?, memory_mib = ?, max_memory_mib = ?, live_cpus = ?, live_memory_mib = ? WHERE environment_id = ? AND id = ?",
		size.CPUs, size.MemoryMiB, size.MaxMemoryMiB, size.LiveCPUs, size.LiveMemoryMiB, envID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSandboxRootDisk records the size a sandbox's root disk was enlarged to.
func (s *Store) SetSandboxRootDisk(ctx context.Context, envID, id string, mib int) error {
	res, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET root_mib = ? WHERE environment_id = ? AND id = ?", mib, envID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSandboxForkDefaults makes a sandbox a base with these defaults, or with nil an ordinary
// sandbox again.
func (s *Store) SetSandboxForkDefaults(ctx context.Context, envID, id string, defaults *ForkDefaults) error {
	var value any
	if defaults != nil {
		data, err := json.Marshal(defaults)
		if err != nil {
			return err
		}
		value = string(data)
	}
	res, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET fork_defaults = ? WHERE environment_id = ? AND id = ?", value, envID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetSandboxTeammate gives a sandbox another owner, or with "" none. A browser sandbox keeps
// its teammate.
func (s *Store) SetSandboxTeammate(ctx context.Context, envID, id, teammateID string) error {
	var value any
	if teammateID != "" {
		value = teammateID
	}
	res, err := s.db.ExecContext(ctx, "UPDATE sandboxes SET teammate_id = ? WHERE environment_id = ? AND id = ? AND kind = ''", value, envID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSandbox removes a sandbox record.
func (s *Store) DeleteSandbox(ctx context.Context, envID, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner string
	err = tx.QueryRowContext(ctx, "SELECT IFNULL(build_job_id, '') FROM sandboxes WHERE environment_id = ? AND id = ?", envID, id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if owner != "" {
		return ErrConflict
	}
	// Its previews' ports on devices are the first to go to others (OpenDevicePreview).
	if _, err := tx.ExecContext(ctx, "UPDATE device_previews SET opened_at = 0 WHERE sandbox_id = ?", id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM sandboxes WHERE environment_id = ? AND id = ? AND build_job_id IS NULL", envID, id)
	if err != nil {
		return err
	}
	if err := exactlyOneRow(res); err != nil {
		return err
	}
	return tx.Commit()
}
