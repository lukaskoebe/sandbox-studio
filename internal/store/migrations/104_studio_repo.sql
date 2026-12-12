-- The teammate keeps a Studio repository, cloned at ~/studio in its computers
-- (docs/design/studio-repository.md). Off until the user turns it on.
ALTER TABLE teammates ADD COLUMN studio_repo INTEGER NOT NULL DEFAULT 0;
