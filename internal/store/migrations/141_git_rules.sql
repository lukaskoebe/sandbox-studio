-- What agents may do on a forge without being asked about, or not at all
-- (docs/git-review.md#what-agents-may-do). A row without a forge and repository is the
-- environment's default; one with both is that repository's own. timed rows are an "allow for an
-- hour" given on a card: one of its own beside the repository's lasting rule, which holds again
-- once the time is up.
CREATE TABLE git_rules (
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    forge_id       TEXT NOT NULL DEFAULT '',
    repository     TEXT NOT NULL DEFAULT '' COLLATE NOCASE, -- owner/repo; forges ignore its case
    action         TEXT NOT NULL,
    timed          INTEGER NOT NULL DEFAULT 0,
    rule           TEXT NOT NULL CHECK (rule IN ('allow', 'ask', 'deny')),
    origin         TEXT NOT NULL DEFAULT 'manual' CHECK (origin IN ('manual', 'approval')),
    created_at     INTEGER NOT NULL,
    expires_at     INTEGER,
    PRIMARY KEY (environment_id, forge_id, repository, action, timed),
    CHECK ((forge_id = '') = (repository = '')),
    CHECK ((timed = 1) = (expires_at IS NOT NULL))
);

-- A repository's rules go with its forge. forge_id is '' for the defaults, so it has no key.
CREATE TRIGGER git_rules_forge_deleted AFTER DELETE ON forges
BEGIN
    DELETE FROM git_rules WHERE forge_id = OLD.id;
END;

-- Set when a rule answered the request, so that nobody was asked.
ALTER TABLE approvals ADD COLUMN by_rule INTEGER NOT NULL DEFAULT 0;
