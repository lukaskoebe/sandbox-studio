-- always_approve_tasks: a teammate whose settings live in its Studio repository changes the
-- title or brief of a task the user made without a proposal: its push to main lands at once,
-- and Studio records it as an approved proposal, which the activity log keeps. Off by default.
ALTER TABLE teammates ADD COLUMN always_approve_tasks INTEGER NOT NULL DEFAULT 0;
