-- A chat may have several turns to try again: a row each, by the turn that failed first.
CREATE TABLE turn_retries_by_turn (
    chat_id        TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    turn_seq       INTEGER NOT NULL,           -- the turn that failed first
    tries          INTEGER NOT NULL,           -- how often it was tried again, the next one included
    due_at         INTEGER NOT NULL,           -- 0 while the try runs
    try_seq        INTEGER NOT NULL DEFAULT 0, -- the running try's turn
    PRIMARY KEY (chat_id, turn_seq)
);
INSERT INTO turn_retries_by_turn (chat_id, environment_id, turn_seq, tries, due_at)
    SELECT chat_id, environment_id, turn_seq, tries, due_at FROM turn_retries WHERE due_at > 0;
DROP TABLE turn_retries;
ALTER TABLE turn_retries_by_turn RENAME TO turn_retries;
