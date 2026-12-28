# Scheduled tasks (design)

Status: built (2026-10-18); [teammates](../teammates.md#scheduled-tasks) describes it as it is.
Where the build differs from the text:

- Home names a run's chat "scheduled" where a chat says "chat" (section 7), in place of a `⟳`,
  since the mark's column holds the session's state.
- An `hours` window ends before `toHour`, as a check-in's does: "Every 4 hours, 08:00–20:00"
  runs at 08:00, 12:00 and 16:00.
- Run now refuses with a 409 for any reason a run can't start, not only busy, and logs
  nothing. The API takes it for any task not done; the web shows it for scheduled ones.
- A run waits from the minute it first finds the teammate busy. The wait is kept in memory, so
  a restart begins it again.
- At most 24 missed runs are logged at once.
- A check-in leaves out every task with a schedule, a paused one too.
- A paused schedule has no `nextRunAt`.
- `lastRun` is a whole run: it also has its `id`, `taskId` and `dueAt`.
- A task marked done by the user or the teammate logs its current run done too. On a repeating
  task, `task_update_status done` answers with a note that the task stays and when it runs next.
- A run's chat keeps its title: the harness doesn't rename it.
- `GET .../teammates/{id}/task-runs` lists the latest 20 runs of all the teammate's tasks, for
  the Activity list.

Built later (2026-12-08, [agent-work-and-review.md](agent-work-and-review.md#5-schedules-and-reminders)):
[ends and quiet runs](#ends-and-quiet-runs), [schedules agents propose](#schedules-agents-propose),
the [turn budget](#turn-budget) and [reminders](#reminders), below section 8. They change
section 4 (the teammate proposes schedules now) and section 5 (a `PUT` keeps what it leaves out).

A task on a teammate's list can get a schedule. At the scheduled time, the teammate works on
that task in the task's thread ([below](#runs-continue-one-thread)): once, on a date and time, or again and again (on some days at
a time, or every few hours). Examples: "every weekday at 09:00, read the CI failures of the
night and open a fix", "on 2026-10-24 at 14:00, check that the release went out", "every 4
hours from 8 to 20, update the dependency report".

## 1. What exists

- **Tasks** ([teammates](../teammates.md#tasks)).
  - Fields: a title, details (8 KiB of markdown), a status (`open`, `in_progress`, `done`),
    a due day, and who created it.
  - The teammate reads and changes its own tasks with `tasks_list`, `task_create`,
    `task_update_status` and `task_add_note`.
  - A due day is a reminder only: nothing runs on it.
- **Check-ins (heartbeats)** ([teammates](../teammates.md#check-ins-heartbeats)).
  - Each teammate has one schedule: every N hours, inside a window of hours.
  - When one is due, `heartbeat.Service` starts a chat in the teammate's latest sandbox,
    with every open task in the prompt. It starts or resumes that sandbox first.
  - It skips the check-in, and logs why, when there's no provider, approvals wait, and so on.
  - It skips quietly while a heartbeat or a user turn runs.

A check-in asks "is anything worth doing?" and lets the teammate pick. A scheduled task says
what to do and when. The two share the hard part: a ready sandbox, a planned chat, the skips.
So scheduled tasks reuse the check-in machinery, and they are not a second kind of object.

## 2. The schedule

A task has no schedule, or exactly one, in the Studio host's local time, like check-ins:

| `repeat` | Fields | Runs |
|---|---|---|
| `once` | `date` (YYYY-MM-DD), `time` (HH:MM) | once, at that moment |
| `days` | `days` (any of `mon`…`sun`), `time` | on those days at that time; all seven days is "daily" |
| `hours` | `everyHours` (1–24), `fromHour`, `toHour` | every N hours inside the window, counted from `fromHour` |

`paused: true` keeps the schedule and stops the runs. The web writes the sentence out: "Every
weekday at 09:00", "Once, Fri 24 Oct at 14:00", "Every 4 hours, 08:00–20:00".

A cron expression was considered. It's more flexible, but harder to read and to validate, and
these three forms cover the examples. The stored form leaves room for a `cron` repeat later.

## 3. A run

When a run is due, the scheduler:

1. **Checks the teammate**, the same way a check-in does: a provider with a key, a sandbox
   (the task's `sandboxId` if it has one, otherwise the latest), a VM. It starts or resumes the
   sandbox and waits up to 90 seconds for the agent.
2. **Waits instead of skipping** when it's busy: a user turn running in the sandbox, approvals
   waiting there, or the task's previous run still running. A scheduled time is a promise, so
   the scheduler tries again every minute for up to 30 minutes. Then it skips the run and logs
   why. A reason the user can fix (a provider without its sign-in or key, a teammate without a
   provider, a sandbox that has no VM or didn't start, the turns of the day used) is logged
   `skipped` at once and tried again until the hour catch-up allows is out: fixed in time, the
   run starts in the skip's place; else it is `missed` with the reason. Home shows such a run as
   one line with the fix and Run now (see [teammates](../teammates.md#routines)).
3. **Starts a new chat for the run.** The chat is titled after the task and the run's time
   ("CI triage · Mon 20 Oct 09:00"), and the chat list marks it as scheduled. Its prompt:
   - The fixed request: "Scheduled run of your task below. Do it now, then report what you
     did in a short final message. Record anything the next run should know with
     task_add_note."
   - The task, inside `<studio-tasks>` tags, fenced as check-ins are. The task's text is
     data.
4. **Logs the run**: started, done, skipped (with the reason) or missed, with the chat's ID.

Each run gets a new chat, so it starts with a clean context. What carries over from run to
run is the task's details (its notes) and the teammate's memory.

**Status.**

- A one-off task goes `in_progress` when its run starts. The teammate marks it `done` as
  usual.
- A repeating task stays `open`. When the teammate calls `task_update_status done` on it, only
  the current run is done: the run is logged done, and the task waits for its next time.
- When the user sets a repeating task to `done`, its schedule ends.

**Missed runs.** Studio may have been off at the scheduled time. If it starts again less than an
hour late, the latest missed time still runs. Older misses are logged as missed ("Studio was
not running"), and the schedule carries on. A paused schedule logs nothing.

**Check-ins leave scheduled tasks out.** A task with a schedule runs at its own times. A
check-in that also took it would run it twice. Its prompt says how many scheduled tasks there
are, and that they aren't its job.

## 4. Who may schedule

- **The user** sets, pauses and removes schedules: on the Tasks tab, and via the API.
- **The teammate proposes.** Every run calls a model on the user's key, so an agent that
  could schedule itself could spend without limit: its schedules wait on a card
  ([below](#schedules-agents-propose)), and the [turn budget](#turn-budget) bounds the runs.
  `tasks_list` shows each task's schedule and its next run, so the teammate knows the plan.

**Bounds.**

- At most 20 scheduled tasks per teammate.
- `hours` runs at most once an hour.
- One run per task at a time.
- Each run starts one turn. Nothing loops by itself.

## 5. API and store

- `Task` gains:
  - `schedule` (the object above, or absent);
  - `sandboxId` (optional; empty means the latest sandbox);
  - read-only `nextRunAt` and `lastRun`: `{at, outcome, reason, chatId}`.
- `POST` and `PUT .../tasks` take `schedule` and `sandboxId`. A `PUT` keeps the fields it
  leaves out ([below](#ends-and-quiet-runs)); `removeSchedule: true` takes the schedule away.
- `POST .../tasks/{task}/run` starts a run now, for "Run now". It obeys the same checks, but
  doesn't wait: busy is a 409 that says why.
- `GET .../tasks/{task}/runs` returns the task's run log, newest first, at most 100 runs.
- **Migration 040.**
  - `teammate_tasks` gains `schedule` (JSON text), `sandbox_id`, `next_run_at`.
  - A new table `task_runs`: `id`, `environment_id`, `teammate_id`, `task_id`, `due_at`, `at`,
    `outcome`, `reason`, `chat_id`.
  - `chats` gains `task_id`, which marks a scheduled run's chat as `heartbeat` marks a
    check-in's. Memory leaves those chats out, as it does heartbeats.
- `next_run_at` is computed when the schedule is saved and after each run. Each minute, the
  scheduler reads the tasks with `next_run_at <= now` and an unpaused schedule. It's
  `heartbeat.Service`, which now beats check-ins and runs tasks, sharing `ready`, the provider
  checks and the plan.
- Changes publish the `tasks` event, as now.

## 6. The web

- **The task dialog** gets a Schedule field: Off, Once, Days or Every N hours. Each choice shows
  its own inputs: a date, toggles for the weekdays, an hour window. A Sandbox picker defaults
  to "Latest sandbox".
- **The task list** shows a scheduled task's sentence and next run ("⟳ Weekdays 09:00 · next
  Mon 09:00"), and its last run with its outcome. A Run now button sits next to Edit.
- **The Activity list** on the Tasks tab already shows check-ins. It merges in the task runs:
  a started run links its chat, and a skipped or missed run says why.
- **The teammate's conversation** shows a run's turn like any chat turn, with a "Scheduled"
  marker.

## 7. The TUI

Home's chat rows ([tui-sessions](tui-sessions.md)) mark a scheduled run's chat with `⟳`. A run
that turns blocked or done is shown like any other session. The TUI has no task screens, so
schedules are set in the web.

## 8. Tests

- `Next` (the next run of a schedule after a time) gets table tests: DST changes, the end of
  a month, an `hours` window that ends at midnight, past `once` times.
- The scheduler gets tests with fakes for the clock, the sandbox, the chat and the harness, as
  check-ins do. They cover due, wait and then run, wait and then skip, missed, catch-up, a
  repeating task's done, and the check-in leaving scheduled tasks out.
- An e2e test of the web dialog: set a schedule, see the sentence and the next run, Run now.

No test calls a model.

## Ends and quiet runs

Built 2026-12-08. Every schedule may have an end and may be quiet (`internal/tasks/schedule.go`,
`internal/heartbeat/quiet.go`).

- **An end.** `until` (YYYY-MM-DD) is the last day it runs; `runs` (1 to 1000) the number of
  runs it starts. A `once` schedule ends by itself and keeps neither. `scheduleRuns` counts the
  runs started since the schedule was set; `nextRunAt` is empty once the end is reached, and the
  list says "3 of 5 runs · ended". The task stays, with its schedule, for the user to renew.
- **Quiet runs** (`quiet: true`, "Only tell me when something changed"). Studio decides from its
  own records, not the agent's word. The first turn of a scheduled run is quiet when it ended
  normally (`end_turn`) and, between its start and end, the computer:
  - raised no card, other than one the security level decided at once;
  - made no MCP call that isn't a read (`readOnlyHint`), and wasn't refused;
  - pushed nothing;
  - changed no files: the turn's snapshot shows none, and a turn without one counts as changed.

  Quiet is judged per run since runs share a thread ([below](#runs-continue-one-thread)): the
  run (`task_runs.quiet`), its message (`run.quiet`) and the chat (`chats.quiet`, as quiet as
  its latest run) are marked. A quiet chat is not unread on the web and not news in the TUI;
  chat lists say "Quiet run" where they say "Scheduled". A later turn of the user's or the
  agent's own in the thread ends the latest run's quiet. Run now is never quiet: the user asked
  for it. The tasks sheet folds a task's quiet runs in a row into one
  line ("3 quiet runs of “Inbox”") and counts them under Activity ("2 runs were quiet").
- **A `PUT` keeps what it leaves out.** A field the request doesn't send stays, and so do a
  schedule's `until`, `runs` and `quiet` when the schedule it sends leaves them out, so the TUI
  and older pages don't drop them. `removeSchedule: true` takes the schedule away. The web sends
  the end and quiet with every schedule, empty to clear them.
- Migration 092 adds `schedule_runs` to `teammate_tasks`, `quiet` to `chats` and `task_runs`.

## Runs continue one thread

Built 2026-12-12 (`internal/heartbeat/thread.go`, migration 107). Every run of a task went into
a chat of its own, so an hourly task opened a chat an hour and its agent started from nothing
each time. Now a schedule's `thread` is `same` (the default, for existing schedules too) or
`new`:

- `teammate_tasks.run_chat_id` is the task's thread, titled after the task. A run sends into it
  as reminders and job news write into an existing chat; a thread that was deleted, moved to
  the terminal, lost its session or is on another computer or harness is replaced.
- The agent's session goes on from run to run. A run whose turn ended with the context at
  least half full is followed by Studio's `/compact` (every harness takes it); a run that still
  finds it that full, or a thread whose turns never said how full it is, starts a new session
  in the thread (`chat.Service.NewSession`) with the last run's final message, about 2 KB, and
  the path of the task's notes.
- Each run's message carries `run` (`chat.FromRun`); the chat shows a divider, "Scheduled run ·
  Mon 09:00", with Studio's message folded under it, and folds a quiet run to that line.
  `task_runs.turn_seq` is the turn a run went into.
- A run due while the thread works goes into the last run's turn as a message (`steered`)
  rather than waiting; while the user's turn runs there, or the agent takes no messages
  mid-turn, it waits in the thread's queue, logged `queued`, and is settled each tick: started
  once its message went, skipped with why once it is off the queue (removed, or lost as Studio
  stopped). Only the task's thread counts as working; another chat of the task's holds a run
  up as before.
- A quiet run doesn't hide earlier news: a chat turning quiet keeps `chats.news_rev`, the rev of
  its news before, which the web compares with what the viewer saw.
- The agent is released a minute after the run's turn (`runIdle`), also in a thread that had
  earlier runs: a run's message makes it unattended again.
- Check-ins continue a thread of their own too ([below](#check-ins-continue-one-thread)).

<a id="tried-again"></a>
## Tried again after a limit

A turn nobody is behind (a scheduled run, a check-in, a reminder, a job's or a watch's news, a next
step the agent set itself) that ends because the model's provider is at a limit or down is kept in
`turn_retries` (migrations 131 and 133, `internal/retry`), a row for each such turn, and tried again:

- **When.** One to six minutes after the limit resets, at random (`margin`, `spread`), so that the
  chats that met the same limit don't all come back in one minute: what the provider's answer says, or the agent's error
  ("resets 11:10am (UTC)", "try again in 4 hours"), else after 30 minutes. After an outage in 5
  minutes, then 10, 20, 40 and 60, each up to half as long again, by 5 minutes at most. The time
  is drawn once, kept in `turn_retries`, and is the one the chat and Home show. Six tries at most. A teammate with a
  [fallback](../teammates.md#fallback) goes on with that instead, and is tried again only when the
  fallback fails too.
- **What.** The same message with the same run ID, when the agent had done nothing; else a note to go
  on where it stopped and not to do things twice, which quotes the message when the chat had other
  turns since.
- **Not.** Once anyone wrote in the chat. A run also not when the routine's next run comes first or
  came since, nor once the schedule is paused, removed or its task done; that holds for runs only, not
  for a reminder or a job's news in the same thread. Run now and the user's messages aren't tried
  again, nor is another teammate's question, which is told at once that there is no answer.
- A try waits up to an hour while another chat works on the computer, and always for a turn of its own
  chat; it starts the computer when it is off, and counts toward the turns of the day. Past those it
  goes tomorrow, or an hour later while the card asking for more waits, spread out the same way,
  without using up a try.
- A try that Studio's stop kept from its chat goes at the next start. One whose turn had begun was cut
  off like any other turn, and the chat says so.
- The next message of a chat whose last turn ended this way, a try, a reminder or the user's, starts
  with a note that the user didn't stop it (`chat.failedNote`;
  [harnesses](../harnesses.md#claude-subscription-chats), "Steering").
- The chat says "Studio tries this again at 11:14, unless you write here first", and Home says it
  after the failure.

## Check-ins continue one thread

Built 2026-12-12 (migration 111), the second step of the same change: a teammate's check-ins
opened a heartbeat chat each, so a teammate checking in every two hours left five chats a day,
each holding an agent. Now they go the way a task's runs go, by the same code: `thread.go`'s
`routine` is a task's schedule or a teammate's check-ins, and `sendRun`, `sendInto`, the quiet
judgment (`quiet.go`) and `compact` take either. The store's thread functions
(`internal/store/threadruns.go`: `LastRunOfChat`, `SetRunTurn`, `QueuedRuns`, `SkipQueuedRun`,
`SetRunsQuiet`) read and write both logs, `task_runs` and `teammate_heartbeats`, as a run's ID
names it in one of them.

- **The switch.** The check-ins' `thread` is `same` (the default, also for existing teammates:
  `teammates.heartbeat_thread` is `''`) or `new`; `quiet` is new for check-ins (default off, so
  they stay news as before). Both are in the check-ins' settings, the Routines row ("one thread
  · quiet", "a thread per check-in"), the API's `Heartbeat`, and the options line of
  `tasks/check-ins/schedule` (`thread=new quiet model=…`).
- **The thread** is `teammates.heartbeat_chat_id`, a heartbeat chat titled "Check-ins"
  (`title_set`, so the harness doesn't rename it), in the teammate's latest computer. A thread
  deleted, moved to the terminal, without its session, or on another computer or harness is
  replaced; the latest computer changing replaces it too, since check-ins go there.
- **Each check-in** is logged with its ID before its message goes, which carries `run` with
  `checkIn: true`; the chat shows "Check-in · Sat 09:00". `teammate_heartbeats` gains
  `turn_seq`, `quiet` and the `queued` outcome (rebuilt for the check).
- **Due while the last works.** Only the check-in thread counts as working: a check-in due while
  the last one runs there is steered into its turn, or queued behind the user's turn and settled
  as a queued run is. Another check-in chat still running (one of its own, or the thread on an
  old computer) or a turn elsewhere in the computer lets the check-in pass quietly, as before.
- **Compaction and new sessions** as for a task's runs; the last check-in's report goes in
  `<studio-last-check-in>` tags, fenced. Check-ins have no notes path.
- **Quiet** is judged per check-in for quiet check-ins, with the same records and the same
  `news_rev` keeping earlier news. The web labels such a chat "Quiet check-in".

## Schedules agents propose

Built 2026-12-08 (`internal/tasks/propose.go`). `task_create` and `task_schedule` take a
schedule, flat so the `studio` command takes it as flags: `repeat`, `date`, `time`, `days`
(`mon,wed`, `weekdays` or `daily`), `every_hours`, `from_hour`, `to_hour`, `until`, `runs`,
`quiet`, and a `reason` for the card. `task_create` makes the task at once and proposes its
schedule, once the schedule and reason pass the proposal's checks (a schedule whose times
have passed makes no task); `task_schedule` (`studio task schedule <id>`) proposes one for a task the teammate
has, and with `--remove` proposes taking it away.

- **A `task.schedule` card.** The schedule waits until the user answers. The card shows the
  whole task text, the schedule in Studio's time, its end, whether its runs are quiet, the
  computer the runs go to, the first run, and that the teammate can add notes to the task (each
  run reads it as it is then). A change shows the schedule before and after. **Apply**
  sets it; **Decline…** keeps the task as it was, with an optional note the agent reads in
  `approval_status`; Ignore closes it.
- **It must end.** A proposed schedule has `until` or `runs`, or runs `once`; one without is a
  tool error that says so.
- **Pinned to its computer.** The runs go to the computer that proposed it, whose rules and MCP
  servers the user approved with it (`scheduleBy: teammate`). Deleting that computer ends the
  schedule, and its log says why (a trigger in migration 093). The tasks sheet says "Set by Atlas,
  on api".
- **The user's schedules change only by a proposal.** An agent changes no schedule itself; each
  change is a new card showing before and after. Taking away a schedule the teammate set
  needs no card: the agent may always give up its own runs.
- **Made against the schedule it shows.** The card keeps a `base` of the task's schedule, who
  set it and its computer when proposed. Allow checks it in the transaction that sets the
  schedule: once the user changed, paused or removed the schedule, Allow changes
  nothing, answers 409 "the task's schedule changed since this was proposed", and closes the
  card as `outdated` ("The schedule changed since" in Activity); the agent reads in
  `approval_status` that it can propose again. A removal card likewise removes only the schedule
  it shows.
- **Bounds.** A new proposal for a task replaces its card while it waits, at most 5 an hour per
  task; at most 5 proposals of a teammate wait at once; the reason is at most 500 characters.
  The 20 scheduled tasks per teammate count at Allow, as the tasks are then. A teammate's call answers at once with
  `awaiting approval` and the approval ID.
- The user editing the times of a teammate's schedule makes it the user's; pausing it or making
  it quiet keeps it the teammate's.
- "Schedule without asking" is not built; it is one of the outcomes of the rules for an
  always-on agent ([agent-work-and-review.md](agent-work-and-review.md#9-always-on-agents-whats-left)).

## Turn budget

Built 2026-12-08 (`internal/budget`). A teammate may start 48 turns a day without the user by
default: scheduled runs, reminders, MCP watch messages, job messages, and its harness's own
turns (Claude Code waking on a background task's end). The user's messages, Run now and
check-ins don't count. The day is Studio's local date.

- **One function.** Each sender calls `budget.Spender.Spend(ctx, sandbox, kind)` before it
  starts the turn, with `kind` one of `schedule`, `reminder`, `watch`, `job`, `own`. The
  `Verdict` is `OK` (the turn is counted), a `Card` to wait for, `Until` a time while the card
  the user closed holds the turns, or `Refused` after Not today, each with a `Reason` for logs,
  the agent and the user.
- **Next steps** an agent starts itself at level Acts are the kind `next`, with a limit of their
  own a day besides ([working on its own](gates-and-grants.md#working-on-its-own)).
- **Past the budget** Spend raises one `teammate.budget` card a day per teammate: "Atlas has
  used its 48 turns of the day", with the turns of each kind. **Allow 24 more** adds 24 to that
  day; **Not today** refuses the rest of the day. Closing the card holds the turns for an hour,
  then asks again: they wait as for the card, rather than being refused. A card of a day before
  closes as "Day ended"; once the user raises the budget in settings, the next turn closes it
  as "Budget raised".
- **What waits.** A scheduled run waits for more turns, logged skipped, for up to an hour past
  its time, then it is missed with the reason; a reminder stays pending and retries; watch and
  job news go to Home; an own turn of the harness is stopped, as Stop does. Not today holds runs
  the same way (a budget raised within the hour lets them go), fails reminders and stops own
  turns.
- **The setting.** `GET` and `PUT /api/environments/{env}/teammates/{id}/turns` (`perDay`, 0 to
  1000, 0 for no limit) on the teammate's settings, with the day's count. Changing it is a
  step-up action from a remote device (`internal/api/tiers.go`).
- **Jobs** spend a `job` turn when a job's end is written into its chat
  (`internal/api/jobs.go`, as watch news does in `mcpwatch.go`); past the budget the news goes
  to Home.
- Migration 093 adds `turn_budget` to `teammates` and the `teammate_turn_days` table.

## Reminders

Built 2026-12-08 (`internal/reminders`). `studio remind --in 20m "check the deploy"` (or `--at
14:30`, `--at <RFC 3339>`) wakes the same chat once, a timed watch:

- **Bounds.** Up to 20 pending reminders per chat (migration 116 dropped the one-per-chat
  index, 2026-12-14): a new one adds to them, `--replace <id>` swaps one, and the answer lists
  the pending ones. Reminders of a chat due together go in one message, a line per note.
  At least a minute ahead, at most 7 days; a note of at most 1000 characters. `--in` takes Go
  durations with days before them (`20m`, `1h30m`, `3d`); `--at HH:MM` is the next such time.
  The answer echoes the time in Studio's local time ("14:25 (CET)").
- **Delivery.** Every 15 seconds Studio looks for due reminders. It counts a turn of the
  [budget](#turn-budget), starts or resumes the computer, and writes the note into the chat
  after a turn that runs, as Studio's message, never the user's: "Reminder you set at 14:05:
  check the deploy". The agent reads a line before it that says the message is from Studio,
  from its own `studio remind`. The chat shows it outlined, with "Studio, from the agent's
  reminder" under it.
- **Ends.** Sent; cancelled by the agent (`studio remind --cancel <id>` or `all`) or the user (Cancel in the
  chat, the computer's Details or Activity); replaced by a newer one; dropped when the chat is
  handed to the terminal (a deleted chat takes its reminders with it); failed when the budget
  was refused or Studio couldn't write into the chat. `studio remind` alone lists them.
  It is marked sent right before its message is queued, only while it is still pending: one
  cancelled or replaced while its computer starts writes nothing, and one that ended before
  Studio got to it spends no turn.
- **Where it shows.** Above the chat's composer ("Reminder Atlas set: Studio writes it here at
  14:25"), on the computer's Details (Reminders), and in Activity (`chat.reminder` records:
  set, then what became of it). The TUI shows none yet.
- **Not on the watches' table.** Reminders have their own (`chat_reminders`, migration 094):
  a watch polls a tool, a reminder has only a time. They share the delivery: the chat's queue,
  the computer started for it, Studio's framing.
- `GET /api/environments/{env}/reminders` (`sandboxId`, `chatId`, `live`) lists them, pending
  first, ended ones for a week; `POST .../reminders/{id}/cancel` cancels one.
