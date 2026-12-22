-- Where Studio keeps a copy of an environment's repositories off this computer
-- (docs/design/studio-repository.md#a-copy-off-this-computer): one private repository on one of
-- its forges.
CREATE TABLE repo_copies (
    environment_id TEXT PRIMARY KEY REFERENCES environments(id) ON DELETE CASCADE,
    forge_id       TEXT NOT NULL REFERENCES forges(id),
    repository     TEXT NOT NULL,
    created_at     INTEGER NOT NULL
);

-- The branches there: source is '' for the environment's repository, else the teammate's ID.
CREATE TABLE repo_copy_branches (
    environment_id TEXT NOT NULL REFERENCES repo_copies(environment_id) ON DELETE CASCADE,
    source         TEXT NOT NULL,
    branch         TEXT NOT NULL,
    pushed_commit  TEXT NOT NULL DEFAULT '',
    pushed_at      INTEGER,
    error          TEXT NOT NULL DEFAULT '',
    failing_since  INTEGER,
    PRIMARY KEY (environment_id, source),
    UNIQUE (environment_id, branch)
);
