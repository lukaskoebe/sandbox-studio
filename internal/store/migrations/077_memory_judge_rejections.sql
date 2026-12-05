-- Judge answers rejected as malformed, counted per pair (docs/memory.md). A pair whose answers
-- were rejected twice by the same model and prompt is not asked again, so a run that covers
-- the same window does not pay for it each time. A changed fact changes the pair's hash.
CREATE TABLE memory_judge_rejections (
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    pair_hash      TEXT NOT NULL,
    model          TEXT NOT NULL,
    prompt_version INTEGER NOT NULL,
    attempts       INTEGER NOT NULL,
    last_at        INTEGER NOT NULL,
    PRIMARY KEY (environment_id, pair_hash, model, prompt_version)
);
