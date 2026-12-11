---
title: Environments
description: Keep work, personal projects, and their access policies separate.
---

An environment is a separate workspace inside Studio. Use the switcher at the top of the sidebar to move between environments or create another one. To rename one, change its name under **Settings → Name and file**; its computers and links stay as they are.

To delete one, use **Delete…** on the same page and type its name. Studio stops and removes its computers with their disks, and deletes its templates, teammates, chats, memory, providers, Git forges, secrets and rules. It can't be undone, so export the environment first if you may want its configuration back. While a computer is busy, an import runs or a template builds, Studio refuses and says why. The last environment can't be deleted.

Each environment has its own:

- computers and templates;
- network rules, and the requests that wait on them;
- secrets and AI providers;
- teammates, Git forges, and memory.

For example, keep work credentials and network rules in a **Work** environment and personal projects in **Private**. A computer belongs to one environment, and an agent can use only that environment's providers, secrets, rules, and memory. The sidebar's **Environment** group, with **Computers**, **Network**, **Secrets**, **Memory** and **Activity**, always shows the environment you are in.

**Settings** groups its sections by what they apply to:

- **Studio**, for the whole of Studio on this machine: **General** (Start at login, browser sessions, SSH access, previews, the terminal shell), **Updates**, **Runtime**, **Ports and LAN**, **Remote access** and **Diagnostics**. **Templates** is listed there too, and shows the templates of the environment you are in.
- **Environment**, which names the environment you are in: **Name and file**, **AI providers**, **Git forges**, **MCP servers** and **Standing answers**.
- **This browser**: **Appearance** (the style, text size and light or dark) and **Notifications**, which each browser keeps for itself. **Notifications** also has **Also tell me in**, which belongs to the environment you are in (see [Remote access](../remote-access/#tell-me-elsewhere)).

![The environment switcher open at the top of the sidebar, listing Default and Private](../../assets/screenshots/environments.jpg)

## Scoping a rule

Network rules can apply to every computer in an environment, one teammate's computers, or one computer. A teammate rule follows the teammate's ownership; it does not grant access to another teammate's computers. An environment-level deny acts as a fence and takes precedence over narrower allows.

See [Network rules](../network/) for rule actions and [Teammates and providers](../teammates-providers/) for which teammate a computer belongs to.

## Export and import an environment

To set up the same environment on another Studio, or share it, choose **Export environment** under **Settings → Name and file**. The `.studio-environment` file holds the environment's providers, teammates, environment and teammate rules, secret names with their hosts, and template specs. A rule that covers only some requests, such as `GET /repos/*`, keeps them. It leaves out provider keys, secret values, forge tokens, computers, rules and secrets scoped to a computer, rules that expire, memory, chats, approvals, and built templates. Template setup scripts and teammates' instructions are in the file as you wrote them, so read it before you share it.

**Import environment** creates a new environment from such a file. Studio checks every value first, and an invalid file creates nothing. Afterwards it lists what the file left out: add each provider's key and each secret's value, and build the templates from their specs.

## Copy a teammate to another environment

To use the same teammate in another environment, open its settings (the caret beside its name in the bar at the top, then **Settings**) and choose **Copy to another environment** under **Routine and access**. The copy keeps its name, role, avatar, instructions, agent, model, git identity and approval setting. Its computers, chats, memory, secrets and keys stay where they are.
