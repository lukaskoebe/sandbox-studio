-- browser_own_localhost: an agent's clicks and typing on its own computer's localhost, at a
-- port Studio forwarded from that computer, go through without an approval
-- (docs/browser.md#localhost). On by default.
ALTER TABLE teammates ADD COLUMN browser_own_localhost INTEGER NOT NULL DEFAULT 1;
