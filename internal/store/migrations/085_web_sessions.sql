-- Studio's own browser sessions (internal/webauth): the cookie a login link, the desktop app,
-- the terminal UI and the studio command get on loopback. The cookie holds the session's ID
-- and a secret, of which only the hash is kept. Logging out deletes the row, and Sign out
-- everywhere every row. Cookies from before this table, which were signed and kept nowhere,
-- are refused (docs/design/remote-access.md, finding 2).
CREATE TABLE web_sessions (
    id          TEXT PRIMARY KEY,
    secret_hash BLOB NOT NULL,            -- SHA-256 of the secret in the cookie
    host        TEXT NOT NULL,            -- the Host it was made for, such as 127.0.0.1:7878
    user_agent  TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
);
