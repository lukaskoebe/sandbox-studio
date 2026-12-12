-- A scheduled task's runs continue one thread (docs/teammates.md#scheduled-tasks): run_chat_id
-- is that chat, NULL until the first run of a schedule whose thread is "same" opens it, and
-- again once the chat is deleted. A run's turn_seq is the turn of its chat it went into: its
-- own turn, or the running one it was sent into; quiet is judged per run by it. NULL for runs
-- logged before, and for runs that didn't start.
ALTER TABLE teammate_tasks ADD COLUMN run_chat_id TEXT REFERENCES chats(id) ON DELETE SET NULL;
ALTER TABLE task_runs ADD COLUMN turn_seq INTEGER;
