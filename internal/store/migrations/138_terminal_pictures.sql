-- The pictures of the conversations in a computer's terminals (docs/harnesses.md, "Pictures in a
-- terminal"): where each is on the computer, how it came there (pasted, read or made) and, for a
-- pasted one, its number in the prompt ("[Image #1]"). The files stay on the computer.
CREATE TABLE terminal_pictures (
    sandbox_id TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    terminal   TEXT NOT NULL,
    path       TEXT NOT NULL,
    how        TEXT NOT NULL,
    n          INTEGER NOT NULL DEFAULT 0,
    at         INTEGER NOT NULL, -- unix milliseconds
    PRIMARY KEY (sandbox_id, terminal, path)
);
