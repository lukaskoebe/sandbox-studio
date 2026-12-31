---
title: Memory
description: Let a teammate recall project notes and propose shared facts across sessions.
---

Memory is scoped to an environment. Each teammate has its own memory, and teammates in that environment can also use shared memory. A computer needs a teammate to use memory.

Studio can recall relevant notes when a supported agent session starts or when you send a prompt. After a session, Studio extracts lasting facts from the conversation and keeps a short summary of it, so the teammate's next session knows what it did last and on which computer. Chats are read a few minutes after their last turn; terminal sessions send their conversation through harness hooks. Memory capture is best-effort; it does not block the agent session.

![The Memory page: its numbers above the index of pages and facts, beside an open project page](../../assets/screenshots/memory.jpg)

## Review memory in Studio

Open **Memory** under **Environment** in the sidebar for shared memory, which every teammate sees. Each teammate also keeps private memory: in its settings, under **Knowledge → Memory**, choose **Open Iris's memory**, or search for *Iris's memory* with ⌘K. Both show an index on the left and what you pick in it on the right, and the address names what is open, so a link opens it again:

- **To review**: conflicts to resolve, suggestions to accept or dismiss, and loose ends: pages that are linked but don't exist yet, pages nothing links to, and topics with several facts but no page. **Create page** starts the missing page.
- **This week**: pages updated and facts learned.
- **Sessions**: what memory gave each agent session and what it learned.
- **Pages**, by kind, and **Facts on no page**, by kind. A pin and **always in prompts** mark a core page, which loads into every session. Click a page to open it; the **⋯** on a row edits, promotes, retracts or deletes, and a page's **⋯** makes it a core page or stops loading it everywhere.

Type in the search box (or press `/`) to filter the index; press Enter to search memory the way an agent does, with the reason for each hit. **Tidy now** consolidates the memory right away; the **⋯** menu next to it has Export, Import, **Tidy history**, **Extraction cost** and **How memory works**. While nothing is remembered yet, the page has only **Teach a fact**.

Under **Knowledge → Memory** in a teammate's settings, **Learn from its chats** turns extraction from its sessions on or off, and **Tidy every night** tidies its memory after 3:00 and after 25 new facts. **Add a fact** and **Tidy now** are there too, and **Teach** in the box on its desk adds a fact without a thread.

- Teammate facts and pages are visible in that teammate's scope.
- A teammate can propose a fact for shared memory. The proposal waits on Home under **Needs you**; it becomes shared only after you approve it.
- If facts disagree, Studio records a conflict for you to resolve, on Home and with **Resolve…** under **To review**: **Keep A**, **Keep B**, **Keep both…**, or **Forget both** for two facts that no longer hold. Ignoring its card does not resolve the conflict. A newer state, such as a port or a version, replaces an older one without asking, and where work stands in a repository, such as the branch checked out, isn't remembered as a fact at all.
- A fact can hold only in a **Context**, such as one project. Search then finds it only for questions that name that context.
- **Suggestions** list what Studio's consolidation proposes but never applies on its own: **Promote** proposes a teammate fact that keeps coming back for shared memory, and **Make core** makes a page that sessions often need a core page. **Dismiss** drops a suggestion for good.
- Under its header, the **Memory** page shows its numbers in one line, leaving out those that are zero: what was used in prompts this week, how many facts a second model checked, which disagree with each other, open suggestions, and when it was last tidied.
- A page can link another with `[[slug]]`, such as `[[project/webshop]]` or `[[topic/deploys|the deploy steps]]`. An open page shows its links, the pages and facts that link to it (**Linked from**), and its timeline. A link to a page that doesn't exist yet reads "(no page yet)"; click it to create the page.
- **Export** downloads a scope's pages and facts as one Markdown file, and **Import** reads such a file back into the same scope. Pages and facts the scope already has are skipped.

A teammate's home shows what it learned between its threads, each with **Forget**.

## Memory inside a computer

Each computer of a teammate has a read-only folder of what the teammate's memory holds, in `~/memory` (for memory in the repository, see below):

- `index.md` lists the teammate's pages, then the shared ones.
- `pages/<slug>.md` is one page, with its facts, its timeline and what links to it. Links between pages are ordinary relative links, so `grep -r`, `cat` and an editor follow them.
- `facts.md` holds the facts no page records.
- `shared/` has the same for shared memory.

Studio rewrites the folder shortly after memory changes while the computer is connected. The agent knows it is there, and you can read it from a terminal too. To search, remember or correct, an agent runs `studio memory search`, `get`, `page`, `remember`, `share`, `correct` and `forget` (see [CLI](../cli/#inside-a-computer)). Facts that hold only in a context and text that looks like a credential are left out.

Agents write pages too: a teammate keeps its own pages up to date, and its changes to a shared page, or to a page you wrote, wait for your approval on Home.

## Memory in the repository

A teammate with a [Studio repository](../teammates-providers/#the-studio-repository) keeps its memory there, as markdown files it reads and edits with git: a page per topic in `memory/`, and `memory/inbox.md` for facts no page holds yet. Its computers find them at `~/studio/memory`, and `~/memory` points there.

Studio moves it by itself, for a new teammate at once and for one from before once after the update, when search finds as much in the files as in the database. Otherwise the memory stays in the database, and **Where it lives** says why. What you move back stays back.

To move it by hand, open the teammate's settings, then **Knowledge → Memory**. Under **Where it lives**, **Check the move** writes the memory out as files without saving them and searches both with queries made from the teammate's own facts. It shows how well each finds the right fact (recall@5 and MRR). When the files do as well, within a point, **Move memory into the repository** moves it. On a very busy machine the check gives up after 5 minutes and says so: try again later.

After the move:

- The **Memory** sheet works as before, and says where each page's file is. What you change there is a git commit by you. You can also edit a file in **Open the files**: **Edit**, then **Commit**. Studio checks it as it checks a push and says what to fix.
- What the teammate remembers with its tools is a commit by the teammate. What Studio learns from a chat, or changes when it tidies, is one commit by **Studio Memory** per run, so the history shows who taught it what.
- Shared memory stays where it is. The teammate gets a copy in `memory/shared/`, and its changes to shared memory still wait for your approval.

**Move back to the database** undoes it. Memory is then what it was at the move. What the teammate learned since stays in the files and their history.

## What leaves the host

Embeddings are generated locally. When automatic extraction or consolidation runs, Studio sends selected conversation text or facts to the utility model for the configured provider, using the host-side API key. The memory budget is shared across the environment and capped at $1 per day for priced models, or 200 calls per day for models without a known price. Choose **Extraction cost** in the **⋯** menu on the **Memory** page to see today's calls and cost, and which model extracts.

The real provider key is not sent to the guest or written in memory. Studio rejects extracted facts that contain credential-like values, but avoid including secrets in conversations in the first place.
