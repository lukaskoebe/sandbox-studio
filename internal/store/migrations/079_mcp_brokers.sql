-- Local (stdio) MCP servers, which Studio installs from npm or PyPI and runs in a broker VM of
-- their own (docs/mcp.md#local-servers). mcp_servers.artifact holds the install record as JSON,
-- and broker_id the broker VM's sandbox row; both were empty for remote servers until now.
ALTER TABLE mcp_servers ADD COLUMN install_log TEXT NOT NULL DEFAULT ''; -- the last install's output, its tail

-- A secret field in placeholder mode: the broker holds the placeholder, and the gateway swaps
-- it for the value in the broker's requests to hosts. Empty hosts is value mode.
ALTER TABLE mcp_secret_refs ADD COLUMN placeholder TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_secret_refs ADD COLUMN hosts TEXT NOT NULL DEFAULT '[]';

-- The broker VM is a sandbox row of kind mcp-broker, which joins the CHECK on sandboxes.kind.
-- SQLite cannot change a CHECK in place, so the table is rebuilt as migration 033 did: a new
-- table, the rows copied, the old table dropped and the new one renamed, with foreign keys off.
-- Its indexes and triggers are created again, and so are the triggers of other tables that name
-- sandboxes, which SQLite checks when a table is renamed.
DROP TRIGGER templates_referenced_state_update;
DROP TRIGGER git_pushes_sandbox_owner;
DROP TRIGGER git_reviews_sandbox_owner;
DROP TRIGGER secrets_scope_insert;
DROP TRIGGER secrets_scope_update;

CREATE TABLE sandboxes_new (
    id                     TEXT PRIMARY KEY,
    environment_id         TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    name                   TEXT NOT NULL,
    generation             INTEGER NOT NULL DEFAULT 1,
    cpus                   INTEGER NOT NULL,
    memory_mib             INTEGER NOT NULL,
    workspace_mib          INTEGER NOT NULL,
    docker_mib             INTEGER NOT NULL,
    created_at             INTEGER NOT NULL,
    dns_port               INTEGER NOT NULL DEFAULT 0,
    max_memory_mib         INTEGER NOT NULL DEFAULT 0,
    build_job_id           TEXT REFERENCES build_jobs(id),
    template_id            TEXT REFERENCES templates(id) ON DELETE RESTRICT,
    teammate_id            TEXT REFERENCES "teammates"(id),
    kind                   TEXT NOT NULL DEFAULT '' CHECK (kind IN ('', 'browser', 'claude-login', 'codex-login', 'claude-utility', 'codex-utility', 'mcp-broker')),
    forked_from_sandbox_id TEXT,
    forked_from_generation INTEGER,
    forked_at              INTEGER,
    started_at             INTEGER,
    live_cpus              INTEGER NOT NULL DEFAULT 0,
    live_memory_mib        INTEGER NOT NULL DEFAULT 0,
    base_image             TEXT NOT NULL DEFAULT '',
    base_version           TEXT NOT NULL DEFAULT '',
    home_mib               INTEGER NOT NULL DEFAULT 0 CHECK (home_mib >= 0),
    fork_defaults          TEXT,
    nested_virt            INTEGER NOT NULL DEFAULT 0,
    UNIQUE (environment_id, name)
);
INSERT INTO sandboxes_new (id, environment_id, name, generation, cpus, memory_mib, workspace_mib, docker_mib, created_at,
    dns_port, max_memory_mib, build_job_id, template_id, teammate_id, kind, forked_from_sandbox_id, forked_from_generation,
    forked_at, started_at, live_cpus, live_memory_mib, base_image, base_version, home_mib, fork_defaults, nested_virt)
    SELECT id, environment_id, name, generation, cpus, memory_mib, workspace_mib, docker_mib, created_at,
    dns_port, max_memory_mib, build_job_id, template_id, teammate_id, kind, forked_from_sandbox_id, forked_from_generation,
    forked_at, started_at, live_cpus, live_memory_mib, base_image, base_version, home_mib, fork_defaults, nested_virt FROM sandboxes;
DROP TABLE sandboxes;
ALTER TABLE sandboxes_new RENAME TO sandboxes;

CREATE UNIQUE INDEX sandboxes_environment_id_id ON sandboxes (environment_id, id);
CREATE UNIQUE INDEX sandboxes_build_job ON sandboxes (build_job_id) WHERE build_job_id IS NOT NULL;
CREATE UNIQUE INDEX sandboxes_browser ON sandboxes (teammate_id) WHERE kind = 'browser';
CREATE INDEX sandboxes_teammate ON sandboxes (teammate_id) WHERE teammate_id IS NOT NULL;
CREATE INDEX sandboxes_template_id ON sandboxes (template_id) WHERE template_id IS NOT NULL;

CREATE TRIGGER sandboxes_build_job_owner_insert
BEFORE INSERT ON sandboxes
WHEN NEW.build_job_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM build_jobs WHERE id = NEW.build_job_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'sandbox build job must belong to the same environment');
END;

CREATE TRIGGER sandboxes_build_job_owner_update
BEFORE UPDATE OF build_job_id, environment_id ON sandboxes
WHEN NEW.build_job_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM build_jobs WHERE id = NEW.build_job_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'sandbox build job must belong to the same environment');
END;

CREATE TRIGGER sandboxes_teammate_owner_insert
BEFORE INSERT ON sandboxes
WHEN NEW.teammate_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM teammates WHERE id = NEW.teammate_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'sandbox teammate must belong to the same environment');
END;

CREATE TRIGGER sandboxes_teammate_owner_update
BEFORE UPDATE OF teammate_id, environment_id ON sandboxes
WHEN NEW.teammate_id IS NOT NULL
 AND (NEW.teammate_id IS NOT OLD.teammate_id OR NEW.environment_id IS NOT OLD.environment_id)
 AND NOT EXISTS (SELECT 1 FROM teammates WHERE id = NEW.teammate_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'sandbox teammate must belong to the same environment');
END;

CREATE TRIGGER sandboxes_template_owner_insert
BEFORE INSERT ON sandboxes
WHEN NEW.template_id IS NOT NULL
 AND NOT EXISTS (
    SELECT 1 FROM templates
    WHERE id = NEW.template_id
      AND environment_id = NEW.environment_id
      AND state = 'ready'
 )
BEGIN
    SELECT RAISE(ABORT, 'sandbox template must be ready and belong to the same environment');
END;

CREATE TRIGGER sandboxes_template_owner_update
BEFORE UPDATE OF template_id, environment_id ON sandboxes
WHEN NEW.template_id IS NOT NULL
 AND NOT EXISTS (
    SELECT 1 FROM templates
    WHERE id = NEW.template_id
      AND environment_id = NEW.environment_id
      AND state = 'ready'
 )
BEGIN
    SELECT RAISE(ABORT, 'sandbox template must be ready and belong to the same environment');
END;

CREATE TRIGGER templates_referenced_state_update
BEFORE UPDATE OF state ON templates
WHEN NEW.state = 'deleting'
 AND (EXISTS (SELECT 1 FROM sandboxes WHERE template_id = OLD.id)
      OR EXISTS (SELECT 1 FROM rebases WHERE template_id = OLD.id))
BEGIN
    SELECT RAISE(ABORT, 'referenced template cannot be marked deleting');
END;

CREATE TRIGGER git_pushes_sandbox_owner
BEFORE INSERT ON git_pushes
WHEN NOT EXISTS (SELECT 1 FROM sandboxes WHERE id = NEW.sandbox_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'push sandbox must belong to the same environment');
END;

CREATE TRIGGER git_reviews_sandbox_owner
BEFORE INSERT ON git_reviews
WHEN NOT EXISTS (SELECT 1 FROM sandboxes WHERE id = NEW.sandbox_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'review sandbox must belong to the same environment');
END;

CREATE TRIGGER secrets_scope_insert
BEFORE INSERT ON secrets
WHEN NEW.sandbox_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM sandboxes WHERE id = NEW.sandbox_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'secret sandbox must belong to the same environment');
END;

CREATE TRIGGER secrets_scope_update
BEFORE UPDATE OF environment_id, sandbox_id, teammates ON secrets
WHEN NEW.environment_id IS NOT OLD.environment_id
  OR (NEW.sandbox_id IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM sandboxes WHERE id = NEW.sandbox_id AND environment_id = NEW.environment_id))
  OR ((NEW.sandbox_id IS NOT NULL OR NEW.teammates = 1)
      AND EXISTS (SELECT 1 FROM providers WHERE secret_id = NEW.id))
BEGIN
    SELECT RAISE(ABORT, 'secret scope: a sandbox of its environment, teammates, or the environment; a provider''s key belongs to the environment');
END;
