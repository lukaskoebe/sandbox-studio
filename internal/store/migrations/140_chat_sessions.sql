-- The agent sessions of a chat that went from one harness to another, one for each harness
-- (docs/teammates.md#switching-a-chats-agent). chats.acp_session_id is the active one's, and its
-- row here says what it knows. A chat that never switched has none.
CREATE TABLE chat_sessions (
    chat_id    TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    harness    TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '', -- as it was when the chat left it; the chat has the active one's
    seen_seq   INTEGER NOT NULL DEFAULT 0, -- the turn up to which it knows the conversation
    first_seq  INTEGER NOT NULL DEFAULT 1, -- the first turn that can be its own
    PRIMARY KEY (chat_id, harness)
);

-- The harness each turn ran on.
ALTER TABLE chat_turns ADD COLUMN harness TEXT NOT NULL DEFAULT '';
UPDATE chat_turns SET harness = (SELECT harness FROM chats WHERE chats.id = chat_turns.chat_id);
