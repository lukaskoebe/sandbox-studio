---
title: MCP servers
description: Give agents the tools of an MCP server, such as an issue tracker, while Studio keeps its key and asks you before the calls you choose.
---

An MCP server gives agents tools: an issue tracker's search, a wiki's pages, an error tracker's reports. Studio can own a remote MCP server for an environment. It keeps the server's key in its vault, connects to the server itself, and passes each call of an agent on. Computers reach the server through Studio at `https://mcp.studio.internal/<name>` and never see the key. Each tool runs without asking, waits for you, or is off.

## Add a server

Open **Settings → MCP servers** and choose **Add server**. Start from one of three tabs:

- **Templates:** servers Studio knows, each with the kind of key it takes: GitHub, Linear, Sentry, Notion, Stripe, Context7, Hugging Face, Cloudflare, Supabase, Neon, Exa, Firecrawl and Tavily. The form says where to make the key, with a link to the provider's docs.
- **Registry:** search the official [MCP Registry](https://registry.modelcontextprotocol.io) by name, open an entry to see where it's reached, and choose **Set up**. Studio keeps the entry's `server.json`. Anyone can list a server there, so read what it does before you add it. A server that runs from a package comes with local servers, later.
- **Custom JSON:** paste the server's JSON, as its docs give it: a `server.json` of the MCP registry, with `remotes`, or a Claude-style `mcpServers` entry with one server of `type` `http` or `sse`, with its `url` and `headers`. A header's `${VAR}` becomes a field named `VAR`; a header with a value written out needs nothing more. Then choose **Next**.

Then fill in what the server needs:

- **Title:** what Studio calls it.
- **Name:** what agents call it, in lower case, digits and dashes. `studio` is taken: it's Studio's own MCP server.
- **Each field:** for a key, paste the value or pick one of the environment's secrets. A pasted value goes into the vault as a secret named `MCP_<NAME>_<FIELD>`, which no computer gets.
- **Computers:** **All my computers, new ones too**, or the computers you tick.

**Add server** connects with those values and lists the tools before it saves anything. A wrong key, or a server Studio can't reach, says so, and nothing is kept.

Studio connects to servers over HTTPS, with Streamable HTTP or the older SSE transport. A server that runs as a local command (stdio), and servers you sign in to, such as Atlassian's for Jira, come later.

## When an agent asks for a server

An agent that needs a server its computer doesn't have asks for it, with a reason. An **MCP server** card on Home names the computer, what it asks for and why, and the best matches: a server you have, a template, or an entry of the MCP Registry. Asking for `jira` finds Atlassian, for example.

- **Give access** gives the computer a server you have, and turns it on if it was off.
- **Set up…** opens **Add server** at the template or registry entry, for the computer that asked. Adding the server answers the card.
- **Another server…** opens **Add server** to pick something else.
- **Decline…** says no, with a note the agent reads.

The agent never gets the key: you set the server up in Studio. It hears your answer within 30 seconds, or later with `studio wait` ([Command line](../cli/)), and sees the server's tools once it restarts (see **Restart to apply** below).

## Tools and what agents may do

A server's page lists its tools, each with its full description as the server wrote it: agents read the same text. Each tool has one of three settings:

- **Allow:** calls go through.
- **Review:** each call waits for you on Home.
- **Off:** agents don't see the tool.

A tool the server marks **Read-only** starts at **Allow**; every other tool starts at **Review**. The mark is the server's word only, so read what a tool does before you allow it.

## Calls that wait for you

A call to a tool at **Review** shows an **MCP call** card on Home. It names the computer, the server and the tool, with what the tool says it does and the exact arguments.

- **Allow once** makes that call.
- **Always allow this tool** makes it and sets the tool to **Allow**.
- **Deny…** refuses it, with a note the agent reads.

Studio holds the call for 30 seconds. After that the agent hears that the call waits for you, and gets the result with `studio wait` once you allow it ([Command line](../cli/)). A toast says how an allowed call went, and **Activity** keeps each card with its outcome.

## When a server changes its tools

Studio lists a server's tools again when you choose **Test**, when it connects, and every 15 minutes. A new tool, or one whose description or arguments changed, goes to **Review**, even one you allowed before. Agents see it at once, but each call waits for you.

An **MCP tools** card on Home shows what changed: a new tool with its description, a changed one as its definition before and after. Set each tool to **Allow**, **Review** or **Off**, then choose **Done**. **Turn them off** turns every new and changed tool off. A tool the server no longer lists is gone for agents.

## Restart to apply

Agents read their MCP servers when they start. When a computer gets or loses a server, a **Restart to apply** chip on its screen lists the chats and terminal sessions that started before the change: they see it after a restart. The chip's **Restart** button restarts the computer, and with it every agent on it; its terminals close. A chat's agent also restarts by itself after 30 minutes without a message.

While Studio owns a server, the computers' Claude Code, Codex and OpenCode use only Studio's servers: an agent can't add an MCP server of its own. A computer with no server keeps its harnesses' own MCP settings.

## Change or remove a server

On a server's page:

- **Status** says whether Studio reaches it: **Ready**, **Needs sign-in** when the server refused the key, **Failed**, or **Off**.
- **Setup** changes the title and the fields. Studio tries a new value before it keeps it, as it does when you add a server.
- **Computers** changes which computers have it.
- **Test** connects and lists the tools.
- **Turn off** takes the server from every computer and keeps its setup, for **Turn on** later.
- **Delete** removes the server and the secrets Studio made for it.
- **Recent calls** lists the latest calls: when, the tool, the computer and how each went. Studio keeps a week of calls, and never their arguments.

A secret a server uses can't be deleted from **Secrets** while the server uses it.
