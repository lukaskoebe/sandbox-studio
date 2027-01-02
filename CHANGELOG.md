# Changelog

## v0.63.0 — 2027-01-02

- **Computers give memory back when this machine runs short.** A computer that ran for days kept every file it had read
  in memory, so it could take several times what its programs use. When less than a fifth of the machine's memory is
  free, Studio now asks the running computers to drop that cache. Nothing in them stops. This works on Linux, and for a
  computer from its next start on.

## v0.62.0 — 2027-01-02

- **Rules for MCP calls by their arguments.** A tool at Review can run without asking for some of its calls, such as
  sending mail to one address with nothing attached, and a tool at Allow can ask about others or refuse them. Make a
  rule from a call's card with **Always allow calls like this…**, or on the server's page under a tool's **Details**.
  A call that gives an argument the rule doesn't name still asks.
- **Fixed: Set up from a copy failed in a new Studio** that had taken no push yet, with "no such file or directory".
- **Fixed: on a phone, a call's card cut off a long value without spaces**, such as an email address in a list. It
  wraps now.

## v0.61.0 — 2026-12-31

- **Studio's backups hold your git repositories too.** Each copy of the database that Studio makes before an update now
  has the teammates' and environments' repositories beside it. Studio also makes one before it first moves anything
  into git.
- **`studio restore-data` goes back to a backup.** It lists the copies, puts the database and the repositories back
  together, and keeps what was there.
- **Set an environment up from its private copy**, on a new computer or in a second Studio: **Settings → Name and file
  → Set up from a copy**. The teammates come with their memory, tasks and work, the environment with its settings, and
  Studio lists the keys, secrets and sign-ins to add. Schedules can start paused.
- **The private copy holds what is needed for that**, on a new branch `setup`: the teammates' names and agents, the
  providers, and the names of the secrets.
- **Fixed: adding one of several missing secrets took the others off the list** of an environment whose settings live in
  its repository. The same went for forges. What waited for a secret now applies as soon as the last one is there.
- **Fixed: a provider's key added in Studio** didn't get into the list of secrets in the environment's repository until
  a later change.
- **Fixed: the links in an import's list** of what to add went to the settings of the environment you were in.

## v0.60.0 — 2026-12-31

- **Teammates and environments live in git by default.** A new teammate has a Studio repository with its settings and
  memory, and an environment keeps its settings in one of its own. Existing ones move once, in the background after the
  update. Memory moves only when search finds as much in the files as before; otherwise it stays, and
  Knowledge → Memory says why. What you move back stays back.
- **What a turn leaves in `~/studio` is saved again after Studio or you changed its repository.** The save was refused
  for commits that were already on `main`, which the agent could do nothing about.

## v0.59.2 — 2026-12-31

- **A Codex session you resume by hand can use `studio` and `git push`.** One that began under Codex's own sandbox kept
  it whenever it was resumed, although new sessions had full access since v0.57.1. Open a new terminal for it.

## v0.59.1 — 2026-12-30

- **Links in a terminal open again when you tap them on a phone,** as in Codex. An address that a program breaks over
  several lines is whole, too: Studio shows it and asks before it opens.

## v0.59.0 — 2026-12-30

- **Agents can push tags,** once you approve: the review shows the tag's message and what is new since the last tag.
  Tags on the forge are never moved or deleted.
- **Agents can ask to merge a pull request.** You see its checks, conflicts and changes and choose merge, squash or
  rebase. Studio merges only the commit you looked at: if something was pushed since, it asks again.
- **Choose what agents may do on your forges.** Settings → Git forges has Allow, Ask or Deny for pushes, pull requests,
  tags, merges and rewritten branches, for every repository or for one. A request's menu has "Always allow for this
  repository" and "Allow for 1 hour". Everything still asks until you change it. A push that changes CI files always asks, and a
  merge goes through by itself only once its checks passed.
- **Two comments on one pull request** both wait for you now; the second one used to be lost while the first waited.
- **Sign in to ChatGPT without a code.** ChatGPT refuses the one-time code unless device code login is on in its
  security settings, and may refuse it even then. The dialog says so now, and **Sign in without a code** signs in
  the ordinary way: paste the address the browser ends on.
- **A failed ChatGPT sign-in says why,** in Codex's own words.
- **An agent hears which of its jobs ended with its computer,** once the computer runs again, after an update, a
  restart or a crash, and starts again what it still needs. Before, only a line in the thread said so, and the
  jobs stayed off until somebody asked.
- **Text selected in a terminal on a phone stays selected** until you copy it, type or tap elsewhere. A program that
  follows the mouse, or the keyboard opening or closing, used to end it at once.

## v0.58.0 — 2026-12-29

- **Share with Studio from your phone.** With Studio installed as an app from Chrome on Android, it is in
  the phone's share menu: share a screenshot, files or a link, and choose a new thread with a teammate,
  a thread's next message, a computer's files or a terminal. Nothing is sent until you send it. Install
  the app again if Studio isn't in the menu after a day. iPhones offer no way for this.
- **An installed app updates itself.** It looks for a new version each time you open it, and takes it while
  nobody looks and nothing is half written. Otherwise it asks, as before, and **Reload** no longer waits
  for a slow request to finish.
- **Terminals on a phone:**
  - Suggestions and corrections of the phone's keyboard change the word, rather than type everything again.
  - Hold a finger on text to select it, drag its ends, and copy it.
  - Hold an arrow key to repeat it.
  - A terminal connects again right away when you come back to the browser. The rest of the page does too.
- **Fewer 502 errors after a pause.** When a site or an AI provider had closed an idle connection, the next
  request through Studio could fail with 502 Bad Gateway, as Codex showed it. Studio now closes idle
  connections sooner, checks them, and sends such a request once more on a new one.
- **Fixes from a review** of agent updates, MCP server updates, the memory search, previews on devices, other
  Studios and the model menu. Among them: a failed update of an agent or an MCP server always goes back
  to the version before, an agent that a teammate no longer and then again runs on keeps its threads,
  and a pull request's title and text stay while you look at another tab.

## v0.57.2 — 2026-12-29

- **An agent you start by hand knows where it is.** Claude Code, Codex and OpenCode now all get the
  teammate's instructions in its computers, also those the teammate isn't set up to run on. Before, a
  `codex` typed in a terminal there knew nothing about `/workspace`, the push review or the `studio`
  commands. Start it again in open terminals.

## v0.57.1 — 2026-12-29

- **Codex can push again.** Codex could run its commands in a sandbox of its own, without the network:
  in a terminal when the repository has a `.codex/config.toml` that asks for one, and when you
  started `codex` by hand in a computer whose teammate runs on another agent. `git push` then
  failed with "Could not resolve host: git.studio.internal", and `studio` commands with "operation
  not permitted". Start Codex again in open terminals.

## v0.57.0 — 2026-12-28

- **Teammates run on several agents.** A teammate can also run on other agents, such as Codex beside
  Claude Code, each with its own provider and models (**Settings → Model → Also runs on**). A thread
  picks one in its model menu. An open thread can move to another agent and back: the next message
  brings along what the new agent missed, and the thread shows where it moved. Check-ins, scheduled
  tasks and the terminal stay on the teammate's own agent.
- **Coding agents stay up to date.** Studio looks once a day for new versions of Claude Code, Codex and
  OpenCode and tells you on Home which computers are behind. With Settings → General → **Update
  coding agents** on **Install when idle**, it also installs them: only in running computers where
  nothing works, one at a time, and only releases that have been out for a day. It tries each new
  version without calling a model, and puts the old one back if it doesn't work. **Keep this
  version** in a computer's Tools leaves that computer out, and **Another version** installs any exact
  one. A version you installed also survives a rebase. Computers that already run need one restart
  before Studio can update them by itself.
- **Files on a phone.** The folders fill the screen, in rows large enough to tap, and an open file has
  a way back to them. Long lines wrap; **Wrap long lines** turns that on or off on any screen.
- **Terminals on a phone.** A finger scrolls them. A terminal open on several screens takes the size of
  the one you use, so its lines aren't cut off or broken in the wrong place: tap it, or come back to
  it. Computers need a restart for the last part.
- **Replace em dashes.** Turn on **Replace em dashes in what teammates write** in Settings → General, and
  new text gets a plain hyphen instead: files, commit messages, pull requests, comments, tasks and
  MCP tool calls. Approval cards show the changed text. Text that was already there stays, and so do
  searches and code such as `"—"`. Off by default; chat messages and other shell commands aren't
  changed.
- **Names for previews.** A teammate can say what runs on a port, such as "Shop", and you see the name
  beside the port when you open the preview. Computers need a restart for this.
- **A pull request together with the push.** Agents propose one with each new branch they push. Its
  title and description are on the push's review, where you can edit them and decide on both at once.
- **Look into background work.** One of Claude Code's own background tasks opens with **Output**, which
  shows what it runs and what it has written so far, or a sub-agent's messages and tools. Computers
  need a restart for this.
- **A command's row says what it runs**, also while the agent is still writing it, instead of a bare
  "Run".
- **Chats that hit the same usage limit or outage no longer all try again in the same minute.** Each
  picks a moment up to 5 minutes later, and says which.
- **After a usage limit, Claude Code no longer takes a cut-off tool call for your refusal.** A retry, a
  reminder or your next message also tells the agent that you didn't stop it.
- **Updating Claude Code, Codex or OpenCode in a computer reaches its running chats**, each once its turn
  has ended. Codex's background server no longer stays on the old version, and **Tools** says which
  older version still runs.
- **Fixed:** after a teammate changed its agent but kept its provider, an open thread could go on with the
  old one. Memory sessions name the agent they really ran on.
- **Fixed: template builds finish again.** Since a microsandbox update every build failed at its end. So
  did templates whose packages bring D-Bus, such as Chromium.
- **Studio can be developed in one of its own computers.** The Studio dev template has everything the
  checks and browser tests need; build one made from the older example again. Artifacts of a Studio
  that runs in a computer show in the preview.
- **Fixed:** opening another version of an artifact could keep showing the notice that the version
  before had left its page. Versions made within the same second are in their order.
- **The desktop app says when Studio was updated** and offers to reload, as the browser does, instead of
  going on with the old version's page.
- **A computer that this machine ended for want of memory says so.** Its page, the line above the
  chat, its jobs and Studio's log say that the machine ran out of memory, instead of only that the
  computer is off (Linux). One that stopped unexpectedly for another reason says that too.
- **Memory search takes far less memory.** Its helper could grow to 2.2 GB after one long text
  and kept it. Now it gives that back after each long text, and ends after 5 minutes without a
  search. The next search starts it again, in a second or two. Of a very long search text, only
  the beginning is compared by meaning; its words are all searched.

## v0.56.0 — 2026-12-26

- **Update an MCP server in place.** **Check for updates** on a local server's **Runtime** tab finds a
  newer version of its npm or PyPI package or its container image, and **Update** installs it. The
  server keeps its keys, computers, network rules and tool settings. If the new version can't be
  installed or doesn't start, Studio goes back to the one it had. **Choose a version** installs a
  certain one, also an older one.

## v0.55.0 — 2026-12-25

- **Your other computers' Studios are part of this one.** The sidebar lists their teammates under
  yours, with who needs you and who works. Home shows the requests that wait there, and a connection
  can be allowed once or denied right away; everything else opens there. Search (⌘K) finds their
  teammates and threads. A notification says what is asked. The other Studio has to be on this
  version too; an older one shows its counts as before.
- **`studio -connect nas` works for a Studio you added in Settings → Other Studios**, for the terminal
  UI and the computer commands.
- **A calmer page for teammates that work in the terminal** (a Claude subscription). The terminal fills
  the page: the computer's tabs moved up beside its name, and the sessions are one row below. The
  panel beside the terminal is closed until you open it, and stays as you leave it. On a phone the
  tabs are at the bottom, for the thumb.
- **Terminals named after the work.** A tab with Claude Code in it shows the title Claude Code gives the
  conversation, such as "Fix voucher total", instead of "claude 2"; so do the sidebar and the
  computers' list. A name you gave it yourself stays. A computer that already runs shows them
  after its next start.
- **The pictures of a terminal's conversation.** Those you paste, and those Claude Code looks at or makes,
  such as screenshots, are listed beside the terminal. A picture's file name in the terminal, or
  `[Image #1]`, is a link that shows it.
- **Fixed:** the name of an environment on another computer's Studio could hold characters that aren't
  seen and turn the text around them.
- **Fixed:** a computer whose VM hangs while it shuts down is forced off again, once its disks are quiet.
  Stopping it failed the first time, and deleting it failed every time.

## v0.54.0 — 2026-12-24

- **A teammate's browser is much smoother to watch and to use.** The live view shows up to 60 pictures
  a second instead of 30, a mouse wheel glides instead of jumping, and moves and clicks go out without
  waiting. On a computer with 8 or more CPU cores the browser gets 4 of them instead of 2, which helps
  most in a large window; one that is already there gets them the next time it starts.
- **The Studios on your other computers, in this browser.** Settings → **Other Studios** connects to a
  Studio on another computer by the name you use with `ssh`. The menu at the top of the sidebar then
  opens it, in the same window, and leads back. Nothing is set up on the other computer, and each
  page is that Studio's own, so the versions may differ. When a connection is gone, Studio says why
  and connects again by itself. Home has a line for each, with how many requests wait for you there
  and how many teammates work, and the menu shows the count too. In **Other Studios** you can have
  this browser tell you when something new waits there. Its previews, apps and DevTools open here as
  well.
- **Previews on your phone.** With **Open previews on your devices** in Settings → Remote access, a
  paired phone or tablet opens what runs on a computer's port, such as the website a teammate works
  on, in a tab of its own. It is off until you turn it on, and each preview is kept apart from Studio
  and from the others.

## v0.53.0 — 2026-12-23

- **Old approval cards no longer keep a schedule from running.** A run or a check-in waits only while
  a request is held for your answer. When one is skipped for that, it says which request it was.
- **Fixed: a page could stay on an old state**, such as an MCP server on "Installing…" or a plan on
  "Drafting", when something changed while the page was opening.
- **A calmer push review**, above all on a phone, where the button to approve could stick out of the
  screen. The heading is short, with the rest under **Details**, so the diff gets the room. Below it is
  one line per choice: whether to open a pull request, and who hears about your decision. Each opens
  for more. **Send without deciding** is now **Send now, decide later**, under the note.
- **Fixed: Back did nothing on a phone** in a chat you had switched to from a push, a file or an
  artifact. It leaves the chat now, and the tab still opens where you were.
- **Fixed: an MCP server that asks for more access could show as a plain error**, without the card
  to sign in again, when another request to it was answered at the same moment.
- **Fixed: a browser action allowed once could go through twice.** An agent that was quick to go on
  after your answer could repeat the same click or entry within five minutes without asking.
- **Markdown as on GitHub**, in chats and in the files a teammate writes: task lists with checkboxes,
  nested lists, code in the colors of its language, strikethrough, alerts such as `> [!NOTE]`, folded
  `<details>`, footnotes, links to a section, reference links, and `<kbd>`, `<sub>` and `<sup>`. A
  Markdown file also has headings of different sizes and lines that fill the width, and doesn't show
  its comments. In the terminal: checkboxes, strikethrough and alerts.
- **Fixed: a footnote stopped a teammate's push.** Studio's checks read `[^1]: It broke twice` as a
  link to a missing file.
- **Enlarge a computer's own disk.** The root disk, which holds what apt and mise install, is in the
  **Resize disks** dialog now. It grows in place: the computer keeps running, nothing is copied, and
  later rebases and forks keep the size. Studio also warns when it is nearly full, as it does for the
  other disks.
- **Find in every view.** Ctrl+F (⌘F on a Mac) finds text in the view you are in, not only in Files: in
  a chat, with its earlier turns on request, in changes and reviews, also in the lines a long diff
  hasn't drawn yet, in the page a teammate's browser shows, in artifacts and on every other page. The
  matches are marked, **Enter** goes to the next one and **Esc** closes it.
- **A copy of the Studio repositories elsewhere.** They were on this computer's disk only. Name a
  private repository on one of your forges under **Settings → Name and file → A copy elsewhere**, and
  Studio pushes the environment's repository and each teammate's to a branch of it, within a minute or
  two of a change. It checks that the repository is private before every push, never overwrites what it
  didn't push, and keeps it out of reach of your teammates' computers.
- **Fixed: a teammate's repository listed folders that did nothing**, such as `reminders/`: a reminder
  written there never came. They are gone from its README, and a push of one says which command sets it.
- **Studio in Studio.** A teammate that works on Studio itself can show you its build: the preview of a
  Studio running in a computer now lets you sign in. The **Studio dev** template has a larger home
  disk, which Go's caches need, and the
  [contributing guide](https://github.com/lukaskoebe/sandbox-studio/blob/main/CONTRIBUTING.md#studio-in-studio)
  has the steps.
- **Fixed: a chat stayed on its old model** after you changed its teammate's model. Existing chats now
  go on with the new one from their next message, also with Claude Code.
- **Fixed: Open on an artifact's new version showed the old one** when the artifact was already open.
- **Stopping a job no longer moves its chat to the top of the list**, and neither does an idle agent
  that Studio puts away. A job that ends by itself still does.

## v0.52.0 — 2026-12-22

- **microsandbox 0.8.7.** Fixes a rare crash of Studio while a computer starts, connections that
  stalled when both sides sent a lot at once, and computers that hung while they shut down. Studio
  installs it at its first start; a running computer gets it when it restarts.
- **Fixed: some retries after a limit got lost.** When several of a chat's turns failed at a limit,
  only the last one was tried again. Each is now, also after a restart of Studio, and a teammate that
  used its turns of the day goes on the next day.
- **Fixed: two cards for one pull request.** An agent that proposed a pull request again, to merge
  into another branch, left the first card waiting.
- **Fixed: agents heard some answers twice**, such as your note on a comment you declined.
- **Fixed: New session was off once Claude Code had ended** in a terminal-only teammate's computer. A
  session that takes a while to start no longer pulls you back to its page.
- **Fixed on phones:** Back at the top shows the chat again when a file or a tab covers it, and a
  computer that hangs while it starts can be stopped from a thread.
- **Fixed: the jump to your last message** stopped where a long thread's earlier messages weren't
  yours.
- **Fixed: a downloaded file's name could run a command** if the agent used the copy command Studio
  suggested for it.

## v0.51.0 — 2026-12-22

- **WebGPU in the agents' browser.** Turn it on under **Browser** in a teammate's settings, for pages
  that draw or compute with WebGPU. The browser has no GPU, so it runs on the CPU and large scenes
  are slow.
- **A scheduled run that hit a limit is tried again.** When a run, a check-in, a reminder or the news
  of a job fails because the model's provider is at a limit or down, Studio tries it again once the
  limit resets, up to six times, and a line in the chat says when. Writing in the chat, or pausing the
  schedule, calls it off. Your own messages stay yours to send again.
- **Agents hear what you decided.** Once an agent has stopped waiting, its chat's next message starts
  with what became of its pushes, pull requests, comments, resolved threads and MCP calls. A comment
  or a resolve you decline with a note reaches its chat at once, as a denied MCP call's note does.
- **Agents can save PDFs.** A PDF that an agent's browser opens or clicks lands in its downloads, and
  the agent is told the file's name. The browser takes this at its next start.
- **Whose job is it?** `studio job list` says which chat started each job, and an agent stops or
  restarts another chat's job only with `--force`.
- **Fixed: large diffs flickered while scrolling.** A fast scroll could show lines in the wrong place
  for a moment, and in very large diffs without their colours.
- **Fixed: a pull request proposal could wait for ever.** When the agent pushed again and proposed the
  same pull request, your answer settled only the first push, and `studio wait` hung on the second. A
  new title or text now replaces the card that waits, and your note reaches the agent.
- **Fixed: the guided setup could stay on Add Iris.** On a slow start the teammate was added, but the
  step went on offering it until the page was loaded again.
- **Fixed: Codex could not run `studio` in some computers.** Under a strict file mode (umask 077) the
  command could be run by root only. A computer's next start repairs it.

## v0.50.0 — 2026-12-20

- **Answers say what they do.** A network request says that Allow or Deny makes a lasting rule, and
  for whom. Deleting a computer says how many threads go with it, and deleting a teammate that its
  tasks, apps and Studio repository do. On Home, what needs you comes before any notice.
- **Agents know more of what waits.** A blocked connection names the approval that holds it, for
  `studio wait`, and a teammate in Claude's terminal mode is told what doesn't work there, such as
  schedules, which waited for you and then never ran.
- **MCP servers on this machine.** A server another program on your machine offers can be added by
  its address, `http://host.studio.internal:<port>/mcp`, once its port is open under **Settings →
  Ports and LAN → This machine**.
- **A phone has a header and a More page of its own.** The top of the page says where you are and
  what it belongs to, with **Back** beside it; tap the name for its options and to switch. **More**
  is a page with your teammates, the environment's pages and the settings, in place of the sidebar.
  Threads can be filtered to those that need you, requests open as a sheet, and the terminal fills
  the screen, with its keys in one row.
- **Back to what you asked.** Scrolled up in a chat, an **↑** button beside **↓** goes to your
  message before what you see, and one further with each click.
- **A new session for teammates in Claude's terminal mode.** **New session** starts Claude Code with
  a fresh context beside the one that runs. The sidebar's **+**, the phone's **+** and the search
  start one too; they left these teammates out before.
- **Fixed: `studio pr create` waits as it says.** While the pull request waits for you, the command
  exits 75, and `--wait` waits for your decision; it exited 0 at once. Shared memory's answers name
  their approval the same way, for `studio wait`.
- **Fixed: `studio pr` in repositories cloned by their own address.** In a clone of
  `https://github.com/…` the commands find the repository, and the pull requests of such clones are
  found too.
- **Fixed: a computer's screen could go blank.** When the strip about a nearly full disk appeared
  above it, the terminal, files and details sometimes vanished in Chrome until the page reloaded.

## v0.49.0 — 2026-12-20

- **Studio on your phone without a connection.** The web app on a paired phone opens offline and
  shows Studio as it last was: Home, what needs you, teammates and the last 20 chats, to read. A
  message you write stays a draft until you send it. **Settings → Remote access → Offline copies**
  sets how long devices keep their copies: off, 1, 3 or 7 days. Signing out or revoking a device
  removes them, and an update starts them anew.
- **Apps your teammates build for you.** A teammate can write a small tool, such as a price list or
  a to-do board, and keep it up to date. You add it from a card, and it opens from the new **Apps**
  page. An app is a page, which needs no computer, or a program in the teammate's computer, which
  starts when you open it and stops when nobody uses it.
- **Apps on your phone.** A program's app opens on paired devices once you tick **Also on paired
  devices** under **⋯**, on the computer running Studio. Each app has a port of its own there, which your
  firewall must let in. While one is open to devices, they reach Studio by its name only: a device
  you paired by IP address pairs again.
- **Teammates that go on by themselves.** **On its own** in a teammate's settings is off, as before,
  until you choose. With **Suggests** the agent proposes the next step of a thread, and **Apply**
  starts it. With **Acts** it starts the step itself, up to 6 a day or as many as you set. Nobody is
  there in such a turn, so what nothing allows yet is refused at once and listed for you, instead of
  holding the work up. Running computers get this when they restart.
- **MCP servers from container images.** Servers published only as an image can be added from the
  registry, a link or a `docker run` example. Studio pins the image's digest and runs it in a VM of
  the server's own. **Check for a newer image** shows the old and the new one before anything
  changes. Options that would widen the container's reach, such as `--privileged` or a folder of
  your computer, are refused with the reason. Private images don't work yet.
- **Jobs start again by themselves.** `studio job start --restart on-failure` or `always`, with
  `--retries`. `--keep` still works and means `on-failure`.
- **New and deleted files in the environment's repository.** Its **Files** view creates and deletes
  the files Studio knows, and says first what that changes.
- **Studio says when it isn't running.** Its page in the browser goes on by itself once Studio is
  back. After an update, an open page offers to reload.
- **Lead counts what needs you as Home does.** Suggestions no longer count as waiting in its day.
- **The Add server form fits a phone** when a computer has a long name.

## v0.48.0 — 2026-12-18

- **Asked for an artifact, a teammate writes it where you see it.** Its instructions say what an
  artifact is in Studio: a file in its Studio repository, which a push shows you, with no server
  or browser to show it. Claude Code's own artifact tools are off, as what they make lands outside
  Studio. A teammate without a Studio repository says that artifacts need one.
- **A new thread from a thread, on a phone.** An open thread's top bar has a **+** that starts the
  next thread with the same teammate; Search is in the sidebar. The menu at the thread's title has
  **New thread** at every width.
- **A warning when a teammate removes many memories.** When one forgets or deletes 10 or more facts
  and pages in a day, or 5 that are a quarter of its memory, Home says so, lists them and brings
  them back.
- **Teammates build their own tools.** Agents are told to write a script when they do the same steps
  for the third time, keep it in their Studio repository's `projects/tools/` and remember it.
  Computers get this when they restart.
- **Links in an agent's terminal open.** Clicking a link in Claude Code's terminal said that opening
  the browser failed. Studio's terminal now asks whether to open the page, and opens it in your
  browser. Running computers get this when they restart.
- **Changes reads alike for every branch.** A repository's branches have one look, whether they are
  checked out in the main folder or a worktree, and repositories without changes are folded. A push
  waiting for you no longer looks like a pull request.
- **Your reviews in the chat are Studio's messages.** A rejected push says "You rejected the push
  to …" above what you wrote, and links to the review.
- **Update available opens the update.** The sidebar's line shows the release, its notes and
  **Update now**, instead of only the settings.
- **Jobs report within the turn.** The end of a `studio job` reaches its agent at once, also in a
  running turn. `--after-turn` waits for the turn's end, as before.
- **MCP Scripting is called CLI usage.** The switch reads **Allow CLI usage**; nothing else changed.
- **Codex and OpenCode update on their own.** A computer's **Details → Tools** has **Update…** for
  each agent, not only for Claude Code.
- **Thinking level.** A teammate's settings have it under **Model**, and a thread's model menu for
  that thread: low to maximum, for Claude Code, Codex and OpenCode. A model without the level takes
  the nearest lower one.
- **Free the space of old images.** Every Studio release leaves its base image on the disk, over
  1 GB each. **Settings → General → Storage**, and the notice when the disk fills, remove the ones
  no computer, checkpoint or template needs.
- **A share of the subscription's week.** A teammate on a Claude or ChatGPT subscription can have a
  percentage of the weekly allowance, under **Turns of the day**. Past it, it starts no more turns
  without you until you allow more or the week ends. Its part is estimated from what the provider
  says of the whole.
- **Suggestions on Home.** Once your teammates have worked a little, Home suggests turning on a
  Studio repository, and setup offers it with the first teammate. After a week of use Home asks
  once for a star on GitHub; the Studio menu has the link too.
- **Studio at your thumb on a phone.** A bar at the bottom has Home, Threads, a new thread from
  anywhere, Computers, and More for the rest. In a thread it switches between the chat and the
  computer's changes, browser, terminal and files.
- **A teammate's browser by touch.** Your finger taps, scrolls and drags in the page, and two
  fingers magnify it. **Pointer** turns it into a trackpad with a pointer, for pages made for a
  mouse. The phone's keyboard opens only for what takes text.
- **The agents' browser opens `.local` names again.** Browsers made by Studio 0.38 or older couldn't
  look them up. Studio now gives an old browser a new machine when it wakes, with a current
  Chromium and the same logins.
- **Artifact previews keep their shape.** A page that fills its window looked squashed in its card
  on wide screens.
- **Rewritten history reads on a phone.** The commits a force-push drops show their whole subject.

## v0.47.0 — 2026-12-17

- **microsandbox 0.8.5.** Deleted checkpoints give their disk space back, and commands that print
  without pause no longer stall. Studio installs it at its first start; a running computer gets it
  when it restarts.
- **A job's result within the turn.** `studio job start --steer` has a build or a test run tell its
  agent in the turn that runs when it exits, instead of after it. **Send now** on a message waiting
  above the composer, a job's result too, does the same by hand.
- **Jobs that keep running.** A job started with `studio job start --keep`, such as a listener, starts
  again each time its computer does, until it exits or is stopped. Jobs used to end for good when
  their computer stopped or was rebased.
- **A teammate's chats know of each other.** With `studio chats` a teammate sees what its other chats
  work on, what they did, and their jobs, reminders and watches, so it doesn't do an errand twice.
- **Teammates ask each other.** With `studio ask` a teammate asks another one a question, and the
  answer comes back into its chat. You allow each pair once, and each question when the other
  teammate's security level is more open. A teammate's message never counts as your approval.
- **A fallback model.** When a teammate's provider reaches its limit or is down, its chats can go on
  with another model, also another provider's that runs the same agent, and the chat says so. Choose
  it under **Fallback** in the teammate's settings.
- **Files for MCP tools.** `studio mcp put` copies a file from a teammate's computer to the machine an
  MCP server runs on, so it can attach one to a draft, say. The call's card lists the files, and you
  can open the copy the server gets before you allow it.
- **The browser's cursor keeps up.** The live view knows where a page's links, fields and text are, so
  the cursor changes as you move over them. A teammate's browser needs a restart for it.
- **Browser notes: now or later.** While the teammate works, **Send now** puts notes into the running
  turn and **Queue** sends them once it ends. Studio used to say "queued" for both.
- **The same reminder isn't set twice.** Setting a reminder tells the agent which ones its other
  chats have, as two chats that both remind themselves of an errand do it twice.
- **Worktrees fold away.** **Changes** lists a repository's worktrees as one line until you open it.
- Long checkpoint names no longer push a computer's **Details** wide.
- An MCP server's page no longer sometimes stays at "Installing…" after the install is done.

## v0.46.1 — 2026-12-15

- **Security: lookups can't go around Studio.** A computer could send DNS queries over TCP straight
  to a public server it picked, as in `dig +tcp @1.1.1.1`, past the network rules and the
  connection log, and so carry data out. New computers can't, forks included. A VM keeps the
  network it was made with, so after upgrading: **Rebase** each existing computer, delete and add
  again each MCP server that runs on this machine, and use **Reset profile…** on a teammate's
  browser, which signs it out of its sites.

## v0.46.0 — 2026-12-15

- **A closed port of this computer is explained.** A computer's HTTP request to a port of this
  computer that isn't open in **Settings → Ports and LAN** gets an answer saying so, instead of a
  dropped connection that tools report as "socket hang up".
- **Teammates help set up MCP servers.** `studio mcp search` finds a server the way **Add server**
  does, and `studio mcp inspect` shows what setting it up takes: its fields, which are secret, and
  a package's exact command and version. `studio mcp propose` puts a card on Home, "… proposes
  setting up … at <host>": **Review and add…** opens **Add server** prefilled, with the secret
  fields empty for you and the host your keys go to named by them. The tool policies an agent
  suggests are only applied if you pick them. Agents never handle keys.
- **Several reminders per chat.** A teammate can set up to 20 reminders in one chat: `studio
  remind` lists them, `--cancel <id>` or `--cancel all` drops them, `--replace <id>` swaps one,
  and reminders due together arrive in one message. Computers that haven't restarted since an
  older Studio keep one reminder per chat until they do.
- **Tidier browser sessions.** Opening a login link again replaces that browser's session.
  Settings → General shows this browser first and when each session was last used, names
  command-line clients as such, folds sessions unused for a week, and signs out one at a time.
- **Remote access keeps its name.** When the network stops handing out a DNS suffix, Studio keeps
  answering the router's name devices paired on, while it still points here, and no longer
  offers a `.local` name that points to a Docker bridge.
- **Remote access says when it isn't listening.** Home and `studio doctor` warn when remote access
  is on but this computer is on a network that isn't ticked, and the doctor shows where the name
  resolves, IPv6 included.
- **Custom JSON keeps written-out values as values.** In an `mcpServers` entry, a value such as
  `"993"` or `"true"` is the variable's own; only `${VAR}` becomes a field, a secret when its name
  says so (password, token, key…). A field can be switched between **Value** and **Secret** when
  you add a server and on its **Setup**, which flags servers that still keep a host or port as a
  secret. A short or common secret value, such as a port, is masked only where it stands alone,
  so it no longer drops whole tool results.

## v0.45.0 — 2026-12-14

- **`studio diagnostics`** saves one archive for a bug report: versions, `studio doctor`, the
  logs' last lines, crash files and the computers' states. Secrets, names, hosts, repositories and
  paths are replaced, and its README says what was and what wasn't: read it before you share it.
  The bug report form asks for it.
- **Crash files.** A crash leaves `logs/crash-<time>.log`; the next start and `studio doctor` say so.
- **Log files rotate** at 10 MiB while Studio runs, keeping 3.
- **A full disk is caught early.** Home and Computers warn when under 15 GB is free, and under 5 GB
  Studio makes no new computers, forks, imports or template builds and grows no disks; running
  computers keep going. On macOS, which can free purgeable space, Studio only warns.
- **Memory.** Starting a computer that takes the computers past 90% of the machine's memory warns,
  and `studio doctor` checks it.
- **`studio uninstall`** also removes Studio's own keychain items and pairings.
- **Claude subscriptions sign in on the computer.** A new **Claude subscription** provider runs
  Claude Code in the computer's terminal, and you sign in there, in Claude Code itself: Studio never
  sees, stores or forwards the sign-in. Its teammates are terminal only, without chats, check-ins
  or schedules; an Anthropic API key gives them those. Claude Code's connections to
  api.anthropic.com and claude.ai need two network rules, which the teammate form offers to add:
  Studio can't look inside them. Forks start signed out, exports leave the sign-in out, and
  Studio won't read it from the computer. A request carrying something shaped like the sign-in
  to any other host waits for **Allow once**, and a sign-in about to end shows on Home.
- **Claude subscriptions Studio holds keep working, behind a notice.** **Switch** moves one onto
  the computers. New ones can't be added: the API and environment files refuse them.
- **Studio's own model** in **Settings → AI providers**: automatic, a provider, or off. A Claude
  subscription is never it.
- **Claude Code is no longer in the base image.** It installs from Anthropic on a computer's first
  start, checked against pinned checksums, and so does its ACP adapter.
- **Teammates use their Studio repository.** A teammate with one is told that `~/studio` is its
  own place, what goes where and how pushing works, and every session points it at the
  repository's README. In a task's thread it hears where the task's notes are.
- **Task notes stay out of the brief.** A teammate's task notes no longer fill up the task's
  details. With a Studio repository they are a file a day in `tasks/<name>/notes/`; otherwise
  Studio keeps the newest 8 KiB, shown under **Notes** in the task's dialog. Each run gets the
  latest notes, cleaned like any text an agent wrote, and where the rest are. Task tools take the
  task's ID as agents name it (`id`, `taskId`).
- **Your tasks change only with your approval.** A teammate whose settings live in its Studio
  repository proposes changes to the title or brief of a task you made. **Always approve**, on the
  card or under **Tasks** in its settings, lets such changes land, each still shown in Activity.
- **Unexpected computer stops are told apart.** A computer whose VM ended without a stop from you
  or Studio, as when the machine ran out of memory, is logged as a warning, and its jobs and
  background tasks say they ended because their computer stopped unexpectedly.
- **`studio doctor` warns about earlyoom** on Linux when it would end a computer first, gives the
  `--ignore` pattern that spares the VMs, and warns when swap is mostly in use.
- **Servers go to jobs.** Agents are told plainly to start servers and listeners with
  `studio job`, not as background commands that die with them.
- **What Studio protects, and what it doesn't.** A new docs page says what Studio enforces, where
  data can still leave (hosts you allowed, the curated list's fetch-on-behalf services such as the
  Go module proxy, lookups under wildcard rules, ports you open), and what Studio trusts.
- **System requirements and first downloads.** The README, Getting started and the landing page
  name 8 GB of memory (16 GB recommended), 15 GB of free disk, and the about 2.3 GB of first
  downloads.
- **Unsigned builds, explained.** Getting started says how to open the unsigned macOS and Windows
  builds and how to verify a download with `checksums.txt` and `gh attestation verify`.
- **Back up and restore Studio; find its log.** Troubleshooting lists what to copy (the data
  directory, the keychain entry or `vault.key`, microsandbox's home) and where the log is on each
  system.
- **Updates from v0.20.0.** Direct updates are supported from v0.20.0; older installs export,
  install fresh and import.
- **Computer, not sandbox.** `studio --help`, CLI messages and `studio doctor`'s rows (**Computer
  VMs**, **Computer storage**) say computer. Command and flag names stay.
- **Checkpoints: saving works, restoring comes later.** `studio restore` is left out of the help,
  and the UI says restoring comes in a later release.
- **Third-party notices.** Every release archive now includes `THIRD_PARTY_NOTICES`, listing the
  licences of the Go modules, npm packages, fonts and libraries Studio ships.
- **Release notes.** Each GitHub release now starts with its changelog section.
- **Contributing.** A roadmap (`ROADMAP.md`) replaces the internal plan, the design notes have an
  index, and the repository has issue and pull request templates and a code of conduct.

## v0.44.0 — 2026-12-13

- **Security fixes from Go 1.26.12.** Studio is built with Go 1.26.12, golang.org/x/net v0.64.0
  and OpenTelemetry v1.47.0, which fix the known vulnerabilities in net/http, crypto/x509,
  crypto/tls, html/template and mime/multipart that affected v0.43.0. ci now checks the binaries
  with govulncheck.
- **Studio's pages can't be framed by other sites.** The local UI sends `frame-ancestors 'self'`
  and `X-Frame-Options: SAMEORIGIN`; previews, DevTools and artifacts work as before.
- **SECURITY.md** describes sessions as they work now (logout, **Sign out everywhere**), with
  response aims, where to report microsandbox bugs, and that Studio hasn't been independently
  audited.
- **Backups before upgrades.** Before a new version upgrades Studio's database, it keeps a copy in
  the data directory's `backups` folder: the newest copy from each of the last three versions
  upgraded from, plus the oldest. A start that fails partway keeps the copy from before it. An
  older Studio that refuses the upgraded database, at start or in `studio restart`, names the copy
  and says how to go back. If the disk is too full for the copy, Studio doesn't upgrade and says
  how much space it needs.
- **`studio doctor` on a new machine.** Sandbox storage no longer warns before microsandbox is
  installed, and a new Host memory check warns under 7 GiB.
- **Install script.** When `~/.local/bin` isn't on your PATH, the next steps print the full path
  to `studio`.
- **Alpha, said plainly.** The README, the site and a banner on the docs say Studio is an alpha
  and what that means, and the app shows *alpha* next to its version.
- **Network and privacy.** A new docs page lists every connection Studio makes by itself, what
  goes to your AI provider, and how to turn each off. Studio sends no telemetry.

## v0.43.0 — 2026-12-13

- **Check-ins continue one thread.** A teammate's check-ins now go into one chat, **Check-ins**,
  and the teammate keeps the conversation from one check-in to the next, each starting with a
  divider such as *Check-in · Sat 09:00*; existing teammates switch too. As with scheduled runs,
  Studio compacts the conversation once it is half full or starts a new session with the last
  check-in's report, and a check-in due while the last one works goes into it as a message or
  waits queued. Your own turns in the thread notify and count like any chat's. Turn off
  **Continue in one thread** in the check-ins settings (or write `thread=new` in
  `tasks/check-ins/schedule`) for a chat per check-in; the new **Only tell me when something
  changed** (`quiet`) folds check-ins that did nothing and keeps them from notifying you.
- **Your turns in a task's thread count like a chat's.** What you write in a scheduled task's
  thread is learned by the teammate's memory, shows the thread to Lead and counts as yours in
  activity, as in the Check-ins thread. Browser notes and @ mentions reach both threads.
- **Saved templates.** Keep a template's spec under a name on Settings → Templates (**Keep it
  as** in the build dialog). A saved template shows **Needs a build** after a change until you
  build it; nothing builds by itself. Keys and tokens in a spec are refused, and a new build can't
  take a saved template's name.
- **Model prices.** Settings → AI providers → **Model prices** sets what Studio's own model calls
  cost, from $0.01 to $1,000 per million tokens; it overrides Studio's built-in prices and gives
  OpenAI-compatible models a price. Every priced call costs at least a micro-dollar and priced
  models keep a daily call cap, so a mistyped price can't make calls free or unlimited. A price no
  provider uses is kept and marked as changing nothing.
- **Templates and prices in the environment's repository.** `templates/<name>/template.yaml`
  (with an optional `setup.sh`) and `pricing.yaml` join the environment's files: an edit or push
  shows what the next build changes and marks the template as needing a build.
- **New threads stay new.** A teammate's first thread is marked new even if Studio hadn't shown
  you a thread before or listed it a moment late; Studio now notes your first visit when it
  opens.
- **Environment settings in a repository (experiment).** Settings → Name and file moves the
  network settings and rules, the local network list and host ports, MCP servers, forges, secret
  names (never values) and notifications into the environment's own git repository, which Studio
  applies as main changes. Edit a file in Studio and see its plan first, or clone the repository
  on this computer (a credential helper, a password you can renew) and push: the push is checked,
  answered with its plan and applied. No computer can reach it. Teammates with a Studio repository
  get copies of the environment's network rules and of their MCP servers' titles and tools; a
  change they propose to a server's tools is applied to the environment once you merge it.
- **Local forges refuse Studio's own folders**, also through a symlink.
- **Waiting requests and activity in the repository (experiment).** With the Studio repository
  on, `~/studio/live/approvals/<kind>/open.md` lists what waits for you: since when, until when
  it is held, and the file and command that would settle it for good; Studio keeps these files
  current and never commits them. Each decision on the teammate's requests becomes a row in
  `activity/<yyyy-mm>.csv`, committed by Studio once a day; **Download CSV** on the Activity page
  saves a month of it. For a teammate whose settings live in its repository, a lasting allow or
  deny goes into `network/rules.yaml` as your commit, earlier lasting answers are moved into the
  file, an answer the file can't take keeps the request waiting, and revoking one is a commit of
  yours.
- **Scheduled runs continue one thread.** A task's runs now go into one chat titled after the
  task, and the teammate keeps the conversation from run to run. Each run starts with a divider
  and a quiet run folds to it; quiet runs no longer notify or hide news you haven't seen. Studio
  compacts the conversation once it is half full, never in the middle of yours, or starts a new
  session in the same thread carrying the last run's report as fenced data. A run due while the
  last one works goes into it as a message, or shows as queued and is logged skipped with the
  reason if it never goes. Turn off **Continue in one thread** in the task's dialog (or write
  `thread=new` in its schedule file) to give every run a chat of its own.
  A run whose agent answers before Studio has logged it is judged like any other: Run now's
  answer stays news, and a quiet run that did nothing is folded and sends no notification.
- **Memory move check: fair, and it gives up honestly.** Before comparing, the check embeds the
  teammate's memory that isn't embedded yet; if it can't in time, both sides are compared by
  keywords and the result says why. Each query is embedded once for both sides, a check you leave
  stops, and on a very busy machine it stops after 5 minutes and says so instead of showing
  "Checking…" forever.
- **Missing llama.cpp said once.** On a system without a prebuilt llama.cpp, Studio says once that
  memory searches by keywords and how to fix it, instead of a warning on every memory write.
- **Settings in the repository (experiment).** With a second switch, a teammate's `soul.md`,
  settings (`teammate.yaml`), tasks and schedules, and lasting network rules live in its Studio
  repository as files. When it wants to change one, the change arrives on Home as a proposal you
  merge or decline, shown as a schedule with its next runs, a word diff or the rules it changes;
  your own edits in Studio are commits by you. Schedules take cron lines.
- **Memory in the repository (experiment).** A teammate with a Studio repository can move its
  memory there, as markdown pages and an inbox it reads and edits with git. Studio first checks
  that search finds as much in the files as in the database, shows both numbers, and moves only
  then; your edits in the Files view are commits by you, a teammate can't rewrite or take over
  what you wrote, and Move back restores the database. Editing a file only you may change needs
  a step-up; files Studio writes can't be edited.
- **Artifacts.** Pages, markdown, SVG, pictures, tables and JSON a teammate pushes to its Studio
  repository show as cards in the chat with a live preview, and in a new Artifacts tab beside
  Changes and Files: versions, Compare, a full view with the version list, and Download as one
  HTML file. Pages run sandboxed on their own opaque origin: they can't reach Studio, open
  popups or leave their frame, and a link out asks first. Studio serves a suggested look
  (`theme.v1.css`, `base.v1.css`) and Chart.js, D3, Mermaid and Papa Parse locally, never from a
  CDN. The push check finds broken links in HTML too.
## v0.42.0 — 2026-12-12

- **Studio repository (experiment).** A switch in a teammate's settings gives it a git
  repository that its computers clone at `~/studio`. Studio checks every push (where files go,
  files only Studio or you change, credentials, broken links) and says what to fix; `studio lint`
  runs the same checks before a commit. Off by default.
- **Studio repository files.** With the experiment on, a teammate's settings open its
  repository: folders, reports rendered with working links, history with who made each commit
  and from which chat, and the `wip/` branches where a turn's unpushed work is saved. Pushes
  that change different files are merged by Studio; links to removed files can be marked stale
  with `-o mark-stale`; commits must be the teammate's own.
- **Routines are spread out more, and set times come early.** A time on set days now starts up
  to ten minutes *before* the time you chose, so its result is there by then; every few hours
  and check-ins start up to twenty minutes after the hour (twice v0.41.0's spread).
- **The forge name `studio` is reserved** for the Studio repository; a forge named so before
  keeps working for teammates without the experiment.

## v0.41.0 — 2026-12-12

- **Pick the model for a routine.** A scheduled task and the check-ins can start on any model
  the teammate offers, such as a smaller one for a routine sweep. Pick it in the task dialog or
  the check-in settings; Routines shows it, and teammates can propose one with a schedule.
- **Routines are spread out.** Repeating schedules and check-ins start a few minutes after their
  hour, the same few each time (up to 5 for set days, 10 for every few hours and check-ins), so
  teammates don't all start at once. The dialog says "around 09:00" and Routines shows the real
  time.
- **Claude's questions reach you.** Claude's multiple-choice questions show as a form in the
  chat, with a field for your own answer, and Claude goes on with your answers. Before, Studio
  refused them.
- **Questions with labelled options.** Questions whose options carry names and descriptions, as
  OpenCode asks them, now show in the chat and the terminal instead of being dropped. A question
  Studio can't show leaves a note in the chat.
- **Edit the message to the agent before it goes.** When a push review sends to a chat, **Edit
  the message first** puts how the push went and your comments into that chat's message box and
  opens the chat, so you can change it before sending.
- **Ignore wherever a connection waits.** The count on a computer's screen and its Connections
  answer like Home: Ignore, Deny, and Allow with a menu for an hour or once. Home's bundle shows
  Deny all and Ignore all as buttons.
- **Own localhost without asking.** Clicks and typing on a teammate's own dev server at
  localhost no longer ask. Deny rules, saved logins, downloads and other sites still do. A
  per-teammate switch under Browser, on by default.
- **A chain of browser steps stops while one waits.** While a click or fill waits for your
  approval, or after you denied it, the agent's next actions on that page are refused instead of
  running without it.
- **One clear line while the browser waits for you.** A browser action that waits for approval
  ends with "waiting for approval: … (Needs you in Studio). Nothing was done.", also once when
  `--wait` starts waiting.
- **Browser refs say when they're gone.** After `open`, `back` or an action that moves the page,
  the agent hears its old refs are no longer valid. A stale ref is refused with where the page
  is now and a fresh snapshot.
- **Agents know how to reach your computer.** Their instructions and `sandbox_info` name
  `host.studio.internal` and its open ports, so an agent asks you to open a port instead of
  trying `localhost` or your LAN address.
- **Agents know when nothing will pick a task up.** With check-ins off, adding a task tells the
  teammate that nothing works on it by itself, so it does the work, sets a reminder, proposes a
  schedule or tells you instead of leaving it there.
- **Long builds go to jobs.** Agents are told to start anything over five minutes, builds and
  test runs included, with `studio job start`, so it isn't lost when the agent is stopped. Agent
  stops are logged, and the agent's own log keeps earlier starts.
- **Scheduled runs and check-ins free their agent slot.** Their agent stops a minute after its
  turn instead of holding one of the computer's four slots for half an hour.
- **↑ and ↓ in the message box leave your text alone.** They bring back earlier messages only
  with the cursor at the very start or end; what you were typing is kept, and ↓ brings it back.
  In a long message the arrows move the cursor.
- **Long commands can be read on a phone.** A command's row in the chat opens to the whole
  command, wrapped to fit, with a button that copies it, even when the command printed nothing.
- **A server set up from a link is named after its domain.** `https://www.name.app/api/mcp` is
  "name", no longer "www", and `api.foo.co.uk` is "foo".
- **A repository that runs its server from its source says so.** Pasting its link no longer ends
  at "found nothing": Studio says it can't install from source yet, and offers to search the
  registry for the repository's name or to open the README's entry in Custom JSON.
- **A busy machine no longer asks for an upgrade.** When microsandbox's runtime is too slow to
  answer Studio's start check, the error says to try again in a moment instead of telling you to
  update the runtime.
- **No "company" in the wording.** Settings, the docs and error messages say "hosts behind a
  VPN" and "its publisher's site", and examples use `git.example.local`.

## v0.40.0 — 2026-12-11

- **Tell me elsewhere.** Settings → Notifications has **Also tell me in**: Studio calls one tool
  of an MCP server you picked, such as a messenger, mail or a webhook, with what needs you in a
  line ("Iris (web-app) wants to push 3 commits to main on github/acme/web: “Fix coupon
  rounding”.") and a link to it, at the phone's address while remote access is on. You fill
  the tool's fields with `{text}` and `{link}` where they go, choose what to send (what needs
  you, also proposals, also finished work), and **Send a test**. The channel only tells: you
  answer in Studio or on your paired phone, and nothing written back is read. Several requests
  go in one message, at most 6 a minute; a failed one is tried once more, and the settings say
  how the last one went. The calls show in the server's Calls as Studio notifications.
- **Diagnostics.** Settings → Diagnostics runs the host checks ("8 checks passed · 1 warning:
  Disk space") and creates a report to paste into an issue: versions, the system, the checks,
  counts, and the last 500 lines of Studio's log, with names, hosts, paths, addresses and emails
  replaced, the same value by the same stand-in. Copy it or save it; Studio sends it nowhere.
- **A network scan is one request.** When a computer tries 8 or more addresses of one network
  on one port, or 8 or more ports of one address, within 10 seconds, its requests show as one
  row: "api tried 30 addresses on port 8080", with the range under it. **Ignore all** is the
  first choice, **Allow range…** or **Allow ports…** makes one rule for the whole scan, and
  **Each** splits it as before. The scan's further attempts are refused at once, telling the
  agent to say what it is looking for, and its running chat hears it once.
- **Rules take ranges.** A rule's host can be a range of addresses such as `198.18.0.0/24`, and
  its ports can include ranges such as `8000-8100`, in the rule dialog, environment files and
  suggested rules.
- **Routines: one list of what starts a teammate's turns without you.** A teammate's tasks
  open on **Routines**: its check-ins, its scheduled tasks, the reminders it set itself and the
  watches it started, each as one row that says what it does, when, who set it, and when it
  runs next and last ran, with its action: Edit, Run now, Cancel or Stop. The task list itself
  only marks the tasks that have one.
- **A scheduled run waits for what you can fix.** A run that can't start because a provider
  needs a sign-in or its API key, the computer didn't start, or the teammate used its turns of
  the day is tried again for an hour and starts as soon as that is fixed; after the hour it is
  marked missed with why. A skipped or missed run shows on Home as one line with the fix, such
  as Sign in, and Run now. Before, such a run was skipped until its next time and only the
  run log said so.
- **An MCP server's page in tabs, with its problems on top.** The page opens on the server's
  tools and keeps the rest in Access, Runtime and Calls tabs; the header shows the package or
  address, how many tools it has, which computers use it and its state, with Turn off and
  Delete in a menu. What's wrong, such as calls that keep failing, a sign-in it needs or a
  failed install, is said above the tabs with the buttons that fix it. A tool's note is written
  in its Details. **Try** runs a tool once as you, from a form or as JSON, and shows what it
  answers; a destructive tool asks first, and the call is listed under Calls as You.
- **Notes on MCP tools.** A tool of an MCP server can carry your note, such as "always
  create tickets in English", which Studio adds to the tool's description wherever an agent
  reads the server's tools, in every harness and in `studio mcp`. Denying a call with a note
  can keep it as the tool's note, and a teammate can propose one with `studio suggest
  tool-note`, which you edit, apply or decline on its Proposed card. Notes are plain text of at
  most 300 characters, and agents never write one themselves.
- **A failing MCP server is restarted, then shown on Home.** When three calls to a server fail
  within five minutes, because Studio can't reach it or it answers with an error of its own,
  Studio restarts a local server once by itself, and the agent reads that it can make the call
  again. If calls still fail, or the server is a remote one, Home says the server fails, with
  the last error and Restart. A tool that reports its own failure doesn't count.
- **A crash in the embedding model no longer takes Studio down.** Teammate memory's model
  (llama.cpp) now runs in a process of its own instead of in Studio's. If it crashes, Studio
  logs how it ended and what it wrote, the memory being embedded is embedded again a minute
  later, search uses keywords meanwhile, and the model starts again. A memory whose text
  crashes the model twice is left to keyword search, and the others are embedded as before.
  After five other crashes in ten minutes Studio stops restarting it until Studio restarts,
  and the Runtime settings say so. The model takes no more memory than before.
- **Agents start each session with less of their context taken.** Studio's MCP server now
  lists only the memory, task and sandbox tools, 13 KB of definitions instead of 30 KB. Pull
  requests, pushes, reminders and soul proposals are `studio` commands the agent's
  instructions name (`studio pr`, `studio git`, `studio remind`, `studio soul propose`), as
  the browser already was, and when to use each memory and task tool is said once instead of
  twice. Results come as compact JSON; a task list holds at most 50 tasks with the start of
  each one's details (`studio task list <id>` shows one whole); reading a pull request cuts its
  description and each comment at 4 KB, which `~/forge` has whole; and the chats one message
  mentions share 48 KB, where five could bring 120 KB.
- **Agents read MCP results, web pages and pull requests as data, not instructions.** An MCP
  server's answer now starts with a line that names the server and tool it came from, and a
  browser snapshot or page text names its page. Studio also removes what you wouldn't see if
  you read them yourself, such as invisible characters and HTML comments, from these and from
  pull requests, their comments and `~/forge`, and adds a line that says how much it removed.
  Emoji and text in every language stay as they are.
- **A resumed session no longer gets its memory a second time.** When a chat comes back after
  it went idle, or a session is resumed in the terminal, its earlier memory is still in it:
  Studio now sends only what changed since, such as a shared fact or an edited page, or
  nothing at all, instead of the whole memory again (up to about 3000 tokens each time). A
  new, cleared or compacted session still gets all of it.
- **OpenCode keeps its prompt cache between prompts.** The memories recalled for a prompt now
  go with that prompt instead of into the system prompt, which changed with every prompt
  and made the model read the whole conversation again at full price. They also stay in the
  conversation now, where before they were gone by the next prompt.

## v0.39.0 — 2026-12-11

- **Scheduled tasks and check-ins run for teammates on a subscription.** A scheduled run or a
  check-in of a teammate whose provider is a Claude or ChatGPT subscription was skipped with
  *provider … needs a login*, although it was signed in: the check only knew API keys. It now
  asks what a chat asks, so a signed-in subscription runs, and so does an OpenAI-compatible
  endpoint that takes no key.
- **↑ in the message box brings back what you sent.** In the empty box, **↑** recalls your
  last message in the thread and then the ones before, **↓** goes forward again.
- **The sidebar marks a thread with work in the background.** A thread whose reply is done
  while a job or one of its agent's background tasks still runs reads **in the background**,
  with a ring in the working colour, and stays in the list.
- **Ignore all** for requests that arrived together: the arrow next to **Allow all** refuses
  them this time without making rules, as **Ignore** does for one.
- **Add an MCP server from its link alone.** Paste the address the server answers at, such as
  `https://mcp.example.com/mcp`, in **Add server**'s search box and choose **Set up from this
  link**, or paste it alone in **Custom JSON**.
- **Worktrees are listed under their repository.** In **Changes**, a folder made with
  `git worktree add` follows the repository it belongs to, marked **worktree**; one whose
  repository is outside `/workspace` says where it is.
- **Your note on a denied MCP call reaches the teammate.** When you deny a call with a note
  after the agent stopped waiting for it, the note is written into the chat that made the
  call, marked **You denied the call**. Until now it was only there if the agent asked.
- **A teammate can take a suggestion back,** with `studio suggest withdraw`, and **a suggested
  rule that would change nothing is refused**: when a rule already allows the host, the agent
  is told which one, and a waiting suggestion that became unnecessary says **Already covered**.
- **Pull request tools find the forge themselves.** With more than one forge, listing or
  reading a repository's pull requests failed with *name the forge* unless the agent guessed
  right. Studio now takes the forge the computer cloned that repository from.
- **An unknown MCP tool's error names the one you likely meant.** `studio mcp` and a harness's
  own call to a tool the server doesn't have now say *Did you mean …?* when a tool's name is
  close. The call is still refused.
- **Tools say which arguments they take.** A teammate that called `remember` or
  `task_add_note` with `content` got *unknown field*. Both now take `content` for their text,
  and an unknown argument's error lists the ones the tool takes.

- **Every change a teammate proposes has the same card.** A suggested network rule or tool
  policy, new instructions, a schedule for a task and a request for an MCP server were four
  cards with four sets of buttons. Each is now marked **Proposed**, names what it changes
  (such as *Adds to* `network.rules` or *Changes* `teammates.iris.instructions`), keeps its own
  details, and shows the change as lines of the environment file under **As a change to the
  environment file**. The answers are the same everywhere: **Decline…**, **Edit first** where
  the change can be edited, and **Apply**. The sections of suggestions on Home and a teammate's
  home are headed **Proposed**; the instructions card's **Save** and the schedule card's
  **Allow schedule** now read **Apply**.
- **A proposal says when it can't be applied as it is.** When what a teammate proposed against
  changed before you answered, the card says so, with **See both** for the setting as it is now
  beside the proposed one (new instructions show that already, as their changes against the
  instructions now), and **Ask** *the teammate* **again**, which declines it with a note of what
  changed. New instructions were the exception until now: applying them replaced
  instructions you had edited in the meantime. Studio now refuses that, and **Edit first**
  lets you combine the two.
- **A suggested rule can be edited before you apply it.** **Edit first** changes its ports,
  whether it is for the computer or all of the teammate's computers, its method, path and note.
  The teammate is told the rule isn't the one it suggested.
- **`.local` hosts resolve again.** Since v0.31.0 a computer could not look up any
  name ending in `.local`: `docker pull`, `curl` and `getent hosts` said *no such host* for a
  name such as `registry.example.local`, although a rule allowed it and it was on the local
  network list. microsandbox 0.8 answers such names itself unless its rebind protection is
  off, so Studio now turns that off for new computers and keeps private addresses from them in
  its own resolver instead. **A computer made before this release needs one rebase**: if your
  local network list has a `.local` name, its Details tab says *Can't look up .local names*,
  with **Rebase…**.
- **An allowed name that isn't on the local network list says why it doesn't resolve.** A name
  that resolves to a private address fails to resolve in a computer until it is listed under
  Settings → Ports and LAN. That looked like a name that doesn't exist; Connections now names
  the address and the list.
- **Lookups follow this machine's resolvers.** Studio read them once, when it started, so a VPN
  connected later was never asked for its names until Studio restarted. It now reads them again
  when they change.
- **Any request says how long its action still waits.** Only a connection's row counted down
  the time it was held. A tool call that waits for a review, a browser action and a command that
  asks for credentials now show the same on their row under Needs you, such as **Held, 24 s
  left**. The API's approvals carry `held` for every kind, and `heldUntil` where the wait has an
  end.
- **An environment nobody watches can deny at once instead of waiting.** A request that nothing
  allowed held the teammate's work until someone answered: a minute for a connection, longer for
  credentials, and without end for an agent's own permission prompt. Settings → Standing answers
  has **Requests nothing answers**: with **Deny at once** the request still shows under Needs you,
  and the action fails right away with a message that says nobody is asked. It applies to every
  kind of request. `studio unknown deny` sets it from a shell, and `studio allow <host> --for 1h`
  allows a host ahead, for good or for a time.
- **The local network list says when an entry is this machine.** An entry for one of this
  machine's own addresses, such as its address on the Wi-Fi, was saved and shown like any other,
  but Studio never lets a computer reach this machine by address, so a service running here, such
  as one an MCP server talks to, stayed unreachable and its connections closed at once.
  Settings → Ports and LAN now marks such an entry and says how this machine is reached, and
  **Open port … under This machine** opens its ports there, for `host.studio.internal`. A range
  that includes this machine's addresses names them. The API's local network list carries the
  reason as `unreachable`, as rules do.
- **What stays answered is in one list, and more of it can be for a time.** A rule, a browser
  action allowed on a site, an MCP tool allowed without review and credentials a teammate may
  have were each kept on a page of their own, and what was allowed until a browser or a computer
  stops showed nowhere. Settings → Standing answers lists them all, with whom each covers, where
  it came from and until when, and Revoke makes what it covered ask again. `studio answers` and
  `studio revoke <id>` do the same from a shell. A browser action, an MCP tool and credentials
  can now be allowed for an hour from More decisions on their card, or for any time with
  `studio approve <id> --for 2h`; an MCP server's page shows until when a tool is allowed.
- **Every approval is answered the same way, and `studio approve` can allow for a time.** How
  long an answer holds had a different spelling for each kind of request: a rule's expiry for the
  network, "remember" for a browser action or an MCP tool, an action of its own for once. An
  answer now names a lifetime: `once`, `session`, `always`, or a time such as `1h`.
  `studio approve <id> --for 1h` makes a rule that ends in an hour, which only the web and the
  terminal UI could do, and `--for always` keeps the answer for a browser action, an MCP tool or
  credentials. Studio counts the time itself, so an hour is the same hour from every client. The
  API's decide call takes `lifetime` and the kind's own `options`, each approval lists the
  `lifetimes` its kind takes, and one it doesn't take is refused with those it does. Calls in the
  older form still work.
- **An exported environment keeps what its rules were limited to.** A rule that allowed only some
  requests of a host, such as `GET /repos/*`, was written to the `.studio-environment` file
  without them, so importing the file allowed the whole host. A rule made for an hour was
  exported too and came back as a rule for good. The file now carries a rule's method and path,
  and rules that expire stay behind. Files exported before this still import, with the wider
  rules they hold: export again from the original environment.
- **An MCP server that loads data before it answers can start.** Studio gave a local server's
  process 30 seconds to answer, then stopped it. A server that fetches what it needs before it
  answers on its first start can take minutes, so each try was stopped before it could save its
  cache and the next began again. A process now gets 5 minutes, and one still silent after that
  fails with "ran for 5 min without answering Studio" and its last whole lines, not "context
  deadline exceeded" and half a line.
- **A companion that never answers isn't taken for ready.** A companion program's ready check
  could, rarely, connect to itself on a port nothing listened on, and the MCP server then
  started without it. The check now ignores such a connection.
- **A Studio that updates itself no longer grows its command line.** Each update or restart
  added another `-no-browser` to the arguments Studio started again with; it now has one.

## v0.38.0 — 2026-12-09

- **The MCP Registry search puts the server you look for first.** The registry answers in
  alphabetical order, so a search for "vercel" listed dozens of sites hosted on vercel.app before
  Vercel's own server, which never showed among the first 30. Studio now reads more of the
  registry's matches and ranks them: the publisher's own servers first (`com.vercel/…`,
  `io.github.vercel/…`), then those named after the word, then the rest. Pasting a link to its
  publisher's site, such as its docs page for the server, lists what the publisher published there.
- **An MCP call's card says what the call does in a sentence.** "Send a message to
  **15550100@chat.example**: *“See you at 6”*" shows above the arguments, with the tool's
  real name under it, and everything the sentence leaves out under **Other details**, open.
  Studio ships sentences for GitHub's and Linear's tools; for other tools the utility model
  writes one at the tool's first review, from its name, description and schema only, once per
  definition and within memory's daily budget, marked **AI-written**; after a failed write it
  waits an hour, then longer, before it asks again. Studio checks each one and shows the form
  when it doesn't pass; **Reset** on the server's tool list drops a written one.
- **A teammate can suggest a change to its settings, and you apply or decline it.** `studio
  suggest` offers a network rule for its computer or itself (add, change or delete), or Allow
  or Review for a tool of one of its MCP servers. The card is marked **Suggested**, with the
  setting before and after and the teammate's reason in its words; it sends no notification and
  the teammate doesn't wait. Suggestions show on the teammate's desk, on Home, and as a banner
  on the Network page and the MCP server's page. **Apply** changes the setting as its page
  does, and refuses one whose setting changed since; **Decline…** takes a note, which the
  teammate reads in its thread. Secrets, security levels, proxy rules and the like stay yours.
- **MCP servers take settings their registry entry doesn't declare.** A local server's setup
  form and page now list its environment variables with **Add variable**, and a remote
  server's list its headers with **Add header**: each a name and a Value, shown, or a Secret,
  kept in the vault like a declared key and never shown again. A registry entry that declares
  none, such as a home automation server that needs an address and a token, says to add them
  from the server's docs. A change restarts a local server's processes at their next call, and
  the settings stay through a reinstall. Names that would change how the program runs, such as
  `PATH` or `NODE_OPTIONS`, and headers Studio sets, such as `Host`, are refused. A secret
  header other than `Authorization`, such as a tenant's key, goes along with a server's OAuth
  sign-in instead of replacing it.
- **An MCP call's card reads as a form, and you can change a call before it runs.** The
  arguments show as fields made from the tool's own schema: the server's words for each, choices,
  dates, lists and groups, with what the agent didn't set named as not set and chips for tools
  the server marks destructive or open world. **Edit** then **Allow with changes** runs the call
  once as you left it; Studio checks the changes against the tool's schema first, and the agent
  hears what you changed and your note. Fields that look like keys or passwords stay locked, at
  any depth, as do numbers too long to show exactly and lists that hold one, and a change that
  types in one of your secrets is refused. An agent can also draft a call for you
  to fill in, `studio mcp <server> <tool> --draft`, which opens as the form with **Send** and
  **Decline**.
- **Diffs show the unchanged lines around a change.** In a push's review, a commit's diff and a
  repository's file on the Changes tab, the bars between changes expand 20 lines at a time, or
  all of them with Shift-click or Expand all, also from the keyboard. Studio fetches the file's
  versions the diff names on the first click, so a file changed since says so rather than
  showing the wrong lines. A forge's pull request and a chat's changes don't expand yet.
- **Python packages that need a newer Python install.** A local MCP server from PyPI whose
  release needs another Python than the image's 3.13, such as one that needs 3.14, used to fail
  its install. Studio now reads the release's requirement from PyPI and has uv download a
  Python that fits, during the install, into the server's own directory. One that no Python
  fits says so in Add server, before anything installs ("… needs Python >=3.16"). A requirement
  Studio can't read installs on the image's Python, as before, and the install log says so. uv
  is now 0.13.13, and the install no longer waits on mise looking up uv's versions.
- **Servers in no registry, by their link.** Add server's Registry search now also takes a
  link to a server's GitHub repository, npm package or PyPI project, or its package's name.
  Studio reads the repository's `server.json`, the package it publishes and the `mcpServers`
  examples in its README (or the docs the README links to), and offers each as a draft, its
  package pinned to an exact version and the example's values as fields you fill in. **Set up**
  goes on as Custom JSON does; **Edit JSON** opens the draft there first. When the registry has
  no match, the tab searches npm for packages tagged `mcp`.
- **Treat as read.** A tool its server doesn't mark read-only can now be watched: turn on
  **Treat as read** under it on the server's page, and its calls count as reads too. Only you
  can set it; its policy still holds, so a watch of a tool at Review asks once, and a new
  definition of the tool turns it off again.
- **Stop when idle for.** A local MCP server's VM no longer always stops after 10 idle minutes:
  its page has a **VM** section with **Stop when idle for** (2 minutes, 10, 30, an hour or
  Never), whether the VM runs, with how many processes, when it stops, and what holds it up,
  such as a companion set to Keep running. A call that runs longer than the idle time holds the
  VM up, and the idle time starts when it ends. **Stop now** stops it at once; the next call
  starts it again.
- **The same MCP server more than once.** Adding a server the environment has already, such
  as a second site of a tracker, was refused because the name was taken. Add server now
  suggests the next free name and title (`jira-2`, "Jira (2)"), and each instance keeps its own
  keys, VM, network access, tools, limits and computers. Sign-in cards now show the server's
  name beside its title, as the other cards do.
- **A teammate's desk lists its threads as one list.** A card per thread, by day, was hard to
  read. The desk now opens with the cards that wait for you, then its threads as rows grouped
  by what needs you (Needs you, Working, Earlier), each with one line of where it stands and
  when; the thread at work shows its last lines under its row, with Open thread and Stop. What
  it learned, its tasks and its work in terminals are short rows under Lately, beside the
  computers. On a phone, the computers are a line of names above the threads.
- **A login that ended says so.** When a browser's or the Studio app's login ends, its page now
  says **Your login ended** and why: Studio's update ended logins from before it, it ran out
  after 30 days, or it was signed out, as Sign out everywhere does. It says how to log in
  again: **Log in again** in the app, `studio login-url` in a browser. Before, it greeted you
  as on a first visit, and its Retry said Studio wasn't connected yet. A phone whose pairing
  ended says that too.
- **A companion's QR code shows whole.** A companion program's terminal has **Maximize**: it
  fills the window, and on a small screen its text gets smaller till a QR code as large as
  a messenger's fits. Before, its dialog cut the code off. The **Log** maximizes too, unwrapped,
  so a code in it keeps its shape.
- **Swipe a toast away on a phone.** A swipe up on a toast now sends it off, though the thumb
  starts a little sideways, as it mostly does; before, such a swipe often did nothing. A swipe
  sideways sends it off too.
- **MCP calls in a chat say which server and tool.** An agent's call to an MCP server now reads
  as **Issue Tracker · create_issue** with a plug icon, from Claude Code, Codex or OpenCode, and
  also when the agent ran it as a `studio mcp` command on its own; a `studio mcp watch` reads as
  **Watch · …**. A line that runs anything else too still shows as that line. Before, it showed
  the harness's tool name or just the command. Its line opens to the arguments as a list, long
  text cut with **Show all**, and **Raw** for the JSON. An **MCP call** card on Home lists its
  arguments the same way.
- **Agents can link to places in Studio.** A teammate can point you at the network rules for a
  host, an MCP server, a computer's Files or a teammate's settings with a `studio:` link
  (`studio links` lists them). It shows as a button labelled with where it goes, whatever the
  agent wrote around it, and only in the agent's own messages.
- **A chat open in two tabs, or chats open in several, now update in every tab.** Each tab held a
  connection to Studio for its changes and one more for each chat it showed, and a browser
  keeps only six to Studio for all its tabs: a few tabs used them up, and the next tab's chat
  stopped updating while its requests waited. A tab now has one connection for all of it, a
  WebSocket, which browsers don't count among the six.
- **Background work in view.** Agents now start dev servers, watchers and other long-running
  programs as jobs, `studio job start --name dev --port 3000 -- npm run dev`, which Studio runs
  in the computer apart from the agent and keeps the output of. Above a chat's message box,
  **2 running in the background** opens what runs: its jobs, with **Logs** and **Stop**, and
  Claude Code's own background tasks, read only. A job that exits by itself tells the chat
  that started it; one that's stopped leaves a line in the chat. The computer's **Details**
  list all its jobs under **Background work**. `studio job list`, `logs`, `stop` and `restart`
  go with it. Jobs don't start again by themselves.
- **End background work.** A chat whose agent sat idle with Claude Code's background tasks
  couldn't be stopped, and kept one of the computer's four agent places. **End background
  work**, in the list above the message box, shuts that agent down; jobs keep running.
- **News no longer holds up scheduled runs and check-ins.** A run or check-in waited, and then
  skipped, while any card was pending on the teammate's computer, including cards the agent
  doesn't wait on: a watch's news, a report to send, a refused secret, a memory conflict. Those
  no longer count.
- **Schedules can end, and their runs can stay quiet.** A task's schedule now ends on a day or
  after a number of runs (**Ends** in its dialog), and the task list says how far it got ("3 of
  5 runs"). **Only tell me when something changed** marks a run quiet when Studio saw it raise
  no card, make no change through an MCP server, push nothing and change no files; a quiet
  run's thread isn't unread, and the task list folds quiet runs into one line. Saving a task
  from the TUI or an older page no longer drops fields it doesn't know.
- **Teammates can propose schedules.** A teammate can now ask to run one of its tasks on a
  schedule (`studio task create --repeat …`, `studio task schedule`). A card shows the whole
  task, the schedule in this Studio's time, its end, which a proposed schedule must have, and
  the computer it runs on; nothing runs until you allow it. The schedule stays on that computer
  and ends with it, and a schedule you set changes only by a new proposal that shows it before
  and after. A card whose task's schedule you changed since changes nothing: allowing it closes
  it, and the teammate can propose again.
- **Turns of the day.** What a teammate starts without you, scheduled runs, reminders, watch
  and job messages and its agent's own turns, now counts toward 48 turns a day. Past them a
  card asks for 24 more; until you answer, or for an hour after you close it, runs and reminders
  wait and watch and job news goes to Home. Change the number under **Turns of the day** in the
  teammate's settings.
- **Agents can set themselves a reminder.** `studio remind --in 20m "check the deploy"` has
  Studio write the note back into the same chat once, at that time, as Studio's message rather
  than yours, starting the computer if it is off. A chat has one reminder at a time; you see it
  above the message box, on the computer's Details and in Activity, each with **Cancel**, which
  holds even while Studio starts the computer for it.
- **An MCP server's own network rules can be edited.** The rules Studio made for a local
  server's VM showed as "Other computer" on the Network page and couldn't be saved. They now
  show the server's name, the scope filter has "MCP server" (and "Browser", for a teammate's
  browser), and the rule dialog can scope a new rule to a server.
- **A computer whose VM hangs while it shuts down no longer stays stuck.** msb sometimes never
  powers a VM off after its guest has stopped (it shows it as draining), and the stop, the
  next start and a rebase of that computer all failed with "graceful stop … timed out". Studio
  now waits until the VM has been shutting down for 40 seconds with its disks quiet for 10,
  then forces it off and logs that. A VM still writing to its disks gets two more minutes,
  and is never forced while it writes.
- **A diff no longer jumps a few pixels as you scroll from one file into the next,** in a
  review or the Changes tab. It reserved 40 px for each file's header and drew it at 44.

## v0.37.0 — 2026-12-08

- **Limits on MCP calls.** Studio now limits how often each computer calls each MCP server,
  however the call is made: by the agent's MCP client, a script, or any program on the
  computer. By default 30 reads and 5 writes a minute, and 1,000 calls a day. Past a minute's
  limit a call fails at once and says when to try again; at the day's, a card asks you to
  **Allow 1,000 more today** or say **Not today**, and closes by itself when the day ends or
  you raise the limit. A server's page has **Limits** for its own numbers, each with its
  default under it.
- **Scripting for MCP servers.** Turn on **Scripting** on a server's page, and its agents can
  run its tools as commands, `studio mcp <server> <tool> --flags`, in loops and scripts, with
  higher limits (120 reads and 20 writes a minute, 5,000 calls a day). `studio mcp` lists the
  servers, `studio mcp <server>` their tools, `--help` a tool's flags, and `--args '{…}'`
  takes nested arguments. While it's off, an agent that tries asks you once on Home, on a card
  that names the higher limits. The switch covers Studio's commands; a program that calls the
  server's address itself is held by the limits.
- **Watches.** With Scripting on, `studio mcp watch <server> <tool>` has Studio call a
  read-only tool every few minutes, for up to a day, and tell the agent's chat when the
  answer changes, or when a jq condition holds (`--until 'test("deployed")'`), starting the
  computer if it's off; the news shows in the chat as Studio's message, the result as a code
  block. A watch started from a terminal reports on Home, one card per computer. A tool at
  Review asks you once for the whole watch, whose time starts when you allow it. The server's
  page and the computer's Details list watches, with their arguments, why each one ended, and
  **Stop**. A computer runs at most 5 watches and starts at most 30 an hour. The conditions use
  [gojq](https://github.com/itchyny/gojq), a new dependency, one at a time in a separate
  process with no access to the environment, files or modules, which ends past 256 MiB or a
  second. On Linux and Windows the system also holds it to 512 MiB; on macOS only Studio's
  watchdog does, which ended the tests' worst cases in about 30 ms.
- **Studio's messages in a chat** (a watch's news, and Lead's messages) have an outlined
  bubble of their own, with Markdown rendered.

## v0.36.0 — 2026-12-07

- **Companion programs for local MCP servers.** Some servers need a program of their own
  running beside them, such as a bridge that holds a login, or a local database. Add up to 4
  under **Advanced** in Add server, or on the server's page. Each is another program of the
  server's package, or a download that Studio checks against a SHA-256: one you give, one from
  a checksum file, or the one it pins at the first install. It runs with your arguments and
  environment, and the server can wait for its port. A secret for it is a value you paste, which
  Studio keeps for the server and no computer gets, or one of the environment's secrets. It runs
  with the server, or **Keep running** keeps it up, also after Studio restarts. The server's
  page shows its state and restarts, with **Restart**, its **Log**, and **Open terminal** for
  the program's own screen, to scan a QR code or type a pairing code. Settings → MCP servers
  says when one isn't running. The MCP docs have a worked example with a messenger bridge.
- **MCP servers work in Claude Code.** Claude Code 2.1.325 refused Studio's tool list, because
  a field it requires was empty, so every MCP server showed as failed there, with no tools.
- **The terminal reaches another computer's Studio.** Turn on remote access there, then run
  `studio pair https://my-pc.fritz.box:7881` once. Compare the certificate's six words with
  Settings → Remote access, type the code that Add a device shows, and choose Allow there. After
  that, `studio -connect my-pc tui` and `studio -connect my-pc ls` (or `STUDIO_CONNECT=my-pc`)
  work against that Studio. Only that Studio's certificate is trusted, and the pairing is kept in
  the system's keychain. A paired terminal reads, chats, approves and starts and stops computers;
  deleting, restoring and settings stay on that computer, and say so. `studio unpair` removes it.
- Studio's own flags, such as `-addr`, given after a command now say they go before it.
- Settings → Secrets labels the secrets Studio keeps for an MCP server "MCP server", not "Forge
  token".
- **Browser sessions can be ended:** logging out now ends a session on Studio too, so a copy
  of its cookie stops working. **Settings → General → Browser sessions** lists them, and
  **Sign out everywhere** ends every one, this browser's too; each needs a new login link then.
  Paired phones stay paired. Sessions from before this version are signed out once: in the
  Studio app, choose **Log in again**; in a browser, open a link from `studio login-url`.
- **Your own certificate for remote access:** in Settings → Remote access, point Studio at a
  certificate and key file, such as `tailscale cert`'s for the computer's tailnet name. Devices
  that open that name need no Studio CA, and **Add a device** goes straight to pairing; every
  other name keeps Studio's own certificate. Studio shows its names and end date, reads the
  files again when they're renewed, and says why when it can't use them.

## v0.35.0 — 2026-12-06

- **Remote access**, in **Settings**, lets you use Studio from your phone on your home Wi-Fi,
  or over your router's VPN, in the phone's own browser. It is off until you turn it on from
  the computer running Studio. Tick your Wi-Fi, and Studio listens on that network over HTTPS,
  but not on another one the computer joins, such as a café's, with a certificate authority of
  its own that can only vouch for home names and private addresses.
  **Add a device** shows two QR codes: one to trust the certificate, one to pair, or a code to
  type; you allow the phone on the computer when both show the same words. A paired phone
  follows, chats and approves; pushes, settings and secrets stay on the computer, greyed out
  on the phone. **Revoke** signs a device out at once. `-remote=off` keeps it off for a run.
  The docs also cover using Studio from a laptop through an SSH tunnel.
- **Passkeys on paired phones:** add one right after pairing, or later in Settings → Remote
  access. With it, the phone can also push, change rules and settings, write secrets and
  delete, after a passkey check that lasts 10 minutes, and it signs in again with one tap when
  its pairing runs out. MCP sign-ins work from the phone, by pasting the address back. While a
  Studio page is open, the phone shows notifications through a service worker; there are no
  push notifications to a closed page.
- WebSocket connections now check the scheme of their Origin, not only its host and port.

- **MCP servers**, in **Settings**, give agents the tools of a remote MCP server, such as an
  issue tracker, while Studio keeps its key: computers reach it through Studio and never see
  the key. Paste the server's JSON, fill in its key, and pick the computers. Each tool runs
  without asking, waits for you on Home with its exact arguments, or is off; read-only tools
  start allowed. When a server changes a tool, Home shows the change as a diff and calls to it
  wait for you again. While Studio owns a server, agents can't add MCP servers of their own,
  and a **Restart to apply** chip on a computer names the agents that need a restart to see a
  change. **Add server** starts from a template (GitHub, Linear, Sentry, Notion, Stripe and
  more, each saying what key it takes and where to make it), a search of the MCP Registry, or
  custom JSON. An agent that needs a server asks for it with a reason; on Home you give it one
  you have, set one up, or decline with a note, and the key never passes through the agent.
- MCP servers can also be local: an npm or PyPI package at an exact version, such as one run
  with `npx` or `uvx`. Studio installs it in a VM of its own, shows the exact commands first,
  and runs it there for each computer that calls it, so it never runs on a computer. Its key
  stays in that VM, or as a placeholder Studio swaps in on the way out, and the hosts it reaches
  ask on Home like a computer's. You set one up in Settings like a remote one, from custom JSON
  or the MCP Registry, and its page shows the install, its log and a **Reinstall** button.
- Remote MCP servers that take no key, such as Atlassian's for Jira and Confluence, now work:
  **Sign in** on the server's page opens the provider in a new tab, and Studio keeps and renews
  the sign-in; computers never see it. When it stops working, a card on Home asks you to sign
  in again. A provider that won't send you back to Studio takes a pasted address instead.
- A local MCP server that signs in through a browser now can: when its program tries to open
  the provider's page, a card on Home says so and names the provider. **Sign in here** opens
  Studio's login window, a browser started for that one sign-in that reaches only the
  provider's sign-in pages and hands the answer to the program; it closes by itself once the
  program has it, and forgets everything. For a passkey or a trusted device, sign in in your
  own browser instead and paste the address it ended on. A sign-in code the program prints
  shows on the card. The program keeps its sign-in in its VM, and **Sign out** or **Forget the
  sign-in** on the server's page removes it.
- New computers, and computers you rebase, run OpenCode 2.4.5. Its chats keep their sessions
  from before and show a marker when OpenCode compacts the conversation; a computer you don't
  rebase keeps OpenCode 1.18.35.
- A computer's ports are listed in order, so a preview without a port picked shows the lowest
  one, and the port list no longer reorders while you pick from it.

## v0.34.0 — 2026-12-05

- **Sign my commits**, in **Settings → Git forges**, signs the commits made in your name in
  computers with a key of your SSH agent, so your forge shows them as verified. It covers your
  own computers and teammates that commit as you; the key never enters a computer, and each
  signature is in **Activity**. Off until you turn it on; computers started before this
  version sign once they restart.
- Previews follow an app's redirects to `localhost`, `127.0.0.1` or the computer's name, on
  the same or another port, and keep its cookies for `localhost`. A redirect to HTTPS or to
  another site says so, with **Open in new tab** for sign-ins.
- Agents hear when your computer slept: a command that ran across a sleep says so beside its
  result, so its timeout makes sense and the agent runs it again.
- Teammates can propose new instructions (their soul) for themselves with
  `studio soul propose`. Home shows the change as a word diff with their reason, and you save
  it, edit it first or decline it with a note they read. A teammate can propose five times an
  hour, and an edit you've begun stays when a newer proposal comes in.
- **Details** shows how full each disk is, the root disk included: a bar per disk with what's
  used and what's free, amber when it's nearly full.
- A computer's **Connections** group by domain: a domain's hosts under one row with the count
  and the latest verdict, which opens to each connection. What waits for you stays on top.
- The first time you click into a password field while driving a teammate's browser, a note
  says what the teammate can and can't see of what you type (the **⋯** menu shows it again).
  Until that page loads again or moves on to another address, agents get no screenshots or
  field values of it, so a **Show password** button can't reveal it; the same goes for a page
  Studio filled a saved login or secret into.
- Memory search follows the links of its best match, so a question about something the notes
  only mention in passing finds the page it's linked to. Popular pages no longer get a boost.
- In memory, a newer state (a port, a version) replaces one you mentioned earlier without
  asking, while what you said you want still wins over what a teammate inferred. A conflict
  you resolved no longer locks the fact, and facts about branches and unpushed work you only
  mentioned in a chat are forgotten at the next tidy.
- Studio prunes old memory logs after 90 days, check-in and task-run logs after 90 days
  (keeping what the lists show), and Lead history after two years (notes after 30 days).
  Open plans stay.
- Files, chat pictures and uploads respect the folders on the way: what the agent's account
  can't reach shows as unreadable, and uploads go only where it could write.

## v0.33.0 — 2026-12-04

- While you drive a page in the live view, **⌘K** (Ctrl+K) and **Ctrl+B** go to the page,
  as other keys do, instead of opening Studio's search or folding its sidebar.
- Notes on the browser's live view stay while you look at another tab or page of Studio,
  on the page as it was when you made them. While there are notes, Back, Forward, Reload,
  the address bar and the page size wait until you send or clear them.
- **@** in a chat's message box also offers your other chats. A chat you pick goes to the
  agent with the message: its conversation, condensed, and whose chat it is and on which
  computer. In the sent message it's a link to that chat.
- When a page in the live view asks for files, **From a computer…** gives it files of one of
  your computers, picked in its tree. They go from the computer to the browser directly, not
  through your device.
- A drop-down list on a page in the live view now opens while you drive: its options show in
  a menu under it, and the one you choose goes to the page. Chromium draws these lists apart
  from the page, so the live view showed nothing before.
- Browser notes go by default to the chat whose agent opened the tab or drove the browser
  last, else to the chat open beside the browser. Studio now tells which chat's agent made
  each tool call, from the process that made it; before, it guessed from which chat was
  running. The list of places shows five chats, with **More chats…** for the rest, and a
  new chat only in the computers at hand.
- A push knows which chat's agent made it. A rejected push or the reviewer's comments reach
  that chat's next message instead of whichever chat in the computer is prompted first, and
  the review's **Send to** picks that chat by default. Chats started before this version,
  and pushes from a terminal, still go to any chat.
- **Allow for this browser session** no longer lets through a computer's own held writes,
  such as a `git push` to GitHub; those still ask on their own card.
- Intercepted connections to local network addresses through `*.lan.studio.internal` names
  now work: HTTPS gets a certificate for that name, and plain HTTP is no longer refused with
  "Open a new connection".
- Network rules that name a method now match it in any letter case. A request with a
  method-override header is no longer let through by an allow for one method, and a deny for
  a method now refuses it.
- A browser-only allow that is more specific than a deny now lets the browser look the name
  up, instead of failing at DNS.
- AWS credentials approved with **Allow until it stops** now ask again after the computer
  restarts, even while the last run's credentials are still cached.
- An OpenAI-compatible provider has a **Context window** setting, filled in from what the
  endpoint lists where it can. With it, OpenCode and Codex compact a long chat on their own
  and the composer shows how full the context is; without it, OpenCode never did either.
- **Compact now** works in OpenCode chats after an undo or a rejected push. Studio's note
  about it went in front of `/compact`, so the agent didn't take it as a command; notes now
  wait for the next message.
- Teammates no longer remember where a repository's work stands, such as which branch is
  checked out or that commits aren't pushed yet. Those claims changed from one session to
  the next and kept raising memory conflicts. The session summary still says where work was
  left, and the next tidy forgets such facts already learned, which closes their conflicts.
- A memory conflict has a **Forget both** choice, for two facts that no longer hold.
- Retracting, replacing or deleting a fact closes its memory conflicts and their cards on
  Home, and the other fact is no longer disputed. Before, the card stayed and the other fact
  was left out of recall.
- A fact learned again while it's in a conflict strengthens the existing fact instead of
  adding a copy that raised another conflict.
- Stopping a browser through another environment's address no longer drops your takeover or
  its throwaway sessions.
- A provider's sign-in can no longer be seen, answered, cancelled or attached to through
  another environment.
- A browser that couldn't be stopped when idle is no longer forgotten while it still runs;
  Studio tries again a minute later.
- Switching tabs in the live view no longer stops Studio from answering a page's file
  picker.
- A login agents may use without asking is no longer filled into a page you just took over.
- `studio browser show` refuses a throwaway session instead of giving you a card for a
  different page.
- A new throwaway session appears only once its first page has opened, so it can no longer
  close while you take it over.
- Aborting a merge always deletes its scratch computer, even if the page is closed
  mid-request.
- A refused secret edit (letting agents use a secret that isn't a browser login) no longer
  saves the rest of the change.
- Creating a computer from a template with nested virtualization on a host without it now
  says why, instead of a generic error.
- A repair of a lost computer that Studio stopped halfway no longer starts the computer with
  empty disks: Studio puts its own disks back first.
- Two backups of microsandbox's catalog taken in the same second no longer delete each
  other.
- Deleting a computer whose VM microsandbox had lost now removes its disks too.
- A brief database error at the end of an import no longer deletes the computer it just
  imported.
- Restarting a chat's agent, as switching back to the default model does, no longer fails
  with "already running".
- Credential prompts and browser approvals waiting on you no longer hold up an agent's hooks
  and tools.
- Prompts with many large pictures or files no longer cut off the chat's agent.
- A message from a chat's agent over 8 MiB ends the turn with an error instead of leaving it
  hanging.
- A command Studio runs in a computer that goes past its time limit now stops along with
  everything it started.
- Studio starts again after an environment delete was interrupted, and a stray file such as
  `.DS_Store` in the template folder no longer stops it.
- The app, the tray, `studio restart` and `studio doctor` see a Studio that waits for the
  keychain as running.
- A forge fetch cut off partway no longer leaves a partial pack file behind.
- Review comments on files with spaces or non-ASCII characters in their names now post on
  GitHub and Forgejo.
- `studio approve --yes --force` can approve a push that rewrites its branch.
- `install.sh` refuses to run as root unless `SANDBOX_STUDIO_ALLOW_ROOT=1` is set.
- A template's setup script can run nix when the template pins it.
- Pushes that name a file with a newline or other control character are refused, so such a
  name can't fake lines in the review diff.
- Deleting an environment just as one of its template builds starts no longer shuts Studio
  down.
- Starting computers and pulling templates no longer wait while a new template is being
  saved.
- On Windows, a second update also updates the tray and the desktop app while they are still
  running.
- Reading a busy pull request shows its newest reviews and comments and says when older ones
  are left out.
- A GitLab review that fails partway says how many comments went out, and posting it again
  doesn't repeat them.
- A push's card no longer shows a fork's pull request whose branch has the same name.
- The Enter that picks a word in an input method (Japanese, Chinese, Korean) no longer sends
  the message, the question to Lead or a plan's reply in Safari and the macOS app, and the
  command palette's Enter waits for the word too.
- Opening a thread on another computer, or leaving one, no longer brings the last computer's
  terminal, port, review or open file to the new screen.
- Switching to another thread no longer loses the first message of a thread you just
  started.
- A waiting message that can't be sent shows why straight away, without a reload.
- What you type while a message's files are still being read stays in the box.
- Cells copied from a spreadsheet paste into a message as text, not as a picture of them.
- Answering an agent's question while Studio can't be reached says so, and the answer can
  be sent again.
- Files attached on a teammate's page now go with a task; Teach says it keeps text only
  instead of dropping them.
- Emptying Lead's daily limit no longer saves $0, which stopped Lead: it says the limit is
  an amount from $0 to $100 and keeps the one it had.
- Two quick changes to Lead's settings, a standing order, private hosts or open ports no
  longer undo each other.
- Lead's pages keep what they show when a reload fails, instead of an error.
- A past day of Lead's no longer offers **Summarize now**, which rewrote today's summary.
- A review waiting behind another tab of a computer's screen shows in the top bar's list
  again.
- **Copy link**, a merge's prompt and the SSH commands copy on plain-HTTP addresses too,
  where the browser refuses the clipboard, and **Copy password** works in Safari and the
  macOS app.
- Tab reaches the Files tree when the file shown is inside a folded folder.
- A long teammate name beside the browser's address bar now truncates. Before, it squeezed
  the address bar to nothing, so you couldn't type an address.
- The browser's downloads list names the computers to send a file to instead of their IDs,
  and its message names the computer the file went to.
- Allowing a write whose headers name another method now works from its card, the TUI and
  `studio approve`: the rule starts at the host, since a rule for one method can't cover it.

## v0.32.0 — 2026-12-02

- In the Linux app, a screenshot or other picture pasted into a message attaches to it, and
  one pasted into a terminal goes into the computer. The app's web view hands a paste no
  files, so a pasted picture did nothing; Studio now reads it from the clipboard.
- A Markdown file a teammate names in a message, such as `docs/plan.md`, is a link that opens
  it in **Files**. A path from inside a repository finds the file in it.
- A preview has a **Close preview** button (×) in its bar. It stops the program listening on
  the port, as Ctrl+C would in its terminal, and the preview goes on to the next port. A
  program that runs as root, such as Docker's proxy for a container, is left alone, and a
  computer started before this version needs a restart first.
- While you drive a teammate's browser, its agents can keep working in a tab of their own,
  which starts with a copy of the browser's logins, instead of waiting for you to hand it back.
  The tab shows in the browser window and ends like a throwaway session. Turn off **Tabs of
  their own** under **Browser** in the teammate's settings to have agents wait as before.
- **Ctrl+F** (**⌘F** on a Mac) finds in the file open in **Files**, also in the desktop app,
  as does its **Find in file** button: the matches are marked, **Enter** and **Shift+Enter**
  step through them, and **Aa** matches case.

## v0.31.0 — 2026-11-30

- A push to a repository with gigabytes of files in its history no longer fails with "could
  not fetch the repository from the forge: context deadline exceeded". From GitHub, GitLab,
  Forgejo and other forges that can leave file contents out of a fetch, Studio now copies only
  the commits and folders before a push, and fetches the files a review shows. A push whose
  changed files the forge doesn't hand out is refused with the reason, to push again.
- An approved push sends only what it adds, also when the forge's default branch moved on
  after the review.
- An agent that finds Studio or its computer confusing or broken can offer a report for
  Studio's developers. Studio takes out the names, addresses and paths it knows; you read and
  edit the report on its card, and **Open on GitHub…** opens a new issue filled in, for you to
  send under your own account. Nothing is sent otherwise.
- A rebase or disk resize no longer copies a disk that keeps its size: the new computer takes
  it over as it is, in seconds however much it holds. Before, a 15 GB workspace and a 20 GB
  Docker disk took about 20 minutes. A disk that changes size is still copied, as is every
  disk on Windows. A rebase that fails afterwards gives the disks back to the old computer.
- Studio uses microsandbox 0.8.3. It copies microsandbox's database to
  `msb.db.before-msb-0.8.3` before the new version first opens it, and running computers keep
  running through the update.
  - An older Studio can't drive microsandbox 0.8. To go back to one, stop Studio and run
    `msb self downgrade 0.7.15` first. The older Studio doesn't see the checkpoints taken
    since: deleting one there leaves its disk space taken.
  - Each computer now takes its checkpoints into a group of its own, as microsandbox 0.8
    needs. Checkpoints from before the update are still listed and can be deleted.
  - microsandbox 0.8.3 can't run programs from a folder the host shares
    ([microsandbox#2121](https://github.com/superradcompany/microsandbox/issues/2121)). Until
    its fix ships, a computer it starts runs a copy of Studio's tools, made as it boots, so a
    Studio update reaches that computer when it restarts.
- **Download** in Files takes any file, of any size, also one Files can't show, and it
  streams: Studio no longer holds the file in memory. Pictures larger than 1 MiB, up to
  32 MiB, now show in Files too, and a picture shown large in the chat has **Download**. A
  toast says a download started, as the app saves downloads without a word.
- A picture in the chat or in Files has **Copy image** on a right-click, and **Copy** when
  shown large. It copies the picture itself, which other apps and Studio's composer paste:
  the web view's own Copy Image left only an address no one else could open.
- A long error in the chat wraps instead of making the conversation scroll sideways. When the
  machine Studio runs on is offline, the error says so, without the JSON-RPC code and Claude
  Code's "This is a server-side issue" around it.
- While an agent works, "… is working…" shows after its last message until its next step
  appears, so a turn no longer looks finished in between. A Claude subscription's tool call
  shows as soon as the model starts writing it, not once its whole input is written.
- A Read of a picture shows the picture when its step is opened. Studio keeps a copy, made
  when the read was done.
- A computer can run VMs of its own: tick **Nested virtualization** when you create it, or in
  its rebase dialog. Studio asks microsandbox whether the host can, and says what is missing
  when it can't: Linux and Windows on x86-64 need nested virtualization turned on in the
  hypervisor, and a Mac an M3 or later with macOS 15. Its `/dev/kvm` works for every user and
  in a container started with `--device /dev/kvm`.
- A secret can be shared by several teammates: tick them under **Teammates** in its scope, and
  every computer of theirs sees it, without the rest of the environment. A secret's name and
  scope can now change after it is added, from its edit dialog; its placeholder stays the
  same. An environment file carries a shared secret's teammates. In the secrets API, a secret
  lists `teammateIds` in place of `teammateId`, which creating one still takes.
- A server or another command a Claude subscription's agent runs in the background no longer
  stops when its chat sits idle for 30 minutes, when a fifth chat needs room, or when the
  chat's model changes: Studio keeps the agent running while it runs something in the
  background, and a model change no longer restarts Claude Code. Agents are also told to
  start a server that should keep running detached, as Claude Code stops its own background
  commands after a time limit.
- Needs you shows the pointer over all of a card that opens something. Files chosen for a page's
  file input just as its browser view connects no longer fail with "Studio can't reach this
  page's debugging port".

## v0.30.0 — 2026-11-26

- Pictures attached to a message show as small thumbnails, in the box before you send and in
  the chat after; a click shows one large. Studio keeps a copy of each picture up to 8 MB you
  send, so the chat still shows it after the computer is gone.
- A computer's Details tab lists its tools: the versions of Claude Code, Codex and OpenCode,
  and every tool mise has, with where each comes from (the template, added in the computer,
  kept from before a rebase, a project's mise.toml, or unused).
- **Update…** next to Claude Code installs its newest stable release in that computer, without
  a new base image. New terminals and chats run it; a rebase or a disk resize brings back the
  base image's version.
- A teammate whose provider needs a sign-in or a key says so with a link: Sign-in needed opens
  the provider's sign-in in Settings → AI providers. The teammate form offers Sign in…, Add
  key… or Add provider… under its Provider, and a message refused for that reason says Fix it
  in AI providers.
- Local network entries can be edited, not only added and removed. Adding one, or an edit that
  lets computers reach more, asks you to type the host first.
- `studio quit`, the tray's Quit and Quit Studio… in another tab close the Studio app too, and
  ⌘K / Ctrl+K has Restart Studio and Quit Studio.
- The Studio menu at the foot of the sidebar fits a narrow sidebar: the version line shortens
  to the version and the menu stays on screen.
- Teammate avatars sit centred in their buttons, with the focus ring around the avatar.
- On Windows, the app and the tray draw at the screen's scale, so they are no longer blurry at
  125% or 150%.
- With Claude on a subscription, what Claude writes once a command that a steered message moved
  to the background finishes shows in the chat, as a turn without a message. Before, Studio
  dropped it, and a message sent during that follow-up ended without its answer.
- A release built without signing secrets says so on its run, for each macOS and Windows build
  that ships unsigned.

## v0.29.0 — 2026-11-25

- The UI calls the VM a teammate or you work in a computer everywhere, where it said "sandbox"
  in many places: Create computer, Import computer, the Computer column. The machine Studio
  runs on is "this machine", as in the Settings group This machine (was This computer), On
  this machine under AI providers and Folder on this machine for a forge.
- Decision buttons say how long they decide for: Always allow, Deny once, Allow for 1 hour.
  On an agent's permission ask and a browser action they say Allow once and Deny once, or
  Always allow and Always deny once "Don't ask again" is ticked. A request that gave up offers
  Ignore and Always allow instead of Dismiss and Allow next time, and Lead says a rejected
  push was rejected, not declined.
- A thread's state is one word everywhere: working, needs you, in the terminal, done or ended.
  "Needs you" names every list of what waits for you, and Memory's filter of facts to curate
  is "To review".
- The Network page starts with the requests that wait for you, so the sidebar's Network count
  leads somewhere you can answer them. A thread no longer counts its computer's network
  requests and pushes; those count on the teammate and on Home.
- Needs you is a list of rows everywhere: on Home, a teammate's home, Network and the top bar.
  Each row says the kind with its icon, who asks, from where and how long ago, then what it
  asks, and answers in place: Deny and Allow for a host and for an agent's permission, Allow
  all or Each for hosts asked together, Review for a push. The arrow beside Allow picks an hour,
  once, or a rule for only this computer or everyone. Choosing a row opens every choice in
  place.
- Lead's day says how many requests need you and links to Home, instead of a second copy of
  them.
- Settings are grouped by what they apply to: Studio, this environment, and this browser.
- The sidebar ends Teammates with All teammates, whose table lists Lead first and says what
  each teammate is doing, or what keeps it from starting, such as a missing key.
- New chat asks who should do it and opens that teammate's box. Thread, Task and Teach sit
  side by side under the box, and its button says what happens: Send, Add task or Remember.
- A teammate's page starts on its desk: what waits for you, its threads and its computers. A
  computer opens beside it, its screen's tabs named and on the left.
- Every list page has the same empty state, with what goes there and how to add the first.
- Adding a teammate takes a name, what it does and a model; the rest keeps its defaults until
  you change it in its settings. Iris is offered only by the guided setup.
- A rule's scopes are listed narrowest first, and a teammate's settings have a Network group.
  Memory says Tidy for what was Dream, and the browser's history is Steps.
- Home shows each computer on one line, and draws the timeline only with Show the lines.
  Lead's Shipped lists only pushes that went out.
- Lead's pages are one column, like a teammate's settings, and the caret beside its name opens
  Today, Standing orders and Settings. Ask and Plan share one box under the day.
- Times read the same everywhere ("12 min", "1 h 20 min"); ⌘K lists the places you last
  worked in under Continue.
- Agents can show pictures in a pull request, a comment or a review:
  `studio pr comment 42 --body "Before and after:" --attach before.png --attach after.png`, or
  `{{attach:shot.png}}` in the text. The card shows them, and once you approve, Studio uploads
  them with your forge account, so the agent needs no write access. GitLab, Forgejo and Gitea;
  on Forgejo and Gitea not yet in a new pull request's description. GitHub has no API to
  upload pictures.
- GitLab threads started on a merge request's conversation, not only those on its files, can
  be resolved: `~/forge` and `studio pr read` name their thread.
- A message sent while Claude works on a Claude subscription now reaches it mid-turn, as it
  does with an API key.
- Claude Code 2.1.325, which Fable 5.2 needs. A computer made before this release gets it with
  Rebase, under Details → Maintenance, onto the current base image.
- The Files tab's code fills the panel, and scrolls only once it reaches the bottom.
- In a teammate's browser, a page's CORS preflight shows on its card as the request it asks
  to send ("POST /v1/items"), a request rule for that method covers it, and Once lets the
  preflight and its request through. When Studio refuses a page's request, the page and
  DevTools show why, such as "waiting for approval", rather than a CORS error.

## v0.28.0 — 2026-11-21

- A thread's title lives in the top bar only. Its menu there holds Rename, Copy link, Continue
  in the terminal and Delete, then the teammate's other threads, and a chip after it says
  whether the thread works, needs you or is done. The header above the conversation, with its
  back arrow, ⋯ and "on computer · Show" pill, is gone: Esc or the sidebar goes back.
- A permission ask and the step it asks about are one card: "Run make test", "asks before
  running · 0:12", the command, and Allow or Deny. The row of steps above it says how long the
  agent worked so far instead of "Waiting for you".
- While a teammate works, the composer says "Steer Iris…", and its foot what the keys do: Enter
  steers this turn, Alt+Enter waits for the next.
- A teammate's home says each thing once. What it does is in the top bar after its name
  ("working on 1 chat", "idle since 10:42"). The box at the top shows only while something waits
  for you or its agents work in terminals; a thread's card says what it waits for ("Asks to run
  make test") and no longer repeats the avatar. A computer's card shows only the computer, under
  "Computers", with a quiet "+ Another computer".
- A computer card's name on a teammate's home opens that computer's details.
- Teammates wear drawn pixel sprites: 30 of them, from a fox and an owl to a robot and eight
  people, on a light tile of the teammate's color. A teammate without a chosen avatar, new or
  old, wears the one its name picks, where it showed its initials before; the initials, shapes
  and emoji stay in its settings.
- One layout switch at the right of the top bar sets a teammate's page: the home or chat alone,
  both side by side, or the computer alone. It replaces Enlarge and Fold on the computer's
  bezel, the desk home's Expand and Fold, Unfold on the folded screen and the strip that
  brought the conversation back. A tab on the folded screen still opens it beside the
  conversation, and the divider still drags.
- Approvals moved from the stack floating in the corner to a "needs you" button at the right
  of the top bar, on every page and at every width. It opens a compact list: one row per
  request, with Allow and Deny for network requests and agents' permission asks, and Review or
  Open for the rest. Home keeps the full cards, so up there the button is only a count. A new
  request flashes the count, and its card slides into Home's list. Nothing covers a
  composer's Send button or a terminal's last lines any more.
- The version line at the foot of the sidebar opens a Studio menu: Check for updates, What's
  new, Restart Studio and Quit Studio. Restart had only the command line before; Quit moved
  here from Settings → General, which drops its Shut down row.
- Agents can ask to mark a pull request's review threads resolved, on GitHub and GitLab, once
  they have dealt with them (`studio pr resolve`). Nothing changes until you approve the card,
  which lists each thread with its first comment. `pr read` now names each review comment's
  thread.
- A message you send takes the chat to its end, and the chat follows the reply there. Before,
  the message moved to the top of the chat and the view jumped once the reply filled the
  screen.
- See a page as a phone shows it. The page size button beside the browser's address offers
  Fit to this view, Phone, Tablet, Laptop, Desktop and Standard. A device's size stays for the
  session, for everyone watching and for the teammate's screenshots, until the browser restarts.
  Teammates set it too, with `studio browser viewport phone` or a size such as `375x667`, to
  screenshot a phone layout. Screenshots too large for the channel now retry at a lower
  quality instead of failing; a running browser gets this once it restarts.
- Give Lead standing orders. **Standing orders** under Lead takes your words, a time and the
  days, such as "each morning, hand failing checks to whoever is idle". When an order comes
  due, Lead drafts the plan and it waits for your approval like any other; **Run now** drafts
  it at once. An order skips a day while its last plan is still open, and a done plan offers
  to become one.
- Lead follows up. When an answer leaves your request unfinished, its report can propose one
  more message in the thread, at most twice a plan, and it waits for your approval like the
  first. In Lead's settings you can let follow-ups go without asking, but only in threads the
  plan itself started, and only when the plan spoke to one teammate, so no answer reaches
  another teammate unasked. Plans now know which teammates are busy and which open pull requests
  have failing checks.
- Lead makes plans. **New plan** under Lead, or **Make a plan** on one of a day's suggestions,
  takes what you want from the team. Lead asks back when something is unclear, or proposes
  messages to teammates' threads or new threads on their computers, with the exact text.
  Nothing goes out until you **Approve and send**. Once the teammates have answered, Lead
  tells you what they said, with links to their threads.
- Ask Lead about a day. The box under a day takes a question, such as "What did Ada get
  done?", and Lead answers in a few sentences from that day's facts and notes, with links to
  the threads, pushes and requests it speaks of. The questions and answers stay with the day.
  Questions leave part of Lead's daily limit for writing the day.
- Home's **Today so far** card says what happened since you last looked at today: who worked,
  pushes, new requests and scheduled runs.
- On Windows, a chat could fail to start with "the agent exited: unexpected EOF" after an
  update made while a sandbox ran. Studio moved the sandbox's guest agent aside for the new
  one, and the running VM then saw a mix of both files. Studio now leaves the agent a running
  sandbox holds, and updates it before the next sandbox starts once none runs or is
  suspended. A sandbox that has this now works again once it is stopped and started.
- In the macOS app, DevTools and keyed previews were blank: the app blocked their
  `*.localhost` addresses. They load now.
- The composer shows how full the agent's context is, and **Compact now** in its popover
  summarizes the thread to make room. Claude subscription chats report their context too.
- Right-click a thread in the sidebar or on a teammate's home to rename it, copy its link,
  continue it in the terminal, or delete it. The thread's **⋯** menu renames it too, and a
  name you give stays.
- A teammate's settings save as you change them, like Lead's. A field saves once you pause
  typing, and when you close the settings. The **Unsaved changes** bar is gone.
- A new thread from a teammate's home, or from **New chat**, opens at once. Your message shows
  there while the computer and the agent start, instead of the composer waiting for them. If
  it can't go, the thread says why and keeps your words in its composer, also after a reload.
- The step an agent is on now looks like the steps before it: a line with a spinner, instead
  of a card. Thoughts in a row of steps are lines too.
- A chat's step row no longer says **Worked for** while a call in it still runs, as when you
  send a message during a long command.
- A pull request review can go without a summary when it has comments on lines. Before, only
  an approval could, and agents had to write one too.
- A locked OS keychain no longer keeps Studio restarting. After a reboot with only SSH logins,
  Studio used to exit at every start, and on Linux its login entry started it again every
  5 seconds, which could fill the keychain's open files and block logging in on the desktop.
  Studio now waits, and its page says **Unlock your keychain**; it starts once you log in on
  the desktop, or on **Retry**, which asks the keychain at most five times. An update doesn't
  roll back while Studio waits for the keychain. The Linux login entry stops after 10 failed starts in 5
  minutes, and Studio updates an entry an older version wrote.

## v0.27.0 — 2026-11-20

- Lead writes up your day. It sits at the top of Teammates and, at 18:00 on weekdays, writes
  what waits for you, what each teammate finished, has open or is stuck on, what shipped and
  what it cost, with links to every thread, push and request. Studio fills in the numbers
  and links; the small model of a teammate's provider writes the sentences, within a daily
  limit of $1 you can change. **Summarize now** writes the day at any time, Home shows
  **Today so far**, and **Copy as Markdown** copies it. Lead only reads: it never messages a
  teammate or answers a request.
- A push review is easier to read. Code shows at 13px on 20px lines instead of 11px on 16px,
  and grows with the text size. Review on a teammate's waiting push opens with the screen
  enlarged over the conversation, so the diff gets the width. Esc, or the folded conversation
  at the side, brings the conversation back. An approval that floats over the review now sits
  above Approve and push instead of covering it.
- A repository cloned from a folder on your computer gets its pull requests from the forge it
  pushes to. `~/forge` and the `studio pr` commands used to stop at the folder, which has
  none, when it was the clone's origin. Now they go to the forge where the pull requests are:
  one the clone also has as a remote, or one the folder's repository pushes to, if that forge
  is set up in the environment.
- A review's comments sit in its bar instead of a Comments tab: **2 comments** lists them and
  goes to one, and its arrows step through them. The note opens with **Add a note** beside
  the decision, which says what goes with it (2 comments · no note) and how many files you
  haven't viewed. Each comment says which it is (1 of 2), and the list of files shows how many
  each has. With a keyboard, **j**/**k** go through the files, **n**/**p** through the
  comments, **v** marks a file viewed and goes to the next, **c** comments on the line in
  focus and **?** lists the keys.
- Mark files viewed in a review. **Viewed** in a file's header or in the list of files folds
  it away, the bar counts them (2 / 3 viewed) and **Next unviewed** goes to the next one. The
  marks stay with the branch: when the agent pushes it again after a rejection, a viewed
  file stays viewed unless it changed, and then says **Changed since you viewed it**.
- A review is one scrolling view: the diff fills the pane, the push's branch and change or the
  pull request's summary scroll away above the first file, and the list of files sits beside
  it. **Approve and push** and **Reject** stay below. The **Commits** tab gave way to a menu in
  the bar, **All 3 commits**, that shows one commit's diff in place of the whole push's.
- A review keeps your place. Switching to another tab, another computer, folding the screen
  or reloading brings a push or pull request review back to the file and line you were
  reading, with your unsent note, line comments, where they go and the tab you were on.
  Deciding the review forgets them. They are kept in this browser or app.
- A chat folds the steps an agent takes between two of its messages into one row: how long it
  worked, how many steps, a chip for each file it edited with the lines added and removed, and
  how many steps failed. The row opens to the steps as quiet lines, each opening to its
  details; a file's chip opens that file's diff in **Changes** once the request is done. While
  the agent works the row is open, its newest step shows in full and the older ones merge into
  one line; it closes when the agent writes again. The agent's messages in between, a question
  or permission that waits for you and a failure that ended the request stay outside the row.
  **Settings → General → Show every step** brings back a card for every step, for everyone
  using this Studio.
- A stopped computer says **Off** rather than *Stopped*, and on a teammate's home it has a
  green **Start** (**Resume** for a suspended one) where it says so; its **Terminal** and
  **Files** start it too and open once it is up. The composer adds *off, it starts as you
  type*, and with the screen folded to a strip, the strip has a power button that starts it.
- The teammate's name in the bar at the top goes to its home; the caret beside it opens the
  menu, as the name did. The teammate's settings are a step in the history now: the
  browser's back, Esc and the new **← Iris Esc** link above the title return to the thread you
  opened them from. The **Conversation** button is gone.
- A teammate's browser takes files from your computer while you drive: when the page asks for
  files, a card over the live view offers **Choose files…**, and files dropped on the page
  reach it where they land. Studio intercepts the page's file chooser over its debugging port
  and gives the input the files it put into the browser VM's pastes (`POST …/browser/files`),
  only while you drive; the action log and the handback note name them.
- Home has **Continue where you left off**: the last three threads, teammates, computers or
  reviews you had open in this browser, newest first, each opening on the tab you left it on,
  such as a thread's Changes. A thread or computer that is gone drops out, and so does a place
  left more than two weeks ago.
- Studio opens in its app by default when the app is installed next to `studio`: a `studio`
  started in a terminal, a second start and the Windows tray's Open Studio start the app, and
  the browser opens only without it, without a display or when it fails to start. The app's
  Open in browser still opens the page in the browser.
- On Windows, a double-clicked `studio.exe` no longer leaves a console window open: it hands
  off to the app, or else to the tray launcher, and its window closes. Without either, it runs
  in the window as before. A double-clicked `studiow.exe` with the app installed starts the
  app instead of a second tray icon. Started from a terminal, `studio.exe` runs there as it
  always did.
- A teammate's pull request no longer ends with "Pushed by … from sandbox … through Sandbox
  Studio." unless you tick it: the pull request goes up under your name. The push review
  shows the line with a checkbox, off by default and remembered per teammate in this
  browser. The same holds for opening the pull request after the push and for one the agent
  proposes. The terminal app never adds it.
- Settings → General → This browser has a text size, from 90% to 150%, that scales the
  whole page with it, terminals and diffs included. In the desktop app, Ctrl and + or −
  change it too, and Ctrl and 0 sets it back.
- Typing a message to a teammate whose computer is stopped or suspended starts it, and the
  message goes once it's up. The chat says the computer is starting, or why it couldn't.
  Before, the chat asked you to start it first, and a message sent meanwhile failed.
- A teammate can no longer read a page its browser rules block by clicking its way there from
  an allowed one: `studio browser snapshot` now checks the rules of the page it reads, as every
  other way of reading a page did. The site's Blocked setting says so.
- A password or token Studio filled into a page no longer reaches the teammate when the page
  puts it in its address. Studio blanked it only as typed, while an address carries it encoded
  (`p%40ss+word`), and the address after a click, a screenshot, going back and a snapshot's
  first line weren't checked at all.
- A sandbox can no longer reach a database or dev server on this computer through the
  computer's public address: it reaches this computer only through `host.studio.internal`.
  A site you serve from this computer at its public address is reached the same way, and a
  rule naming one of the computer's public addresses says so.
- A teammate's browser no longer keeps your browser logins, and your rules, after you hand it
  back: the connections it opened while you drove end at their next request, and the browser
  opens new ones that follow the agent's rules. The same happens when another agent starts
  driving.
- A long agent message with stray `*`, `_`, `[` or `![` no longer freezes the chat: one of
  20 KB took a quarter of a second to show, and one of 256 KB would have taken about 40.
  Bold, italics, links and inline code over 500 characters (1,000 for code) now show their
  markers, and a paragraph over 32 KB shows as plain text. Each event of a running chat
  now parses only the message it changed, instead of every message on screen.
- A file change in a chat shows only the lines that changed, with a little context, in a file
  of any size: one edit in a 600-line file showed all 600 lines removed and added again.
  Removed lines come before the ones that replace them, and a change of more than 2,000 rows
  shows its first 2,000 and says how many changed lines it leaves out.
- A note you send with a push review's decision reaches its chat or terminal even if the
  review closed before the decision was in, as when a slow push left the list or you picked
  another change. It went nowhere before. The same holds for a pull request review.
- Allow all and Deny all on a card of several hosts, and on a sandbox's count of waiting
  requests, no longer spin forever when Studio stops answering partway, as while it
  restarts. They answer the hosts they can and say they couldn't answer every host.
- A card that just moved into place under your pointer, because you answered the one there,
  ignores clicks for half a second. The card you answered stays disabled until it's gone. So
  a quick second click no longer answers a request you haven't read. The count's Allow all
  and Deny all wait the same half second after a host joins the list.
- A network card says what its Allow or Deny decides while its Options are folded, for
  example "Each host gets a lasting rule for every sandbox in Default".
- A sandbox's count of waiting requests closes once you've answered them, so the next request
  no longer opens it by itself.
- Deleting a sandbox in `studio tui` waits until Studio has removed it, instead of failing
  with "context deadline exceeded" after 15 seconds while the delete goes on, which made a
  second try say the sandbox was busy.
- `studio restart` refuses to replace a Studio whose database is newer than the binary it
  runs from, which couldn't open it, instead of stopping that Studio and leaving none. A
  Studio that fails while starting ends the wait at once, instead of after three minutes,
  and the restart says that chats in the middle of a turn stop.
- Quitting or restarting Studio while you save something lets that save finish before Studio
  closes its database, instead of failing it or cutting it off halfway. Event streams and
  terminals still end at once.
- An update gets 15 minutes instead of two to start serving before Studio goes back to the
  old version, so a slow first start (a database migration, downloading msb) no longer undoes a
  good update. Stopping Studio while the new version starts, or another program holding its
  port, no longer undoes it either, nor, on Windows, opening Studio from the tray while it
  updates.
- Continuing in chat after the terminal no longer repeats the chat's turns as terminal turns,
  or drops their undo, when you sent a message while one of them ran.
- A chat is no longer lost for good when its agent fails to reopen it for a moment: only an
  agent that says it no longer has the chat's session ends it. Any other failure says to try
  again, and a chat coming back from the terminal stays in the terminal until it can.
- Listing the pull requests of a large GitHub repository (`studio pr list`, `~/forge`) no longer
  fails with "unexpected end of JSON input": Studio read only the first MiB of a forge's answer,
  and a page of 100 pull requests runs to a few. It reads up to 8 MiB now, and says so when an
  answer is larger.
- A push, pull request, review or comment you approved no longer stays "approved" for good when
  Studio stopped or the page closed in the middle of sending it: what it did is recorded, and
  one Studio didn't finish fails at the next start with what to do, so it can be pushed or opened
  again and the teammate's wait ends. A later push to the branch no longer replaces one you
  approved a moment before; approving one that a later push did replace says to review that one.
- Accepting a fork merge that stopped partway, on a full disk or a lost VM, can be finished by
  accepting again: the files and branches it already copied no longer count as changed in the
  sandbox meanwhile. A disk without room for the merge refuses it before anything changes, and
  a file with a long name no longer fails it.
- Undo never writes a file from a saved copy that a crash damaged: it lists the file as not
  restored and leaves it as it is. A copy that a crash cut short is saved again on the next
  turn, and a turn's record that a crash broke no longer makes every later snapshot fail.
- A rebase, fork, disk resize or import waits until the copy is on the new computer's disk
  before it counts as done, and fails if the disk couldn't take it, instead of finishing while
  the data was still in memory.
- A stopped computer that a fork or an export started for its copy is stopped again when Studio
  next starts, if Studio stopped (or the stop failed) before it could. Before, a base could stay
  running in transfer mode, and every fork of it that copies Docker images was refused.
- A failed import whose half-made computer couldn't be removed then no longer leaves it in the
  list for good: Studio tries again at its next start.
- A git name with a no-break space or a joined emoji (a teammate named after its display name,
  or your own name on a computer without a teammate) no longer breaks every git command in the
  sandbox, and an email with # or ; in it is no longer cut short.
- A sandbox has at most 2048 connections open through Studio, so one that opens connections
  and never closes them can't run Studio out of file descriptors for every sandbox. If
  accepting a connection fails anyway, Studio keeps trying instead of cutting every sandbox's
  network off until it restarts.
- A sandbox has at most 100 network requests waiting for you. Past that, a request to a new host
  is refused at once and says why, instead of adding a card, until you answer some.
- At the assisted level, the AI reviewer answers at most 60 questions per sandbox an hour; past
  that, the sandbox's new hosts are asked about as at the ask level, so a sandbox can't run up
  the model's bill.
- An app in the preview panel can no longer send Studio's page to another address: the frame
  may run the app, its forms, popups and downloads, but not navigate the window it sits in. A
  link of the app's own that targets the whole window opens in the panel.
- A teammate's request to run a command shows the command itself, not only the agent's title
  for it, in the chat and in the requests stack. A very long one says it was cut short.
- A click or a fill you allowed in a teammate's browser runs only on the element the card was
  for, on the site it named: a page that swapped the button under the same address, or went
  to another site while you decided, is refused, and the teammate looks again.
- A computer whose create or fork finished just as Studio stopped is no longer deleted when
  Studio starts again. Studio keeps a note while a create or fork runs and removes it at the
  end; if that removal didn't happen, the next start took the computer for one that failed
  halfway and removed its VM. It now tells them apart by whether the computer ever started.
- A computer can no longer slow Studio down or fill its memory by opening its agent's channel
  and never introducing itself, or by sending an endless first line: it has ten seconds and
  4 KB, and at most eight such channels wait at once.
- A request waiting for you no longer disappears while the screen is enlarged over a
  teammate's conversation, or covers it on a phone. The hidden conversation kept its requests
  out of the floating stack, so they showed nowhere until you went back to it.
- `studio approve` on a push shows its branch, commits and file counts and asks before
  pushing, as the card shows them before its Push button. Without a terminal, or in a script,
  it takes `--yes`.
- A teammate can no longer mark a memory as something you said. A fact it saves with
  `source: user` is kept as its own conclusion, and becomes yours once Studio finds your
  words for it in the conversation.
- `studio uninstall` on Windows closes the tray and the desktop app, and ends by naming the
  one file it can't remove, the running `studio.exe`, instead of asking to run it again.
- SECURITY.md and the API docs say what a browser session can't do: it lasts 30 days and
  can't be revoked before, and the web app has no logout.
- Studio's log says how long a teammate's browser took to wake, so a slow wake can be told
  from a slow page.
- A large diff starts getting its colours as soon as it opens, rather than one file at a time
  as each scrolls into view, so a fast first scroll through a review no longer shows screens
  of uncoloured code for a moment.
- The spike programs Studio was planned with are archived; their results stay in
  `docs/spikes.md`, which names the commit that still has the code.

## v0.26.0 — 2026-11-18

- `studio approve`, `studio deny` and the terminal UI decide a computer's write to a host of
  the curated list as the browser's card does. They took it for a browser's request, because it
  names its method too, so the rule they made covered only the browsers and the computer's
  next push asked again. Its rule now covers the computers, with the teammate's usual scope,
  and writes like it, such as `POST /repos/*` on `api.github.com`; in the terminal UI, `p`
  steps back to every write to the host.
- Studio's pages name the places as they are now: the Network and Secrets pages under
  Environment instead of Settings, Settings → Git forges, and Home instead of the inbox, also
  in what teammates are told when they propose a memory. A check-in's thread is called
  **Check-in** in All chats and in Home's Earlier list too, where it was **Heartbeat**, and
  the Network page says a teammate's own level can be stricter or looser than the
  environment's.
- On a phone, a thread of a teammate with a long name keeps its title, its state and its
  options in view: the name in the back button shortens, where it pushed the options past the
  screen's edge, out of reach.
- On a phone, a teammate's settings no longer slide sideways: the table of Secrets, and
  anything else wide in an opened row, scrolls in its own box.
- A page opened just as something changes shows the change at once. If a connection was
  held while the page was still loading, its approval could stay out of sight for up to 15
  seconds, and other changes until their next refresh: the page's first read answered from
  before the change, and its live updates started listening only after it.
- DevTools for the teammate's browser now open in the desktop app on macOS and Linux and in
  Safari, docked under the page as in Chrome, where they used to show only their address to
  copy into Chrome. Studio gives Chrome's DevTools the one thing they need that those
  browsers' WebKit lacks. Firefox still shows the address.
- Teammates can show you pictures in the chat, such as a screenshot of a page they changed. A
  teammate writes the picture's path into its message as `![what it shows](/path.png)`, and
  the chat shows it, larger on a click; teammates are told how, and the soul can ask for a
  screenshot after every UI change. Studio keeps a copy of PNG, JPEG, GIF and WebP pictures up
  to 8 MiB once the message is written, so the picture stays after the file changes or the
  computer is stopped or removed; one it couldn't copy says why, with **Try again**. A picture
  on the web stays a link, and the terminal UI names the picture and its path. A computer
  started by an older Studio sends pictures up to 180 KB until it restarts.
- Home's lines cross less. A session that opened and closed while another was still open now
  branches nearer the sandbox's line than it, so the two no longer cross, and terminals,
  browser sessions and previews share lanes. Flags' words no longer cover another flag's tick
  or words, go left of the tick when they don't fit to its right, and words drawn across a
  line keep a margin around their letters. The outermost terminal's program names no longer
  touch the next sandbox.
- Home no longer shows a terminal twice. Studio named a terminal on Home by when it was
  created, moved into its own clock, and that shift came out a second apart now and then, and
  far apart after the computer slept: the name changed, and the terminal was two lanes, each
  closing as the other opened. Terminals and the programs in them are now named by the
  sandbox's own times, a program's start no longer moves by a second from one look to the
  next, and Home joins the lanes already recorded.
- An upgrade from v0.22.0 or older no longer leaves sandboxes unable to start when
  microsandbox's home is a link, such as `~/.microsandbox` pointing into another folder, and
  its folders were made under umask 0002, as Ubuntu's is. microsandbox 0.7.15 checks the path
  as written too, where the link doesn't keep other accounts out, so it refused to move the
  sandboxes' disks into folders of mode 775. Studio now takes group and other write off
  microsandbox's folders as it starts when the home is a link: the home's own folders and the
  sandboxes' folders, never what a guest sees (a sandbox's root filesystem, image layers,
  volumes). `studio doctor` and Settings name the folder and the `chmod` for it, instead of
  removing leftover VMs first and Move disks, which failed the same way.
- The terminal UI's composer completes as you type, as the browser's does. `/` at the start
  of a prompt lists commands that go where a key would: `/term`, `/files`, `/changes`,
  `/browser`, `/details`, `/threads`, `/new`, `/stop`, `/start`, `/stop-computer`, `/home`,
  `/search` and `/keys`, only the ones that can run, filtered by what you type. `enter` runs
  one, `tab` completes it, and a prompt that names no command is sent as text. `@` lists the
  files of the thread's computer, changed files first; picking one writes `@path` into the
  prompt and sends the file to the agent, with lines after `:12` or `:12-20`.
- The terminal UI finds anything by name with `ctrl+k`, as `⌘K` does in the browser, with the
  same words and the same order: a teammate, a computer or one of its tabs (`blub files`), a
  thread, a place of the environment, a section of Settings, or an action such as a new thread
  with a teammate or stopping the computer on show. A typo is forgiven (`netwrok` finds
  Network). With nothing typed it lists what you opened from it last and what waits for you.
  `>` searches the actions only, `@` the teammates, and `/` the files of the computer on show,
  opening the one you pick in its Files tab. `/` opens it too, except in the composer and on
  Activity, and the sidebar's `/ Filter` is now `/ Search`.
- The terminal UI's Changes tab takes comments on the lines of a diff. `c` puts a cursor on the
  diff, `↑` and `↓` move it, `enter` asks for the comment and `esc` lets go. On a push that
  waits, the comments show under their lines until you decide it: `r` sends them with what to
  change, written as the browser writes them, and `L` leaves them on the push for its agent
  without deciding it. On a change or a request of the thread, the comment goes into the
  thread's composer as `@web/src/login.tsx:13` and its text, with the file sent to the agent as
  the browser's `@` does.
- The terminal UI's computer has the browser's Files and Browser tabs. Files lists a folder of
  the computer, folders first with each file's size and age, and shows the file you open beside
  the list with its line numbers, or as a picture on a terminal of 256 colors or more; `j` and
  `k` move, `enter` opens, `←` goes up, `r` switches between `/workspace`, `/tmp` and the whole
  computer, and `o` prints where the browser edits and uploads. Browser, on a teammate's
  computer, shows the page its browser is on, who drove it last and the page itself, sized to
  the pane, with the address where you drive it in the browser. `1` to `5` pick the tabs in the
  web's order.
- The terminal UI no longer passes a computer's escape sequences to your terminal. A file name,
  a line of a diff, an agent's answer or its tool's output could carry one, which could set
  your terminal's title or clipboard; they are removed now, and other control characters show
  as symbols, such as `␇`.
- The terminal UI's computer has the browser's Changes tab, between Terminal and Details. On
  the left it lists the computer's pushes and pull requests that wait for you, the ones that
  went out in the last day with their pull request's number, each repository under `/workspace`
  with its branch and its staged, not staged and untracked changes, and beside a thread the
  requests of the thread that changed files. Beside the list is the row you're on: a push's
  review, decided there with its usual keys, a change's diff, or what a request changed. `j`
  and `k` move through the list, `↑` and `↓` scroll, `[` and `]` jump between files, `enter`
  folds a repository, and `c` in a thread or on a teammate's home shows the tab. Git is read
  every 5 seconds while the tab shows and at once when a request of the thread ends. `enter`
  on a push on Home now opens it in this tab, and the Git screen and its `g` key are gone; a
  push of a computer in another environment opens on its own.
- The terminal UI is laid out as the browser is. The top row says where you are (`Iris › Fix
  the login form`) with the computer on show and what waits for you. From 100 columns the
  sidebar is always on the left, and narrower `\` slides it in. A thread has its computer
  beside it from 120 columns, and `tab` shows it in the thread's place below. A computer has
  the browser's tabs, Terminal and Details: Terminal shows every terminal of the computer as a
  row of chips over the one on show, live at every width, with `+` for a new shell, `alt+1`–`9`
  for another, and `ctrl+]` to give the keys back; Details holds the facts, the dashboard, the
  ports and the keys that start, suspend, fork, checkpoint and delete it. A teammate's row opens
  its home, with its computers, tasks and what it knows over a box whose first prompt starts a
  thread. A request a thread waits on, such as its tool's host or its push, is a card above the
  composer. `alt+z` gives the whole screen to what has the keys, `esc` goes back through the
  places you opened, and `?` lists the keys of the place you're in. `n` no longer means new
  anywhere, `+` does: a new thread, a new shell, a new computer. The sidebar's numbers, `c`,
  `C` and the lifecycle keys on Home's list are gone; those keys are on Details and the
  Computers list.
- The terminal UI's Home is one list of everything, sorted by how much it needs you: WAITING
  FOR YOU with every request of every environment, WORKING with the threads at work, and QUIET
  with the threads that ended in the last day, each teammate's next scheduled run and your computers.
  A reading pane shows the row under the cursor in full: a request's card, a push's commits
  and diff, a thread, a computer's dashboard. The row's keys answer it, `tab` goes to the next
  request, and after a decision the cursor is on the next one. `y` on a push asks once more,
  as its diff wasn't read. The Approvals screen and its `a` key are gone; the banner's More…
  and `alt+a` take you to the request on Home, and `\` gives the keys to the sidebar.
- The terminal UI's list reads as the browser's sidebar: TEAMMATES with their threads under
  them, wherever the thread runs, as the browser lists them (every live one, the two latest of
  the day, `+ n older` or `→` for the rest), YOUR COMPUTERS with their terminals, and
  ENVIRONMENT with Computers, Network, Secrets, Memory, Activity and Settings. Computers lists
  every computer of the environment with its dashboard beside it from 100 columns, and takes a
  computer's keys. A thread waits on its own permissions and on its computer's other requests
  only while it is the teammate's latest thread there, as in the browser. The TUI uses the
  browser's words (computer, thread, requests, "waiting for you"), reads the environment's
  threads and terminals in two calls instead of two a computer, and the sidebar is 30 columns
  wide. No key changed what it does.
- The address bar of a sleeping browser takes an address: enter wakes the browser on that
  page. The asleep card's button lines up with its address field, and eases to its new width
  when its words change ("Wake up", "Open") instead of jumping.
- A review link, as from a notification, no longer folds the Changes tab's other sections and
  says so in a notice: it opens the review's section and leaves the others as they were.
- Toasts follow the theme picked in Studio instead of the system's, so "v0.24.0 is the newest
  release." and other toasts' descriptions are readable in dark mode on a light system.
- The teammate's browser shows its Esc, Tab, Ctrl, arrow and keyboard keys under the page by
  itself only on a phone or a tablet. A narrow window or a laptop with a touch screen has the
  toolbar's keyboard button for them.
- A change made while a page loads, such as a connection asking to be allowed, shows without
  a reload. The page reads again once Studio's stream of changes is open, as it already did
  after the stream came back from an error.
- Two shells opened in the same second keep their names in the order they were opened: the
  first is `workspace` and the next `workspace 2`, where the two could swap before.

## v0.25.0 — 2026-11-17

- On Windows, Studio starts after an update made while sandboxes ran. It stopped at its start
  with "Access is denied", because a running sandbox holds the guest agent open and Windows
  won't replace an open file: the new agent now takes its place while the sandbox keeps the old
  one. Where Windows refuses even that, Studio starts with the old agent and says to restart it
  with the sandboxes stopped. The new upgrade test found it.
- The smoke tests upgrade from the latest release to the new build on Linux, macOS and Windows,
  with `install.sh` where there is one. A sandbox the release made keeps running through the
  upgrade with its files, and it still stops, starts and forks under the new build.
- ⌘K forgives a typo ("netwrok" finds Network), and `/` in ⌘K, @ in the composer and Files' Go
  to find a file by its letters in order ("chkcoup" finds checkout/coupon.ts), with them marked.
- ⌘K finds more places: a teammate's browser, tasks and memory, each row of its settings by
  what it holds ("stealth", "soul", "check-ins"), a computer's tabs ("docs changes"), and Home.
- Alt+← and Alt+→ go back and forward through Studio's pages, also in the desktop app, and ⌘[
  and ⌘] do on a Mac. Text fields, the terminal and the browser you drive keep the keys.
- The teammate's Profile card is gone from the crumb's teammate menu. Its settings took what
  only the card had: their header names the teammate's role, agent, model and what it is doing,
  and the Tasks row has New task. Old `?profile=card` links open the settings.
- Typing `localhost:3000` into the teammate's browser opens the dev server on the computer
  you're looking at: local addresses open over http, and its ports are refreshed with each
  page you open, so it works before any agent has used the browser.
- Chrome's DevTools for the teammate's browser: the browser's ⋯ menu opens them under the page,
  with a split you can drag, or in a window of their own, which the panel's header breaks them
  out into. They reach that page and nothing else of the browser, and end when the browser
  goes to sleep or restarts. They need Chrome, Edge or another Chromium browser: elsewhere,
  the desktop app on macOS and Linux included, the panel gives their address to open in one.
  A browser that was already awake needs to be put to sleep and woken once after the update.
- Start work and Bring X in are gone. A new thread starts from the teammate's home: its
  composer, which the sidebar's + and ⌘K's "New thread with X" now open with the cursor in it.
- Home's sandbox lines no longer pile up copies of one terminal or port. When Studio missed a
  sandbox for a moment, every session closed. On the next look each came back as a new row,
  and a terminal's new row was dated from when the terminal started, so one terminal filled
  dozens of lanes. A session that comes back now picks up its own row, and the copies already
  recorded are drawn as one.

## v0.24.0 — 2026-11-16

- Fixes from v0.23.0, which copied microsandbox's database every five minutes and after each
  create or fork from inside Studio's own process. Closing those copies dropped the locks
  microsandbox's library in Studio holds on the database. Another microsandbox process, such
  as a VM's or the SSH connection behind each VS Code window, could then take itself for the
  database's last user and delete its write-ahead log while Studio still wrote to it. What
  Studio wrote afterwards was lost to every other process until Studio restarted. That showed
  as "database disk image is malformed" while `studio doctor` found the database fine, and as
  forks failing with "insert run: FOREIGN KEY constraint failed", since the new VM couldn't
  see its own record. Now:
  - The copies are made by a process of their own (`studio msb-backup`).
  - Once microsandbox's library has its database open, Studio's process refuses to open the
    database's files itself, so no later change can bring the problem back.
- Failed creates and forks no longer leave VMs behind in microsandbox:
  - Removing a VM whose start just failed waits for microsandbox to let go of it, for up to
    about 15 seconds, and stops it by force first, as `msb remove --force` does. Before,
    microsandbox could refuse because the failed VM's own cleanup was still running, and keep
    a half-made record.
  - `studio doctor` and Settings have a new **Leftover VMs** check. It lists the VMs
    microsandbox keeps under Studio's names that no sandbox uses, with the `msb remove --force`
    command that removes them. Studio doesn't remove them itself: after its data was reset or
    restored from an older copy, one may hold work no record knows about.
  - On a Mac, such a VM that microsandbox still counts as running stops it from moving any
    other sandbox's disks ("cannot exclude a writer in sandbox …"). The **Sandbox storage**
    check and **Move disks** now name that VM and say to remove it first.
- On a Mac, Studio moves the disks microsandbox 0.7.15 won't start until they are moved.
  Before, a rebase, start or fork failed with "legacy storage requires explicit maintenance
  recovery", and only `msb self repair` in a terminal got the sandbox going again:
  - Home and Computers show a notice while sandboxes, teammates' browsers or Studio's own VMs
    are in the old layout.
  - **Move disks** stops them, has microsandbox move their disks (it keeps the originals), and
    starts again the sandboxes that ran. You confirm first that no older Studio or msb still
    runs.
  - Start, rebase and fork refuse such a sandbox before they stop anything, and say why.
  - This is tested only against Studio's test runtime, since only a Mac's microsandbox does
    this. Feedback from a Mac with such sandboxes is welcome.
- Finding your way around is new:
  - The sidebar lists each teammate's threads under it: every one that runs, waits or works in
    a terminal (marked `>_`), then the two latest others, then "All N threads". On hover a
    teammate shows `>_` (a terminal on the computer last used for it) and + (Start work).
  - **Your computers** lists the computers without a teammate. **Environment** has Computers,
    Network, Secrets, Memory and Activity.
  - **Environment › Computers** lists every computer, with forks under their base, their state,
    who uses each, what runs on it, its disk and when it was last used. All, Running, Yours and
    Bases filter the list.
  - Search (⌘K or Ctrl+K) finds teammates, threads, computers, pages, settings sections, actions
    and what waits for you. Starting with `/`
    searches the files of the computer in view and opens the one you pick in Files.
  - A row of breadcrumbs above every page says where you are: a teammate › its thread, with a
    chip for the computer it shows, or Environment, Settings or Computers › a page. Each part
    with a caret opens its neighbours. The chip switches the computer, with forks under their
    base. The screen's own computer switcher is gone.
  - The splits between the conversation and the screen, and beside the lists, drag. A
    double-click resets them.
  - A computer's ⋯ menu is shorter, and its details moved to a **Details** tab.
  - **Changes** comes in sections, with **Pushed** for the last day's pushes. Each push shows
    its pull request's number, whether it is open, merged or closed, its checks and its
    comment count, kept up to date.
  - A teammate's settings are a page of their own.
  - On a phone, the approvals are a button in the breadcrumb row, beside Search, instead of a
    pill over the composer.
- A teammate's page has three states:
  - Its **home** takes the page. First comes the **Now** card: what waits for you, what the
    teammate is working on and what keeps it from working, with Start work. Then the threads,
    newest first, and its computers as cards with Terminal, Browser and Files. On a phone the
    first two computers show, then "All N computers".
  - Its **desk** opens a computer with the home narrowed to a panel beside it.
  - A **thread** has the conversation on the left and the screen on the right.
  - The rim between the home and the screen drags all the way: from the folded rail to the
    desk and on to a full-page screen.
  - The page has no header of its own: the teammate's name is in the breadcrumbs, whose menu
    has Profile, Threads and Settings.
- **Start work** asks how a teammate should work: in a chat, with its agent in a terminal you
  can type along in, or just on the computer; and on which of its computers, or in a fresh
  fork. **Bring X in**, on the desk, starts a chat on the computer shown, with the terminal's
  last lines and the uncommitted changes as context unless you untick them.
- **Review** on a push or pull request card opens it on its computer's Changes tab. The review
  sheet that opened over the page is gone.
- The approval cards no longer cover a composer's Send button: they sit just above the
  composer and move up as a draft grows.
- Comments you leave on a waiting push without deciding it now reach any agent in its sandbox,
  also one you started by hand in a terminal. They show in `git_push_status`, in
  `approval_status`, in `studio wait`, which returns when new comments arrive, and in the next
  chat prompt. Before, they only lived in the open page.
- **Send to** also lists terminals where you started an agent by hand, such as opencode. Studio
  types the comments in only while that agent still runs there, and says so if it has left.
- On a Mac, scrolling over a teammate's browser while you drive it no longer makes the whole
  page rubber-band.

## v0.23.0 — 2026-11-14

- Studio uses microsandbox 0.7.15, which fixes three security advisories (GHSA-3f94,
  GHSA-34hr, GHSA-cvr8) and keeps its database and the sandboxes' disks where no other account
  can swap them. Once it has opened microsandbox's database, an older Studio can't use it:
  - microsandbox refuses a home that another account could change, such as one below a
    group-writable directory. Studio checks that before it touches microsandbox, makes the home
    itself private, and otherwise stops with the directory and the `chmod` that fixes it; after
    an update, that brings the previous Studio back instead.
  - Studio copies microsandbox's database to `msb.db.before-msb-0.7.15` before the new
    version first opens it.
  - A sandbox still running as the older microsandbox started it can't take checkpoints until
    it restarts, and says so; microsandbox moves its disks to the new layout as it starts.
    `studio doctor` and Settings list such sandboxes in the new **Sandbox storage** check, with
    the `msb self repair` a macOS sandbox needs before it starts.
  - **Repair** keeps the checkpoint history of the disks it adopts, so the repaired sandbox
    can take checkpoints, and leaves disks alone that microsandbox was part way through moving.
  - Studio's copies of microsandbox's database are readable only by you.
- Studio's Go and web dependencies are updated, among them Caddy 2.11.9, huma 2.40 and
  React 19.3.1.
- While you drive a teammate's browser, the cursor follows the page: a pointer over links, a
  text cursor over fields and text, and the page's own cursors such as grab or resize. The
  page is asked as the mouse moves, by a fixed read-only script in the browser VM.
- Home's notice about sandboxes on an old base image has **Rebase all…**: it lists where each
  goes (the current base, or its template rebuilt on it) and skips one whose template isn't
  rebuilt yet, with the same keep choices as a single rebase.
- Rebases and disk resizes run one at a time: one started while another copies waits its turn,
  and its page says so. Several at once could run the machine out of memory.
- Rebases and disk resizes are faster, and shorter for the sandbox:
  - The new VM is made, and its image pulled, before the sandbox stops, so it keeps running
    through the pull.
  - Keeping tools, on a rebase or a fork, no longer copies the versions the new VM has already.
  - The copy reads several files at a time and writes to the disk while the next files arrive.
    A cold export of many small files took 0.7 s instead of 1.8 s on a test tree.
  - Studio's log says how long each phase took and how fast each tree copied.
- Uploads into Files have no 100 MiB limit any more: a file can be as large as the free space
  on the workspace's disk, which Studio checks before it sends anything. Each upload shows how
  much is sent and has a cancel button (**Cancel all** for several); a cancelled upload leaves
  nothing behind. A sandbox started by an older Studio takes 100 MiB at most until it
  restarts, and says so.
- Studio no longer leaves a sandbox stranded when microsandbox's database loses its VM, as
  after a damaged database was rebuilt from an older copy:
  - The sandbox's page and screen say so and offer **Repair**: microsandbox gets a new record
    of the VM around the disks it kept, and the sandbox starts with its files, home and
    checkpoints as they were.
  - `studio doctor` and Settings fail the new **Sandbox VMs** check for such a sandbox, naming
    the VM and the generations microsandbox does know.
  - Studio backs microsandbox's database up every five minutes when it changed and soon after
    a create, fork, rebase or disk resize, keeping ten copies.
  - `studio restore-msb-db` picks the saved copy that knows the most of Studio's sandboxes,
    instead of the newest one moved aside, and keeps the one in place when no copy knows more.
- A sleeping browser's card keeps a long address on one truncated line instead of running
  out of the card, and so do **Wake on** and the waking spinner.

## v0.22.0 — 2026-11-13

- A teammate can comment on a pull request's conversation (`studio pr comment <number>
  --body …`, or the `git_pull_request_comment` tool) on GitHub, GitLab, Forgejo and Gitea.
  Nothing is posted until you approve it. The card shows the comment, which you can edit, and
  it posts as your forge account, optionally ending with "Comment by <teammate> (agent)".
  `studio wait` or `--wait` says what became of it, and an idempotency key keeps a repeated
  call from asking twice.
- A teammate's **Default model** and **Also offered in chats** suggest the provider's models
  for every provider, not only an OpenAI-compatible endpoint's: Claude's models (and `sonnet`,
  `opus`, `haiku` on Claude Code) for a Claude subscription or Anthropic key, and OpenAI's for
  ChatGPT or an OpenAI key. Any other model can still be typed. The suggestions open in the
  app's own popup, which follows the theme; the browser's native list showed light in dark
  mode. Native controls and scrollbars now follow dark mode too.
- Taking over the browser no longer leaves the page a step behind. A scroll or click on a
  photo-heavy page sometimes didn't show for 3 s or more, until the mouse moved again: a frame
  over 256 KiB could stop part-way from the browser's VM until Studio sent something back.
  Studio now nudges the stream every 100 ms while you watch. In a measurement, no scroll took
  longer than a few hundred milliseconds to show.
- `studio wait <id>` waits for the user's decision on something an agent asked to approve, and
  says what became of it: the push pushed, the pull request opened, the review posted, or
  failed with the forge's answer. It exits 0 when that went through and 1 otherwise.
  - Answers that wait for the user name their approval, and the command's message names
    `studio wait`. `git pushes` names a pending push's approval.
  - `approval_status` is also an MCP tool, and answers only about the sandbox's own approvals.
  - `pr review --idempotency-key <key>`: asking again with the key, as after a timeout,
    answers with the draft already made instead of replacing it with a second.
- `studio pr checks` shows a pull request's CI checks: GitHub's check runs and statuses,
  GitLab's pipeline jobs, and Forgejo's and Gitea's commit statuses.
  - A failed check comes with the end of its log, where the forge serves one (GitHub Actions
    and GitLab).
  - Without a number it takes the open pull request of the branch checked out.
  - `--wait` waits until no check runs. It exits 1 when one failed and 8 while one runs.
  - In `~/forge`, an open pull request gets a `checks.md`.
- After the setup, Home shows **Get to know Studio**: a first task to give a teammate, which
  opens a new chat with it to edit, and five features (network approval, pushes and pull
  requests, the browser, previews and secrets) that tick off as they happen. The first time
  each one happens, a tip beside it explains it, one at a time; **Got it** closes it, **Stop
  tips** closes them all, and Settings → General shows them again. Features used before
  this release get no tip.
- `studio` in a sandbox runs Studio's tools as shell commands, so an agent can loop over them
  and pipe them through `grep`: `studio pr list`, `studio browser snapshot --full`, `studio
  memory search …`, and `studio call <tool> '<json>'` for any tool. Flags come from the tools'
  arguments, a pull request command takes the forge, repository and branch from the checkout,
  a screenshot goes to a file, `--json` prints JSON, and exit code 75 means it waits for the
  user's approval (`--wait` keeps asking). A sandbox gets the command when it starts.
- The browser is a command only: agents drive it with `studio browser …` (`studio browser
  --help` explains it), and the MCP server no longer lists browser tools. Over many pages an
  agent loops and greps in its shell, which came out about 3.5× cheaper in a test. The
  managed instructions gain a **Studio's command** section saying what the browser and the
  pull request commands do, and the browser's messages name the commands.
- Taking over the browser feels smoother: the live view asks for up to 30 frames a second, one
  in flight at a time, so a slow link drops stale frames instead of queueing them, and it
  acknowledges a frame once it is drawn. Mouse moves and wheel turns go once per screen
  refresh, the wheel summed, instead of every move up to 20 a second.
- `~/forge` holds the pull requests of a sandbox's repositories as read-only files, on GitHub,
  GitLab, Forgejo, Gitea and Codeberg: `pulls.md` per repository with the open ones and those
  closed in the last week, and a folder per pull request of the sandbox's own branches or one
  it read (`pr.md` with front matter, `conversation.md`, `reviews.md`, `files.md`). Studio
  writes it when a session starts, every 5 minutes while one runs, and on `studio forge
  sync`; tokens are redacted, and the forge's text is marked as data, not instructions.
- A sleeping browser picks up where it left off: its last pages, each of which wakes it on that
  page, **Wake on** its last host, and the sites whose logins it keeps, as chips.
- A preview has a browser bar locked to it: back, forward and reload; the address shows the
  port as a fixed part that opens the port picker, and the path after it is typed; it lists
  the pages visited and shows a thin bar while one loads. A link to another site opens in a
  new tab, and one to another forwarded port of the sandbox switches to that port.
- A teammate's settings have a **Knowledge** group. **Memory** shows its pages, facts, facts
  this week and last dream, with **Open its memory**, **Add a fact**, **Dream now**, and two
  new switches per teammate: **Learn from its chats** and **Dream every night**
  (`PUT /api/environments/{env}/teammates/{id}/memory`). **Tasks** shows its open and
  scheduled tasks. Routine and access gains **Network rules** (its own and its computers',
  the environment's folded, each linking to Settings → Network) and **Copy to another
  environment**.
- Memory is an index and a reader. The index has Needs you, This week and Sessions, the pages
  folded by kind, and the facts on no page as Preferences, Decisions and Facts and events; the
  filter narrows it and Enter searches. A page shows its facts newest first, ten at first,
  with chips by kind. The open page or group is in the URL (`?open=`), and on a narrow screen
  the index comes first, with a back arrow from a page.
- The screen's **Changes** tab is a rail with the change picked beside it (the sidebar of the
  Changes mock A): the pushes waiting for you, each repository's branch and its staged, not
  staged and untracked files as flat rows, and what this thread changed; a change shows its
  diff, area and **Open in Files** on the right. The pick is in the URL (`?change=`), so Back
  and **Open in Files** return to it. On a narrow screen the rail comes first.
- A part of Studio that fails shows what went wrong in its place, and the rest stays, instead of
  a blank window. A part that didn't load because Studio was updated since the window opened,
  such as the diff view, says so and offers **Reload**. A missing file under `/assets/` is a
  404 now, not the app's page.
- The **Changes** tab opens again after **Open in Files**; before, it showed Files again until
  the window was reloaded.
- Files on a sandbox whose agent is from before Studio could browse `/` says to restart the
  sandbox, instead of "unknown files root".

## v0.21.0 — 2026-11-12

- A teammate's browser fitted to the view is sharp on a high-density screen: the page gets the
  screen's scale, so its frames have a pixel for each of the screen's.
- A preview behind HTTP basic auth asks for the sign-in in Studio's own dialog over the preview
  instead of the browser's over all of Studio, then opens the page again. Studio keeps the
  sign-in in memory until it stops and sends it to that preview only.
- **Files** browses the whole computer: the path's root goes to `/workspace`, `/tmp` or `/`,
  and **Go to a path** (or a click beside the path) opens any folder or file typed. A folder
  the sandbox's user can't read isn't listed. `/` goes to Go to file also in the Studio app,
  where it did nothing after a click on a button.
- A full-length diff shows its lines **Stacked** or **Split**, old beside new. The switch above
  the diff is remembered in this browser.
- **Settings → Updates** has **Check for updates**: it asks GitHub now, in every mode, and says
  whether Studio is up to date (`POST /api/system/updates/check`).

## v0.20.0 — 2026-11-12

- A diff of several files, in a push's review, a pull request review and a commit, lists its files
  with what happened to each and the lines added and removed, beside the diff when there's room
  and above it otherwise. A click jumps to the file.
- A comment in a push's review can cover several lines: drag over their numbers, or press the
  comment button and drag, or click one and shift-click another. The comment names the range,
  and the agent gets those lines quoted.
- A push's **Commits** tab opens each commit to its own diff (`GET …/approvals/{id}/commits/{sha}`).
  Its commits list each before its parents, as git log does, also when they were made in the
  same second, which left them in any order.
- A nearly full Docker disk counts the space Docker's daemon may still use: the blocks ext4 keeps
  for root. It read 0 B free while Docker had a twentieth of the disk left. And Home's notice of a
  full disk gives the advice for that disk, not always the home disk's.
- The screen has a **Files** tab of its own, and **Changes** shows what git sees: the pushes
  waiting for you first, then each repository in `/workspace` with its branch, how far it is
  ahead of what it tracks, and its staged, unstaged and untracked files, each opening its diff
  and Open in Files; then what the thread's requests changed. It's read-only: committing stays
  the agent's. The tab counts the changed files (`GET …/sandboxes/{id}/git`, `…/git/diff`).
- Previews work in the Studio app's window. They all said "Open this preview from Sandbox
  Studio.": the app's webview keeps no cookie for a framed preview. There the screen frames the
  preview on a host that carries its key, `<port>-<id>-<key>.localhost`, which needs no cookie.
- A teammate has a **Default model** and models **Also offered in chats**. With some offered, the
  composer picks the thread's model, from the next message; a thread keeps it and shows where it
  changed, and a new one starts on the default. The agent switches in place over ACP; one that
  refuses a model says so. Codex only switches to models it lists. The terminal, check-ins and
  scheduled tasks use the default (`PUT …/chats/{chat}/model`, `model` on a new chat).

## v0.19.0 — 2026-11-12

- An agent can propose a pull request for a branch it pushed, with its own title and description,
  through the `git_pull_request_create` tool. You open or decline it on the same card a push's
  pull request is proposed on.
- A push to the branch a repository on this computer has checked out can update its files: the
  card offers **Update the checked-out files too**, ticked, and git still refuses the push when
  the working copy has changes of its own. Before, git always refused it.
- One base serves several teammates: **New computer** keeps its **Teammate** field when it starts
  from a base, **Fork** has one too, and either can pick **None**. A stopped computer changes its
  teammate under **Teammate** in its ⋯ menu; the new one's rules, secrets and harness settings
  apply from its next start. The home is copied or kept as it is, harness history and logins
  included, as the dialogs say. In the API, a fork takes `teammateId` and
  `PUT …/sandboxes/{id}/teammate` changes the owner.
- **Settings → General** deletes an environment after you type its name: its computers with their
  disks, templates, teammates, chats, memory, providers, secrets and rules. Studio refuses while
  one of its computers is busy, and the last environment can't be deleted
  (`DELETE /api/environments/{env}`).
- A teammate's settings look like its profile card: rows with an icon, the current value and a
  caret, grouped under **Profile** and **Routine and access**, each opening to its fields in
  place. A setting has the same name in both (**New hosts**, not Network). The name in the
  header has a caret, and **Settings** at the end of the header opens the settings directly.
- A module service worker, such as the one Vite's PWA plugin registers in development, installs in
  a preview. Chrome fetches its script and imports without cookies, so the preview refused them
  with 403. Previews' pages now load a small Studio script that gives the worker a capability
  in its URL instead.

## v0.18.0 — 2026-11-12

- A rebase keeps the tools from `mise use` unless you untick them, and can keep Docker's images,
  containers and volumes too: tick **Keep Docker's images, containers and volumes**. That copy
  takes a while, up to 15 minutes for 10 GB. A fork takes the tools by default as well. In the API,
  `keepTools` defaults to true and `keepDocker` to false.
- A new environment opens at once. Before, its page said Not found until Studio was restarted. A
  page that doesn't exist now has a link back to Studio, since the app has no address bar.
- **Settings → General** renames an environment. Its sandboxes and links stay as they are
  (`PATCH /api/environments/{env}`).
- **Files** browses `/tmp` too: pick it from the first part of the path. Uploads and mentions stay
  in the workspace. A sandbox from an older Studio needs a restart for it.
- A link in a terminal opens: in your browser, or in the desktop app's default browser. A link to
  one of the sandbox's ports opens as a preview, or says to turn previews on.
- A computer without a teammate gets git's setup: pushes go through the forges you set up, and
  commits use the name and email from git on this computer.
- The diff view no longer jumps near its end when you scroll fast. It measured lines as 20 px
  before drawing them at 16.
- A teammate with several computers opens the one you looked at last, not always the newest.
- A damaged microsandbox catalog fails stop, pause, resume and removal with the fix, restarting
  Studio, as start already did, rather than "file is not a database".

## v0.17.0 — 2026-11-06

- A fresh computer per task: **Use as a base** in a computer's **⋯** menu makes it a starting point
  that **New computer** offers under **Start from**. A base says what its copies take by default,
  and **Fork** offers the same choices for one copy: Docker's images, containers and volumes, which
  need the computer stopped; the tools from `mise use`; and running
  `~/.config/studio/on-fork.sh` in a terminal named `on-fork`, which only happens if you ask for it.
- An SSH session has the terminal's environment. An interactive one opens your terminal shell at
  `/workspace`, and a command, such as an editor starting its backend, runs through `bash -l` in the
  home, so it has the CA variables, secret placeholders and mise. This applies to sandboxes created
  from now on; an existing one gets it with its next rebase or disk resize.
- Diffs in the Changes panel, a review and a message's changes are drawn by `@pierre/diffs`. They show
  what changed inside a line, line numbers, renames and mode changes, keep each file's name in view
  while you scroll, and colour about 300 languages. Scrolling a long diff no longer stalls the page,
  and a diff you've opened before shows at once. The first diff after loading Studio takes about
  twice as long to appear, around half a second, and colouring a large new diff takes about two
  seconds rather than one. To comment on a line, hover its number and use the button, or
  click the number. There's no keyboard way to do it yet.
- Allow once on a browser's card answers the request it showed and other reads. Any other write held
  behind that card asks for itself, so a page can't send a `POST` you never saw on the answer to a
  `GET`.
- An agent copying a browser download into its workspace asks you every time, and no rule can allow
  it. The download folder also holds what you saved while driving the browser, and Studio can't tell
  those files apart.
- A program in a terminal can write your clipboard only within 2 s of your own key or pointer press
  in that terminal, which still covers a tmux selection or a yank. A refused write says so.
- The waiting chip's Allow all and Deny all make rules for that sandbox, not for the whole
  environment, and the popover says so.
- A scheduled run claims its time just before its chat starts. A crash loses that run and can't run
  it twice, and a task paused or edited in the meantime doesn't run.
- An update also waits for a fork, rebase, resize, export, restore or import, and checks again after
  its backup. A terminal agent doesn't hold it up.
- A rebase onto a template without a home disk is refused for every sandbox, including one that has
  no home disk either. A sandbox from before home disks stays as it is.
- Accepting a fork merge takes no checkpoint for now: restoring one isn't available, so it only used
  disk and could fail the merge. It comes back with copy-on-write snapshots.
- `install.sh` stops before putting an older release over a newer one, which may not open the newer
  one's data. `SANDBOX_STUDIO_ALLOW_DOWNGRADE=1` allows it.

## v0.16.0 — 2026-11-04

- `docker pull` from Docker Hub or Quay no longer stops on a card. Their downloads also come from
  `production.cloudfront.docker.com` and `cdn01.quay.io` to `cdn03.quay.io`, which the curated list
  was missing.
- The curated list allows reads, not writes. At the Guarded and Assisted levels, a sandbox could push
  to `github.com` or `gitlab.com`, publish to npm, crates.io or RubyGems, or push an image to Docker
  Hub, GHCR or Quay with anybody's token, and nobody was asked. Those eight hosts' requests are now
  read, so a clone, a pull and an install go through as before, and a write gets a card showing what
  it is. A rule for the host still allows everything. Studio now terminates TLS for these hosts, so a
  tool with its own certificate store, such as a JDK from mise, needs a rule for them or the CA in
  that store.
- With several approvals open, the floating stack squeezed each card and cut off its Allow and Deny
  buttons on a small window.
- A DNS lookup can't carry data out anymore. A sandbox could send anything to the owner of a domain
  just by looking up a name, and nobody was asked. Now a lookup leaves Studio only for a name the
  sandbox may already connect to, by a rule, the curated list or the level Open. Any other name gets
  an address of Studio's own, and connecting to it asks as always. Until it is allowed, `dig` shows
  that address, TXT, MX and SRV lookups come back empty (Connections says so), and a name that
  doesn't exist fails when connecting rather than at lookup. Lookups of names under no real
  top-level domain, such as `.internal` or `.local`, fail at once unless a rule or the local network
  list covers them. Each sandbox's resolver also remembers a limited number of names now.
- Request rules can't be slipped past. A connection to a host with a request rule used to go through
  unchecked if its first bytes didn't look like web traffic, such as a leading line break, an unusual
  method or a late TLS hello. It is now refused, and Connections says why. Rules now match the whole
  path rather than its first 1024 bytes, and a backslash counts as a slash.
- An approval holds for what its card shows. Browser: an Allow for typing "Alice" no longer lets a
  retry type "Mallory", and an approved key doesn't press another, as the key is now on the card. A
  retry with other arguments replaces the card. A credential isn't filled into a field that changed
  while you decided. Git: a card left behind by a crash can't approve a newer push than the one it
  shows.
- An export file stays gzip again when the guest uploads it. With the faster uploads in v0.13.0 it
  became zstd without saying so, and Studios older than that can't import it.
- `studio uninstall` is careful with what isn't its own. It removes only the VMs and checkpoints of
  sandboxes in its own catalog, so another Studio's with other data stay, and it refuses while such
  a Studio is running. It lists the VMs before asking. If it can't read microsandbox's list or its
  own catalog, it removes nothing and says why; `-keep-data` still removes the programs. A VM it
  can't remove stops it there, with the data and the program kept, so it can be run again.
- Undo no longer deletes files it can't vouch for. If git couldn't list the workspace when a turn
  was undone, or the turn had removed `.git`, ignored files such as `.env` or `node_modules` looked
  new and were deleted, and no snapshot holds them. They now stay, and the note in the chat says
  how many did.
- A disk resize no longer loses the home of a sandbox from an old template. Its home is on the
  root disk, which a resize replaces, and a change to the workspace or Docker disk used to go
  ahead and leave it empty. Studio now refuses, and the dialog says to rebase onto a rebuilt
  template first.
- A connection a sandbox waits on can be answered where you see it. The Connections list has
  "Waiting for you" on top, with each host's time left, Allow and Deny, Allow all and Deny all,
  and Options for who and how long. A sandbox's screen shows a quiet count, "2 requests waiting",
  which opens the hosts when you click it: nothing opens by itself there, and they float only on
  other pages.
- Studio says when a connection stops being held. A card counts down, "Connection held, 42 s
  left". After that it says the client saw a failure, and offers "Allow next time" and Dismiss;
  the Connections list keeps these under "Gave up waiting". When the client tries again, the
  request is held again.
- Connections held while Studio isn't in front make one notification per sandbox, gathered over a
  few seconds, and one that names all its hosts has an Allow all button in the app. Allow all there
  makes a rule for that sandbox and only what the notification names. Settings → General can turn
  these notifications off.
- A full home disk is easier to recover from. A sparse file stays sparse in a rebase or disk
  resize, so one larger than the disk no longer fails the copy. A disk that fills up during the
  copy says which disk and what to do, instead of a broken pipe error. A rebase onto a template
  no longer shrinks a disk you resized, which made growing a full home and then rebasing fail.
  Starting an agent on a full home says the home is full. In all of these, the sandbox and its
  files stay as they were.
- The settings sidebar's section headings stand out from its items: the items use the foreground
  color, as in the main sidebar, and the headings stay muted.
- On Linux the Studio app is in the desktop's launcher, with its icon, and can be pinned there:
  the installer and the app's start write its desktop entry, its window says which entry is its
  own, and `studio uninstall` removes it.
- A long diff in a review no longer holds up the page while it opens: a diff over 600 lines is
  highlighted in a worker, a file at a time, and shows plain until then. A line over 2000
  characters, as in a minified file, stays plain.
- The Studio app's window has no system title bar on Linux and macOS, and the height it took goes
  to the page. On Linux a slim bar at the top of the main column moves the window (double click
  maximises) and has its minimise, maximise and close buttons, and the window resizes from its
  edges. On macOS the system's window buttons sit over the top of the sidebar.
  `SANDBOX_STUDIO_TITLEBAR=system` brings the system's title bar back.
- Rebase and disk resize work in every state with a VM. They were refused for anything but
  **running** and **stopped**, though a sandbox whose VM reports another state can look like
  either: a crashed one shows as failed, and one that is draining as stopped. The copy starts the
  VM by itself, and a sandbox that wasn't running stays stopped afterwards.
- `studio uninstall` removes Studio and all it created: its programs, the start at login entry,
  the SSH Include line, the data directory, its sandboxes, and microsandbox unless that has
  sandboxes of its own. It lists what goes and asks you to type `uninstall`. `-keep-data` keeps
  the data and sandboxes for installing again.
- Installing a new version restarts a running Studio, so it no longer has to be stopped by hand.
  `studio restart` does the same, and Settings > General has **Shut down** for desktops without a
  tray. Sandboxes keep running.
- A request for changes on GitLab now sets GitLab's own reviewer state, as its "Request changes"
  button does, besides the note that says so. GitLab publishes the user's pending draft comments
  with it, so Studio refuses while there are any. Tested against a fake of the API, not a real
  GitLab.
- A rebase, disk resize or fork no longer grows its VMs to their memory limits. The copy passed
  through each guest's page cache, and a VM keeps every page of memory it has touched resident
  on the host, which with two VMs could bring a machine close to running out. The export and
  the import now drop the cache of the files they copy as they go: copying 1.8 GiB peaked at 256
  MiB of host memory instead of 2.1 GiB, in 29 s instead of 48 s. A running sandbox's fork
  leaves the files it had in its cache there.
- The copy of a fork, rebase or disk resize shows how far it got: which of the
  workspace, home directory, tools and Docker's data it is on, with a bar and the bytes copied
  of the total, in the app and the terminal UI.

## v0.15.0 — 2026-11-04

- microsandbox's database survives the loss of its first page ("file is not a database"):
  Studio's repair at start and `studio restore-msb-db` rebuild that page from the rest of the
  list of tables and keep every sandbox, where they gave up before. Studio no longer repairs
  the database while another process has it open, a sandbox VM still running or a second
  Studio, which damaged the new one; it names those processes in Settings and `studio doctor`
  instead. A second Studio on the same microsandbox home, even with another data directory,
  stops with an error, and `restore-msb-db` refuses while either runs.
- Home draws each sandbox as a line over the last 30 minutes, hour, 2, 8 or 24 hours, with every
  session branching off as it opens and rejoining as it closes: chats above it with their turns,
  terminals below with the programs that ran in them, browser sessions with the stretches you
  drove, and previews dotted, three or more that open together on one branch. A branch widens
  with how busy it was (a chat's tool calls, a terminal's output, browser actions, a preview's
  requests, minute by minute in its tooltip), and flags name what you would want to know: a
  failed command, a question for you with how long it waited, a push, a blocked request. Forks
  start their own line, checkpoints and merges sit on it, and a branch opens its thread or tab.
  The quiet style draws it in sans with rounded widths. It replaces the list of chats working
  now.
- A link to a sandbox's Preview tab while previews are off opens the tab anyway, saying that
  previews are off, listing the ports and offering to turn them on, where before it showed the
  terminal instead.
- An approved push that the forge refuses now says so: the web shows the forge's reason as the
  approval closes, and the push's review offers "Push again" once the cause is fixed. A token
  that can read but not write is named as such, both then and when testing the forge with a
  repository, rather than as "authorization failed".
- A review of a push or pull request with thousands of changed lines opens, scrolls and takes
  typing without lag: the diff renders in chunks, each only while it is near the view, and the
  note and comments no longer render the whole diff again with every key.
- The Studio app opened again while Studio runs in the background loads it reliably: its
  "Starting Studio…" page can no longer cover Studio, a second start while Studio is still
  starting waits for it instead of reporting that it didn't start, and a second start of an
  app whose window is gone or shows an error opens Studio afresh.
- Teammates can review GitLab merge requests as they review GitHub and Forgejo pull requests:
  `git_pull_request_list`, `git_pull_request_read` and `git_pull_request_review` work on a
  GitLab forge, subgroup projects included. A posted review becomes an approval, a discussion
  for each line comment and a note with the summary; GitLab has no "request changes" verdict,
  so that is a note starting with **Changes requested.**
- Rebasing a sandbox can keep the tools installed with `mise use`: the dialog's "Keep the tools
  installed with mise use", ticked by default, copies the toolchains the new template lacks and
  keeps their pins, while the template's own versions stay the default.
- Settings → General has an "Update now" button when an update is available, which installs it
  without waiting for the next check, and "Restart now" while an installed update waits for
  sandboxes to go idle.
- Tables no longer tint only part of a row on hover, and their headers don't tint at all; the
  git forges table also fits a long remote URL without scrolling sideways.
- An agent that asked for the browser back is told it has it as soon as the user allows it,
  rather than at times that the user hasn't answered yet.

## v0.14.0 — 2026-11-02

- A chat, a new chat and a teammate's home keep what was typed but not sent: leaving and
  coming back, or reloading the tab, finds the draft again.
- Scrolling up through a long chat no longer jumps up and down in Safari and the macOS app.
  Messages off screen stood in at a fixed height and took their real one as they scrolled in,
  which only browsers with scroll anchoring absorb; elsewhere they now render in full.
- The macOS menu bar shows the cube rather than a filled rounded square.
- An OpenAI-compatible provider can run on this computer or the local network:
  `http://localhost:11434/v1` or `http://192.168.1.20:8000/v1` is now a base URL, and its key is
  optional. Saving it opens the port or adds the host to the local network list, so every
  sandbox of the environment can reach it; each connection still asks for approval until a
  rule allows it. A server on the local network takes no key, as plain http:// would carry it
  across the network.

## v0.13.0 — 2026-10-31

- **Disk resizes, rebases and forks copy much faster.** A guest's writes to msb exec, which
  carried the copy of its disks, run at about 5 MB/s, so a resize with tens of GB of Docker
  data took an hour or more. The old VM now sends its disks to Studio's gateway instead,
  which hands them to the new VM: about 90 MB/s for data that doesn't compress, such as
  Docker's images, so up to 18 times faster. Trees of many small files gain less, since
  reading them is what takes the time.
- A recording of intercepted traffic no longer shows a request now and then without its body.
- **AWS access keys work in sandboxes.** AWS's tools sign requests with the secret key, so
  a placeholder can't stand in for it. A secret of the new kind **AWS access key** stays in
  Studio, which gives sandboxes hour-long session credentials made from it instead, through
  a profile in `~/.aws/config` that `AWS_PROFILE` picks when there is one, optionally for a
  role to assume. The first time a sandbox asks, a **Credentials** card lets it have them
  until it stops, or always for its teammate. A request signed with a placeholder key is
  refused with a message saying so, and `AWS_CA_BUNDLE` points AWS's tools at the CA
  bundle that trusts Studio.

## v0.12.0 — 2026-10-30

- **A computer's intercepted traffic can be recorded.** **Record intercepted traffic** in the
  Connections panel keeps the HTTP requests Studio handles for the computer (a browser's
  pages, proxy and Caddy rules, hosts with secrets) with their headers and bodies, what Studio
  changed and the secrets it sent, to see what a tool sends. Secret values are masked; the
  recording stops by itself after 15 minutes and what it kept, in memory only, goes an hour
  later or on **Clear**.
- **A teammate's browser saves logins.** When you type or paste a password into a page while
  you drive, the browser offers to save it as one of the teammate's *browser logins*, with
  an optional username: a secret only that teammate's browser uses, which no sandbox sees.
  The teammate's agents fill it into the site's pages through the credential card, or
  without asking once you turn on **agents use it without asking** for that login (off by
  default). **Copy password** in the site info, or under the teammate's browser logins in
  Settings → Secrets, gives the password back when you need it. **Never for this site**
  stops the offer in this browser.
- **Sites that ask for a username and password (HTTP Basic) work in a teammate's browser.**
  Studio's gateway sends the site's saved login to that site alone; agent-browser's own
  credentials would have gone to every host a page loads from. A site without one says so
  over the page, and **Sign in…** saves the login and reloads; a refused login can be
  changed there, and one held back from the agent driving can be given to it.
- **The browser page can fit the live view.** **Fit the page to this view** in the browser's
  menu gives the page the view's size, so it shows at one pixel to one, and follows the
  window as it changes, up to 3840×2160, so a large or enlarged panel is filled at full size
  too. Turned off, the page goes back to 1280×720. In stealth mode, the browser's screen is
  3840×2160.
- **Adding a forge starts with its repository.** Paste a repository's URL, or pick a folder
  on this computer with **Pick a folder on this computer…**, and the dialog detects the
  forge and asks only for what detecting left, such as a token. The forge's name defaults to
  its host in kebab case. The dialog checks the API with the token before saving, with a box
  to save it anyway, and a URL of an unknown host asks it which forge it runs.
- **A paste into a teammate's live browser types this computer's clipboard.** The first
  time, a warning says what the teammate can and can't read of it, and can be told not to
  ask again.
- **A page a deny rule blocks says so** over the page in the teammate's browser, naming the
  rule, with **Open the rule** to edit it in the network settings.
- **A computer pinned beside a chat on another says so**, on the screen and on the chat's
  chip, with **Show** to go back to the chat's computer; the switcher marks the open chat's
  computer.
- **Alt+Shift+] and Alt+Shift+[ step through a computer's terminals**, and the terminal
  switched to takes the keyboard.
- The collapsed sidebar centres teammates' avatars and the environment's badge, and a
  memory page's crumbs sit on one baseline, with a long slug ending in an ellipsis.
- **A sandbox's disks can be resized.** **Disks** in the computer's menu, or **Resize
  disks…** on the strip that says a disk is nearly full, gives the workspace, Docker and
  home disks new sizes, bigger or smaller. A disk can't change its size in place, so Studio
  moves the sandbox to a new generation on its own template, as a rebase does, and copies
  `/workspace`, the home and Docker's images, containers and volumes into it; the CPUs and
  memory stay. The history shows it as *disks resized*. Through the API it is
  `PUT …/sandboxes/{id}/disks`.
- **A sandbox's home disk can be bigger than 4 GiB.** `home: 8GiB` under `resources` in a
  template's spec, or `homeMiB` when creating a sandbox through the API, sizes the disk that
  holds `/home/agent`, where agents keep their sessions and caches. Forks keep the size, and
  so does a rebase onto a template that names none. An export of a template's sandbox whose
  CPUs or memory were resized no longer fails to import with "resources do not match the
  template spec": the import keeps the sandbox's own resources.
- **An SSH forge can have pull requests.** Give it its host's API and a token (Forgejo or
  Gitea, GitHub, or GitLab) in the Add forge dialog, or later with **Add an API token** in
  its row. git keeps going over SSH, and through the API Studio lists the forge's
  repositories, proposes a pull request with an approved push, and agents read and review
  pull requests, all on one forge. A pasted SSH URL of github.com, gitlab.com or
  codeberg.org fills in the API. Without one, the pull request tools no longer say the
  environment "has no forge with an API": they name each forge and why it has none, such as
  an SSH forge without an API token.
- **The app opens on macOS, with the system's notifications.** `studio app` failed there
  with "notifications require a valid bundle identifier" and fell back to the browser: macOS
  gives notifications only to an app bundle, and the app was a bare binary. The macOS
  release now has `Sandbox Studio.app`, which the install script and the updater put next to
  `studio` in place of the bare `studio-app`. A bare `studio-app` starts too, without the
  system's notifications, and Studio's page shows its own. CI now starts the app on macOS
  rather than only building it.
- **Long chats open quickly in `studio tui`.** A chat opened with its whole log, so switching
  to a long one took a while, and a chat whose log passed 16 MB never opened: it said
  "Studio answered with invalid JSON" and tried again every few seconds. A chat now opens
  with its last 40 turns, as on the web, and the earlier ones load when you scroll to the
  top. The chat screen also lays out only what changed, so its frames take about 2 ms
  where a chat of a few hundred turns took tens of milliseconds for each frame and key.
- **A message sent while the teammate works reaches it right away.** It used to wait until
  the whole request was done; now the teammate reads it at its next step and the chat shows
  it there, for Claude (on an API key or a provider other than the subscription), Codex and
  OpenCode. **Alt+Enter** still makes a message wait for the request to end.
- **A terminal open during a rebase gets the secrets.** It reconnected as soon as the
  rebased computer's agent did, before Studio had sent the environment's secrets, so its
  shell went without them, and was bash where you picked zsh. A terminal now waits for them.
- **A terminal's text no longer turns invisible.** When the browser took the terminal's
  WebGL context away, as after sleep or a GPU restart, most characters showed in the
  background's color until a theme switch or a reload. The terminal now draws without
  WebGL until it is shown again, and then uses it again.

## v0.11.0 — 2026-10-29

- **Loading a long chat's earlier turns keeps your place** while they render. The message
  you were reading could slip out of view as the turns above it settled.
- **A discarded review keeps its note** when you leave the page right after discarding it,
  which could drop the note.
- **Docker's disk is watched too.** Home and the sandbox's page warn when the Docker disk
  (`/var/lib/docker`) is nearly full, as for the home and workspace disks, and suggest
  `docker builder prune` and `docker image prune -a`. Agents are told the same: Docker has
  its own disk, its data-root stays there, and they free it with those commands, asking
  before they remove volumes. An agent had moved Docker's data to `/workspace` when that
  disk filled, which fills the workspace and puts Docker's data into every fork and
  checkpoint.
- **Files shows nothing beside the tree until you open a file**, instead of listing the
  folder a second time. The empty view still takes uploads into the folder selected in the
  tree, dropped on it or picked with **Upload into …**.
- **Agents find the pull requests to review.** `git_repositories` lists the repositories
  each forge's token reaches and `git_pull_request_list` a repository's pull requests,
  anyone's, so "review the open pull requests in acme/web" works without handing the agent
  a number. Reading a pull request now includes the line comments of its reviews. A review
  still waits for you to post it, on your own pull requests or other people's.
- **SSH into a sandbox from any client.** Turn on **SSH access** in Settings → General, or
  run `studio ssh enable`, and `ssh my-app.studio` reaches sandbox my-app, as do scp,
  sftp, VS Code Remote-SSH, Cursor, Zed and JetBrains Gateway, which list the sandboxes
  among their hosts. Studio adds one Include line to `~/.ssh/config`, for a file it keeps
  up to date, and uses its own keys. A stopped sandbox starts, and a suspended one
  resumes, when you connect. **Connect over SSH** in the computer's ⋯ menu shows the
  commands and opens the sandbox in VS Code or Cursor. The base image gets `rsync`.
- **A full home disk says so.** Agents keep their sessions in the sandbox's 4 GiB home
  disk, and when it filled, OpenCode failed with "OpenCode service failure" and nothing
  said why. A request or agent start that fails on a full disk now says which disk is full
  and how to free it. While a disk is nearly full, Home names its sandbox, and the
  sandbox's page and its chats show a strip. A sandbox started by an older Studio needs a
  restart for this.
- **Undo's snapshots leave room.** They take at most a quarter of the home disk as well as
  2 GiB, and the oldest go when the disk runs low rather than after it filled. A request
  with no room for its snapshot runs on; it just can't be undone. A snapshot that couldn't
  store a file no longer leaves it out, which undoing to it would have deleted.
- **OpenCode keeps no snapshots of its own**: a Git copy of the workspace in the home disk,
  which it added to at every step. Studio's undo covers the same.
- **Lines of an @ mention reach OpenCode.** The link to the file names the lines in its
  query too, which is where OpenCode reads them, so it reads those lines instead of the
  whole file.
- **The Studio app on NixOS.** When the app can't load its libraries, `studio app` names
  the Nix packages to add to `programs.nix-ld.libraries` (on other systems, the packages to
  install) before it opens the browser instead.

## v0.10.0 — 2026-10-27

- **Forks and rebases** of a sandbox with a home disk work again. v0.9.0 copied the home and
  the workspace at the same time, but a VM runs one such command at a time, so the copy
  failed with "runtime has an active or pending run" and the sandbox stayed as it was. They
  copy one after the other again, still compressed with zstd.
- **The terminal keeps to itself.** When it connects after the page opens, it no longer takes
  the keys from a box you are typing in, such as the chat's.
- **Text sizes** follow one scale across every page: 14px for the titles of pages, dialogs
  and cards, 13px for the titles of rows and sections, 12px for body text, notices and
  messages, 11px for captions and 10px for badges. Queued messages read at the chat's size
  instead of larger, Home's notices (notifications, previews, a newer base) share one
  padding and size, and text without a size of its own is no longer the browser's 16px. An
  end-to-end test checks every page in both styles.
- **The Studio app.** `studio app` opens Studio in a window of its own, with a tray icon and
  the system's notifications, on Linux, macOS and Windows. It starts Studio in the background
  when it isn't running and leaves it running when the app closes, so the browser keeps
  working beside it. Links to other sites, sign-ins and previews open in the browser. Each
  archive has `studio-app` next to `studio`, and `install.sh` and the updater install it
  too. Without it, without a display, or on Linux without WebKitGTK 4.1, `studio app` opens
  the browser and says why.
- **@ mentions a file.** Typing @ in a chat's box lists the sandbox's workspace files,
  names that match first and the ones Git reports changed marked; Enter adds one, Tab goes
  into a folder, and `:20-28` after it mentions those lines. In a repository the list is
  what Git knows, without its ignored files. The agent gets the text as written, with
  `@path:20-28`, and a link to each file to read itself; in the sent message each file
  opens in Files. Files has **@** at the top of a file to mention it, or its selected lines,
  in the chat beside it. A sandbox started by an older Studio needs a restart for the list.
- **Files has a tree.** The workspace's folders open in place beside the folder or file shown,
  and stay open as you move about; the path above links each folder, and **Go to file**
  (or **/**) opens a file or folder by its name. The arrow keys move through the tree. In a
  narrow panel the tree opens over the file and closes once you pick one; on a wide one it
  can be hidden.
- **Syntax highlighting** in Files, in a push's and a pull request's diff, and in the changes
  of a chat, for the common languages: TypeScript and JavaScript, Python, Go, Rust, Java,
  C and C++, PHP, Ruby, shell, SQL, HTML, CSS, JSON, YAML, TOML, Markdown, Dockerfiles and
  more. Each language loads when a file of it first shows. Files shows line numbers too.
- **Files keeps its place in the browser's history.** Each folder and file Files opens is a
  step of its own, so Back (Alt+← or the mouse's back button) goes to the previous folder or
  file instead of leaving the page, Forward comes back, and the address links to the file in
  view.
- **Checkpoints after every task.** A sandbox's checkpoint schedule can take one each time an
  agent finishes a message that changed files, as **After every task** under **Take
  checkpoints**. They are pruned like the scheduled ones: the newest 3 and the last of each
  day for a week.

## v0.9.0 — 2026-10-27

Fixes from the first days with v0.8.0, and what its users asked for: terminal sessions as
tabs, a teammate's status that counts what runs in them, long chats that load in pages,
pull request reviews a teammate drafts and the user posts, and memory pages that link each
other.

- **Teammates** count what runs in their terminals. One works while an agent such as
  opencode prints in one of its terminals, and is idle with a ring instead of a dot while a
  program such as `npm run dev` runs, so a dev server doesn't look like work. The header says
  which terminal and links to it, and the sidebar names the program.
- **Terminal:** sessions are tabs over the terminal instead of a menu, named by what runs in
  them or by their directory instead of `2` and `3`, with a dot while an agent works and a
  ring while a program runs. Double-click renames one; the tooltip has the command, its
  directory and when it started. Alt+Shift+T, Alt+Shift+W and Alt+Shift+[ and ] open, close
  and switch sessions from the keyboard, and closing one a program runs in asks first. The
  Terminal tab counts the sessions.
- **zsh:** the base image has zsh, and **Settings → General → Terminal shell** makes new
  terminals start it, with the CA, secrets and mise as in bash, history and completion set
  up, and a `~/.zshrc` of your own that runs after Studio's defaults. Agents run bash either
  way, and a sandbox on an older image keeps starting bash until it is rebased.
- **Resources:** a running computer takes a change of CPUs or memory right away, up or down,
  while it fits the room it started with, which Studio now gives every VM: twice its memory
  and its CPUs plus as many again, at most 4 more. The Resources dialog says per resource
  whether a value applies now or needs a restart, and has **Save and restart** for the rest;
  until then the menu shows both, such as `2 CPU · 4 GiB · 12 GiB after restart`.
- **Git review:** an agent can rebase a branch and force-push it. The review says it rewrites
  history, lists the commits it drops with the new ones that replace them, and only
  **Force-push** (`F` in the terminal app) approves it; Studio pushes with a lease on the
  commit you reviewed. The default branch still takes only fast-forward pushes.
- **Pull request reviews:** an agent can review a pull request on GitHub or
  Forgejo/Gitea/Codeberg and drafts its verdict, summary and line comments for you. The draft
  waits on Home beside the diff, where you change the verdict, edit, drop or add comments,
  see whether the pull request moved since the agent read it, and **Post review** posts it as
  your account; **Discard…** tells the agent your note instead. A line saying the teammate
  wrote it is optional and off by default.
- **Long chats** open on their last 40 turns, and load the earlier ones from a row above them,
  which also loads when you scroll up to it. They open faster and scroll lighter.
- **Chats:** sending a message no longer jumps a long chat back to its first message. The
  scroller went to every message from when the page opened that it hadn't gone to yet, and an
  agent's first words, taking the place of its starting, set it off. The composer now ends on
  the right where the messages and tool calls do, and at the bottom where the computer's
  screen does.
- **Base images:** a sandbox made from an older release's base image says so. Its computer's
  menu has a dot and **Built on an older base** with the release it came from and a
  **Rebase…** button, and Home lists such sandboxes after an update until you dismiss the
  notice. A rebase can now go onto the current base image, keeping the sandbox's resources,
  and a template built on an older base has **Rebuild on the current base** in Settings →
  Templates; the rebase dialog then picks the rebuilt template. The dialog lists what a rebase
  keeps and what it loses, and the "image predates chats" errors say to rebase.
- **opencode** starts for the agent again in every sandbox. Installing it into the base
  image as root left a root-owned `/tmp/opencode` behind that the agent couldn't write to;
  the image no longer has it, and the guest removes it from older sandboxes at boot.
- **Sidebar:** collapsed, it opens every teammate and Home again. The hidden section labels
  sat over the rows next to them and took their clicks.
- **Forks and rebases** copy faster: the workspace and the home are compressed with zstd
  instead of gzip, which packs about 1.7 times and unpacks about 2.5 times as fast, and are
  copied at the same time instead of one after the other. Export files stay as they were.
- **Memory is one panel** instead of five tabs that each looked different. One search box on
  top filters as you type and searches on Enter; under it come what needs you (conflicts,
  suggestions), loose ends, core pages, pages, facts and sessions, every row alike. Dream now
  sits in the header, and Export, Import, the dream history and the extraction cost in its ⋯
  menu. A page opens in the panel as formatted text.
- **Memory pages link each other** with `[[slug]]`. An open page shows the pages and facts
  that link to it, and a link to a page that doesn't exist yet creates it. Loose ends lists
  such wanted pages, pages nothing links to, and topics with several facts but no page.
  Search ranks a page that much is linked from a little higher.
- **Teammates write memory pages** with a new `memory_page` tool: their own directly, and a
  shared page, or a change to one you wrote, after you approve it in the inbox. A session
  starts with a list of the pages in memory, and `memory_get` shows a page's links and what
  links to it.
- **`~/memory` is a folder** in each sandbox: `index.md`, a file per page with its facts,
  timeline and backlinks, and the facts no page holds, for the teammate and for shared memory.
  Links between pages are relative, so `grep -r` and an editor follow them. A deleted page
  disappears from it. Sandboxes on an older guest keep the two files of before.
- **Memory:** long facts, such as a path, wrap instead of running past the edge, in the
  profile card, the memory table and the teammate's home. The memory sheet says who sees the
  memory once instead of twice.
- **Notifications** have their close button on the top right corner, as dialogs do.
- **Switches** have a soft shadow that no longer looks broken in dark mode.
- **Updates:** a Studio started in a terminal that a systemd service runs, as on GNOME or in a
  UWSM session, took itself for a service: it exited for the update and nothing started it
  again. Only the process systemd starts counts as one now. On Linux and macOS a Studio
  started in a terminal becomes the new version in the same process, so it keeps the terminal
  and Ctrl-C, and goes back to the old version by itself if the new one fails to start. On
  NixOS the error of a new version that can't run names `programs.nix-ld`, and a Studio from
  the Nix store says to update it through Nix instead of offering to install.
- **Agents** know they are the user `agent` with passwordless sudo, and take a path root made,
  with sudo or a Docker bind mount, with `sudo chown`. They know the rules of a push through
  Studio's review: branches only, no deletes, a branch the forge has only takes commits that
  build on it, and new history goes to a new branch. Refused pushes say so too. `/tmp` and
  `/var/tmp` are open to every user at each start of a sandbox.
- **Sandboxes:** deleting a sandbox right after its create or fork failed waits a moment for
  the create to let go, instead of failing because the sandbox is busy. The fork dialog and
  the docs say that a fork, and a rebase, leave behind software installed outside
  `/workspace` and the home, such as apt packages and tools from `mise use -g`.
- **Setup:** its title, and the one of the page that connects a browser, are in the style's
  heading font.

## v0.8.0 — 2026-10-26

Studio's pages share one style now: square, with titles, buttons and labels in mono. A softer
style is a switch away.

- **Style:** every page draws its corners, borders, shadows, buttons and section labels the
  same way. The default, **Pixel**, has square corners, status dots, switches and radio
  buttons, borders a step darker, a hard shadow on what is raised, and titles, buttons and
  labels in mono, labels in small capitals. **Settings → General → Style** switches a browser
  to **Quiet**: rounded, with soft shadows and titles and labels in sans.
- **Home:** the notification banner, the empty states and the getting-started card are set at
  the size of the rest of the page, the banner wraps on a phone, and Earlier keeps each time on
  one line.
- **Settings → Network:** the security levels are rows of one card, with what connects without
  asking and what asks in two columns, so they compare at a glance. The rules' filters sit on
  top of their card; each rule shows its action and scope with a mark, its age with how it came
  to be, and **Add note** on hover. A domain gets a heading only when it has several rules. The
  curated list shows its entries in columns by group, with each entry's hosts behind its count,
  and says when the environment is Locked and the list isn't used. Trackers is one switch with
  its list beneath.
- **Settings → Ports and LAN:** what each section opens up reads as text, with one warning line
  instead of a box.
- **Settings → Secrets:** a secret's note sits under its name, which leaves its hosts and
  placeholder room.
- **Switches** that are on show their color in dark mode too.
- **Previews** on a computer's screen stay logged in while they are shown: an app left open
  for more than eight hours no longer gets refused until it is reloaded.

## v0.7.0 — 2026-10-25

A teammate's page is now your conversation with it beside the screen of its computer, and a
computer without a teammate gets that screen to itself.

- **Teammates:** the page opens on the teammate's home: its threads as cards by day, marked
  **New** while one has something you haven't seen, with what it learned, its tasks and what
  waits for you between them. One box starts a thread on the computer shown, hands over a task
  or teaches it a fact. A thread opens in place, with **Back** or Escape to the home. The name
  at the top opens its profile: open tasks, memory, computers and the main settings, each also
  a sheet. **Copy to environment…** is at the bottom of the profile.
- **Computers:** the screen beside the conversation has the tabs **Terminal**, **Browser**,
  **Preview** (while previews are on) and **Changes**, a dot on a tab where something waits
  for you, a power button, and a **⋯** menu with the computer's ID, template, size, uptime, CPU
  and memory, checkpoints, fork, merge, connections, resources, rebase, export, suspend and
  delete. The terminal's chip switches sessions, opens a shell and closes one. A
  computer that is off shows a dark screen with **Start**; its teammate's browser stays a tab.
  Enlarge the screen to give it the page, with the conversation a strip beside it, or fold it
  to a strip of tabs; on a narrow window it is that strip, and opens over the conversation.
- **Browser:** the browser is the screen's **Browser** tab, with one toolbar like any
  browser's: Back, Forward, Reload, the address, and a chip that says who drives, with **Take
  the wheel** or **Hand back**. The page fills the rest. Tabs show only while an agent has a
  throwaway session open. On a computer, the keyboard button in the toolbar shows the keys the
  page can't get from your keyboard. The clock in its toolbar shows **Activity** and **Sites**
  beside it, or over it on a narrow screen, with each step in words ("Ada clicked “Sign in”"),
  and a replayed step says the same under its screenshot.
- **Sidebar:** Home, then Teammates, each with a word for what it is doing or how much waits
  for you, then Your computers with their state, and Settings, the version and the theme at
  the bottom. **+** next to Your computers makes a **New computer** or imports one.
- **Home and Settings:** one centred column each. Home's Earlier links each decision and chat,
  with **All chats** and **All activity**.
- **Teammate settings:** closing the settings sheet with unsaved changes asks first, as leaving
  the page does.
- **Providers:** an OpenAI-compatible endpoint says whether its model can see images, with
  **The model can see images** in its settings. It is off at first, as many local models read
  text only: browser notes then go to its teammates as text alone, and an image in a chat is
  refused with a message that says why, instead of reaching the model as an error it can't
  read. Ticked, OpenCode passes images on to the model, which it didn't before.
- **Setup:** **Open sandbox** opens the first computer's screen, with a way back to the setup.
- Links to the old sandbox workspace, the teammate tabs and chats lead to the matching place
  on the new pages.

## v0.6.1 — 2026-10-23

A crashed browser wakes up again, notes you pin on the live browser go to a chat with the
elements they are on, and Network moves back into Settings.

- **Browser:** a teammate's browser that crashed, or stopped outside Studio, wakes up again.
  Studio trusted the connection left from the run that ended, so **Wake up** did nothing and
  the Browser page kept saying the browser had stopped unexpectedly, even once an agent had
  opened a page. When waking fails, the card now says why, with **Try again**.
- **Browser notes:** right-click the live browser to pin a numbered note on the page, as many
  as you like. Each note names the element it is on, such as a button and its label, and
  outlines it while you write. **Send to chat** posts one screenshot with the numbers and
  boxes drawn on it, and the notes as text, to one of the teammate's chats or a new one. The
  text says what each note is on, so an agent that can't take images gets the notes as text
  alone. Studio never reads what a form field holds for a note. The view holds still while you
  write.
- **Browser:** the live view no longer turns scrollable in a narrow side panel after you hand
  the wheel back.
- **Sidebar:** Network leaves the sidebar for now; the rules and the security level stay in
  Settings → Network, and waiting network approvals still count under Home.
- **Site:** one overview video on the landing page in place of the two: an agent gets its own
  microVM on your computer, a new website asks you first, copies run Claude Code, Codex and
  opencode side by side, and its push waits for your review.

## v0.6.0 — 2026-10-22

Forks merge back into the sandbox they came from, Windows gets a tray launcher, agents can
show you what they built, Studio keeps itself up to date if you let it, and it upgrades
microsandbox to 0.7.8 on its own.

- **Windows:** `studiow.exe`, in the Windows archive next to `studio.exe`, runs Studio without
  a console window. It starts Studio in the background, opens it in the browser, and puts an
  icon in the notification area with **Open Studio**, **Logs**, **Start at login** and
  **Quit**. With it next to `studio.exe`, **Start at login** starts the tray, and an update
  replaces it too.
- **CLI:** `studio quit` stops the running Studio and waits until it has.
- **Sandboxes:** **Merge into** in a fork's options menu brings the fork's changes back into
  the sandbox it was forked from. Studio merges them in a scratch copy of that sandbox: files
  three-way with conflict markers, commits as `fork/<fork>/<branch>` branches, and the tools
  the fork installed. You resolve conflicts there, or ask its teammate to, then **Accept**
  checkpoints the original and copies the result in, and **Abort** deletes the copy. Forks
  made from now on record what they started from; an older fork's merge treats every
  difference as a conflict.
- **Chat:** a link to a server in the sandbox, like `http://localhost:5173/login`, is a button
  that opens that page in the port's preview.
- **Agents:** the `sandbox_info` tool, and `studio-agent info` in a terminal, tell an agent its
  sandbox, the ports listening in it with the links that open them, its security level and
  the network rules that cover it. `STUDIO_SANDBOX_ID` and `STUDIO_SANDBOX_NAME` are set in
  every sandbox.
- **Previews:** previews of sandbox ports are off until you turn on **Previews** under
  **Settings → General**. While they are off, the web hides the Previews menu and the chat's
  Preview tab, links to the sandbox's servers in a chat are plain text, and the details and
  the TUI list ports without their addresses. If you had sandboxes before, Home says so once.
- **Browser:** an agent shows you what it built with `browser_show`: it opens the page in its
  browser, under the browser's rules, and posts a card with the address and its note. **Watch**
  opens the teammate's Browser page and **Take the wheel** also hands you control; the agent
  carries on meanwhile.
- **Git:** when git in a sandbox wants credentials for a host no forge covers, Home shows a
  card. **Add forge** opens the Add forge dialog filled in from the repository's URL, **Not
  now** stops asking about the host for a day, and the agent reads in git's output that you
  have the card.
- **Secrets:** when a host answers 401 three times in ten minutes to requests that carried a
  secret, Home shows a card saying the host keeps refusing it. **Update secret** opens the
  secret, or **Settings → AI providers** for a provider's key, and **Not now** stops asking
  for a day.
- **Network:** a card for git over SSH to a forge's host (port 22 of `github.com`, for
  example) points to the repository's `https://` URL, which goes through Studio's git remote,
  and offers to add the forge if Studio has none for the host.
- **Updates:** Studio checks GitHub for a newer release once a day unless you turn **Updates**
  off under **Settings → General**; before, the check was off until you turned it on, and a
  choice you made stays. **Install automatically** also installs the release: Studio downloads
  it, checks it against `checksums.txt` and its GitHub build attestation, waits until no chat,
  template build or sign-in is running, backs up its database and restarts into it. If the
  new version doesn't start within two minutes, the old one and the database come back.
- **Providers:** the setup and **Settings → AI providers** notice Claude Code, Codex and
  opencode signed in on this computer and offer the matching provider. Studio still signs in on
  its own, so the computer stays signed in; for ChatGPT it names the account Codex uses.
  opencode's plain API keys can be imported one by one. [Logins on this computer](docs/host-logins.md)
  says what Studio reads, and when.
- **Templates:** the editor's **Insert example** menu has **Studio dev**, with Go, Node.js
  and pnpm, and Chromium, for working on Studio in a sandbox. Studio runs there as its e2e
  build, since sandboxes can't run VMs of their own yet.
- **Runtime:** microsandbox 0.7.8. When it starts, Studio upgrades an older msb in
  `~/.microsandbox`, which needs network access once. Running sandboxes keep the old msb
  until they restart. If the upgrade fails, Studio still starts and says so, and sandboxes
  start again once a later start of Studio has upgraded msb. An msb that `MSB_PATH` points
  at, or a newer one, is left alone, and `studio doctor` reports the mismatch.

## v0.5.2 — 2026-10-22

Fixes from the first round of feedback: Studio on Windows no longer freezes after a click in
its window, a damaged microsandbox database keeps your sandboxes, and the web has fewer rough
edges.

- **Windows:** Studio turns off the console's QuickEdit, whose selection froze it after a
  click in the window, and logs to `%LOCALAPPDATA%\Sandbox Studio\logs\studio.log` with only
  warnings and errors on the console. The login link is clickable in Windows Terminal.
- **Start:** Studio opens its login link in the browser when started in a terminal
  (`-no-browser` turns that off; autostart passes it). Starting it again while it runs opens
  the running Studio and exits, instead of a second Studio on the same data. A page left on
  the login screen connects by itself once Studio answers again.
- **Start:** Studio refuses a database that a newer version migrated, untouched, instead of
  running on tables it doesn't know. Closing Studio's terminal shuts it down like Ctrl-C.
- **Runtime:** when microsandbox's database is damaged, the repair keeps the rows it can and
  leaves out msb's maintenance leases instead of giving up; `studio restore-msb-db` rebuilds it
  from the file a repair moved aside. A sandbox msb lost says so, and Studio warns about VMs
  that still run during a repair.
- **Runtime:** a pull refused because of an expired `docker login` says so and gives
  `docker logout` as the fix, and `studio doctor` mentions a saved login for the base image's
  registry.
- **Agents:** the instructions describe their machine: sudo and Docker, installing tools
  with mise, that a held connection waits for you and a refused one says so, that servers open
  in Studio's Previews, and that pushes go to review. mise trusts `/workspace` and installs
  Python prebuilt, and its downloads are on the curated list.
- **Network:** the security level is chosen from cards, in Settings → Network, the guided
  setup and a teammate's settings, each saying what connects without asking and what asks.
  A rule made from an approval keeps the note written under the card's Options, or one saying
  what was asked, by which sandbox and when. Network sits under Home in the sidebar with the
  count of approvals waiting.
- **Git review:** a push's review has tabs, Changes, Commits and Comments, above a footer that
  stays in view with Reject and Approve, the rest under More. Comment buttons show on touch
  screens.
- **Web:** a sandbox that is down shows Start or Resume in its header, its menu, its
  workspace and above its chats. A teammate's settings have one save bar and no longer run off
  the right edge. Approvals notify whenever Studio's window is not in front, and Settings →
  General has the button to allow notifications. Terminals follow the light and dark theme,
  with Always dark in their menu, and Claude Code's theme is auto.
- **Web:** chats close their stream in hidden tabs, so background tabs no longer hold up every
  request, and the change stream reopens after Studio restarts. A sandbox's status says it may
  be out of date only after 15 s without fresh data. A rule's note shows in full on hover in
  the rules table and in Activity, and a secret Studio manages links to where it is changed.
  A sandbox's History and checkpoints sheet is wide enough for its history line.
- **Site:** a Docs link on the landing page, screenshots that open full size, a comparison
  with other ways to sandbox an agent, and the videos' cursors click where they point. The
  screenshots show this release, and the sandbox, checkpoint and chat pages describe the
  sandbox's header and options menu instead of the dashboard v0.5.1 replaced.

## v0.5.1 — 2026-10-21

v0.5.0 was tagged but never released; this is that release, with the live smoke test
updated for the new sandbox workspace.

A calmer Studio, built around your teammates: the web's sidebar and the TUI's list are one tree
of teammates and what they work in, Home is what needs you, a sandbox opens on its chats and
terminals, and Settings is a page. One decision pushes a branch and opens its pull request,
and review feedback can go to a new chat.

- **Git review:** one decision pushes a branch and opens its pull request. The review of a
  push to a branch other than the default one offers "Also open a pull request", ticked for a
  new branch, with a title you can edit; unticked, approving only pushes, and the decided
  review keeps an **Open pull request** button for later. A push to a branch that already has
  an open pull request says it updates it and no longer proposes a second one that the forge
  would refuse. In the TUI's review, `p` turns the pull request on or off and `o` opens it
  after the push. Clients that don't send the choice still get the separate `git.pr`
  approval.
- **Git review:** review feedback can go to a new chat in the push's sandbox, the default for
  a teammate's sandbox; it starts only when there is a note or a line comment to send.
- **Web:** the sidebar is one tree: each teammate with its sandbox and that sandbox's chats,
  terminals and waiting reviews, then the sandboxes without a teammate, with New chat on top
  and a menu for a new teammate, a sandbox without one, or an import.
- **Web:** Home shows what needs you (the approvals waiting, decided on the spot), the chats
  working now and the latest network activity, in place of the sandbox table.
- **Web:** a sandbox opens on its workspace; the dashboard is gone. Its chats, terminals and
  the git reviews waiting on it are tabs, and **+** starts a chat with its teammate, the
  teammate in a terminal, or a shell. The status pill in the header opens its details
  (template, resources, ID, ports, start, stop and resize), **Checkpoint** saves one, and
  ⋯ › History and checkpoints shows where it came from and its checkpoints.
- **Web:** Settings is a page instead of a dialog, with a searchable nav in three groups:
  this environment (General, Network, Secrets, Shared memory, Activity), accounts (AI
  providers, Git forges) and this computer (Templates, Runtime, Ports and LAN, Updates). The
  Network, Git, Secrets and Memory pages moved into it: the network rules and security level
  are Settings → Network, the host ports and local network list are Settings → Ports and LAN,
  and Activity lists every decision (network, pushes, tool permissions, browser, memory) with
  a filter by kind. Requests waiting for you are on Home. The old addresses and `?settings=`
  links lead to the section that replaced them.
- **Web:** a teammate's page has a smaller header with its role, harness and presence, and
  says there what keeps it from working. The rail shows its computer, the sandbox it works
  in, with a menu to fork it or add another (two or more are listed as Sandboxes), its last
  chats, what it knows and its check-ins; the Chats tab is gone, its "All" link leads to the
  list. Its Settings tab is a column of cards that say what each part is set to and open to
  edit it.
- **TUI:** the list is teammate-first, as the web's sidebar: it starts on Home's row, which
  says what needs you, then each teammate with its computer and that sandbox's sessions
  (several sandboxes are listed each under it), then the sandboxes without a teammate. A push
  waiting for review is a session of its sandbox. On Home's row the pane shows the cards
  waiting (`tab` the next, `y` `a` `n` on an agent's permission), the sessions working now and
  what was decided today, and `u` undoes a network decision's rule for a minute. A teammate's
  row shows its sandboxes, sessions, tasks, what it knows and its network level, with `c`
  chat, `T` agent, `t` shell, `+` another sandbox and `f` fork. The header's tabs are Home,
  Activity and Settings; `,` opens Settings, the web's sections with what each is set to.
  Activity lists every decision, and `←/→` narrows it to network, git, agents or memory. In a
  git review, `r` requests changes with a note that goes to a new chat.
- **Web:** the work mode setting is gone, from Settings and from the guided setup, which now
  has six steps. A sandbox's workspace opens its latest chat when no tab is picked; every
  session still opens in the terminal with one click. `GET` and `PUT /api/settings/ui` are
  removed.
- **Providers:** an OpenAI-compatible endpoint's model field suggests the models the
  endpoint lists, once its base URL and key are entered; any other name can still be typed.
  Studio asks the endpoint itself (`POST …/providers/models`), so the key never leaves it.
- **Teammates:** "Use my git identity" in a teammate's Git identity section has its sandboxes
  commit as you: the `user.name` and `user.email` of your git config on the Studio host, read
  when a session starts. The form shows the identity it would use; without one, the
  teammate's own git name and email stay in use. Environment files keep the choice.
- **Git:** the setup's first sandbox step lists the repositories of your forges (Forgejo,
  GitHub, GitLab, or a folder on this computer) to search and tick, and clones the ticked
  ones into the sandbox's `/workspace` once it runs, through Studio's git remote, so their
  pushes come to you for review. `GET …/forges/{id}/repositories` lists them and
  `POST …/sandboxes/{id}/clone` clones one.
- **Git:** the Add forge dialog's "Short name" is now "Name in Studio", at the end of the
  form, and fills itself in from the host as you type the URL (`github`, `gitlab`, `example`
  for `git.example.org`, `local` for a folder). It says what it is for, with the remote URL
  sandboxes will use; most people never touch it.
- **Git:** a folder on this computer can be picked with **Browse…** in the Add forge dialog:
  it lists the host's folders from your home directory, marks the git repositories, and
  fills in the one you choose (`GET /api/system/folders`).
- **Sandboxes:** tab completion works in the sandbox shell, for git's commands, branches and
  remotes too: the base image has `bash-completion`, which its terminals load. Templates
  built on the new image have it as well.

## v0.4.2 — 2026-10-19

v0.4.1 was tagged but never released; this is that release, with typing after a mouse
selection in the terminal fixed.

Agents that get on with the work, a steadier chat, markdown in the TUI, a browser that stays
the user's while they drive it, and a microsandbox database that repairs itself.

- **Teammates:** the default soul has a teammate work on its own in its sandbox: it reads,
  runs, edits and installs what the work needs without asking, and checks with the user only
  before something outside the sandbox that can't be undone, such as a force-push or sending
  something. Teammates that kept the old default get the new one. Claude chats run in
  `bypassPermissions` mode, as in the terminal; questions such as AskUserQuestion still come
  to the user.
- **Chat:** a sent message shows in the chat at once and goes back into the box if it
  couldn't be sent. A new chat started from a sandbox's workspace opens in its chat tab instead
  of falling back to the terminal. Stopping a message while its agent starts now
  holds, tool calls still open when a turn ends show as stopped, and a prompt that waits in
  the queue says why it couldn't go. An agent idle for 30 minutes stops, and a fifth chat in a
  sandbox takes the place of the one idle longest; the next message resumes it. Large
  prompts with attachments get through to Claude.
- **Chat:** markdown tables render in the web chat, with their alignment and pipes inside
  code spans.
- **Terminal UI:** chats render markdown as the web does: headings, bold, italics, inline
  code, links with their address, nested lists, quotes, rules, code blocks, and tables
  boxed to the terminal's width.
- **Browser:** while the user drives the browser, agents can neither use it nor see it, and
  their paused calls tell them the user still has control. The new `browser_request_control`
  tool asks for it back: a notification, and a Handback card on the Browser page and in the
  TUI with Hand back and Keep driving. After a handback agents hear how long the user drove
  and where the page is now; the pages the user visited stay private unless the teammate's
  new **Tell agents where you browsed** setting is on.
- **Browser:** a long tab label stays inside its tab.
- **Terminal:** images pasted or dropped into the web terminal go into the sandbox, and their
  path into the terminal, so an agent such as Claude Code can read a screenshot. A mouse
  selection is copied when you let go and stays where it was, instead of clearing and
  jumping to the bottom; a click clears it, and typing goes to the shell as before.
- **Memory:** a one-off answer, such as "defer" to a question about one fix, no longer
  becomes a standing preference. Each fact records how far it reaches (general, a project or
  the task) and the question it answered. The embedding model says why it can't start, in
  the log and in `studio doctor`; on NixOS it needs `programs.nix-ld` with libstdc++ and
  libgomp, and `STUDIO_LLAMA_LIB` loads a system llama.cpp instead.
- **Sandboxes:** Studio checks microsandbox's own database when it starts. A damaged one is
  moved aside, never deleted, and rebuilt from the rows that still read, and the checkpoints
  on disk are indexed again. `studio doctor` fails for a damaged database and for one a newer
  msb migrated, with the fix, and errors from the database say what to do instead of a bare
  SQLite message.

## v0.4.0 — 2026-10-19

One look everywhere: the TUI's style in the web app, the docs and the videos. A TUI Home of
sandboxes and their sessions beside a live pane, approvals from a full-screen terminal,
settings as a dialog, scheduled tasks, and memory that catches up on the chats it missed.

- **Terminal UI:** Home lists each sandbox's sessions under it: its agents running in a
  terminal, its newest chats and its other terminals, each agent marked working, blocked or
  done. A number from 1 to 9 goes straight into a session, `Ctrl-]` (or `esc` in a chat) comes
  back, and `tab` finds the next one that waits for you. `T` starts the teammate's agent in a
  new terminal, `c` opens the newest chat and `C` a new one. The Chats screen is gone.
- **Terminal UI:** from 100 columns, Home is a sidebar of sandboxes with their sessions, each
  marked agent, chat, term, sched or check, beside a pane that shows the session under the
  cursor live: an agent's or a terminal's screen, or a chat. `enter`, a number or a click gives
  the pane the keys, `Ctrl-]` gives them back, `alt+1`–`alt+9` switch session and `alt+z` goes
  full screen. A blocked agent's pane shows its approval in a banner, and `y`, `o` or `n` in
  the sidebar decide a network request. A sandbox's header shows its dashboard, with CPU over
  2 minutes as an area chart and memory as a gauge and history. The 120-column detail pane and
  the 160-column network column are gone; the dashboard has both.
- **Terminal UI:** an approval waiting in a sandbox shows as a banner over each of its
  sessions, terminals and chats, with its choices as buttons. In the pane, `alt+a` answers it
  and gives the keys back to the agent; **More…** opens its card and returns to the session once
  it is decided. A terminal attached full screen sets its title and rings the bell when an
  approval arrives, and `Ctrl-]` goes straight to it, then attaches again.
- **Terminal UI:** `←`/`→` move over the buttons and toggles of approval cards, the banner, a
  chat's permission and question choices and the delete and restore confirmations, and `space`
  or `enter` presses one. Confirmations start on Keep.
- **Terminal UI:** the chat's prompt is a box at the bottom of the chat, in its color, instead
  of the line above the key bar.
- **Terminal UI:** `g` and the Git tab open a Git screen that lists the pushes and pull
  requests waiting for review, then the decided ones; before, the tab opened the approvals.
- **Website:** the landing page takes the TUI's look: monospace headings, a teal accent and
  the TUI's Home among the code samples.
- **Web app, docs and videos:** the same look as the TUI and the landing page. Text is set in
  Instrument Sans, and titles, keys and identifiers in JetBrains Mono, both bundled. The grays
  are cooler, buttons and links are teal (green now only means running or ok), keys are drawn as
  keycaps, and terminals use the TUI's colors. The cube of the app icon, the favicon, the logo
  and the TUI's `◆` is teal too, and the docs' screenshots show the new look.
- **Command line:** `studio shell <sandbox> [terminal]` opens any of a sandbox's terminals,
  such as an agent's.
- **Web app:** Settings is a dialog over the page you are on instead of a page of its own,
  with its sections down the side. `?settings=<section>` opens it, so a section can be linked,
  and the old `/settings/…` addresses open it over Home.
- **Web app:** form dialogs such as the git forge, provider, secret, teammate and task dialogs
  are wider on large screens and set short fields side by side, so they are no longer tall and
  narrow.
- **Command line:** `studio shell` answers approvals too. When the sandbox asks for something,
  the terminal's title says so and the bell rings; `Ctrl-]` then shows the request instead of
  detaching, and `o`, `y` or `n` allows it once, allows it or denies it before the terminal is
  attached again. `enter` goes back to the terminal and `q` detaches.
- **Memory:** a chat whose turns weren't read into memory is read later instead of being
  skipped. A failed call is tried again after 15 minutes and an hour, a run over the daily
  budget waits for the next day, and every 15 minutes a sweep catches up on up to 4 chats that
  went idle while Studio was stopped or busy, one at a time. A stopped utility VM isn't started
  while the host has less than 1.5 GiB of memory free, and one extraction reads at most a chat's
  newest 500 items.
- **Scheduled tasks:** a task can get a schedule in its dialog: once at a day and time, on
  some weekdays at a time, or every few hours inside a window. At each time the teammate works
  on that task in a new chat, marked as scheduled, in its latest sandbox or the one you pick. A
  busy teammate makes the run wait up to 30 minutes; a time Studio was off for runs if it is less
  than an hour late and is logged as missed otherwise. The task list shows each schedule with its
  next and last run, **Run now** starts one at once, and Activity lists the runs. Check-ins leave
  scheduled tasks out. Only the user sets schedules.
- **Fix:** the TUI no longer crashes when its terminal gets only a few rows, such as a phone
  over SSH turned on its side while Home's pane shows a terminal.
- **Fix:** `studio tui` and `studio login-url` read the Studio's key without opening the
  catalog for writing, so a newer binary no longer migrates the catalog of the Studio it talks to.

## v0.3.5 — 2026-10-17

A terminal UI that looks like Studio and decides every approval, Codex memory that works
in chats, and releases checked on real VMs before they go out.

- **Terminal UI:** on color terminals, `studio tui` has the web's look: area colors and status
  dots, tabs, approvals as cards with their choices as keys, a shaped chat, CPU and memory
  sparklines, and an Activity strip. Wide terminals show the selected sandbox beside the
  list, with a picture of its teammate's browser, and from 160 columns its network as it
  happens. The git review gets a file list, side by side diffs and the changed words
  highlighted. The mouse works: click a row, a tab or a key. What an action did, or an error,
  shows at the top right for 3 seconds. `STUDIO_TUI=plain` and `NO_COLOR` keep the plain look.
- **Terminal UI:** every kind of approval can be decided there: browser actions and
  credentials, memory shares and conflicts, and an agent's permissions and questions. New are
  checkpoints, fork, suspend and a running sandbox's ports. Allowing a browser request covers
  only the browsers, as on the web (`s` picks who; `--sandboxes` in the CLI).
- **Codex:** its memory hooks run in chats too; Codex skipped them silently there because
  they weren't trusted. Its chat-titling requests no longer get the chat's memory.
- **Agents:** an agent started in a terminal is recognized as an agent session, with its chat.
  Claude's compaction summaries and slash-command lines no longer show up in what memory
  learns from a chat.
- **Browser:** a teammate's browser activity updates as each step lands, not every 10
  seconds. `GET .../browser/frame` returns the page's latest picture as a JPEG.
- **Command line:** `studio checkpoint <sandbox>` without a name works; it failed with
  "validation failed". The checkpoint is named after the time, as on the web.
- **Sandboxes:** resize, suspend and resume, SSH access and scheduled checkpoints were run on
  real VMs. A resize of a running sandbox applies at its next start: the microsandbox
  version Studio uses can't resize a running VM. The SSH steps in the docs now set
  `User agent`, which the login needs.
- **Git:** the SSH host keys GitHub, GitLab and Bitbucket publish are built in, so adding one
  of those forges needs no fingerprint check, and any other key for those hosts is refused.
- **Releases:** each release is published only after Studio built from it boots a sandbox on
  Linux and Windows, runs the live browser tests there, and embeds with the real model on
  every host.
- **Docs:** the site and its landing page are redesigned, with overview videos.

## v0.3.4 — 2026-10-16

A browser that asks far less, messages you can send while the agent works, and sandboxes that
can reach this computer and the local network when you let them.

- **Browser:** allowing a page also allows its site for the browser session, so the page's
  own scripts and images no longer ask one after the other; a page that is still loading
  counts as its site. Reports Chromium sends sites on its own, such as Network Error Logging,
  are refused without asking. A rule from a browser request covers only the browsers, not the
  sandboxes, unless you choose **Browsers and sandboxes**; rules get an **Only in the
  browser** switch.
- **Approvals:** a network approval's **Options** ask two things: **Who** (the teammate's
  browser, all browsers, or browsers and sandboxes; for a sandbox, its scope and ports) and
  **For** (always, 1 hour, this session or once). The buttons say how long they last, such
  as **Allow for 1 hour**. When Studio rejects a decision, the message says which field
  failed, and suggests restarting a Studio that is older than the page.
- **Chats:** a message sent while the agent works waits above the composer, where you can
  edit or remove it, and goes as the next turn; Enter during a turn steers the next one.
  Only chats with replies you haven't seen are marked in green, a working agent pulses
  quietly, and open chat tabs survive a reload.
- **Network:** sandboxes can reach open ports of this computer as `host.studio.internal`, and
  addresses on the **Local network** list as `192-168-1-20.lan.studio.internal`; both are off
  by default. The Rules page flags a rule no sandbox can reach, with the reason.
- **Git review:** a **Folder on this computer** forge serves repositories from a folder such
  as `~/git` with no token; an approved push goes in as `git push` to the folder would.

## v0.3.3 — 2026-10-15

Scheduled checkpoints, review feedback that reaches the agent, a browser that opens what its
sandbox serves, and fixes from feedback.

- **Checkpoints:** a sandbox can take checkpoints on a schedule, every 1, 4, 12 or 24 hours.
  It keeps the newest 3 and the last of each day for a week, and never deletes yours. Off by
  default; checkpoints can now be deleted oldest first.
- **Git review:** comment on lines of the diff, and send your review straight to the agent:
  as a prompt to one of the sandbox's chats (queued while a turn runs) or pasted into an
  agent's terminal. Pushes and pull requests have their own **Git** page in the sidebar,
  with the count waiting for review. An SSH forge's address takes a clone URL such as
  `git@github.com:owner/repo.git`.
- **Browser:** a teammate's browser opens what its sandbox serves at `localhost`, and clicks
  on the live view land where the pointer is (they drifted down toward the bottom of the
  page). After you hand the browser back, the teammate is told how long you drove, the pages
  you were on and where the page is now. A new **Stealth mode** in a teammate's settings
  presents its browser as a desktop Chrome for sites that turn automated browsers away.
  Chromium no longer asks about Google's services.
- **Previews:** an app's service worker works in the chat's preview panel; its script and
  fetches got 403 there.
- **Memory:** embeddings work again; every chunk failed with "invalid memory handle" and
  search ran on keywords alone.
- **Sidebar:** a running sandbox's terminals are listed under it, and a link can name the
  workspace tab to show.
- **Terminal:** Ctrl+L clears a terminal that is scrolled up.
- **Teammates:** without a provider, adding a teammate says why it can't and leads to the
  providers.
- **App:** Studio can be installed as an app, with its own icon and the number of approvals
  waiting on it.
- **Command line:** `studio -h`, `--help` and `help` list Studio's commands, and every command
  answers `-h`.
- **Sandboxes:** a second Studio on the machine can start sandboxes; DNS ports another
  program holds are skipped.

## v0.3.2 — 2026-10-15

A browser that works like a browser, a finished terminal UI, and fixes from feedback.

- **Browser:** a teammate's browser is one window with tabs (its profile, then each throwaway
  session), Back, Forward, Reload, an address bar and Downloads. Typing an address or going
  back takes the wheel; one line says who drives. The agent's questions show on the page,
  and a sleeping browser wakes when you open a page. The teammate's Browser tab has its
  Activity (every step by session, replayed from screenshots) and Sites (Ask first, Allowed
  or Blocked per site, hidden fields) beside it; the same window opens beside a sandbox and
  beside the teammate's conversation, whose thread shows a live card while it browses.
  Throwaway sessions end with the chat that opened them, when their sandbox stops, or with
  their tab's close button.
- **Approvals:** an approval shows in one place on the page; the floating stack leaves out
  cards a conversation, a chat, the browser, Home or a review page already shows.
- **Previews:** a preview's service worker can no longer catch Studio's login, and **Open
  fresh** clears a preview's caches, storage and service workers for an app that left a
  worker behind.
- **Terminal:** selecting text copies it, right-click opens Copy and Paste instead of the
  browser's menu, and Ctrl+Shift+C copies; a sandbox can no longer read your clipboard.
- **Claude subscription sign-in:** a step-by-step dialog, and the code you paste goes into
  Claude Code for you instead of having to be typed into the terminal.
- **Terminal UI:** `studio tui` has chat with streamed turns, Activity, git push review with
  the diff in a pager, and new sandboxes with their progress.
- **Sandboxes:** the workspace status line shows CPU and memory use; rebase runs in the
  background with the progress view and names the step that failed.
- **Pages:** git push reviews, memory conflicts and build logs have pages of their own to
  link to. Secrets are grouped by scope, and a teammate's settings list its secrets.
- **Git:** upstream fetches are rate-limited per staging mirror, so agent-signed fetches
  don't ask on every push.
- **Windows:** a sandbox's agent channel keeps accepting after a client hangs up, and closing
  it no longer hangs when the client hangs up at the same moment.
- **Tests:** the e2e suite drives git push review, chats and the browser with fakes, and the
  smoke workflow runs a browser test against a real VM.

## v0.3.1 — 2026-10-14

Fixes creating sandboxes on Windows.

- **Windows:** Studio serves each sandbox's agent channel on a named pipe that only your user
  can open. v0.3.0 used a socket file there, which microsandbox rejects on Windows, so every
  sandbox failed to create with "vsock host path must be a local Windows named pipe".
- **Doctor:** on Windows, `studio doctor` fails when Studio runs in a job object that keeps
  sandboxes from starting detached (they would fail with "Access is denied"). On a Mac
  without Hypervisor.framework it says so instead of reporting an error.
- **Smoke tests:** a nightly workflow builds Studio on Linux, macOS and Windows, starts it,
  and creates and deletes a sandbox. It replaces the old nightly integration test.

## v0.3.0 — 2026-10-14

Teammates you talk to in one place, a command line, subscription sign-ins, and network
security levels.

- **Teammate conversation:** a teammate's page opens on one thread: its chat turns with
  their tools, the facts it learned (with Forget), its tasks and its terminal sessions, the
  approvals it waits on, and the running turn live. The composer sends a message, hands over
  a task or teaches a fact; a rail shows what it is doing, knows and runs on.
- **Command line:** `studio ls`, `show`, `start`, `stop`, `suspend`, `resume`, `create`,
  `fork`, `rm`, `shell`, `ask`, `approvals`, `approve`, `deny`, `checkpoints`, `checkpoint`,
  `restore` and `envs` talk to the running Studio, with `--json`, exit codes for scripts and
  shell completion.
- **Terminal UI:** `studio tui` lists sandboxes live, starts and stops them, decides
  approvals and attaches to a sandbox's terminal in full screen.
- **Memory:** chats are remembered once they go idle, each session leaves a short summary
  that the next sessions see, and the memory tools say when to use them. The memory page
  shows quality numbers, suggestions to promote or accept, and exports and imports one
  markdown file per scope. Facts can hold in a context, and each sandbox has a read-only
  `~/memory`.
- **Teammate tasks and check-ins:** teammates keep a task list with MCP tools, and check in
  on open tasks on a schedule.
- **Subscription sign-ins:** Claude and ChatGPT subscriptions sign in through small system
  VMs; their tokens stay on the host. Claude subscription chats run through Claude Code, and
  `claude` in a terminal starts without asking how to sign in.
- **Security levels:** each environment and teammate has a level that decides requests no
  rule covers, with a curated list of development infrastructure and an AI reviewer at the
  assisted level, which Activity lets you revert.
- **Network rules and approvals:** rules record their origin, can expire, count their hits
  and are flagged when unused for 30 days. Approvals can allow once or for an hour, are
  grouped when they arrive together, and start at the teammate's scope and pattern level.
  Rules can name a request's method and path; proxy rules can send requests to another
  upstream. Private hosts (such as hosts behind a VPN) are reachable only through an explicit
  per-environment list, and deny rules answer lookups with NXDOMAIN.
- **Browser:** browsing is scoped per site with request-level approvals, a tracker list is
  denied, downloads go to the agent and to you, and lost replies and large screenshots no
  longer break a call.
- **Teammates:** emoji or generated avatars, copying a teammate to another environment,
  environment export and import, and agents are told which sandbox they are in.
- **Sandboxes:** live CPU and memory resize where the VM allows, uploads from the Files
  panel, SSH docs, Nix as a template tool, and an export disk guard.
- **Git:** GitLab as a forge, integration MCP tools for push and pull request status, and a
  note in the next chat when a push is rejected.
- **Look:** Home as one dashboard with inline approvals and an activity feed, polished
  sandbox and Settings pages, Settings at the bottom of the sidebar, and themed scrollbars.
- **Quality:** golangci-lint in CI, fuzz targets for the gateway's parsers and the Caddyfile
  compiler, and a memory retrieval eval.

## v0.2.0 — 2026-10-13

Shaped by feedback on v0.1: a new layout and look, a guided setup, and safer defaults for
git and secrets.

- **Guided setup:** a first start opens `/setup`, a stepper through the host check, work
  mode, AI provider, a default teammate (Iris), git, network and a first sandbox. Every step
  can be skipped, and Home shows a setup card until it is done or dismissed. The login link
  is printed as a banner at startup.
- **New layout:** a compact sidebar with sandboxes, their status and the approvals waiting
  on them. Teammates get their own pages (overview, chats, memory, browser, settings), and
  settings are split into general, providers, git, templates and runtime. Each sandbox has a
  dashboard (facts, uptime, ports, connections, history, checkpoints, chats, terminals) and a
  separate workspace with one side panel at a time. Old addresses redirect.
- **Workbench look:** denser tables and lists, monospace identifiers with copy buttons,
  status dots with words, an accent color per area, and a light/dark/system theme toggle in
  the sidebar footer. Home shows a stat strip, a sandbox table, the family tree, approvals
  and teammates.
- **Network:** rules, requests and activity are tabs with their own URLs; rules are grouped
  by domain with filters kept in the URL.
- **Sandbox creation and fork** run in the background with step-by-step progress.
- **Lineage:** each sandbox records where it came from and what happened to it (created,
  forked, rebased, checkpointed, restored, deleted); the dashboard shows its history and
  Home the family tree, both updated live. Templates are named by their stack, such as
  `node-22+python-3.13@2`.
- **Persistent home directory:** new sandboxes get a 4 GiB home disk that is kept across
  rebases and is part of forks, checkpoints and exports. Template toolchains moved to
  `/opt/mise`. Exports from v0.1 still import.
- **Git over the host's SSH agent:** forges can use your SSH agent instead of a stored key,
  with a hint to use a dedicated key and a warning when signing is slow.
- **Scoped secrets:** a secret can belong to an environment, a teammate or a single
  sandbox; the narrowest one wins.
- **Template editor:** the template spec editor has YAML highlighting, completion from the
  spec vocabulary, validation as you type and an example template.
- **Agent browser:** a teammate can open an ephemeral session that starts clean and is
  discarded when closed, next to its usual one. Clicks in the live view land where you
  click.
- **New chat** preselects the teammate or sandbox it was started from; a chat started in a
  workspace opens there.
- **End-to-end tests:** a Playwright suite against a fake runtime runs in CI and nightly.
- **Base image:** the image build fails if the mise download fails.

## v0.1.1 — 2026-10-12

- Mobile terminals have touch controls for Ctrl, Esc, Tab, arrows and the keyboard.
- Browser takeover accepts mobile text input, including composed text and paste, and offers
  touch keyboard controls.
- Teammate sandboxes can show their current browser in a resizable side panel, with a
  full-width view on small screens and a toggle to hide it without stopping the browser.
- Copy buttons work on the local HTTP development server, including when accessed over the LAN.
- Memory hooks load in both OpenCode V1 and V2, fixing the plugin error in upgraded VMs.
- Stopping a chat immediately after sending a message preserves prompt/cancel ordering.
- The browser has an address bar and guidance for a blank start page.
- Dev-server previews handle IPv6 loopback listeners and closed idle connections.
- Long network approval patterns stay inside their cards, and the guest agent's directory
  is traversable by the sandbox user.

## v0.1.0 — 2026-10-11

The first public release.

- **Sandboxes:** microVMs on microsandbox with persistent workspace and Docker disks, Docker
  inside, browser terminals (tmux) and port previews, disk checkpoints, suspend and resume,
  fork, rebase onto a new template, and export/import as a `.studio-sandbox` file.
- **Templates:** YAML specs (resources, Node/Python/Go versions, apt packages, a setup
  script) built into cached, content-addressed templates.
- **Environments:** isolated sets of rules, secrets, providers, teammates and memory, with a
  switcher in the UI.
- **Network gateway:** all sandbox TCP egress goes through Studio; `allow`, `proxy`,
  `caddy` and `deny` rules per environment, teammate or sandbox; unknown hosts are held
  until approved in the approvals inbox; per-environment TLS CA; connection log.
- **Secrets:** an encrypted vault on the host; guests see placeholders that the gateway
  substitutes only for bound hosts.
- **Teammates:** named agents with a role, soul, git identity and a harness (OpenCode,
  Claude Code or Codex) on Anthropic, OpenAI or OpenAI-compatible API keys. Subscription
  logins are not supported yet.
- **Chat mode:** chats with teammates over the Agent Client Protocol, with permission
  requests and questions, per-turn changes and undo, a file browser, an embedded preview,
  and a handover to the terminal and back. Onboarding asks for Chat or Terminal.
- **Memory:** per-teammate and shared memory with hybrid search on local embeddings,
  automatic recall and capture through harness hooks, consolidation and contradiction
  handling.
- **Browser broker:** a Chromium VM per teammate driven only by Studio, with approvals,
  redaction, credential fill, history and a live view with takeover.
- **Git review:** a virtual git remote; pushes are staged and reviewed before Studio pushes
  them upstream. GitHub, Forgejo/Gitea, HTTPS and SSH forges; pull request proposals on
  GitHub and Forgejo.
- **Packaging:** `studio doctor`, opt-in start at login and update check, `install.sh`,
  release builds for Linux (amd64, arm64), macOS (Apple Silicon) and Windows (amd64,
  preview) with checksums and build provenance attestations.
