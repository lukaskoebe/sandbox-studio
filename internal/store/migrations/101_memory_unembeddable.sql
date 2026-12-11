-- Chunks whose text ended the embedding model's process twice (a native crash or a hang in
-- llama.cpp): they stay searchable by keywords, and the worker doesn't embed them again with
-- this model. A new model tries them again.
CREATE TABLE memory_unembeddable (
    chunk_id   INTEGER PRIMARY KEY REFERENCES memory_chunks(id) ON DELETE CASCADE,
    model      TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
