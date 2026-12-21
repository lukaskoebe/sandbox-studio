-- Answers to what an agent asked that nothing of it waited for: its chat's next prompt says them
-- (docs/approvals.md#how-the-agent-hears-of-an-answer).
CREATE TABLE untold_decisions (
    approval_id    TEXT PRIMARY KEY REFERENCES approvals(id) ON DELETE CASCADE,
    environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    sandbox_id     TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    chat_id        TEXT NOT NULL DEFAULT '', -- the chat that asked; '' when unknown
    decided_at     INTEGER NOT NULL
);
CREATE INDEX untold_decisions_sandbox ON untold_decisions (sandbox_id, decided_at);
