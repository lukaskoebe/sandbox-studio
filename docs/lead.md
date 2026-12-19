# Lead

Lead is a teammate without a computer that writes up each environment's day: what waits for
the user, what each teammate finished, has open or is blocked on, what shipped, and what it
cost, and answers the user's questions about a day. Studio fills in every number, state and
link from its own records; the environment's utility model only writes the sentences. On the
user's request Lead also makes plans: messages to teammates that Studio sends only once the
user approved them as they stand, follows up on their answers, and drafts plans on its own
for the user's standing orders. Beyond that it has no tool that acts on a teammate, a
computer or an approval.

Code: `internal/lead` (the service, facts, prompts and views; `ask.go` for questions,
`plan.go` for plans and follow-ups, `orders.go` for standing orders, `integration.go` for the
plan's approval), `internal/store/lead.go`, `067_lead.sql` to `070_lead_orders.sql`,
`internal/api/lead.go`, `leadplans.go` (which sends the messages) and `leadorders.go`; the
web's `components/lead/` and `lib/lead.ts`; the TUI's `internal/tui/lead.go`. Design: the
meta-agent concept and mocks.

## Data

Days are local dates (`YYYY-MM-DD`) in Studio's time zone, since the day is the user's.

- `lead_settings`, one row per environment, made on first read: the name (Lead), when the day
  is written (`write_at`, minutes after midnight, 18:00) and on which days (`days`, a bit per
  weekday, Monday bit 0, weekdays by default), `skip_quiet` (no day without turns),
  `own_computers` (the user's own computers are part of the day, off), `show_costs`,
  `heading`, `daily_limit` (USD × 10^6, $1), `notify` (`waiting`, `always`, `never`) and
  `follow_ups` (a follow-up in a thread the plan started goes without asking, off).
- `lead_days`: a written day: when and why (`schedule` or `now`), the model and what its call
  cost, the facts (JSON), the sentences (JSON), a note when it has none, and a digest of what
  the sentences were written from.
- `lead_notes`: Lead's short note of each teammate's day, and the newest summary or turn it
  has taken in. No foreign key to teammates, so a day keeps the notes of a teammate deleted
  since. The user's own computers have no note; the day has their facts only.
- `lead_usage`: each day's calls, tokens and cost.
- `lead_asks`: the user's questions about a day and Lead's answers: the state (`answering`,
  `answered`, `failed`), the answer, the facts its refs point at (JSON, pruned to them), a note
  when it has no answer, the model and cost. Questions left answering when Studio stopped are
  failed when it starts.
- `lead_seen`: when the user last looked at today, for Home's since you looked.
- `lead_plans`: a plan: its title, state (`drafting`, `asking`, `proposed`, `running`,
  `done`, `cancelled`, `failed`), its steps (JSON, each with its state), the `lead.plan`
  approval it waits on, when the user last approved its messages, and the standing order it
  was drafted for (`order_id`). Each step has its round: 0 for the first messages, then 1 and
  2 for follow-ups, with when the user approved it or whether it went without asking.
  `lead_plan_items` is its conversation: the user's messages (`you`), Lead's replies (`lead`,
  with a proposal's steps or a question's options), Lead's `report`s and Studio's `note`s,
  each reply with its model and cost.
- `lead_orders`: a standing order: the user's words, when it comes due (`at`, minutes after
  midnight, and `days`, as the settings' bits), whether it is on, the day it last came due
  (`last_day`), the plan it drafted last, and a note when it drafted none.

Once an hour the tick prunes: written days, their usage and the questions about them after
two years (730 days), which is more than the day page's previous and next reach; notes after
30 days, as they only feed the writing of their day; and plans closed (`done`, `cancelled`,
`failed`) and unchanged for two years, with their conversations, except the last plan of a
standing order. Open plans stay. Lead also forgets what it holds in memory for environments
that were deleted, and for days it no longer writes (which day was quiet, a retry).

## How a day is written

`Service.Run` ticks every minute. Before `write_at` on a day it is written on, a tick folds
what is new into the notes; then it writes the day that is due: today once past `write_at`,
else yesterday if Studio wasn't running at its time (one day back, no further). A day is due
when it isn't written, or was written before its time (Summarize now earlier on). A day
without turns is looked at once per `write_at` and skipped when `skip_quiet` is on. A
scheduled write that fails for a reason that may pass (not a missing model or the limit)
tries again every 15 minutes, three times, and its note says when. **Summarize now**
(`POST …/lead/summarize`) writes today's day at once, in the background; a second one while a
write runs is 409. A write has five minutes, its folds two, and the day is saved even when the
request that asked for it is gone.

1. **Fold.** Each teammate's note takes in memory's session summaries and the digests of the
   turns that ended since its last fold (the prompt, the answer and the tool calls' titles),
   at most every 15 minutes, and always before today's day is written. A fold reads at most
   100 turns per teammate and sends the newest 30. Without a model, an empty note takes
   memory's latest summary as it is.
2. **Facts.** `gather` reads the day from Studio's records: each teammate's threads with turns
   that day (turn count and time, state, cost by the agent's reported session cost), pushes and
   pull requests, scheduled task runs, blockers (a thread that stopped early, a task run that
   was missed or skipped, a failed or declined push, denied requests, commands that failed again and
   again, a nearly full disk) and what waits for the user now. Each item gets a ref,
   such as `push:2`, in the order the page shows them.
3. **Sentences.** One call to the utility model with the facts and the notes, as JSON between
   tags, asks for a heading, a two or three sentence summary, up to five lines per teammate
   (done, open or blocked) and up to three suggestions for tomorrow. `parseProse` drops unknown
   teammates and refs, checks the states, takes refs out of the heading and cuts every text to
   one line of its size. Credential-like strings are redacted from what the model reads and
   writes. A day whose facts and notes match the digest keeps its sentences without a call.

Without a model, over the limit or after a failed call, the day is saved with its facts and a
note saying why. The Markdown escapes every text that isn't Studio's own (the sentences,
names, notes, thread titles, branches), so a link or picture in one stays text; the TUI
unescapes it to show.

## Questions

`Ask` takes a question about a day that has come, one at a time per environment (409 while
one is answered), saves it as answering and answers in the background within 2 minutes. The
model gets the day's facts (stored for a written past day, live for today or an unwritten
one) and notes, what was written about it with refs as names, the summaries of up to 5 days
before, the 6 questions before this one with their answers (refs as names) and the question,
each in its tags and JSON-quoted, and the time now. It answers in at most 5 sentences and 3
paragraphs, plain text, citing refs. The answer is cleaned as the day's sentences are (refs
that aren't in the facts dropped, secrets redacted, 1200 characters at most), and its refs
keep the facts they point at, so an answer still links after the day moves on. Without a
model or over the limit the question is saved failed, with a note saying why.

## Plans

The user asks Lead for something that takes teammates (`NewPlan`, from the day's box in its Plan
mode, or Make a plan on a day's suggestion, which opens `/lead/plans/new` with the words). Lead drafts a plan in the background within 2 minutes,
from a roster of the environment's teammates (not the user's own computers) and whether one
has a turn running, their computers, their 30 latest threads (title, whether a turn runs, the
last prompt), their open pull requests from the last 7 days with the state of their checks
(at most 10, read from the forge as Pushed does, 15 s at most), and the plan's conversation
so far. It answers with a reply and either a question with up to 4 answers to
pick, or up to 6 steps: a **message** to a thread, or **start** a new thread on a teammate's
computer, each with its text. `parsePlan` keeps only refs from the roster, so Lead can't
write to a thread or computer the roster doesn't name. Studio adds two steps of its own:
**wait** for the teammates to answer and **tell** the user what they said.

A plan with steps is `proposed` and waits on one `lead.plan` approval, whose payload has the
messages as they stand and a digest of them. Every message the user sends to the plan
(`PlanMessage`) withdraws that approval and has Lead write the plan again, so an approval only
ever allows what the user saw. Allowing it (on the plan page, its card or Home) runs
`Approve`, which checks the digest; denying or dismissing it cancels the plan with nothing
sent. **Cancel** cancels at any point; messages already sent stay. One still waiting in a
thread's queue is taken back (`Messenger.Unqueue`), and one waiting for its computer to start
never goes: the plan's steps run under a context the cancel ends (`planRun`). Either step
ends `skipped`.

Approved, the plan runs its steps in order. A message goes in with `chat.Queue`, so it waits
behind a turn that runs, and a start makes a titled thread; both start or resume the
computer if it's off. The user's item carries `lead` (the name, plan and approval time), so
the thread shows the message as Lead's, approved by the user. **Wait** polls every 10 s until
each thread has finished the turn Lead's message started, for at most 6 hours. **Tell**
gives the model each thread's answer (its first 1500 characters) and has it write the report,
with links to the threads; without a model, the report lists the answers as they are. A plan
whose messages all failed is `failed`, else `done`. A step runs once: the run that carries
it out first moves it from pending to running under the plans' lock (`claimStep`), and a
second run of the plan, as a follow-up's approval can start while the first is still going,
leaves that step and the ones after it to the first, so they keep their order. A step whose
claim can't be saved (a full disk) is tried twice more, then the run stops there with the step
pending, so no later step goes first. When Studio
starts, a plan left drafting asks the user to send their message again, and a running one
carries on (a message that was being sent is marked failed rather than sent twice; a wait
or report that was running starts again, the wait from when it first began).

Lead still only messages teammates: a teammate it messages asks the user for pushes, pull
requests and requests as before, and steering, stopping or a task's run aren't plan steps.

### Follow-ups

The report also reads what the user asked for, and may follow up: one message in a thread
the round wrote in, only when it moves the request on (never to thank or ask for status). A
plan has at most 2 rounds of follow-ups after its first messages, and the report is told how
many are left. A follow-up is a round of its own: by default the plan goes back to
`proposed` with a new `lead.plan` approval for just those messages, and allowing it sends
them, waits and reports again. With `follow_ups` on, a follow-up whose threads were all
started by this plan's own start steps goes at once, marked as sent without asking, as long
as the round spoke to one teammate: a follow-up may carry what one teammate answered, and that
reaches another only with the user's approval. One in any other thread still waits for
approval. The report reads the settings as they are when it runs, since a plan can wait for
hours. A message sent without asking carries `auto` in
the thread's `lead`, so the thread says so. A change the user asks for while a follow-up
waits redrafts only that round; the rounds already sent stay.

## Standing orders

A standing order is the user's words for a plan Lead drafts on its own, such as "each
morning, hand failing checks to whoever is idle". Lead's tick (every minute) drafts the plan
of each order that is on, on today, past its time and not yet due today, with the order's
words as the plan's first message and `order_id` set. The plan waits for approval as any
plan does; the order only saves asking for it. A draft that finds nothing to do (no steps,
no question) ends the plan as done with Lead's reply. An order whose last plan is still open
drafts none that day and says why. Studio that wasn't running at an order's time drafts it
when it starts, the same day only. A new order, or one moved to a time that has passed today
or turned on after it, first comes due at its next time. **Run now** drafts the plan at once,
on or off, and leaves the schedule as it is. An environment has at most 20 orders.

## The model and its budget

Lead calls the utility model of the first teammate's provider that has one, as memory does
(`agentmem.EnvironmentUtility`). Every call is counted in `lead_usage`. A priced model stops
when the estimated next call would pass `daily_limit`; an unpriced one after 60 calls a day.
The notes and questions keep the rest for the day itself: folds stop at 60% of the limit, or
40 calls unpriced, and questions and plans at 80%, or 50 calls. A call is checked against
the day's usage plus the estimates of the environment's calls still in flight, and holds its
own estimate until its real tokens are counted, so a fold and Summarize now can't both pass
the same check. No lock is held during a call: a slow call of one environment doesn't hold
up another's. The provider's key never appears in an error.

## API

Under `/api/environments/{env}/lead`:

- `GET` is Lead: settings, today so far (notes, counts, and once written its summary with the
  refs written out as names), the written days newest first, whether it is writing, today's
  usage, the model, and Studio's time zone and offset.
- `GET /days/{day}` is one day's page: written or, for today, the facts so far, with the
  sentences, the cost of Lead's calls, the day as Markdown and the written days before and
  after it. Facts that hide costs (`show_costs` off) carry none.
- `GET /days/{day}/asks` is the questions about a day, oldest first; `POST` asks one (202 with
  it answering, 409 while another is, 422 for a day that hasn't come).
- `POST /seen` records that the user looked at today. `GET`'s `today.since` counts what
  happened since then (teammates with a turn, threads, pushes and pull requests, requests
  that began to wait, task runs), when it was today.
- `POST /summarize` writes today's day now (202, 409 while writing).
- `PUT /settings` replaces the settings, `followUps` among them.
- `GET /plans` is the 30 latest plans; `POST /plans` makes one from the user's message (202,
  drafting). `GET /plans/{plan}` is a plan with its conversation; `POST /plans/{plan}/messages`
  sends it another message (409 while Lead drafts or carries it out, or once it is closed),
  and `POST /plans/{plan}/cancel` cancels it. A pending approval of kind `lead.plan` carries
  `leadPlan`: the plan, its title, Lead's name and the messages (for a follow-up, its own).
- `GET /orders` is the standing orders, oldest first, each with its last plan and when it
  comes due next; `POST /orders` adds one (201; 409 at 20, 422 without words or days).
  `PUT /orders/{order}` changes one, `DELETE` removes it (its plans stay), and
  `POST /orders/{order}/run` drafts its plan now (202, the plan).

The `lead` event topic says when a day began or finished being written, a question was asked
or answered, a plan changed (its ID is `plan:` and the plan's), a standing order changed (ID
`orders`), or the settings changed; the web invalidates Lead's queries and the day's page on
it and on the approvals and chats topics.

## Web

- The sidebar has Lead at the top of Teammates, with "writing" or when today was written, and
  its open plans under it with their state; on Lead's pages the last days it wrote are listed
  under it. Lead's crumb has a menu like a teammate's: Today, Standing orders and Settings;
  those two pages have "← Lead" above their title, and Esc goes back too (`lead/back.tsx`).
  Every Lead page is one centred column, as wide as the plan page's.
- `/e/$env/lead` is today, by Studio's date (`today.day`), not the browser's; `/lead/$day` a
  written day, `/lead/settings` its settings, saved one after another. A day:
  the caption (written when, on request or not, the model, the cost), the summary, four
  numbers (today's waiting count is the live one), what waits for you (today: the live count
  and a link to Home's Needs you, which answers them; a past day's snapshot; as there, without
  what an agent suggests and what was refused while it worked on its own), each
  teammate's lines with links to its threads, and under them what shipped (only pushes that
  went out), blockers, costs and suggestions for tomorrow. **Copy as Markdown** copies the day.
  A day with no turns, pushes, blockers or prose, and nothing waiting, is one note instead:
  "Quiet so far" with when Lead writes it (or that it doesn't on that weekday), or "A quiet
  day" for a past one; Copy and Summarize now hide on it. Summarize now writes today, so a
  past day doesn't have it.
- Under the day, the questions asked about it with Lead's answers (`ask.tsx`), and one box
  with two modes: Ask asks another (Enter sends; one at a time), Plan starts a plan and opens
  it. Opening and leaving today records the look.
- Home's **Today so far** card shows the notes or, once written, the summary, with Summarize
  now and Open the day, and "Since you looked at …" when something happened since. It keeps
  what it showed while Home is open, and records the look.
- `/lead/plans/new` (with an optional `text`) asks Lead for a plan; `/lead/plans/$plan` is the
  plan's conversation: the user's messages, Lead's replies with the answers to pick, the steps
  with Approve and send and their states once approved, notes, and the report with links to
  the threads, with a box for a change or another message at the bottom. The plan page claims
  its approval, so the top bar's list leaves it out there; elsewhere the list and Home show
  its card (`plan-approval.tsx`) with the messages and Approve and send. Each round's steps
  show at the reply that proposed them, a follow-up's headed Follow-up 1 or 2, with who
  approved it when or that it went without asking. A plan drafted for a standing order says
  so with a link; a done plan of the user's own offers to become a standing order.
- `/lead/orders` (with an optional `text`) is the standing orders: each with its words (Edit
  words), on/off, time and days, when it comes due next, its last plan and note, Run now and
  Delete; and a form to add one. Lead's settings say whether follow-ups in Lead's own threads
  wait for approval (`orders-page.tsx`, `settings-page.tsx`).
- Each of a day's suggestions for tomorrow has **Make a plan**, which opens a new plan with
  the suggestion as its text. A thread shows a message from a plan with "Lead, approved by you
  at …", or "Lead, follow-up without asking", and a link to the plan (`FromLead` in
  `chat-items.tsx`).
- `useLeadNotify` notifies when today's day is written while the page is open, as the
  `notify` setting says.

## TUI

Home lists Lead first under QUIET once a teammate worked today or the day is written: its
summary and when it was written, or today's counts so far. The reading pane is the day as
Markdown; `w` writes it now. Questions, plans and standing orders are web only for now; a
plan's approval, a follow-up's too, shows in the inbox with what goes to whom, and enter
opens the plan in the browser.
