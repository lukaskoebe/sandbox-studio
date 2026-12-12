-- The environment's template sources and model prices (docs/design/studio-repository.md,
-- phase 5): what templates/<name>/ and pricing.yaml of the environment's repository hold.
--
-- A template source is a named build source: its spec (template.yaml, as written) and, when it
-- keeps its setup script in a file of its own, that script (setup.sh). Either may be empty for a
-- moment while a change of the other lands; a source with neither is gone. Whether it needs a
-- build is worked out from the templates built from it, never kept.
CREATE TABLE template_sources (
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    name           TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
    spec           TEXT NOT NULL DEFAULT '' CHECK (length(CAST(spec AS BLOB)) <= 65536),
    setup          TEXT NOT NULL DEFAULT '' CHECK (length(CAST(setup AS BLOB)) <= 65536),
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (environment_id, name)
);

-- A model's price for Studio's own model calls, in US dollars per million tokens: it takes the
-- place of the price Studio knows, or prices a model Studio has none for.
CREATE TABLE model_prices (
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    model          TEXT NOT NULL CHECK (length(model) BETWEEN 1 AND 128),
    input          REAL NOT NULL CHECK (input >= 0.01 AND input <= 1000),
    output         REAL NOT NULL CHECK (output >= 0.01 AND output <= 1000),
    PRIMARY KEY (environment_id, model)
);
