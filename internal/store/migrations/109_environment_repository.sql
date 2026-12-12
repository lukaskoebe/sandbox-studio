-- The environment's settings in a repository of their own (docs/design/studio-repository.md,
-- phase 5): network/, mcp/<slug>.yaml, forges.yaml, secrets.yaml (names, never values) and
-- notify.yaml are the truth, and the rows what Studio applies when they land on main. What
-- Studio last applied is a row of settings_repo_applied with an empty teammate_id.
ALTER TABLE environments ADD COLUMN settings_storage TEXT NOT NULL DEFAULT 'database' CHECK (settings_storage IN ('database', 'repository'));

-- For a file that didn't apply: the commit whose version of it Studio last applied, by path (a
-- JSON object). Studio applies what changed from there when it tries again.
ALTER TABLE settings_repo_applied ADD COLUMN bases TEXT NOT NULL DEFAULT '{}';
