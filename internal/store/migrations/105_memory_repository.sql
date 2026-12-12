-- Memory in the Studio repository (docs/design/studio-repository.md, phase 2). A teammate's
-- memory lives in the database or in its repository's memory/ files; the switch flips only
-- after the check (memory_storage_checks) found recall holds with the files.
ALTER TABLE teammates ADD COLUMN memory_storage TEXT NOT NULL DEFAULT 'database' CHECK (memory_storage IN ('database', 'repository'));

-- The file a fact of a repository scope is in (memory/inbox.md or a page's); NULL until it
-- is written there, and again once it left the files.
ALTER TABLE memory_facts ADD COLUMN repo_path TEXT;

-- How far the index of a teammate's memory files has read its repository's main.
CREATE TABLE memory_repo_index (
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    commit_hash    TEXT NOT NULL,
    indexed_at     INTEGER NOT NULL,
    PRIMARY KEY (environment_id, teammate_id)
);

-- The check before a teammate's memory moves into its repository: the retrieval eval on the
-- database and on an index of the exported files. The latest per teammate is shown.
CREATE TABLE memory_storage_checks (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    created_at     INTEGER NOT NULL,
    result         TEXT NOT NULL -- JSON: memrepo.Check
);
CREATE INDEX memory_storage_checks_teammate ON memory_storage_checks (environment_id, teammate_id, created_at);
