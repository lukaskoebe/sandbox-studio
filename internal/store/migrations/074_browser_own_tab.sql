-- browser_own_tab: an agent may open a tab of its own in the teammate's browser, a throwaway
-- session that starts with a copy of the profile's logins, also while the user drives the
-- browser (docs/browser.md#tabs-of-their-own). On by default.
ALTER TABLE teammates ADD COLUMN browser_own_tab INTEGER NOT NULL DEFAULT 1;
