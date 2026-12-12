-- A teammate's settings in its Studio repository (docs/design/studio-repository.md, phase 3):
-- soul.md, teammate.yaml, tasks/<name>/task.md and schedule, tasks/check-ins/schedule and
-- network/rules.yaml are the truth, and these rows what Studio applies when they land on main.
ALTER TABLE teammates ADD COLUMN settings_storage TEXT NOT NULL DEFAULT 'database' CHECK (settings_storage IN ('database', 'repository'));

-- A task's folder in its teammate's repository, tasks/<name>/; empty until its settings move
-- there. A name never changes once given.
ALTER TABLE teammate_tasks ADD COLUMN repo_name TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX teammate_tasks_repo_name ON teammate_tasks (environment_id, teammate_id, repo_name) WHERE repo_name != '';

-- What Studio last applied of a teammate's settings files: main's commit it applied, and the
-- files of it it couldn't apply (a JSON list), with why. Those are applied again with every
-- change of main and at start, until they take.
CREATE TABLE settings_repo_applied (
    environment_id TEXT NOT NULL,
    teammate_id TEXT NOT NULL,
    commit_hash TEXT NOT NULL,
    pending TEXT NOT NULL DEFAULT '[]',
    problem TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (environment_id, teammate_id)
);
