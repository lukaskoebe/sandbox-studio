---
title: Chat mode
description: Work with a teammate in a chat, approve its steps, undo its changes, and see its files and running app.
---

Chat mode lets you work with a teammate's agent like in a messenger instead of in its terminal app. The agent is the same one, with the same harness, model, and computer; Studio shows its work as messages, cards, and buttons. The terminal is always one click away.

## Chat or Terminal

You can work with an agent in two ways:

- **Chat** (recommended): write to your teammates like in a messenger, see what they do, and approve risky steps with a click.
- **Terminal**: run each agent's own command-line app on its computer, as a developer would.

A teammate's page has both side by side: its home or the open thread on the left, and its computer's screen, with the terminal, on the right. The thread's title in the top bar opens its options, among them continuing it in the agent's own interface on the terminal, so both stay one click away.

## What chats need

A chat talks to the teammate that owns a computer, so you need:

1. A provider: an Anthropic API key, an OpenAI API key, an OpenAI-compatible endpoint, or a signed-in Claude or ChatGPT subscription. See [Teammates and providers](../teammates-providers/).
2. A teammate that uses it.
3. A computer owned by that teammate, running.

A Claude subscription runs chats too: Studio runs Claude Code itself for the teammate, and its permission requests appear as cards like any other agent's. Studio's own tools (memory and tasks) don't ask.

## Start a chat

Open the teammate's page and write in the box at the bottom of its desk: what you send starts a thread on the computer named under the box, and the thread opens. A chat is a thread on its teammate's page. The box can also pick another of the teammate's computers, and the thread's model when the teammate offers more than its default. **+** next to the teammate in the sidebar, and **New thread with Iris** in ⌘K, open the same box. **New chat** on the Chats page, and in ⌘K, asks who should do it and opens that teammate's box. The chat starts with that first message, so there are no empty chats.

- **Enter** sends; **Shift+Enter** starts a new line.
- **↑** with the cursor at the very start of the box brings back the last message you sent in the thread, and pressed again the one before; **↓** at the very end goes forward and at last back to what you were typing, which is kept meanwhile. Anywhere else, or once you clicked or pressed another key, the arrows move the cursor through the text, so a message over several lines can be changed.
- Use the paperclip to attach files, up to 10 MiB per message in total, or paste them. A picture shows as a small thumbnail, in the box and in the sent message; click it to see it larger. Studio keeps a copy of each picture up to 8 MB that you send, so the chat still shows it after the computer is gone.
- Type **@** to mention a file of the computer's `/workspace`. The list ranks names that match first and marks the files Git reports changed. **↑** and **↓** choose, **Enter** adds the file, **Tab** goes into a folder, and `:20-28` after the name mentions those lines. In a Git repository the list has the files Git knows, without the ones it ignores; elsewhere it leaves out folders such as `node_modules`. The agent gets the message as you wrote it, with `@web/src/checkout/coupon.ts:20-28`, and a link to each file, and reads the files itself, so it sees them as they are. In the sent message each file is a link that opens it in **Files**.
- The same list offers your other chats under **Other chats**, those whose titles have what you typed, the latest first. Picked, a chat reads as `@"Rounding fix"` in the message, and the agent gets that chat's conversation with it: your messages and its agent's replies, each tool call as one line, and the end of a long one. It's told whose chat it is and on which computer, so it knows when that chat's files aren't on its own. A message mentions at most five chats, and in the sent message each is a link to it.
- While the teammate works, the box says **Steer Iris…** and **Stop** ends the current request. A message you send meanwhile goes to the teammate right away: it reads it at its next step, after the tool it's running, so you can steer it without stopping it. The message shows in the chat where the teammate took it. With **Alt+Enter**, or **Alt** and the send button, the message waits above the box instead and goes as soon as the teammate finishes. Messages wait in the order you sent them; **Edit** takes one back into the box, the **×** removes it. Waiting messages don't survive a restart of Studio.
- Scrolled up in a long chat, two buttons float over it: **↑** goes to your message before what you see, one further with each click, and **↓** back to the end.
- The agent may give the chat a title as it goes. **All chats**, beside **Earlier** on Home, lists every chat of the environment; the teammate's desk lists its own, grouped by what needs you.
- A thread says where it stands in one word everywhere: **working**, **needs you**, **in the terminal**, **done** or **ended**. On the desk, a dot marks a thread that has something you haven't seen yet, such as a finished reply or a chat that started while you were away, until you open it. What you have seen is remembered in this browser.

The chat shows the agent's replies, its plan as a checklist while it works, and the steps it takes in between: what it thinks, the tools it runs and what you allowed or answered. Under each finished request you see how many files it changed and, if the agent reports it, tokens, cost, and how full its memory is.

The steps between two of the agent's messages fold into one row, such as **Worked for 1m 52s · 14 steps**, with a chip for each file it edited (`total.ts +3 −2`) and how many steps failed:

- Choose the row to see the steps, one line each; choose a line to see its details, such as an edit's diff or a command's output. A command's details start with the whole command, wrapped to fit, so a long one reads on a phone too, with a button that copies it.
- A call to an [MCP server](../mcp-servers/) reads as the server and the tool, such as **Issue Tracker · create_issue**, also when the agent ran it as a `studio mcp` command on its own (a line that runs anything else too shows as that line); a watch reads **Watch · Issue Tracker · create_issue**. Its line opens to the arguments as a list, with **Raw** for them as sent.
- Choose a file's chip to open that file's changes on the **Changes** tab, once the request is done.
- While the agent works, the row is open and shows its newest step in full. It closes when the agent writes again, unless you opened or closed it yourself.
- A question or permission that waits for you, and a failed step that ended the request, stay outside the row. While a permission waits, the step it asks about is its card, and the row says how long the agent worked so far.

To see every step as its own card, as before, turn on **Show every step** in **Settings → General**. It applies to everyone using this Studio.

## Approve steps

When the agent wants to do something that needs your permission, a card appears in the chat: the step, such as **Run make test**, what it asks and for how long (**asks before running · 0:12**), what **Allow once** would run, and **Allow once**, **Deny once**, and **Ignore**. The top bar shows **needs you** beside the thread's title meanwhile. The same request also shows on Home under **Needs you**, and in the **needs you** list at the right of the top bar on Studio's other pages, with **Allow** and **Deny**, so you can answer from any page.

- **Don't ask again for this** appears when the agent offers to remember the decision; ticked, the buttons say **Always allow** and **Always deny**.
- **Ignore** says no without an answer; the agent stops waiting.

Network requests to hosts without a rule still go through [network approvals](../network/), as in a terminal session.

## Answer questions

Sometimes the agent asks you something, such as which option to pick. The question appears as a short form in the chat, with each option's name and what it means. Fill it in and choose **Send answer**, or choose **Skip this question**. Where a question offers a field for your own answer, type it there instead of picking an option. Claude's questions come the same way, and Claude goes on with your answers. If an agent asks a question Studio can't show, the chat says so and the agent is told the question was cancelled; you can answer it in your next message.

## Reports for Studio's developers

When something in Studio or a computer confuses or misleads your teammate, such as an instruction that doesn't hold or an error that names the wrong cause, it can offer you a report for Sandbox Studio's developers. The report waits on Home under **Needs you**, and your teammate goes on with its work meanwhile.

- Studio takes out what it finds that could tell who you are: your computers', teammates' and repositories' names, hosts, email and IP addresses, your user name in paths, and keys. The card says how many it took out.
- Read the title and text, and change them if you like. **Open on GitHub…** opens a new issue on Sandbox Studio's GitHub repository with them filled in, in your browser; you send it there under your own GitHub account, or close the tab. The issue is public.
- **Don't send** drops the report. Nothing is sent unless you send it on GitHub.

## Background work

A thread whose reply is done while something it started still runs reads **in the background** in the sidebar, with a ring in the working colour.

Your teammate starts a dev server, a watcher or anything else that must keep running after its reply as a **job**: Studio runs it in the computer apart from the agent, keeps its output, and shows it to you. While something runs, a line above the message box says so, such as **2 running in the background**; choose **Show** to see what:

- A job shows its name, its command, since when it runs and its port. **Logs** shows what it printed, as it prints it, and **Stop** ends it, with everything it started.
- Claude Code's own background tasks, such as a sub-agent or a command it moved to the background, show too, marked **Claude Code's**, with what they run. **Output** shows what a command printed so far, or a sub-agent's messages and the tools it used, as it goes. Claude Code runs them, so they have no **Stop** of their own, and they end with the agent.
- **End background work** shuts the agent down while it isn't working, which ends Claude Code's tasks and frees its place on the computer; **Stop** next to the message box does nothing then. Jobs keep running. Your next message starts the agent again.
- **All on** followed by the computer's name opens its **Details**, which list every job of the computer.

When a job exits by itself, Studio tells your teammate in the chat, with the exit code and its last lines, and it carries on; you see that message on your side, marked as Studio's. While your teammate works, the message waits above the message box until it is done, unless it asked to hear at once, as for a build it waits for; **Send now** beside it passes it on right away, as it does for a message of yours that waits. A job you or your teammate stopped, or whose computer stopped, leaves a short line in the chat with **Logs**; one whose computer stopped without you or Studio stopping it, as when the machine ran out of memory, says it ended because its computer stopped unexpectedly. A job started from a terminal, or whose chat is gone, shows on Home instead, until you choose **Seen**. A job can start again by itself when it fails, or whenever it ends: ask your teammate for one that restarts (`studio job start --restart always`). It then starts again after a second, then two, four and so on, five times in a row unless your teammate says otherwise, and with the computer after that was off. The list says so, such as **restarts on failure, 2 of 5**. Your teammate only gets a message once Studio stops trying. **Stop** ends it for good, also while the computer is off.

## Reminders

Your teammate can set itself a reminder in a chat, such as to look at a deploy again in 20 minutes. At that time Studio writes the note into the same chat as its own message, not yours, and starts the computer if it is off; your teammate carries on from there. A chat can hold several reminders, up to 20, each at most 7 days ahead, so a teammate can promise one thing for Wednesday and another for Saturday in the same chat; reminders due at the same time come in one message.

While any are set, they are listed above the message box, each with its time, its note and **Cancel**. The computer's **Details** list them under **Reminders**, and **Activity** keeps it. Reminders count toward the teammate's [turns of the day](../teammates-providers/#turns-of-the-day).

## Next steps

A teammate you let work [on its own](../teammates-providers/#on-its-own) can name the next step of a chat. It shows on your side of the chat, as a message your teammate wrote: **Next step it set itself** when Studio started it, **Next step you applied** when you did.

## Context and compacting

Once your teammate has answered, a small ring beside the message box shows how full its context is: how much of this thread it keeps in mind. When the context runs full, your teammate summarizes the conversation on its own to make room. To choose when, select the ring and **Compact now**; this sends `/compact` to the agent, which summarizes the thread so far. Compacting waits while your teammate works.

## Pictures from your teammate

A teammate can show you a picture in its message, such as a screenshot of a page it changed. It writes the picture's path on its computer into the message as `![what it shows](/path/to/picture.png)`, and the chat shows the picture with those words under it; select it to see it larger. Teammates know how; to have one always show you its changes to a UI, say so in its **Instructions**, for example: "After you change the UI, take a screenshot with `studio browser screenshot` and show it in your message."

- Studio copies the picture once the message is written, so it stays when the file changes or the computer stops or is removed. The copies go with the chat.
- Right-click a picture for **Copy image**, which copies the picture itself to paste into another app or a message, and **Download**; shown large, it has **Copy** and **Download** too.
- PNG, JPEG, GIF, and WebP pictures up to 8 MiB are shown. Otherwise the chat says why in place of the picture, for example that the file isn't there or that the computer wasn't running; start the computer and choose **Try again**.
- A computer that was already running when Studio was updated sends pictures only up to 180 KB; restart it for larger ones.
- A picture on the web stays a link: loading it would tell its server who reads the chat.
- The [terminal UI](../tui/) names a picture and its path instead.

## Files your teammate names

A Markdown file your teammate names in its message, such as `docs/plan.md` or `/workspace/app/NOTES.md`, is a link: select it to open the file in **Files**, beside the chat. A path that isn't in `/workspace` itself, as when the teammate names a file from inside a repository there, opens the workspace file whose path ends in it.

## Links to places in Studio

Your teammate can point you at a place in Studio, such as the network rules for a host, an MCP server, a computer's Files or a teammate's settings. Such a link shows as a small button labelled with where it goes, such as **Network · github.com**, whatever words your teammate wrote around it. Select it to open that page; a link only opens a page and never changes anything.

## Undo a change

Each finished request that changed files shows **Changed N files** and **Undo** below it. Undo puts the files in the computer's `/workspace` back to how they were before that message.

- **Undo also undoes every later change.** The confirmation says so, for example "Undo this and 2 later changes?".
- Undone messages stay in the chat, dimmed, with a "Changes undone" note.
- Your teammate is told about the undo with your next message, so it knows its earlier edits are gone.
- Undo is available when the teammate isn't working and the chat isn't open in the terminal.

What undo doesn't touch:

- Git history (`.git` folders) and files Git ignores, such as installed packages and build output.
- Files over 16 MiB.
- Anything outside `/workspace`, such as installed system packages or Docker data. For that, use [checkpoints](../checkpoints/).

Studio keeps undo for the newest 50 requests of a chat; older ones lose their Undo button. To keep the snapshots small, it also drops the oldest ones when a computer's snapshots reach 2 GiB or a quarter of its home disk, or when the home disk runs low: agents keep their sessions there, and stop when it is full. A request with no room for its snapshot can't be undone.

## Changes, Files, and Preview

The screen beside a thread shows the computer at a glance: **Changes** has what changed, **Files** its files, **Preview** what it serves, and **Details** the computer itself. The layout switch at the right of the top bar picks **Chat only**, **Both** or **Computer only**; the folded screen is a strip of tab icons, and a tab opens it beside the chat. On small screens the switch has the two alone, and a tab opens over the conversation.

- **Changes:** what the computer's repositories have staged, not staged and untracked, the pushes waiting for you and those of the last day, and, under **This thread**, the files each of the thread's requests created, changed, or deleted, with the lines added and removed. Pick a request at the top of This thread, or choose **Changed N files** under a message. Expand a file to see its changes. The changes compare the files before and after that request, so they stay accurate after later edits. Lines are highlighted by the file's language. Very long changes are cut, and non-text files are only listed. Once a request can no longer be undone, its list of files remains but the line-by-line details are gone.
- **Files:** the computer's files: `/workspace`, `/tmp`, the whole computer, or any path from **Go to a path…**. Open folders, view text files with line numbers and highlighted by their language, and see PNG, JPEG, GIF, and WebP images. Each folder and file you open is a step in the browser's history, so Back (Alt+← or the mouse's back button) returns to the one before, and the address links to the file in view. Files over 1 MiB, other file types, and files the agent can't read are listed but not shown. Files changed by the request selected in Changes are marked. Folders show at most 1,000 items. **@** at the top of a file mentions it in the chat beside it, or the lines selected in it, and **Download** saves it. Drop files on it, or use the upload button, to put them into the folder shown. To change a file, ask your teammate, so undo stays accurate.
- **Preview:** the website or app running on the computer, while **Previews** is on under **Settings → General**. Its bar has Back, Forward and Reload, a path to type after the port, **Reload fresh**, and **Close preview** (×), which stops the program on the port. When the teammate starts a server, its port appears here within a few seconds; pick the port if there are several. The preview reloads when a request finishes. Some apps refuse to be shown inside another page, and some browsers block the login it needs; if the preview stays blank or shows an error, choose **Open in new tab**. Previews only work on the machine running Studio. See also [Open a preview](../sandboxes/#open-a-preview).

## Open in the terminal and back

Choose **Continue in the terminal** in the menu of the thread's title in the top bar to continue the same conversation in the agent's own terminal app. Studio opens that terminal on the computer's screen, and the agent keeps the conversation so far.

While the chat is in the terminal, it is read-only and shows **Back to chat**. Choose it to end the terminal app and continue in the chat; what happened in the terminal shows up in the chat, marked "Continued in the terminal". Exiting the terminal app yourself doesn't bring the chat back. Continue in the terminal is available when the teammate isn't working.

Requests made in the terminal have no Undo or Changes of their own. Undoing an earlier chat message still puts back everything after it, including what happened in the terminal.

## When a chat ends

If the agent can't pick a conversation back up, for example because the computer was rebased and its home folder was replaced, the chat ends. An ended chat is read-only and offers **Start a new chat**.

**Delete thread…** in the menu of the thread's title in the top bar removes the conversation. What the agent changed on the computer stays.

## Rename a thread

A thread is named after its first message, and the agent may give it a better name as it works. To name it yourself, choose **Rename…** in the menu of its title in the top bar, or right-click it in the sidebar or on the teammate's desk. A name you give stays: the agent no longer changes it. The right-click menu also copies the thread's link, continues it in the terminal, and deletes it.
