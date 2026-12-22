-- The size of a sandbox's root disk once it was enlarged, so that a rebase or a fork makes the
-- next VM with it; 0 for the size every VM starts with.
ALTER TABLE sandboxes ADD COLUMN root_mib INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rebases ADD COLUMN root_mib INTEGER NOT NULL DEFAULT 0;
