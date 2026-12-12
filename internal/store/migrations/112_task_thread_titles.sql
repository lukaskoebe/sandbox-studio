-- A task's thread is a routine's thread (store.Chat.RoutineThread): a task's chat whose title is
-- set, as the check-in thread's is. The user's turns in it count as a chat's. Threads made before
-- are marked: the chats teammate_tasks.run_chat_id names.
UPDATE chats SET title_set = 1 WHERE task_id != '' AND id IN (SELECT run_chat_id FROM teammate_tasks WHERE run_chat_id IS NOT NULL);
