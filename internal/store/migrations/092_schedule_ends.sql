-- Schedules that end and quiet runs (docs/design/scheduled-tasks.md#ends-and-quiet-runs).
-- schedule_runs counts the runs a task's schedule started, for a schedule that ends after a
-- number of runs; quiet marks a run, and its chat, that changed nothing the user must see.
ALTER TABLE teammate_tasks ADD COLUMN schedule_runs INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_runs ADD COLUMN quiet INTEGER NOT NULL DEFAULT 0;
ALTER TABLE chats ADD COLUMN quiet INTEGER NOT NULL DEFAULT 0;
