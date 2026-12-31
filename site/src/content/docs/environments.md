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

- **Studio**, for the whole of Studio on this machine: **General** (Start at login, browser sessions, SSH access, previews, the terminal shell), **Updates**, **Runtime**, **Ports and LAN**, **Remote access**, **Other Studios** and **Diagnostics**. **Templates** is listed there too, and shows the templates of the environment you are in.
- **Environment**, which names the environment you are in: **Name and file**, **AI providers**, **Git forges**, **MCP servers** and **Standing answers**.
- **This browser**: **Appearance** (the style, text size and light or dark) and **Notifications**, which each browser keeps for itself. **Notifications** also has **Also tell me in**, which belongs to the environment you are in (see [Remote access](../remote-access/#tell-me-elsewhere)).

![The environment switcher open at the top of the sidebar, listing Default and Private](../../assets/screenshots/environments.jpg)

## Scoping a rule

Network rules can apply to every computer in an environment, one teammate's computers, or one computer. A teammate rule follows the teammate's ownership; it does not grant access to another teammate's computers. An environment-level deny acts as a fence and takes precedence over narrower allows.

See [Network rules](../network/) for rule actions and [Teammates and providers](../teammates-providers/) for which teammate a computer belongs to.

## Export and import an environment

To set up the same environment on another Studio, or share it, choose **Export environment** under **Settings → Name and file**. The `.studio-environment` file holds the environment's providers, teammates, environment and teammate rules, secret names with their hosts, and template specs. A rule that covers only some requests, such as `GET /repos/*`, keeps them. It leaves out provider keys, secret values, forge tokens, computers, rules and secrets scoped to a computer, rules that expire, memory, chats, approvals, and built templates. Template setup scripts and teammates' instructions are in the file as you wrote them, so read it before you share it.

**Import environment** creates a new environment from such a file. Studio checks every value first, and an invalid file creates nothing. Afterwards it lists what the file left out: add each provider's key and each secret's value, and build the templates from their specs.

## Settings in a repository

Studio keeps an environment's settings as files of a git repository of its own, and the files decide. Environments made with an older Studio move there once, after the update. **Settings → Name and file → Settings in a repository**, on the computer Studio runs on, moves them back to the database or into the repository again. The files are:

- `network/settings.yaml`: the security level, what becomes of a request nothing answers, trackers and the curated entries turned off;
- `network/rules.yaml`: the environment's lasting allow and deny rules (rules for a time, for one computer or one teammate, and proxy and Caddy rules stay on the Rules page);
- `network/private-hosts.yaml`: the local network list and the ports of this machine open to computers;
- `mcp/<server>.yaml`: each MCP server, the computers that have it, its tools' policies and notes, its extra settings and its companion programs;
- `forges.yaml`, `secrets.yaml` (names, hosts and whom each is for, never a value) and `notify.yaml`;
- `templates/<name>/template.yaml`: each [saved template](../templates/#saved-templates), with its setup script in `setup.sh` beside it if you like. A change marks the template as needing a build, which you start on **Settings → Templates**: nothing builds by itself;
- `pricing.yaml`: the model prices, in US dollars per million tokens.

A change on a settings page is then a commit by you. **Files** in the same row opens a file: **Show the plan** says what the change does in Studio, marking what lets more through, and **Commit and apply** commits it. **New file** there adds one that is missing, such as a template's `setup.sh`, and **Delete…** removes one, each with its plan first. **Clone on this computer…** gives a `git clone` command for a clone on this machine, which asks Studio for its password, so the clone never holds it (**New password** changes it); clone it outside the folders you share with computers. A push is checked, answered with its plan, and applied. No computer can reach the repository, and a secret's value is refused wherever it appears. What a file can't set (a new secret's value, a forge's token, a server set up from another `server.json`) waits under **Not applied** until you do it in Studio.

Teammates with a Studio repository get no copy of the templates or the prices; they get copies of `network/rules.yaml` and `network/settings.yaml` under `network/environment/`, and of the files of the MCP servers they have under `tools/mcp/`. A teammate proposes a change to a server's file on a `propose/<name>` branch; when you merge it, Studio commits it to the environment's file and the copy follows.

**Move back…** keeps the settings as the files say them, in Studio's database again.

## A copy of the repositories elsewhere

The Studio repositories, the environment's and each [teammate's](../teammates-providers/#the-studio-repository), are on this computer's disk only, also the [copies Studio makes](../troubleshooting/#go-back-to-an-older-version-of-studio) before updates. To keep a copy elsewhere, make an empty private repository on your forge, add the forge under **Settings → Git forges** if it isn't there, and choose **Settings → Name and file → A copy elsewhere → Set up…**, on the computer Studio runs on.

From then on Studio pushes the main branch of each repository to a branch there, within a minute or two of a change: `environment` for the environment's settings, `teammate/<name>` for each teammate, and `setup` for what sets it all up again: the teammates' names and agents, providers, rules without a file, and the names of secrets. The row shows when each was last copied, or why it wasn't, and **Copy now** tries at once.

- **What goes there:** memory, notes, projects and reports, tasks, settings, network rules with their hosts, and the activity log. Never a secret's value.
- **It must be private.** Studio asks the forge before every push, and stops if others may read the repository. A plain HTTPS or SSH forge can't be asked, so you confirm it yourself.
- **It is one way.** Studio reads nothing back into this environment, and never overwrites a commit it didn't push. If you edited a branch there, move or delete it and Studio copies again.
- **Your teammates' computers can't reach it** through Studio, as it holds what they don't see of each other. Don't give one a token of your own that can read it.

**Stop copying** leaves what was copied where it is.


## Set up from a copy

On a new computer, or in a second Studio, an environment comes back from that copy with its settings and its teammates, their memory, tasks, notes and work, and the history of it all:

1. In the new Studio, add the forge the copy is on under **Settings → Git forges**, in any environment.
2. Choose **Settings → Name and file → Set up from a copy → Choose a copy…**, on the computer Studio runs on, and name the repository. **Look at it** shows what the copy holds and changes nothing.
3. **Set up** makes a new environment from it. The one you are in stays as it is.
4. Studio lists what a copy never holds. Add each provider's key and each secret's value, sign in to the forges and MCP servers, and build the templates. What waits for one of them applies once you add it, and until then is under **Not applied**.

Computers, chats, approvals and browser sign-ins aren't in a copy. Give each teammate a new computer. To move a computer's home too, [export the workspace](../sandboxes/#export-a-workspace) on the old machine.

**Pause the schedules** is on at first: while the other Studio still runs them, both would. It pauses every schedule and turns check-ins off, so turn them on again when this Studio takes over. A teammate that acted on its own only suggests, until you allow it again.

If this Studio replaces the other one, set the copy up again under **A copy elsewhere** with the same repository: it goes on where the old one stopped. Don't let two Studios copy to one repository. The one that comes second stops and says so.

Only set up from a repository that nobody else can write to: its network rules and settings apply here. A copy made by Studio 0.60 or older has no `setup` branch, so choose each teammate's agent and provider again.

## Copy a teammate to another environment

To use the same teammate in another environment, open its settings (the caret beside its name in the bar at the top, then **Settings**) and choose **Copy to another environment** under **Routine and access**. The copy keeps its name, role, avatar, instructions, agent, model, git identity and approval setting. Its computers, chats, memory, secrets and keys stay where they are.
