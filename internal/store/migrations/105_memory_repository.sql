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

-- What Studio wrote into a repository teammate's memory rows since it last committed them
-- (memrepo's flush clears it): the index of a push leaves these rows be, and doesn't bring
-- back a line of the files that only says what Studio just changed (old_text). Written by the
-- triggers below for teammates whose memory is in the repository, but not while the index
-- itself writes (memory_repo_indexing holds a row inside its transaction).
CREATE TABLE memory_repo_pending (
    seq      INTEGER PRIMARY KEY AUTOINCREMENT,
    scope    TEXT NOT NULL,
    kind     TEXT NOT NULL CHECK (kind IN ('fact', 'page', 'entry')),
    item_id  TEXT NOT NULL,
    deleted  INTEGER NOT NULL DEFAULT 0,
    old_text TEXT -- a fact's or entry's text before, a deleted page's slug
);
CREATE INDEX memory_repo_pending_scope ON memory_repo_pending (scope, seq);

CREATE TABLE memory_repo_indexing (scope TEXT PRIMARY KEY);

CREATE TRIGGER memory_facts_pending_insert AFTER INSERT ON memory_facts
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM teammates t WHERE t.id = substr(NEW.scope, 10) AND NEW.scope = 'teammate:' || t.id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id) VALUES (NEW.scope, 'fact', NEW.id);
END;

CREATE TRIGGER memory_facts_pending_update AFTER UPDATE OF text, kind, status, tier, valid_from, valid_until, context, entity_ids, attribute ON memory_facts
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM teammates t WHERE t.id = substr(NEW.scope, 10) AND NEW.scope = 'teammate:' || t.id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id, old_text) VALUES (NEW.scope, 'fact', NEW.id, OLD.text);
END;

CREATE TRIGGER memory_facts_pending_delete AFTER DELETE ON memory_facts
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM teammates t WHERE t.id = substr(OLD.scope, 10) AND OLD.scope = 'teammate:' || t.id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id, deleted, old_text) VALUES (OLD.scope, 'fact', OLD.id, 1, OLD.text);
END;

CREATE TRIGGER memory_pages_pending_insert AFTER INSERT ON memory_pages
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM teammates t WHERE t.id = substr(NEW.scope, 10) AND NEW.scope = 'teammate:' || t.id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id) VALUES (NEW.scope, 'page', NEW.id);
END;

CREATE TRIGGER memory_pages_pending_update AFTER UPDATE OF title, kind, compiled, always_load, tier ON memory_pages
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM teammates t WHERE t.id = substr(NEW.scope, 10) AND NEW.scope = 'teammate:' || t.id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id) VALUES (NEW.scope, 'page', NEW.id);
END;

CREATE TRIGGER memory_pages_pending_delete AFTER DELETE ON memory_pages
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM teammates t WHERE t.id = substr(OLD.scope, 10) AND OLD.scope = 'teammate:' || t.id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id, deleted, old_text) VALUES (OLD.scope, 'page', OLD.id, 1, OLD.slug);
END;

CREATE TRIGGER memory_timeline_pending_insert AFTER INSERT ON memory_timeline
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM memory_pages p JOIN teammates t ON p.scope = 'teammate:' || t.id
             WHERE p.id = NEW.page_id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id) SELECT scope, 'entry', NEW.id FROM memory_pages WHERE id = NEW.page_id;
END;

CREATE TRIGGER memory_timeline_pending_delete AFTER DELETE ON memory_timeline
WHEN NOT EXISTS (SELECT 1 FROM memory_repo_indexing)
 AND EXISTS (SELECT 1 FROM memory_pages p JOIN teammates t ON p.scope = 'teammate:' || t.id
             WHERE p.id = OLD.page_id AND t.memory_storage = 'repository')
BEGIN
    INSERT INTO memory_repo_pending (scope, kind, item_id, deleted, old_text) SELECT scope, 'entry', OLD.id, 1, OLD.text FROM memory_pages WHERE id = OLD.page_id;
END;
