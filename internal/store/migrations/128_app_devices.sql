-- Served apps that paired devices may open (docs/design/apps.md, "On paired devices"), a switch
-- of the host's, off for every app. Each has a TLS port of its own on the remote listener's
-- addresses, which is its origin in the device's browser.
ALTER TABLE apps ADD COLUMN devices INTEGER NOT NULL DEFAULT 0;
ALTER TABLE apps ADD COLUMN device_port INTEGER NOT NULL DEFAULT 0;

-- The ports ever given to apps. A port goes to no other app, also once its app is gone: a page of
-- the old one still open on a device would share the new one's origin.
CREATE TABLE app_ports (
    port   INTEGER PRIMARY KEY,
    app_id TEXT NOT NULL UNIQUE
);
