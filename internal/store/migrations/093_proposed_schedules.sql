-- Schedules agents propose, and the turns a teammate may start without the user in a day
-- (docs/design/scheduled-tasks.md#schedules-agents-propose).
--
-- schedule_by says who set a task's schedule: the user, or the teammate through a task.schedule
-- card the user allowed. A teammate's schedule is pinned to the computer that proposed it, whose
-- rules and MCP servers the user approved with it, and ends with that computer: when deleting it
-- empties the task's sandbox, the trigger takes the schedule away and logs why.
ALTER TABLE teammate_tasks ADD COLUMN schedule_by TEXT NOT NULL DEFAULT 'user' CHECK (schedule_by IN ('user', 'teammate'));

CREATE TRIGGER teammate_tasks_pinned_schedule_ends AFTER UPDATE OF sandbox_id ON teammate_tasks
WHEN NEW.sandbox_id IS NULL AND OLD.sandbox_id IS NOT NULL AND NEW.schedule_by = 'teammate' AND NEW.schedule IS NOT NULL
BEGIN
    UPDATE teammate_tasks SET schedule = NULL, next_run_at = NULL, schedule_runs = 0, schedule_by = 'user' WHERE id = NEW.id;
    INSERT INTO task_runs (id, environment_id, teammate_id, task_id, at, outcome, reason)
        VALUES (lower(hex(randomblob(8))), NEW.environment_id, NEW.teammate_id, NEW.id, CAST(strftime('%s', 'now') AS INTEGER), 'skipped',
            'The computer the schedule was pinned to was deleted, so the schedule ended.');
END;

-- turn_budget is how many turns a teammate's agent may start in a day without the user:
-- scheduled runs, reminders, watch and job messages, and its harness's own turns. 0 is no limit.
ALTER TABLE teammates ADD COLUMN turn_budget INTEGER NOT NULL DEFAULT 48;

-- A teammate's turns of one day (Studio's local date): how many of each kind, the turns the
-- user allowed past the budget, and the card that asks for more, or refused once the user said
-- not today.
CREATE TABLE teammate_turn_days (
    teammate_id    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    day            TEXT NOT NULL,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    turns          INTEGER NOT NULL DEFAULT 0,
    kinds          TEXT NOT NULL DEFAULT '{}',
    extra          INTEGER NOT NULL DEFAULT 0,
    approval_id    TEXT NOT NULL DEFAULT '',
    refused        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (teammate_id, day)
);
