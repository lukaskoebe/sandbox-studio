# Diagnostics

Settings → Diagnostics (`components/settings/diagnostics.tsx`) has the host checks and a
report to paste into an issue. Studio sends neither anywhere.

## Host checks

The same checks as `studio doctor` and Settings → Runtime (`internal/doctor`,
`GET /api/system/doctor`, read tier): a line says how they went, "8 checks passed · 1 warning:
Disk space", over the list with each one's fix. **Run again** runs them again.

## The report

**Create report** calls `POST /api/system/diagnostics/report` (`createDiagnosticsReport`),
which runs the checks and writes a text report (`internal/diagnostics`):

- Studio's and msb's versions, and the OS and architecture;
- how many environments, computers, chats, teammates and MCP servers there are;
- the host checks, with the fixes of the ones that aren't ok;
- the last 500 lines of Studio's log.

Studio logs to stderr, which a service manager keeps in its journal, or to a file on Windows. The
server's logger also writes into a ring of its last 2,000 lines in memory
(`internal/logring`, `withRing` in `cmd/studio/main.go`), which the report reads; a restart
empties it.

### Anonymized before anyone sees it

The report goes through the replacer agents' reports use (`reports.Replacer`, see
[reports](reports.md#what-studio-takes-out)), with a numbered stand-in per value: the first host
reads `<host-1>` wherever it appears, in the checks and in the log, the next `<host-2>`, so the
log still says which lines are about the same thing. It replaces the names Studio knows in
every environment (environments, computers, teammates and their git names and emails, MCP
servers, forges with their user names and hosts, the local network list), the user Studio runs
as and the machine's name, Studio's data directory, email addresses, IP addresses other than
loopback, the user part of home folders, projects under `/workspace`, hosts that aren't public
services, URL paths, and secrets. The answer says how many things it replaced; the page shows
the report in a `pre` with **Copy** and **Save…** (a `.txt` download), and asks the user to read
it before sharing it.

The route is local only: it reads the host's log, so a paired device can't create one.

## Tests

`internal/diagnostics` (no name, host, path, address or email survives; the same value is the
same stand-in; the log is its last 500 lines), `internal/reports` (`Replacer`),
`internal/logring`, `TestDiagnosticsReport` in `internal/api`, and
`web/e2e/diagnostics.spec.ts`.
