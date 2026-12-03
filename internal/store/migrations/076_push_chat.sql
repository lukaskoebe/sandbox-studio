-- chat_id: the chat whose agent pushed, as its git told Studio (agentproto.GitChatHeader); ''
-- when it can't be told. The push's news goes to that chat's next prompt
-- (docs/git-review.md#decisions).
ALTER TABLE git_pushes ADD COLUMN chat_id TEXT NOT NULL DEFAULT '';
