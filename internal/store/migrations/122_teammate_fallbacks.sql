-- The model a teammate's chats go on with while its own provider is at a limit or down
-- (docs/teammates.md#fallback).
CREATE TABLE teammate_fallbacks (
    teammate_id TEXT PRIMARY KEY REFERENCES teammates(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    model       TEXT NOT NULL DEFAULT '', -- '' for the provider's own
    until       INTEGER,                  -- in use until then
    reason      TEXT NOT NULL DEFAULT ''  -- why it is in use
);
