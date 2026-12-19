-- The apps teammates keep for the user (docs/design/apps.md): a page of the teammate's Studio
-- repository, or a program in its computer. For a teammate whose settings live in its repository
-- the rows are what apps/<name>/app.yaml and jobs/<job>.yaml on main say; else they are the truth.
CREATE TABLE apps (
    id             TEXT PRIMARY KEY,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    teammate_id    TEXT NOT NULL REFERENCES teammates(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    title          TEXT NOT NULL,
    icon           TEXT NOT NULL DEFAULT '',
    page           TEXT NOT NULL DEFAULT '', -- a static app's file in the repository
    serve          TEXT NOT NULL DEFAULT '', -- JSON of store.AppServe for a served one
    sandbox_id     TEXT NOT NULL DEFAULT '', -- the computer it runs in; '' for the teammate's latest
    chat_id        TEXT NOT NULL DEFAULT '', -- the chat it was proposed in, which hears of its failures
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    UNIQUE (teammate_id, name)
);
CREATE INDEX apps_environment ON apps (environment_id, title);

-- A job of an app that starts when the app is opened: it doesn't start with its computer.
ALTER TABLE jobs ADD COLUMN on_demand INTEGER NOT NULL DEFAULT 0;
