-- claude_terminal: a Claude subscription that signs in inside the computer's own Claude Code.
-- Studio holds no token for it, so it never has a secret (docs/teammates.md, providers). The
-- kind CHECK of migration 033 refuses it, so providers is rebuilt the same way, with its
-- columns since then, and its owner triggers as migration 072 left them. Triggers of other
-- tables name providers (secrets_scope_update), so the rename runs in legacy mode, which leaves
-- them as they are: they find the new table under the old name.
PRAGMA legacy_alter_table = ON;
CREATE TABLE providers_new (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('anthropic_api', 'openai_api', 'openai_compatible', 'claude_subscription', 'chatgpt_subscription', 'claude_terminal')),
    base_url       TEXT NOT NULL DEFAULT '',   -- openai_compatible only
    model          TEXT NOT NULL DEFAULT '',   -- openai_compatible only: its single model
    secret_id      TEXT UNIQUE REFERENCES secrets(id),
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    images         INTEGER NOT NULL DEFAULT 0,
    context_window INTEGER NOT NULL DEFAULT 0,
    UNIQUE (environment_id, name),
    UNIQUE (environment_id, id),
    CHECK ((kind = 'openai_compatible') = (base_url <> '' AND model <> '')),
    CHECK (kind <> 'claude_terminal' OR secret_id IS NULL)
);
INSERT INTO providers_new (id, environment_id, name, kind, base_url, model, secret_id, created_at, updated_at, images, context_window)
    SELECT id, environment_id, name, kind, base_url, model, secret_id, created_at, updated_at, images, context_window FROM providers;
DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;
PRAGMA legacy_alter_table = OFF;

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
