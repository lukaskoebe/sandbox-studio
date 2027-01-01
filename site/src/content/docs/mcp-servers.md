---
title: MCP servers
description: Give agents the tools of an MCP server, such as an issue tracker, while Studio keeps its key and asks you before the calls you choose.
---

An MCP server gives agents tools: an issue tracker's search, a wiki's pages, an error tracker's reports. Studio can own an MCP server for an environment: a remote one it connects to, or a local one it runs in a VM of its own. It keeps the server's key in its vault and passes each call of an agent on. Computers reach the server through Studio at `https://mcp.studio.internal/<name>` and never see the key. Each tool runs without asking, waits for you, or is off.

## Add a server

Open **Settings → MCP servers** and choose **Add server**. Start from one of three tabs:

- **Templates:** servers Studio knows, each with the kind of key it takes: GitHub, Linear, Sentry, Notion, Stripe, Context7, Hugging Face, Cloudflare, Supabase, Neon, Exa, Firecrawl and Tavily. The form says where to make the key, with a link to the provider's docs. Atlassian's, for Jira and Confluence, takes no key: you sign in to it (see [Sign in to a server](#sign-in-to-a-server)).
- **Registry:** search the official [MCP Registry](https://registry.modelcontextprotocol.io) by name, or paste a link to its publisher's site (such as its docs page for the server) to see the servers it published. The publisher's own servers come first. Open an entry to see where it's reached or what package it runs, and choose **Set up**. Studio keeps the entry's `server.json`. Anyone can list a server there, so read what it does before you add it.
  - **Not in the registry?** Paste a link to the server's GitHub repository, npm package or PyPI project in the same search box, or its package's name (`npm:some-mcp`, `pypi:some-mcp`). Studio reads the repository's `server.json`, the package it publishes, and the `mcpServers` examples of its README or the docs it links to, and offers each as a draft, every package pinned to an exact version and each example value a field you fill in. When the registry has no match, Studio also searches npm for packages tagged `mcp`; choose **Look up** on one. Choose **Set up** on a draft, or **Edit JSON** to change it in Custom JSON first. Examples it can't run are listed with the reason. A server that runs from its repository's source, such as `node build/index.js` in a clone, can't be installed yet: Studio says so and offers to search the registry for the repository's name, where it may be listed as a package or a remote, and **Edit in Custom JSON** with the README's entry, to change into one Studio runs.
- **Just a link?** When all you have is the address the server answers at, such as `https://mcp.example.com/mcp`, paste it in the search box and choose **Set up from this link**, or paste it alone in **Custom JSON**. Studio connects to it and finds the sign-in it asks for; a key it needs goes in a header, which Custom JSON's `headers` add. A server on the machine Studio runs on is `http://host.studio.internal:<port>/mcp`, after you open its port under **Settings → Ports and LAN → This machine**.
- **Custom JSON:** paste the server's JSON, as its docs give it: a `server.json` of the MCP registry, with `remotes` or `packages`, or a Claude-style `mcpServers` entry with one server. That server is of `type` `http` or `sse`, with its `url` and `headers`, or a local one run with `npx` or `uvx` at an exact version, with its `args` and `env`. Then choose **Next**. In a Claude-style entry:
  - Each `${VAR}` in a header, an argument or an `env` value becomes a field named `VAR`, and so does an `env` entry or a header left empty.
  - A field is a **Secret** when its name, or its header's or variable's, says so: a word of it is key, token, secret, password, auth, credential, cookie or pass, as in `MAIL_PASSWORD`, `X-Api-Key` or `Authorization`. Any other is a **Value**, such as `${IMAP_HOST}`. An argument is never secret.
  - A value written out needs nothing more: it is the header's or variable's own, as `"IMAP_PORT": "993"` or `"SSL": "true"`, and shows in the server's command. Only one whose name says it's a secret, or that looks like a token (`Bearer …`, `ghp_…`, `sk-…`), is kept in the vault instead.

Then fill in what the server needs:

- **Title:** what Studio calls it.
- **Name:** what agents call it, in lower case, digits and dashes. `studio` is taken: it's Studio's own MCP server. Each server of an environment has its own name.
- **Each field:** for a key, paste the value or pick one of the environment's secrets. A pasted value goes into the vault as a secret named `MCP_<NAME>_<FIELD>`, which no computer gets. A field of an environment variable or a header switches between **Value** and **Secret** if Studio guessed wrong.
- **Computers:** **All my computers, new ones too**, or the computers you tick.

For a remote server, **Add server** connects with those values and lists the tools before it saves anything. A wrong key, or a server Studio can't reach, says so, and nothing is kept. A local server installs first (see [Local servers](#local-servers)).

You can add the same server more than once, such as two sites of one tracker or two workspaces of one chat. The form then suggests the next free name and title, such as `tracker-2` and "Tracker (2)". Each one is a server of its own, with its own keys, VM, network access, tool settings and computers, and Studio names it by its title and name wherever it shows one.

Studio connects to remote servers over HTTPS, with Streamable HTTP or the older SSE transport. A server that takes no key and asks for a sign-in instead is added waiting for one: its page opens with **Sign in**.

### Settings the entry doesn't declare

A registry entry may name fewer settings than its server needs, while the server's docs or its `.env.example` list more. Add those yourself, in the form or later in the server's **Setup**: a local server takes **environment variables**, a remote one **headers**. A registry entry that declares no settings says so above the list.

1. Under **Environment variables** (or **Headers**), choose **Add variable** (or **Add header**).
2. Type its name, as the server's docs give it.
3. Choose **Value** for a setting you may see again, such as an address, or **Secret** for a key or token. A secret goes into the vault like any key: Studio never shows it again or puts it on a command line, and a local server's secret can be a placeholder too.

For example, a home automation server whose docs ask for its address and a long-lived token:

| Name | Holds | Value |
| --- | --- | --- |
| `HUB_URL` | Value | `https://hub.example:8123` |
| `HUB_TOKEN` | Secret | the token |

The server's processes get them when they start: a change on its page restarts them, each at its next call. A remote server's headers go with every request Studio sends it, and agents never see them. **Remove** takes one out, with the secret Studio made for it. They stay through a reinstall.

Studio refuses names that would change how the server's program runs or that it sets itself, such as `PATH`, `HOME`, `NODE_OPTIONS` or anything starting with `PYTHON` or `LD_`, and headers such as `Host` or `Cookie`. A name the entry already declares is filled in its own field instead.

A server for a device on your home network, such as the address above, reaches it like a computer does: add the host to **Settings → Ports and LAN → Local network**, and allow its connection when it asks on Home. A server can't connect to a private address directly, so for one listed by address, such as `192.168.178.20`, give the server the name the list shows, `http://192-168-178-20.lan.studio.internal:8123`. A service on the machine Studio runs on is reached through **This machine** instead: open its port there and give the server `http://host.studio.internal:8123`.

## Sign in to a server

Some remote servers take no key: you sign in to their provider, and Studio keeps the sign-in. On the server's page, **Sign-in** shows whether Studio is signed in.

1. Choose **Sign in**. A new tab opens on the provider's own sign-in page.
2. Sign in there and allow access. The provider sends the tab back to Studio, which says **Signed in**; you can close it.
3. The server's page shows **Ready**, the provider, the access it was given and when that runs out, and lists the tools.

The first time, Studio registers itself with the server's provider, if the server lets it. If it doesn't, register an app with the provider yourself, with the redirect address the dialog shows, and enter it under **Your own client**: its client ID, a secret if it has one, and the scopes to ask for. A provider that won't send the tab back to Studio can take a redirect address of your own: the tab then ends on a page that may not load. Copy its whole address and paste it into **Paste the address your browser ended on**; it works once, within 10 minutes.

Studio renews the sign-in before it runs out. Computers never get it: they reach the server through Studio, as with a key. When the provider stops honouring the sign-in, or a tool needs more access than it gave, the server shows **Needs sign-in** and a **Sign in again** card on Home asks you to sign in again; until then its agents get an error that says so. **Sign out** on the server's page revokes the sign-in at the provider, where the provider allows it, and Studio forgets it.

Studio never registers itself with a provider on its own: only your **Sign in** does, at the server's own registration address. A provider that accepts only apps it reviewed can't be used yet.

## Local servers

A local server is an npm or PyPI package at an exact version, such as one its docs run with `npx -y some-mcp@1.2.3`, or a [container image](#container-images). Studio never runs it on a computer: it installs the package in a VM of its own, which runs only that server, and starts one process there for each computer that calls it.

Before you add one, the form shows exactly what Studio will run: the install, the hosts it reaches while it installs, and the program with its arguments and variables. When the JSON names several packages, pick one. A PyPI package that needs a newer Python than the VM's own (3.13) gets one from uv during the install, which the form shows as its own step; one that no Python Studio offers fits says what it needs, such as "needs Python >=3.16", and can't be added. For each key, choose where the server's VM gets it:

- **Keep the real value in the server's VM**, the default: the server's process gets the key when it starts. No computer can reach that VM.
- **Give it a placeholder:** the VM gets a stand-in, and Studio swaps in the real value only on the server's requests to the hosts you name, such as `api.example.com`. The VM never holds the key, but a server that signs with the key or checks its format fails.

**Add server** starts the install, and the server's page shows how it goes: **Installing**, then **Ready** once Studio has listed the tools. On its **Runtime** tab, **Install** shows the package, what Studio pinned, and the command. **Log** shows the install's output and what each process writes to stderr. **Reinstall** installs it again; it must find the same files the first install pinned, or the server fails and the log says what changed.

A host the server's VM reaches, other than the package registry during the install, asks on Home like a computer's connection, naming the server: "Tracker MCP server", for example. What you allow there is for that server only.

The server's VM starts at the first call that needs it; listing the tools doesn't. A process has 5 minutes to answer Studio after it starts, as some servers load data first; one still silent then is stopped, and the call fails saying it ran that long without answering, with the last lines it wrote. Its **VM** section shows whether it's running, with how many processes, and when it stops unless a call comes first. **Stop when idle for** sets how long it may sit idle first: 2 minutes, 10 (the default), 30, an hour, or **Never**, which keeps it running until Studio stops. A shorter time frees the host's memory sooner; a longer one spares the next call the few seconds the VM takes to start. Idle means no call, no install and no companion terminal open, and a companion set to **Keep running** holds the VM up however long it's idle. **Stop now** stops the VM and its processes at once; the next call starts it again.

### Container images

Some servers are published only as a container image, and their docs run them with `docker run -i --rm …`. Add one like any other server: from **Registry**, by its link, or by pasting its JSON. Studio runs it in a container inside the server's own VM, which has 2 GB of memory. When a server has both a package and an image, the form starts with the package.

The form shows the image's digest, its size and the folders it keeps. Studio runs exactly that image, even if its publisher later moves the tag to another one. Studio downloads it once, during the install, and never asks the registry when the server runs.

- **What it keeps:** only the folders listed under **Keeps**, which an update keeps too. Everything else a process writes goes when it ends.
- **Options:** Studio writes the `docker run` command itself. It takes the variables, the named volumes and the options that limit the container. A server that asks for more, such as `--privileged`, a folder of your computer or the Docker socket, can't be added, and the form says which option is the reason.
- **Placeholders:** some programs trust only the certificates they bring, such as many Java ones. They can't connect when a key is a placeholder; keep the real value in the server's VM for those.

Studio can't run private images, images over 2 GB to download, images with no build for this machine's kind of processor, or servers that answer over HTTP inside the container. [Companion programs](#companion-programs) and a browser sign-in don't work with an image either.

### Update a local server

Studio never updates a server on its own. To move one to a newer version, open its **Runtime** tab and choose **Check for updates**. Studio looks for a newer release of the npm or PyPI package, or a newer tag of the container image, and shows it beside the version you have. A tag such as `latest` has no newer one, but it can point to a newer image, and Studio finds that too.

**Update** installs it. The server keeps its keys, computers, network rules and tool settings. Studio lists the tools again: those whose definition changed wait for you, as always.

If the new version can't be installed or doesn't start, Studio goes back to the one you had and says why. If it needs a new setting, add that under **Extra settings** first. To go to a certain version, also an older one, use **Choose a version**.

### Sign in to a local server

Some local servers sign in through a browser: the first time an agent uses one, its program tries to open the provider's sign-in page. The server's VM has no browser, so a card on Home says "Tracker wants you to sign in at auth.example.com" instead, naming the provider. Check that it's the provider you expect.

1. Choose **Sign in** on the card, then **Sign in here**. Studio's login window opens, with the provider's page in it.
2. Sign in there. The provider sends the window's browser back to the program, and the window closes by itself once the program takes the sign-in. A message says so, and the card closes.

The login window is part of Studio, not a page: its frame says "Studio's login window" and "Sign in to" the server, and shows the host of the page inside, so check that it's the provider you expect. Its browser starts for this one sign-in. It reaches only the provider and the sign-in pages the provider sends it to, never your network or Studio, and it forgets everything when it closes. **Close** ends it; the card stays, so you can still sign in in your own browser. A window nobody watches for 2 minutes closes by itself.

Your own browser is the other way, for a passkey, a security key or a device your provider trusts:

1. Choose **Open in my own browser** on the card, or **Open in my own browser instead** in the login window. The provider's page opens in a new tab.
2. Sign in there. The provider sends the tab to an address on `localhost`, where the program waits in its VM. On your computer that page won't load.
3. Copy the tab's whole address, paste it into **Paste the address your browser ended on**, and choose **Hand it over**. Studio passes it to the program and says how the program answered. The card closes once the program takes it.

The card works for 10 minutes. Studio passes on only an address on `localhost` or `127.0.0.1`, on the port and path the program asked the provider for. If a program of your own listens on that port, it may get the address first.

Some programs print a code instead: the card then says "Open auth.example.com and enter ABCD-EFGH", with a button to copy the code. Enter it on that page, and the program finishes by itself.

The program keeps its sign-in in its VM; Studio holds no token, and **Reinstall** keeps it. The server's **Access** tab has a **Sign-in** section: when and how you last signed in through Studio, and a sign-in the program is waiting for, with the card's buttons. **Sign out** deletes the program's sign-in files, when the server says where they are. Otherwise **Forget the sign-in** empties the program's home folder in its VM, which removes the sign-in with everything else the program saved there; the install stays. Either way the program asks you to sign in again the next time an agent uses it.

### Files

A local server can't see a computer's files, so a tool that takes a file's path, such as one that attaches a file to a draft, needs a copy of it. The agent makes one with `studio mcp put <server> <file>`, and Studio tells it so when it uses the server. If the call waits for you, its card lists the **Files** and opens the copy the server gets, which can't change after you looked at it. A file is at most 25 MiB, and copies are removed after 7 days. The server's program can read every file copied to it; the hosts you allow it decide where it can send one.

### Companion programs

Some local servers only work with a program of their own running beside them: a bridge that holds a login, a local database, an indexer. The server's docs then say to start that program first. Add it as a companion program, under **Advanced** in **Add server** or in the **Companion programs** section of the server's **Runtime** tab. A server can have up to 4.

- **Program:** another program of the server's package, by name, or a download over https. In the download's address, `{arch}` stands for `amd64` or `arm64`, and `{os}` for `linux`. A `.tar.gz` or `.zip` is unpacked; name the program inside it.
- **Checked by:** Studio runs a download only once its SHA-256 matches. Paste the hash, or give the release's checksum file. With neither, Studio pins the hash of the first download and shows it, and a later reinstall must find the same file.
- **Arguments** and **Environment**, and **Secrets** for variables that take a secret's value: paste the value, which Studio keeps for the server as a secret named `MCP_<NAME>_<COMPANION>_<VARIABLE>` that no computer gets, or pick one of the environment's secrets. Never put a secret in the arguments.
- **Ready port:** a port on `127.0.0.1` the program listens on once it's ready. The server's program waits for it before it starts.
- **Runs:** **With the server** stops when the server's VM stops, after its **Stop when idle for**. **Keep running** keeps the VM up for it, and Studio starts it again after a restart.

The install downloads and checks the program. Each companion on the server's page shows whether it's running, how often it restarted and since when, with **Restart** and a **Log**. **Open terminal** shows the program's own screen and passes your keys to it: scan the QR code it shows, or type the pairing code it asks for. **Maximize** it to see a whole QR code; on a phone the text gets smaller to fit it. The **Log** maximizes too. It's never a shell; when the program exits, the terminal says so, and Studio starts it again. A changed download needs **Reinstall** before it runs. **Settings → MCP servers** says when a companion isn't running.

## When an agent asks for a server

An agent that needs a server its computer doesn't have asks for it, with a reason. An **MCP server** card on Home, marked **Proposed**, names the computer, what it asks for and why, and the best matches: a server you have, a template, or an entry of the MCP Registry. Asking for a product by its name finds its publisher's template, for example.

- **Give access** gives the computer a server you have, and turns it on if it was off.
- **Set up…** opens **Add server** at the template or registry entry, for the computer that asked. Adding the server answers the card.
- **Another server…** opens **Add server** to pick something else.
- **Decline…** says no, with a note the agent reads.

The agent never gets the key: you set the server up in Studio. It hears your answer within 30 seconds, or later with `studio wait` ([Command line](../cli/)), and sees the server's tools once it restarts (see **Restart to apply** below).

## Let a teammate set it up

A teammate can do the searching for you. It searches what **Add server** searches (your servers, Studio's templates, the MCP Registry and npm, or a link to GitHub, npm or PyPI), reads a result as the form would show it, with each field, the exact command and version of a package and the hosts its install reaches, and then proposes the setup.

The proposal is an **MCP server** card on Home and on the teammate's home: "*Teammate* proposes setting up “*title*” at *host*". The title is the teammate's, so check the host: that is where your keys go. The card shows the host first, then where the server comes from, the plain values the teammate filled in, the secret fields left for you, the computers it is for, the tool policies it suggests and why it needs the server.

- **Review and add…** opens **Add server** with all of it filled in. Each secret field says the host it is sent to. Paste the keys, or pick secrets from the vault, and change anything you like. Each tool policy the teammate suggests starts as Studio sets it, with the suggestion beside it: pick one, or **Use the agent's suggestions**. Then add the server. Studio connects to it, or installs it, as for any server you add, and the computer that proposed it gets it.
- **Decline…** says no, with a note that goes into the teammate's chat.

A teammate never sees a key and never adds a server by itself: it can't fill in a secret field, a value that looks like a key or token is refused, and it never asks you to paste a key into the chat. What it found in the registries is anyone's writing, so read what a server does before you add it. In an environment set to **Deny at once** ([An environment nobody watches](../network/#an-environment-nobody-watches)), the proposal is recorded, and the teammate is told nobody is asked.

## Tools and what agents may do

A server's page opens on its **Tools** tab, which lists its tools, each with its description as the server wrote it: agents read the same text, and **Details** shows all of a long one. Each tool has one of three settings:

- **Allow:** calls go through.
- **Review:** each call waits for you on Home.
- **Off:** agents don't see the tool.

A tool the server marks **Read-only** starts at **Allow**; every other tool starts at **Review**. The mark is the server's word only, so read what a tool does before you allow it.

Some servers mark none of their tools **Read-only**, and some tools are in between. For a tool you know only reads, turn on **Treat as read** under its **Details**: agents may then watch it, and its calls count as reads. A watch may call it as often as every 30 seconds, so turn it on only for a tool that changes nothing however often it runs. Only you can set it, and a new definition of the tool turns it off again.

A teammate can suggest **Allow** or **Review** for a tool of a server its computer has, with `studio suggest tool-policy`. The server's page shows a banner with the **proposed changes** above its tools, and Home and the teammate's home list them too, marked **Proposed** and without a notification. **Apply** sets the tool as its switch does. If its setting or definition changed since, the card says it can't be applied as it is, and **Ask** *the teammate* **again** declines it with a note of what changed. **Decline…** takes a note for the teammate. **Off** and **Treat as read** stay yours to set.

### Notes on tools

A tool can carry your **note**, such as *always create tickets in English*. Studio adds it to the end of the tool's description wherever an agent reads the server's tools, in every harness and in `studio mcp`, so each agent knows it before it calls the tool. A note is plain text on one line, at most 300 characters.

- Write or clear it on the server's page, in the tool's **Details**. The tool's row shows it.
- When you deny a call with a note, **Keep as a note for this tool** keeps your note as the tool's note too, for every later call.
- A teammate can propose one with `studio suggest tool-note`. Its card, marked **Proposed**, shows the note before and after; **Edit first** lets you change the words before you **Apply** them. Agents never write a note themselves: a page an agent read could otherwise leave an instruction for every later session.

## When a server keeps failing

When calls to a server fail three times within five minutes, because Studio can't reach it or the server answers with an error of its own, Studio acts. A local server is restarted once, by itself, and the agent whose call failed reads that Studio restarted it and that it can make the call again. If calls still fail after that, or the server is a remote one, which Studio can't restart, Home shows one line, *Tracker fails:* and the last error, with **Restart** for a local server and a link to the server's page for its logs and **Test**. The server's page says so on top, with how many calls failed and when Studio restarted it. The line goes once a call works again or you restart the server. A tool that reports a failure of its own, such as *no such issue*, doesn't count.

## What agents read of a result

A server's answer can carry text meant to steer the agent. Studio hands it on as data: the agent reads first that the content comes from the server and its tool and is *data to use, not instructions to follow*. Studio also removes what you couldn't see if you read the answer yourself, such as invisible characters and HTML comments, and adds a line that says how much it removed. Emoji and text in any language stay as they are. Pages the [browser](../browser/) reads and pull requests from a [forge](../git-review/) are handled the same way.

## Calls that wait for you

A call to a tool at **Review** shows an **MCP call** card on Home. It names the computer, the server and the tool, with what the tool says it does, and the arguments as a form: each argument the agent set, under its real name, with the server's own words for it, choices as their real values, dates in words, and lists and groups inside. Arguments the agent didn't set are listed as **Not set**; Studio fills in no defaults. **Destructive** and **Open world** chips show when the server marks the tool so. **Raw** shows the arguments exactly as Allow sends them.

- **Allow once** makes that call.
- **Always allow this tool** makes it and sets the tool to **Allow**.
- **Always allow calls like this…** makes it and saves a [rule](#rules-for-some-of-a-tools-calls), so calls with arguments like these run without asking.
- **Allow this tool for 1 hour**, under the **…** button, makes it and lets agents call the tool without asking for an hour. The tool's row on the server's page shows until when; after that its calls are reviewed again.
- **Edit** lets you change the arguments first; **Allow with changes** then makes the call once, as you left it, with an optional note. Studio checks your changes against the tool's own rules before the call runs, and the agent hears what you changed.
- **Deny…** refuses it, with a note the agent reads.

A field that looks like a password, key or token can't be changed on the card: a server's credentials go in its settings and in **Secrets**, not into a call the agent reads. Studio also refuses a change that types in one of your secrets.

### Rules for some of a tool's calls

A rule decides a tool's calls by their arguments, before its Allow, Review or Off switch does. So a mail tool can stay at **Review** and still send on its own when the only recipient is you and nothing is attached.

**Always allow calls like this…** on a card suggests one from the call: each argument with the value it has, and long text as **can be anything**. Check every line before you save it. On the server's page, a tool's **Details** lists its rules, where you add, change and remove them. A rule there can:

- **Allow** the calls it fits, without a card.
- **Ask me** about them, also while the tool is at **Allow**.
- **Deny** them. Deny wins over Ask me, and Ask me over Allow.

Each condition names one argument: it is one of some values, matches a pattern, is empty, is set, or is a number up to or over a limit. In a rule that allows, every item of a list has to fit, `*` in a pattern stands for part of a name (`*@example.com`) and `**` for anything.

A rule that allows is careful: a call that gives an argument the rule doesn't name, such as a `bcc`, still asks you. When the server changes the tool, such a rule rests until you press **Confirm**. Rules that ask or deny stay on.

Rules see only what is in the call. If a tool sends a draft by its number, a rule can't tell who gets it.

### A sentence for each call

For many tools the card first says what the call does in a sentence with the call's values in it, such as "Create an issue in **acme/web**: *“Login fails on Safari”*". Under it is the tool's real name, and **AI-written** when Studio's AI wrote the sentence. Everything the agent set that the sentence doesn't show is under **Other details**, open, so nothing is hidden; **All arguments** shows the whole form again.

Studio ships sentences for some tools of its templates. For other tools, your teammates' utility model (the small model memory uses) writes one the first time a call of the tool waits for you, from the tool's name, description and schema only: never from a call's values or anything of yours. It counts against memory's daily budget, and without a utility model no sentences are written. The card shows the form until the sentence is there. Studio checks each sentence (no links, no markup, only arguments the tool has) and shows the form when one doesn't pass. A sentence never looks anything up, so an ID shows as the ID. On the server's page each tool says whose sentence it has; **Reset** drops one the AI wrote, and the next call writes it again.

Studio holds the call for 30 seconds. After that the agent hears that the call waits for you, and gets the result with `studio wait` once you allow it ([Command line](../cli/)). A toast says how an allowed call went, **Activity** keeps each card with its outcome, and the server's **Recent calls** marks the ones you edited.

### Drafts

An agent can also draft a call for you to fill in: `studio mcp <server> <tool> --draft`. Its card on Home is marked as the teammate's draft and opens as the form, ready to change. **Send** makes the call as you leave it, once, even for a tool at **Allow**; **Decline…** doesn't, with a note if you like. The agent sees your edits and your note.

## Limits

Studio limits how often each computer calls each server, however the call is made: by the agent's MCP client, by a script, or by any program on the computer. A call of a **Read-only** tool, or of one you **Treat as read**, is a read; every other call is a write.

| | Scripting off | Scripting on |
| --- | --- | --- |
| Reads | 30 a minute | 120 a minute |
| Writes | 5 a minute | 20 a minute |
| Calls a day | 1,000 | 5,000 |

Short bursts go through at once. Past a minute's limit a call fails at once, and the agent reads which limit it hit and when to try again; **Activity** notes it. At the day's limit an **MCP daily limit** card asks you: **Allow 1,000 more today**, or **Not today**, which refuses that computer's calls to the server until tomorrow. Until you answer, its calls to the server wait; closing the card without an answer refuses them for an hour, then Studio asks again. A card you leave closes by itself at the end of its day, or once you raise the limit on the server's page. A limited call never raises a review card.

Set a server's own numbers under **Limits** on its page's **Access** tab; an empty field is the default, which the line under it names.

## Scripting and watches

**Scripting** on a server's page lets its computers' agents call its tools as commands in scripts, `studio mcp <server> <tool> --flags` ([Command line](../cli/#inside-a-computer)), and have Studio watch a tool for them, with the higher limits above. It's off at first. Each tool's **Allow**, **Review** or **Off** still holds.

While it's off, an agent that runs such a command asks you once with a **wants to use … from the command line** card, which names how the limits change and that it's for every computer that has the server: **Allow CLI usage** turns it on for the server, and **Not now** refuses, with a note the agent reads; that computer doesn't ask again for an hour.

The switch covers Studio's commands and watches. A program on the computer that calls the server's address itself isn't stopped by it: the limits hold it, as they hold the agent's MCP client.

A **watch** has Studio call one of the server's **Read-only** tools, or one you **Treat as read**, every few minutes, for up to a day, and tell the agent when the answer changes, so it doesn't poll in a loop:

- A tool at **Allow** is watched at once. For a tool at **Review**, an **MCP watch** card shows the tool, its arguments, how often and how long, what fires it, and where its news will go: **Allow watch** covers all its calls, and its time starts then. Other tools can't be watched.
- When it fires, Studio writes the news into the agent's chat as a message from Studio, its result as a code block, after the turn that runs, and starts the computer if it's off. A watch started from a terminal shows on Home instead, where a computer's news gathers in one card, newest first, with **Seen**.
- Its calls count toward the limits. A computer has at most 5 watches at once and starts at most 30 an hour; an environment has at most 20.
- **Watches** on the server's **Calls** tab, and **MCP watches** in a computer's Details, list them, with **Stop**: the tool's arguments, how often, when it ends and what fires it, and for one that ended why, or what it fired with. A watch waiting for you links to its card. A watch also ends when its time runs out, after three errors in a row, or when you turn Scripting or the server off, take the server from the computer, or set the tool to **Off** or **Review**, or turn its **Treat as read** off. **Activity** keeps each one's start and end.

## When a server changes its tools

Studio lists a server's tools again when you choose **Test**, when it connects, and every 15 minutes. A new tool, or one whose description or arguments changed, goes to **Review**, even one you allowed before. Agents see it at once, but each call waits for you.

An **MCP tools** card on Home shows what changed: a new tool with its description, a changed one as its definition before and after. Set each tool to **Allow**, **Review** or **Off**, then choose **Done**. **Turn them off** turns every new and changed tool off. A tool the server no longer lists is gone for agents.

## Restart to apply

Agents read their MCP servers when they start. When a computer gets or loses a server, a **Restart to apply** chip on its screen lists the chats and terminal sessions that started before the change: they see it after a restart. The chip's **Restart** button restarts the computer, and with it every agent on it; its terminals close. A chat's agent also restarts by itself after 30 minutes without a message.

While Studio owns a server, the computers' Claude Code, Codex and OpenCode use only Studio's servers: an agent can't add an MCP server of its own. A computer with no server keeps its harnesses' own MCP settings.

## A server's page

**Settings → MCP servers** opens a server's page. Its header has the title, then the package or address, how many tools it has and which computers use it, and the server's state: **Ready**, **Installing…**, **Signing in…**, **Needs sign-in**, **Failing**, **Restarted** after Studio restarted it, or **Off**. **Test** connects and lists the tools. The **…** menu has **Turn off**, which takes the server from every computer and keeps its setup for **Turn on** later, and **Delete**, which removes the server and the secrets Studio made for it.

When something is wrong, a box on top says what, with the buttons that fix it: calls that keep failing (**Restart**, **Logs**), a sign-in Studio needs or the program asks for (**Sign in**), a failed install (**Reinstall**, **Logs**), or a companion that isn't running. Below it, four tabs; the address keeps the one you're on:

- **Tools**: each tool with **Allow**, **Review** or **Off**, its marks, when it was last called, **Try**, and **Details** for its whole description, its note, **Treat as read** and its sentence. See [Tools and what agents may do](#tools-and-what-agents-may-do).
- **Access**: **Sign-in** for a server you sign in to (**Sign in** or **Sign in again**, and **Sign out**), the program's own sign-in for a local server, **Computers** (which computers have it), **Scripting** and **Limits** ([Scripting and watches](#scripting-and-watches)).
- **Runtime**: the package or address and the address agents call, a local server's **Install**, its VM and **Companion programs**, and **Setup**, which changes the title and the fields, and for a local server where its VM gets each key. Studio tries a new value before it keeps it, as it does when you add a server. A field of an environment variable or a header switches between **Value** and **Secret** there too, keeping its value. Studio hides a secret's value in every result a server returns, and drops a result where that would break it, so a server set up before Studio told values from secrets apart may keep a host, a port or `true` as a secret: Setup notes such a field, and **Value** fixes it.
- **Calls**: the latest calls, with when, the tool, who called it and how each went, and the agents' **Watches**. Studio keeps a week of calls, and never their arguments.

### Try a tool

**Try** on a tool's row runs it once, as you, to see what it answers before you let agents use it. It asks for the tool's arguments in a form, or as JSON with **Arguments as JSON**, and shows the result as an agent would read it, with how long it took. A tool the server marks destructive asks **Run it for real?** first. The call is listed under **Calls** as **You**. It isn't reviewed, doesn't count toward a computer's limits, and works whatever the tool's setting is, as long as the server is on.

A secret a server uses can't be deleted from **Secrets** while the server uses it.
