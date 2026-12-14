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

## The archive

`studio diagnostics` saves a gzipped tar for a bug report (`diagnostics.Archive`):
`README.txt`, which says what it holds, what was left out and exactly what was replaced, and
asks the user to read every file before sharing it; `report.txt`, the report above with every
VM Studio keeps (kind, status, CPUs, memory, disks) and the catalog's schema version besides;
and the last 1 MiB of `logs/studio.log`, `logs/studio-app.log`, the macOS LaunchAgent log and
the `.1` of each, and of the crash files of runs that crashed. One `reports.Replacer` goes
through every file, so a value reads the same stand-in in each. First the vault's values of 8
characters or more, and the string fields of those that are JSON (`diagnostics.SecretValues`),
anywhere; then the patterns of `reports.Anonymize`; then, for logs only, every host under a
public top-level domain but the services in `publicDomains`, runs of 32 or more lower-case hex
digits, the values of `host=`, `origin=`, `remote=`, `repo=`, `owner=`, `ref=`, `branch=` and
`secret=`, the values of `Authorization`, `Cookie` and `Set-Cookie` headers, and absolute paths
outside `systemRoots` after their first segment; and last the names Studio knows, secrets' names
and the repositories and branches of the last 180 days' pushes among them. Names are matched
with one `strings.Index` pass each over a lower-case copy, not a regexp each: six logs of 1 MiB
with 300 names take about 5 seconds. `Archive` stops when its context ends.

When the vault's values can't be read, the README and the command's output warn in capitals that
they weren't replaced. Without a running Studio the command opens the vault itself, read-only,
through the keychain (unless `KeychainLocked` says it is locked, as on Linux reading it then
prompts) or the key file, waiting the keychain's minute at most.

With a Studio running it comes from `POST /api/system/diagnostics/archive`
(`createDiagnosticsArchive`, local only, a plain handler as huma would buffer an answer that
isn't JSON anyway), which the command reaches signed in as the local owner (`tui.Connect`,
`Client.Raw`). Without one the command builds it: the host checks as `studio doctor` runs
them, the catalog opened read-only (`store.OpenReadOnly`, which refuses another schema: names
are then replaced by their patterns only, and a note says so), and whether msb runs each VM
from the process list.

## Crashes

A Studio that holds its data directory makes `logs/crash-<UTC time>.log` and points
`debug.SetCrashOutput` at it (`logfiles.StartCrashFile`): a fatal error writes its stacks there
besides stderr, which the Windows tray's Studio doesn't have and a journal rotates away. The
file stays empty otherwise, and stays after the run, as the marker of the last run: the next
start logs a warning when it isn't empty, and the doctor's **Last run** check
(`logfiles.LastRun`, the newest crash file but this run's) warns "Studio crashed last time:
<file>" until a run ends without one. A start removes the empty files of older runs and keeps
the five newest crashes (`TidyCrashes`). A run killed from outside, as by the out-of-memory
killer, leaves its file empty.

## Logs

Studio's log goes to stderr, which is a terminal, a systemd user journal, launchd's
`~/Library/Logs/Sandbox Studio.log` (macOS autostart) or `logs/studio.log` in the data
directory (a detached Studio: the app, `studio app`, `studio restart`); on Windows Studio
writes `logs/studio.log` itself. The Studio app's output goes to `logs/studio-app.log`.

`internal/logfiles` keeps them from growing while Studio runs. Windows' `studio.log` is a
`logfiles.Writer`, which moves the file to `.1` by rename before the write that would take it
past 10 MiB. The others are held open by another process (the launcher, launchd, the app), so
`logfiles.Watch` looks every minute and copies a log past 10 MiB to `.1` and empties it in
place (copy-truncate; every writer appends, so it writes on at the start). `.1` moves to `.2`
and `.3` first; three are kept. The journal is left to journald's limits.

## Tests

`internal/diagnostics` (no name, host, path, address or email survives; the same value is the
same stand-in; the log is its last 500 lines), `internal/reports` (`Replacer`),
`internal/logring`, `internal/logfiles` (rotation, crash files), `TestDiagnosticsReport` and
`TestDiagnosticsArchive` in `internal/api`, `TestOpenReadOnly` in `internal/store`, and
`web/e2e/diagnostics.spec.ts`.
