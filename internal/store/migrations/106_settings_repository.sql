-- A teammate's settings in its Studio repository (docs/design/studio-repository.md, phase 3):
-- soul.md, teammate.yaml, tasks/<name>/task.md and schedule, tasks/check-ins/schedule and
-- network/rules.yaml are the truth, and these rows what Studio applies when they land on main.
ALTER TABLE teammates ADD COLUMN settings_storage TEXT NOT NULL DEFAULT 'database' CHECK (settings_storage IN ('database', 'repository'));

-- A task's folder in its teammate's repository, tasks/<name>/; empty until its settings move
-- there. A name never changes once given.
ALTER TABLE teammate_tasks ADD COLUMN repo_name TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX teammate_tasks_repo_name ON teammate_tasks (environment_id, teammate_id, repo_name) WHERE repo_name != '';
