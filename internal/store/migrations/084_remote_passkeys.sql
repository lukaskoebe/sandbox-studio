-- Passkeys on paired devices (docs/design/remote-access.md, stage 2). A device may have more
-- than one, so they get a table of their own instead of stage 1's passkey column. Revoking a
-- device deletes its passkeys.
CREATE TABLE remote_passkeys (
    id              BLOB PRIMARY KEY,         -- the WebAuthn credential ID
    device_id       TEXT NOT NULL REFERENCES remote_devices(id),
    rp_id           TEXT NOT NULL,            -- the listener's name it was made for
    public_key      BLOB NOT NULL,            -- COSE
    sign_count      INTEGER NOT NULL DEFAULT 0,
    transports      TEXT NOT NULL DEFAULT '', -- comma-separated, as the browser named them
    aaguid          BLOB,                     -- which kind of authenticator made it
    backup_eligible INTEGER NOT NULL DEFAULT 0, -- it may sync, through iCloud Keychain or Google Password Manager
    backup_state    INTEGER NOT NULL DEFAULT 0, -- it is synced now
    created_at      INTEGER NOT NULL,
    last_used       INTEGER                   -- NULL until its first check after it was made
);
CREATE INDEX remote_passkeys_device ON remote_passkeys(device_id);

-- When a device last signed in with a passkey: its 90 days count from then instead of from its
-- pairing. NULL until the first.
ALTER TABLE remote_devices ADD COLUMN signed_in_at INTEGER;
ALTER TABLE remote_devices DROP COLUMN passkey;
