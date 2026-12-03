-- context_window: an OpenAI-compatible provider's model context window in tokens, 0 when
-- unknown. OpenCode and Codex compact a conversation and report how full it is only for a
-- model whose window they know (docs/harnesses.md#context-and-compacting).
ALTER TABLE providers ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;
