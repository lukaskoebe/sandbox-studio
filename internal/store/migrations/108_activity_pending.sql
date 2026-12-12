-- The activity log of a teammate with a Studio repository (docs/design/studio-repository.md,
-- phase 4): one row per decision on a request of its computers, which Studio commits to
-- activity/<yyyy-mm>.csv once a day. A row is taken here the moment the request is decided,
-- by the triggers below, with what the request was: the request itself may be gone by the
-- commit (a removed computer takes its requests with it). Who decided, how long the answer
-- holds and for whom are added by the decision when the user made it (decided_by empty
-- until then: Studio's own, such as a card replaced by a newer one).
CREATE TABLE activity_pending (
    seq            INTEGER PRIMARY KEY AUTOINCREMENT,
    environment_id TEXT NOT NULL,
    teammate_id    TEXT NOT NULL,
    approval_id    TEXT NOT NULL,
    decided_at     INTEGER NOT NULL,
    kind           TEXT NOT NULL,
    subject        TEXT NOT NULL,
    computer       TEXT NOT NULL DEFAULT '',
    decision       TEXT NOT NULL,
    lifetime       TEXT NOT NULL DEFAULT '',
    scope          TEXT NOT NULL DEFAULT '',
    decided_by     TEXT NOT NULL DEFAULT '',
    note           TEXT NOT NULL DEFAULT '',
    commit_hash    TEXT NOT NULL DEFAULT '',
    -- noted: the answer's handler added its part; a row without it is committed only once it
    -- is a little older, so the commit doesn't come between the decision and its note.
    noted          INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX activity_pending_teammate ON activity_pending (environment_id, teammate_id, seq);
CREATE INDEX activity_pending_approval ON activity_pending (approval_id);

-- decided_by starts as how a request no rule covered was decided without asking (the network
-- payload's decided: open, curated, reviewer, chromium), else empty.
CREATE TRIGGER approvals_activity_decided AFTER UPDATE OF status ON approvals
WHEN OLD.status = 'pending' AND NEW.status <> 'pending' AND NEW.sandbox_id IS NOT NULL
BEGIN
    INSERT INTO activity_pending (environment_id, teammate_id, approval_id, decided_at, kind, subject, computer, decision, decided_by)
    SELECT NEW.environment_id, s.teammate_id, NEW.id, IFNULL(NEW.decided_at, NEW.updated_at), NEW.kind, NEW.subject, s.name,
        NEW.status || CASE WHEN NEW.once THEN ' once' ELSE '' END,
        CASE WHEN json_valid(NEW.payload) THEN IFNULL(json_extract(NEW.payload, '$.decided'), '') ELSE '' END
    FROM sandboxes s JOIN teammates t ON t.id = s.teammate_id AND t.studio_repo = 1
    WHERE s.id = NEW.sandbox_id;
END;

CREATE TRIGGER approvals_activity_inserted AFTER INSERT ON approvals
WHEN NEW.status <> 'pending' AND NEW.sandbox_id IS NOT NULL
BEGIN
    INSERT INTO activity_pending (environment_id, teammate_id, approval_id, decided_at, kind, subject, computer, decision, decided_by)
    SELECT NEW.environment_id, s.teammate_id, NEW.id, IFNULL(NEW.decided_at, NEW.updated_at), NEW.kind, NEW.subject, s.name,
        NEW.status || CASE WHEN NEW.once THEN ' once' ELSE '' END,
        CASE WHEN json_valid(NEW.payload) THEN IFNULL(json_extract(NEW.payload, '$.decided'), '') ELSE '' END
    FROM sandboxes s JOIN teammates t ON t.id = s.teammate_id AND t.studio_repo = 1
    WHERE s.id = NEW.sandbox_id;
END;
