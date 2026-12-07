-- Scripting and rate limits of the MCP servers Studio owns (docs/design/mcp-scripting.md).
-- scripting lets agents call the server's tools as `studio mcp` commands and watch them,
-- with higher limits. The limits override the defaults of the server's scripting state, per
-- computer: reads and writes a minute, calls a day; 0 is the default.
ALTER TABLE mcp_servers ADD COLUMN scripting INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mcp_servers ADD COLUMN limit_reads INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mcp_servers ADD COLUMN limit_writes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mcp_servers ADD COLUMN limit_day INTEGER NOT NULL DEFAULT 0;

-- How many calls a row of the call log stands for: a limit's refusals of a computer's calls
-- of a tool in one minute share a row, so a program that keeps calling doesn't flood it.
ALTER TABLE mcp_calls ADD COLUMN count INTEGER NOT NULL DEFAULT 1;

-- Each computer's calls to each server on a day, Studio's local date, against the daily cap,
-- so a restart doesn't start the count again. extra is what the user allowed past the cap
-- that day; refused is set once they said Not today; approval_id is the card that asks.
CREATE TABLE mcp_call_days (
    sandbox_id  TEXT NOT NULL REFERENCES sandboxes(id) ON DELETE CASCADE,
    mcp_id      TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    day         TEXT NOT NULL,
    calls       INTEGER NOT NULL DEFAULT 0,
    extra       INTEGER NOT NULL DEFAULT 0,
    refused     INTEGER NOT NULL DEFAULT 0,
    approval_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (sandbox_id, mcp_id, day)
);
