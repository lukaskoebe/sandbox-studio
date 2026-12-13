-- A task's notes (task_add_note) for a teammate without a Studio repository: a JSON list of
-- {at, text}, newest last, kept apart from the task's details, which are the user's brief.
-- Notes appended to the details before stay there.
ALTER TABLE teammate_tasks ADD COLUMN notes TEXT NOT NULL DEFAULT '';
