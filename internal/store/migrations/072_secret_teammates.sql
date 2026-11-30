-- A secret can cover the sandboxes of several teammates, and its name and scope can change.
-- The teammates move to secret_teammates, and secrets.teammates marks a secret scoped to them;
-- teammate_id goes. A name is still unique per teammate: a teammate has one secret of each name
-- of its own, as with the old (teammate_id, name) index. A secret whose last teammate is
-- deleted goes with it, as teammate_id's ON DELETE CASCADE did.
-- The table is rebuilt to drop teammate_id and the CHECKs naming it. It is copied out and back
-- rather than renamed, so the triggers of forges that name it stay valid, as in migration 022.

CREATE TABLE secret_teammates (
    secret_id   TEXT NOT NULL REFERENCES secrets(id) ON DELETE CASCADE,
    teammate_id TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    PRIMARY KEY (secret_id, teammate_id)
);
CREATE INDEX secret_teammates_teammate ON secret_teammates (teammate_id);

CREATE TABLE secrets_old AS SELECT * FROM secrets;
INSERT INTO secret_teammates (secret_id, teammate_id)
SELECT id, teammate_id FROM secrets_old WHERE teammate_id IS NOT NULL;
DROP TABLE secrets;

CREATE TABLE secrets (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sandbox_id     TEXT REFERENCES sandboxes(id) ON DELETE CASCADE,
    teammates      INTEGER NOT NULL DEFAULT 0, -- scoped to the teammates secret_teammates lists
    name           TEXT NOT NULL,              -- also the env var name sandboxes see
    value          BLOB NOT NULL,              -- sealed by the vault (nonce || AES-GCM ciphertext)
    hosts          TEXT NOT NULL,              -- comma-separated host patterns the value may be sent to
    placeholder    TEXT NOT NULL UNIQUE,       -- what sandboxes see instead of the value
    note           TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    studio_only    INTEGER NOT NULL DEFAULT 0,
    browser_only   INTEGER NOT NULL DEFAULT 0,
    username       TEXT NOT NULL DEFAULT '',
    agent_may_use  INTEGER NOT NULL DEFAULT 0,
    kind           TEXT NOT NULL DEFAULT '',
    fields         TEXT NOT NULL DEFAULT '{}',
    CHECK (teammates = 0 OR sandbox_id IS NULL),
    -- Studio's own secrets (forge credentials) belong to the environment.
    CHECK (studio_only = 0 OR (teammates = 0 AND sandbox_id IS NULL)),
    -- A browser login is its teammates'.
    CHECK (browser_only = 0 OR (teammates = 1 AND studio_only = 0)),
    CHECK (agent_may_use = 0 OR browser_only = 1),
    CHECK (kind = '' OR (studio_only = 0 AND browser_only = 0))
);
INSERT INTO secrets (id, environment_id, sandbox_id, teammates, name, value, hosts, placeholder, note, created_at, updated_at,
                     studio_only, browser_only, username, agent_may_use, kind, fields)
SELECT id, environment_id, sandbox_id, teammate_id IS NOT NULL, name, value, hosts, placeholder, note, created_at, updated_at,
       studio_only, browser_only, username, agent_may_use, kind, fields FROM secrets_old;
DROP TABLE secrets_old;

CREATE UNIQUE INDEX secrets_environment_name ON secrets (environment_id, name) WHERE teammates = 0 AND sandbox_id IS NULL;
CREATE UNIQUE INDEX secrets_sandbox_name ON secrets (sandbox_id, name) WHERE sandbox_id IS NOT NULL;

CREATE TRIGGER secrets_scope_insert
BEFORE INSERT ON secrets
WHEN NEW.sandbox_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM sandboxes WHERE id = NEW.sandbox_id AND environment_id = NEW.environment_id)
BEGIN
    SELECT RAISE(ABORT, 'secret sandbox must belong to the same environment');
END;

-- A secret stays in its environment, its sandbox is one of it, and a provider's key stays the
-- environment's.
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

CREATE TRIGGER secret_teammates_insert
BEFORE INSERT ON secret_teammates
WHEN NOT EXISTS (SELECT 1 FROM secrets s JOIN teammates t ON t.environment_id = s.environment_id
                 WHERE s.id = NEW.secret_id AND t.id = NEW.teammate_id AND s.teammates = 1)
BEGIN
    SELECT RAISE(ABORT, 'secret teammate must belong to the same environment, of a secret scoped to teammates');
END;

CREATE TRIGGER secret_teammates_name_insert
BEFORE INSERT ON secret_teammates
WHEN EXISTS (SELECT 1 FROM secret_teammates o JOIN secrets os ON os.id = o.secret_id
             WHERE o.teammate_id = NEW.teammate_id AND o.secret_id <> NEW.secret_id
               AND os.name = (SELECT name FROM secrets WHERE id = NEW.secret_id))
BEGIN
    SELECT RAISE(ABORT, 'UNIQUE: a teammate has one secret of each name');
END;

CREATE TRIGGER secrets_teammate_name_update
BEFORE UPDATE OF name ON secrets
WHEN NEW.teammates = 1
 AND EXISTS (SELECT 1 FROM secret_teammates mine
             JOIN secret_teammates o ON o.teammate_id = mine.teammate_id AND o.secret_id <> NEW.id
             JOIN secrets os ON os.id = o.secret_id
             WHERE mine.secret_id = NEW.id AND os.name = NEW.name)
BEGIN
    SELECT RAISE(ABORT, 'UNIQUE: a teammate has one secret of each name');
END;

-- A teammate's deletion takes the secrets only it had. The store replaces a secret's teammates
-- by deleting them all first, so this is on teammates, not on secret_teammates.
CREATE TRIGGER teammates_secrets_delete
BEFORE DELETE ON teammates
BEGIN
    DELETE FROM secrets WHERE teammates = 1
       AND id IN (SELECT secret_id FROM secret_teammates WHERE teammate_id = OLD.id)
       AND NOT EXISTS (SELECT 1 FROM secret_teammates o WHERE o.secret_id = secrets.id AND o.teammate_id <> OLD.id);
END;

-- A provider's key belongs to its environment as a whole.
DROP TRIGGER providers_secret_owner_insert;
DROP TRIGGER providers_secret_owner_update;

CREATE TRIGGER providers_secret_owner_insert
BEFORE INSERT ON providers
WHEN NEW.secret_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM secrets WHERE id = NEW.secret_id AND environment_id = NEW.environment_id
                 AND teammates = 0 AND sandbox_id IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'provider secret must be an environment secret of the same environment');
END;

CREATE TRIGGER providers_secret_owner_update
BEFORE UPDATE OF secret_id, environment_id ON providers
WHEN NEW.secret_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM secrets WHERE id = NEW.secret_id AND environment_id = NEW.environment_id
                 AND teammates = 0 AND sandbox_id IS NULL)
BEGIN
    SELECT RAISE(ABORT, 'provider secret must be an environment secret of the same environment');
END;
