-- A chat may hold several pending reminders (up to a limit the reminders service keeps), each
-- with its own time and note: a new one no longer replaces the one before.
DROP INDEX chat_reminders_pending;
CREATE INDEX chat_reminders_chat ON chat_reminders (chat_id) WHERE state = 'pending';
