-- What teammates took out of their own memory, by forgetting it or by a push to their
-- repository (docs/memory.md#many-memories-removed). Studio's own tidying isn't here.
CREATE TABLE memory_removals (
    id             INTEGER PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    at             INTEGER NOT NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('fact', 'page')),
    item           TEXT NOT NULL,              -- the fact's id, the page's slug
    title          TEXT NOT NULL,              -- the fact's text, the page's title
    path           TEXT NOT NULL DEFAULT '',   -- the repository file it was in, if any
    commit_hash    TEXT NOT NULL DEFAULT '',   -- the push's commit; '' for a forgotten fact
    kept           TEXT NOT NULL DEFAULT '',   -- JSON: the page with its timeline (memory.Page)
    warned         INTEGER NOT NULL DEFAULT 0, -- 1 once the user is told
    settled        INTEGER NOT NULL DEFAULT 0  -- 1 once the user answered
);
CREATE INDEX memory_removals_teammate ON memory_removals (teammate_id, at);
