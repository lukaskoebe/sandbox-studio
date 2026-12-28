-- What a teammate also runs on besides its own harness, provider and model, which stay in its
-- columns as the default (docs/teammates.md#also-runs-on).
CREATE TABLE teammate_harnesses (
    id          TEXT PRIMARY KEY,
    teammate_id TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    harness     TEXT NOT NULL CHECK (harness IN ('opencode', 'claude', 'codex')),
    provider_id TEXT NOT NULL REFERENCES providers(id),
    model       TEXT NOT NULL DEFAULT '',
    models      TEXT NOT NULL DEFAULT '[]', -- JSON: the models also offered in chats
    position    INTEGER NOT NULL
);
CREATE INDEX teammate_harnesses_teammate ON teammate_harnesses (teammate_id, position);
CREATE INDEX teammate_harnesses_provider ON teammate_harnesses (provider_id);

-- Which of them a chat runs on; '' is the teammate's default.
ALTER TABLE chats ADD COLUMN harness_id TEXT NOT NULL DEFAULT '';

-- A teammate may use several subscriptions, each with a week of its own.
CREATE TABLE teammate_weeks_new (
    teammate_id TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    resets_at   INTEGER NOT NULL,
    used        REAL NOT NULL, -- percent of the subscription's week
    PRIMARY KEY (teammate_id, provider_id)
);
INSERT INTO teammate_weeks_new (teammate_id, provider_id, resets_at, used) SELECT teammate_id, provider_id, resets_at, used FROM teammate_weeks;
DROP TABLE teammate_weeks;
ALTER TABLE teammate_weeks_new RENAME TO teammate_weeks;
