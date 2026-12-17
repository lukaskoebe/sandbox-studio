-- A subscription's week, as its provider's answers say how much of it is used, and each
-- teammate's estimated part of it (docs/teammates.md#a-share-of-the-week).
CREATE TABLE provider_weeks (
    provider_id TEXT PRIMARY KEY REFERENCES providers(id) ON DELETE CASCADE,
    used        REAL NOT NULL,    -- percent
    resets_at   INTEGER NOT NULL, -- seconds; names the week
    seen_at     INTEGER NOT NULL
);
CREATE TABLE teammate_weeks (
    teammate_id TEXT PRIMARY KEY REFERENCES teammates(id) ON DELETE CASCADE,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    resets_at   INTEGER NOT NULL,
    used        REAL NOT NULL     -- percent of the subscription's week
);
-- The percent of the week past which a teammate starts nothing without the user; 0 for no limit.
ALTER TABLE teammates ADD COLUMN week_share INTEGER NOT NULL DEFAULT 0;
-- Past its share, the turns of the day up to which the user allowed more.
ALTER TABLE teammate_turn_days ADD COLUMN week_until INTEGER NOT NULL DEFAULT 0;
