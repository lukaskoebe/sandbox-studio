-- Questions between teammates (studio ask, docs/teammates.md#questions-between-teammates).
CREATE TABLE teammate_asks (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    from_teammate  TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    from_chat      TEXT NOT NULL,
    to_teammate    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    to_chat        TEXT NOT NULL DEFAULT '',
    parent_id      TEXT NOT NULL DEFAULT '', -- the question from_chat was answering
    question       TEXT NOT NULL,
    state          TEXT NOT NULL,            -- store.Ask*
    approval_id    TEXT NOT NULL DEFAULT '',
    answer         TEXT NOT NULL DEFAULT '', -- or why there is none
    told           INTEGER NOT NULL DEFAULT 0, -- from_chat has the answer
    created_at     INTEGER NOT NULL,
    sent_at        INTEGER,
    ended_at       INTEGER
);
CREATE INDEX teammate_asks_open ON teammate_asks (told, state);
CREATE INDEX teammate_asks_from ON teammate_asks (from_teammate, created_at);
CREATE INDEX teammate_asks_to_chat ON teammate_asks (to_chat);

-- Which teammate may ask which without the user's answer to each question.
CREATE TABLE teammate_ask_pairs (
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    from_teammate  TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    to_teammate    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    created_at     INTEGER NOT NULL,
    PRIMARY KEY (from_teammate, to_teammate)
);
