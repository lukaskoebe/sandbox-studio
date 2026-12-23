-- The other computers' Studios that this one connects to over SSH
-- (docs/design/connected-studios.md). Their logins are never kept: Studio gets one each time it
-- connects.
CREATE TABLE studios (
    id         TEXT PRIMARY KEY, -- the name in its address, studio-<id>.localhost
    name       TEXT NOT NULL,
    host       TEXT NOT NULL UNIQUE, -- what ssh is given: a Host of ~/.ssh/config, or user@host
    port       INTEGER NOT NULL,     -- the port that Studio listens on, on its own computer
    program    TEXT NOT NULL DEFAULT '', -- the studio command there; '' finds it
    created_at INTEGER NOT NULL
);
