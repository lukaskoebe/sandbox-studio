-- How long a teammate's agents think before they answer, and a chat's own choice
-- (docs/teammates.md#thinking-level): low, medium, high, xhigh or max. '' leaves it to the model,
-- for a chat to its teammate.
ALTER TABLE teammates ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE chats ADD COLUMN effort TEXT NOT NULL DEFAULT '';
