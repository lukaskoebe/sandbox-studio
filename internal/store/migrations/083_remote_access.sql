-- Remote access (docs/remote-access.md): the devices paired with the remote listener, the CA
-- they trust, and what happened to them. The listener's addresses, port and name are a setting.
CREATE TABLE remote_devices (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    user_agent  TEXT NOT NULL DEFAULT '',
    secret_hash BLOB NOT NULL,            -- SHA-256 of the secret in the device's cookie
    paired_at   INTEGER NOT NULL,
    last_seen   INTEGER NOT NULL,
    last_ip     TEXT NOT NULL DEFAULT '',
    passkey     BLOB,                     -- a passkey's credential, from stage 2
    revoked_at  INTEGER                   -- NULL while the device may sign in
);

-- One CA at a time; making a new one replaces it, and every device installs it again.
CREATE TABLE remote_ca (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    cert       BLOB NOT NULL,             -- DER
    sealed_key BLOB NOT NULL,             -- PKCS #8, sealed by the vault
    suffix     TEXT NOT NULL DEFAULT '',  -- the user's own DNS suffix in its name constraints
    created_at INTEGER NOT NULL
);

-- Pairings, revokes, sign-ins from a new address and failed attempts. Failed attempts are
-- grouped per address and hour: bucket names the group, and count grows.
CREATE TABLE remote_log (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    at        INTEGER NOT NULL,
    kind      TEXT NOT NULL,
    device_id TEXT NOT NULL DEFAULT '',
    device    TEXT NOT NULL DEFAULT '',   -- the device's name at the time
    ip        TEXT NOT NULL DEFAULT '',
    detail    TEXT NOT NULL DEFAULT '',
    count     INTEGER NOT NULL DEFAULT 1,
    bucket    TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX remote_log_bucket ON remote_log(bucket) WHERE bucket != '';
