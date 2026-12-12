-- A scheduled task's runs continue one thread (docs/teammates.md#scheduled-tasks): run_chat_id
-- is that chat, NULL until the first run of a schedule whose thread is "same" opens it, and
-- again once the chat is deleted.
ALTER TABLE teammate_tasks ADD COLUMN run_chat_id TEXT REFERENCES chats(id) ON DELETE SET NULL;

-- A chat's news_rev is, while it is quiet, the rev up to which it had news before its quiet
-- runs: a quiet run never clears unseen news.
ALTER TABLE chats ADD COLUMN news_rev INTEGER NOT NULL DEFAULT 0;

-- task_runs is rebuilt for two changes: a run's turn_seq is the turn of its chat it went into,
-- its own turn or the running one it was sent into, by which quiet is judged per run (NULL for
-- runs logged before, and for runs that didn't start); and a run may be queued, waiting in its
-- thread's queue behind the turn that runs there. The trigger that logs into it goes and comes
-- back around the rebuild.
DROP TRIGGER teammate_tasks_pinned_schedule_ends;

CREATE TABLE task_runs_new (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL,
    task_id        TEXT NOT NULL REFERENCES teammate_tasks(id) ON DELETE CASCADE,
    due_at         INTEGER NOT NULL DEFAULT 0,
    at             INTEGER NOT NULL,
    outcome        TEXT NOT NULL CHECK (outcome IN ('started', 'queued', 'done', 'skipped', 'missed')),
    reason         TEXT NOT NULL DEFAULT '',
    chat_id        TEXT REFERENCES chats(id) ON DELETE SET NULL,
    quiet          INTEGER NOT NULL DEFAULT 0,
    turn_seq       INTEGER,
    FOREIGN KEY (environment_id, teammate_id) REFERENCES teammates (environment_id, id) ON DELETE CASCADE
);
INSERT INTO task_runs_new (id, environment_id, teammate_id, task_id, due_at, at, outcome, reason, chat_id, quiet)
    SELECT id, environment_id, teammate_id, task_id, due_at, at, outcome, reason, chat_id, quiet FROM task_runs;
DROP TABLE task_runs;
ALTER TABLE task_runs_new RENAME TO task_runs;
CREATE INDEX task_runs_task ON task_runs (task_id, at);
CREATE INDEX task_runs_teammate ON task_runs (teammate_id, at);

CREATE TRIGGER teammate_tasks_pinned_schedule_ends AFTER UPDATE OF sandbox_id ON teammate_tasks
WHEN NEW.sandbox_id IS NULL AND OLD.sandbox_id IS NOT NULL AND NEW.schedule_by = 'teammate' AND NEW.schedule IS NOT NULL
BEGIN
    UPDATE teammate_tasks SET schedule = NULL, next_run_at = NULL, schedule_runs = 0, schedule_by = 'user' WHERE id = NEW.id;
    INSERT INTO task_runs (id, environment_id, teammate_id, task_id, at, outcome, reason)
        VALUES (lower(hex(randomblob(8))), NEW.environment_id, NEW.teammate_id, NEW.id, CAST(strftime('%s', 'now') AS INTEGER), 'skipped',
            'The computer the schedule was pinned to was deleted, so the schedule ended.');
END;
