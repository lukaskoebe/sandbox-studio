-- The TLS port on which paired devices open the preview of a computer's port (docs/design/apps.md,
-- "Previews"): its origin in the device's browser. A preview keeps its port, so that the page
-- keeps its storage; one that wasn't opened for a month can lose it to another, whose first
-- visit then clears what the old one left (reused).
CREATE TABLE device_previews (
    device_port INTEGER PRIMARY KEY,
    sandbox_id  TEXT NOT NULL,
    port        INTEGER NOT NULL,
    opened_at   INTEGER NOT NULL,
    reused      INTEGER NOT NULL DEFAULT 0,
    UNIQUE (sandbox_id, port)
);
