---
title: Troubleshooting
description: Fix common setup, network, provider, Git, and checkpoint issues.
---

## Studio will not start a computer

Run `studio doctor` or open **Settings → Diagnostics**. Check that hardware virtualization is available and that the host has enough free disk space. On Linux, verify your user can read and write `/dev/kvm`; on Windows, enable Windows Hypervisor Platform and reboot. See [Getting started](../getting-started/).

On Windows, if creating a computer fails with "Access is denied", Studio was started inside a job object that keeps it from starting VMs detached, as CI runners and some service managers do. Start Studio from a normal terminal or the Start menu instead.

On first start, Studio may need to download the runtime and base image. Check the host's network connection and available disk space. The app listens on loopback at `127.0.0.1:7878` by default.

If creating a computer or signing in says that `ghcr.io` refused the login saved on this computer, a `docker login ghcr.io` from earlier has probably expired. microsandbox pulls with a saved login when there is one and doesn't fall back to pulling without it, although Studio's images are public. Run `docker logout ghcr.io` (or `msb registry logout ghcr.io` if you logged in through msb), then try again. `studio doctor` mentions a saved login for the base image's registry while the image isn't downloaded yet.

## The disk is nearly full

Home and Computers say **Only … free on this machine's disk** when the disk with Studio's data or microsandbox's home has less than 15 GB free. Under 5 GB Studio doesn't create, fork or import computers, build templates or grow disks, and says how much is free; the computers that run keep going, and stopped ones still start. On a Mac the figure leaves out space macOS can purge, such as caches and local snapshots, so there Studio only warns. Delete computers, forks and checkpoints you no longer need (each holds copies of its disks), empty Docker's caches inside computers with `docker system prune`, or free space elsewhere on the disk. **Remove old images** in that notice, or under **Settings → General → Storage**, removes the base images of earlier Studio releases that no computer, checkpoint or template needs; they can be tens of gigabytes.

## A computer may run out of memory

When a computer you start, create or fork takes the running computers past 90% of this machine's memory, Studio starts it anyway and says how much they are given. If they use it, the machine runs out and its out-of-memory killer may end a computer. Stop computers you don't need, or give them less memory in their settings. `studio doctor` and **Settings → Diagnostics** show the same as **Computers' memory**.

A computer that was ended this way says so on its page: **was ended**, because the machine ran out of memory. What ran in it is gone; its files are kept. On Linux, Studio reads this from the system's journal, so your user must be allowed to read it (on Ubuntu, a member of the `adm` group, as the first user is); otherwise the computer says **stopped unexpectedly**.

## Report a problem

Run `studio diagnostics` and attach the archive it saves to the issue, after reading it. It holds Studio's and microsandbox's versions, the system, the host checks, your computers with their state and size, the database's schema version, and the end of Studio's logs and crash files (the last 1 MB of each). It leaves out the database, chats and anything from inside your computers, and replaces the values of your secrets, keys, tokens, cookies, the names Studio knows (computers, teammates, secrets' names, repositories and branches you pushed), hosts other than public services, paths, addresses and emails, each with the same stand-in in every file; `README.txt` in the archive says exactly what. The replacing is a best effort: a name Studio doesn't know can stay. When Studio can't read your secrets' values, as with the keychain locked, the archive and the command say in capitals that they weren't replaced. It asks the Studio running on `-addr` (127.0.0.1:7878 unless you started it with another), and reads the data directory when Studio isn't running or doesn't start. `-o` saves it elsewhere than the current directory.

When Studio crashes, Go's error and the stacks go to `logs/crash-<time>.log` in the data directory too, and `studio doctor` and **Settings → Diagnostics** say "Studio crashed last time" with the file until Studio has run once without a crash. The five newest crash files are kept.

**Settings → Diagnostics** runs the host checks and creates a report to paste into an issue: Studio's and microsandbox's versions, the system, the checks, how many computers, chats, teammates and MCP servers you have, and the last 500 lines of Studio's log. Before you see it, Studio replaces names, hosts, paths, addresses and emails, each value with the same stand-in everywhere, such as `<host-1>`. **Copy** or **Save…** it; Studio sends it nowhere. Read it before you share it: the replacing is a best effort. The report can only be created on the computer Studio runs on.

## Find Studio's log

Where Studio's log goes depends on how it was started:

| Studio started | Its log |
| --- | --- |
| At login on Linux (**Start at login**, or `studio autostart enable`) | The systemd user journal: `journalctl --user -u sandbox-studio` |
| At login on macOS | `~/Library/Logs/Sandbox Studio.log` |
| In the background on Linux or macOS, by the Studio app, `studio app` or `studio restart`, when it doesn't start at login | `logs/studio.log` in the [data directory](../getting-started/#where-studio-stores-data) |
| With `studio` in a terminal on Linux or macOS | That terminal |
| On Windows, however it started | `%LOCALAPPDATA%\Sandbox Studio\logs\studio.log`; a console window shows only warnings and errors |

The [Studio app](../getting-started/#studio-in-a-window-of-its-own) keeps its own log, `logs/studio-app.log` in the data directory. On Windows, **Logs** in the tray icon's menu shows `studio.log` in Explorer. While Studio runs, a log file over 10 MB moves to `.1` (the one there to `.2`, and so on), and the three before the current one are kept: `studio.log`, `studio-app.log` and the macOS log alike. The journal on Linux keeps to its own limits. The report under **Settings → Diagnostics** holds the last 500 lines of the log, whichever way Studio started.

## Studio stops answering on Windows

A double-clicked `studio.exe` or `studiow.exe` runs Studio in the background, with the Studio app or the tray icon. Started from a terminal, or without the app and `studiow.exe` next to it, Studio runs in that console window, which must stay open: closing it stops Studio. Studio turns off the console's selection mode (QuickEdit), which used to freeze it after a click in the window. A page that lost Studio connects again by itself once Studio runs. The log is `%LOCALAPPDATA%\Sandbox Studio\logs\studio.log`.

## A computer says microsandbox lost its VM

microsandbox keeps the record of each computer's VM in its own database, `~/.microsandbox/db/msb.db`. When Studio starts and finds that database damaged, it moves it aside as `msb.db.broken-<time>`, keeping it, and rebuilds it from the rows it can still read, even when the file's first page, which SQLite needs to read it at all, is lost ("file is not a database"). If it could read none, microsandbox starts with an empty list, and the computers it lost can't start, although their disks are kept. Each one's screen says so and offers **Repair**, which gives the VM a new record around the disks it kept, and `studio doctor`'s **Computer VMs** check names them. Studio also keeps backups of the database, as `msb.db.backup-<time>`.

Studio doesn't repair the database while another process has it open, such as a computer's VM that kept running after Studio quit, or a second Studio: moving it aside under them damages the new one. Settings and `studio doctor` then name those processes; stop them, for example with `kill <pid>`, and start Studio again. Only one Studio runs on a microsandbox home: a second one, even with its own data directory, stops with an error. Give it a home of its own with `MSB_HOME`. Keep `~/.microsandbox/db` out of sync and backup tools that replace files while they are open.

To get the lost records back instead, quit Studio and run:

```sh
studio restore-msb-db
```

It looks at every copy kept next to the database: the broken ones, including one an earlier Studio couldn't read, the ones it replaced before, and Studio's backups. It counts how many of the computers Studio expects each one knows, and restores the one that knows the most, the newer on a tie. If none knows more than the database in place, it keeps that one and says so. The one in place is moved aside as `msb.db.replaced-<time>`. If it knows computers, the command names them and stops; run it with `-replace` to restore anyway. Afterwards it names the computers still missing: start Studio and choose **Repair** on each. To restore from an older file, name it: `studio restore-msb-db ~/.microsandbox/db/msb.db.broken-20261022T072947Z`.

## An agent cannot start

- Confirm the computer is running and has a teammate assigned.
- Confirm the teammate's harness supports the selected provider.
- Add an API key to the provider and verify it is still valid. For a subscription, choose **Sign in** next to the provider under **Settings → AI providers**; a ChatGPT sign-in can expire.
- Confirm an environment network rule does not deny the provider's API host.

Claude Pro/Max and ChatGPT subscriptions sign in from Settings → AI providers. A Claude subscription works in terminal sessions and in chats.

## An agent's command timed out while the computer slept

Computers pause while your computer sleeps or hibernates, and agents carry on when it wakes. A command that was running can time out right then, because its timer counts the sleep. Studio tells the agent: next to that command's result it says when the host computer was asleep and that the timeout may come from the sleep, so the agent runs it again rather than hunting for a bug. Where a harness can't be told per command, the agent hears it with your next message.

## A command says it is waiting for network approval

Answer the request: on the computer's screen, **1 request needs you** opens it; on other pages the count at the top right lists it, and Home and **Network** list it under **Needs you**. Studio holds the connection for a minute, and an answer in that time lets it through. After that the command sees a failure: choose **Allow** to make the rule and run it again. If a rule denies the host, change it on **Network**.

## A computer cannot reach this machine or a host on the local network

Computers reach public addresses only, so `localhost`, the Studio machine's own addresses, a NAS or a host behind a VPN fail by default, and a rule alone does not open them: **Network** marks such a rule with the reason. Open the port under **This machine** on **Settings → Ports and LAN** and connect to `host.studio.internal`, or add the host under **Local network**. See [Network rules](../network/#this-machine).

## A name doesn't resolve in a computer

A name that resolves to a private address, such as a host behind a VPN, doesn't resolve in a computer until it is on the **Local network** list, even when a rule allows it: the computer's **Connections** name the address and the list. A computer made by Studio 0.38 or older can't look up names ending in `.local` at all, and its **Details** tab says *Can't look up .local names*: rebase it once. See [Names and lookups](../network/#names-and-lookups) and [Local network](../network/#local-network).

## A page says "Your login ended"

A browser's login lasts 30 days, and ends sooner when you choose **Sign out everywhere** or when an update of Studio ends the logins from before it. In the Studio app, choose **Log in again**; in a browser, run `studio login-url` on the machine running Studio and open the link. See [Browser sessions](../remote-access/#browser-sessions).

## A page says "Is Studio older than this page?"

The page sent something the running Studio doesn't know, which means the page is newer than that Studio. Run `studio restart`, so the version you installed last runs, then reload the page.

## A page says Studio was updated since this window loaded

Studio was updated while the page was open, so a part of the old version is gone. Choose **Reload** to get the new one.

## A Git push is still pending

A push waits on Home and in the computer's **Changes** tab under **Needs you**, with a dot on the tab; **Review** opens its diff. Studio does not push it upstream before approval. If you intended to use a forge but see no push to review, check that the forge is configured in this environment and that the computer's remote routes through it.

## A checkpoint cannot be restored

Saving works; restoring isn't available yet. It needs a newer microsandbox than the one Studio runs on, and comes in a later release (see [Checkpoints](../checkpoints/#restore-is-currently-unavailable)). Checkpoints can be saved, renamed and deleted, but not restored yet. For a portable copy, [export](../sandboxes/#export-a-workspace) the computer: the file holds `/workspace` and the home, not Docker data or the environment's secrets.

## A preview does not open

Confirm the computer is running, the server is listening on the port you selected, and you opened the link on the machine running Studio. Preview links use `.localhost`; they are not intended for another device on your LAN. If the preview shows an old version of the app, or an app that no longer runs on that port, choose **Reload fresh** in the preview's bar: a service worker may be answering from its cache. If it says the app sent you to HTTPS, the app redirects to `https://localhost`, which a preview can't follow: turn that redirect off while you develop. For other redirects, see [Open a preview](../sandboxes/#open-a-preview).

## Checkpoints, forks or disk resizes fail after an upgrade

A computer that was running while Studio upgraded microsandbox still runs as the version before, so checkpoints, forks and disk resizes fail until it restarts. Stop it and start it again; `studio doctor`'s **Computer storage** check names such computers.

## Studio says a computer's disks must move

microsandbox keeps computers' disks in a newer layout, and moves a computer's disks there as it starts. Where it can't do that by itself, mostly on macOS, `studio doctor`'s **Computer storage** check and a notice on Home and on **Computers** say so. **Move disks** in the notice stops those computers, moves their disks, keeping the originals, and starts again what ran. Remove any VMs that `studio doctor` lists under **Leftover VMs** first: microsandbox won't move disks while one seems to run. If it says microsandbox's folders can be written by other accounts, run the `chmod` command it prints, or restart Studio where microsandbox's home is a link.

## A disk is full

When a computer's disk is nearly full, the strip above its screen or chat says so and has **Resize disks…**. The same is **Resize…** under **Disks** on its **Details** tab. See [Computers](../sandboxes/#stop-suspend-and-resume).

## Studio asks you to unlock your keychain

Studio keeps the key to your secrets in the OS keychain. On Linux the keychain usually unlocks when you log in on the desktop, so after a restart of the machine with only SSH logins it stays locked. Studio then waits instead of starting, and its page says **Unlock your keychain**. Log in on the machine's desktop, or unlock the keychain another way, and Studio starts by itself; the page goes on with your session. **Retry** asks the keychain again at most every 15 seconds, which may show its password prompt on the desktop, and five times in all while it stays locked; after that, unlock it on the desktop. A Studio that waits like this right after an update isn't undone for waiting: the 15 minutes an update has to start count from when the keychain unlocks.

## Back up and restore Studio

Studio keeps what you made in two places, and needs one key besides:

- **Studio's [data directory](../getting-started/#where-studio-stores-data).** It holds the database `studio.db`, with your environments, teammates, rules, chats, memory and sealed secrets, and the folders beside it: pushes waiting for review, teammates' own repositories, templates, the copies of the database in `backups`, and the logs.
- **The key that unseals your secrets.** Where the OS has a keychain, it is an entry there named `Sandbox Studio`, with the account `master-key-` and a number for this install: in Keychain Access on macOS, in Credential Manager on Windows, and in the Secret Service keyring, such as GNOME Keyring, on Linux. Without a keychain, it is the file `vault.key` in the data directory. Studio won't start with a database whose key it can't find.
- **The computers' disks.** microsandbox keeps them in its own home, `~/.microsandbox` (`%USERPROFILE%\.microsandbox` on Windows, or `MSB_HOME` when it is set): the disks and checkpoints under `sandboxes`, and its record of each VM in `db/msb.db`. They are separate from Studio's data directory, and usually much larger.

To back up:

1. Stop the computers you want a copy of, then quit Studio with `studio quit`. Computers keep running after Studio quits, and a copy of a disk in use, or of a database Studio is writing, can be broken.
2. Copy the whole data directory. A copy of `studio.db` alone misses the rest.
3. If you want the computers too, copy microsandbox's home with a tool that keeps sparse files, such as `rsync -aS`: a disk file is as big as its size, but takes only the room it uses.

The keychain entry stays where it is. That covers a restore on the same machine and account; for another machine, see below.

To restore, quit Studio, put the data directory back in place of the one there, and, if you copied it, microsandbox's home too, with no computer running. Then start Studio and run `studio doctor`. With only the data directory restored, the computers made since the backup stay in microsandbox, which **Leftover VMs** lists, and the ones deleted since have no disks any more, which **Computer VMs** lists: delete those in Studio.

To move to another machine, the keychain entry doesn't move with the files. With a [copy of the repositories elsewhere](../environments/#a-copy-of-the-repositories-elsewhere), [set each environment up from it](../environments/#set-up-from-a-copy): memory, tasks and work come along. Without one, export and import instead. Export each environment and each computer on the old machine, and import them on the new one. See [Export and import an environment](../environments/#export-and-import-an-environment) and [Export a workspace](../sandboxes/#export-a-workspace).

## Go back to an older version of Studio

Before a new version of Studio upgrades its database, it keeps a copy of the database as it was, in the `backups` folder of the [data directory](../getting-started/#where-studio-stores-data), named like `studio-before-schema-98-to-112-20261213T101500Z.db`. The first number is the schema of the database in the copy, which is the schema of the version you upgraded from. The copy of the git repositories of your teammates and environments lies beside it, in a folder of the same name that ends in `.repos`. It shares its files with the originals, so it takes next to no space. Studio keeps the newest copy from each of the last three schemas it upgraded from, and the copy from the oldest schema. If Studio can't make the copy because the disk is too full, it doesn't start and says how much space it needs: free some space and start it again.

An older Studio refuses a database that a newer one upgraded. To go back:

1. Stop Studio with `studio quit`.
2. Run `studio restore-data`. It lists the copies, newest first, with the schema of each. Then run it with the one you want, such as `studio restore-data studio-before-schema-98-to-112-20261213T101500Z.db`. It puts back the database and the repositories, and keeps what was there in a folder it names. A copy that an older Studio made may have no repositories: they stay as they are then.
3. Install the older version. With the install script, name the version:

   ```sh
   curl -fsSL https://raw.githubusercontent.com/lukaskoebe/sandbox-studio/main/install.sh | SANDBOX_STUDIO_VERSION=v0.42.0 SANDBOX_STUDIO_ALLOW_DOWNGRADE=1 sh
   ```

4. Start it. If it stops with "the database is from a newer version of Studio (schema 112; this one knows 98)", the number after "this one knows" is its schema: the copy to use is the newest whose name starts with `studio-before-schema-98-`, or one from a lower schema.

If you installed a version without `studio restore-data` already, copy the file over `studio.db` in the data directory yourself, with Studio stopped, and delete `studio.db-wal` and `studio.db-shm` there if they exist.

Changes made in Studio since the copy, such as new chats and settings, aren't in it. An update from **Settings → Updates** that doesn't start goes back by itself.

## Undo the move into git

Before Studio first moves teammates and environments [into git](../teammates-providers/#the-studio-repository), it keeps a copy named like `studio-before-git-20261231T101500Z.db`, with the repositories beside it. To move one teammate's memory or settings back, use its settings. To go back to everything as it was, quit Studio and run `studio restore-data` with that copy. Studio moves everything again two minutes after it starts, so move back or turn off what you don't want there.

## Move the data directory

Set `SANDBOX_STUDIO_HOME` before starting Studio. Moving the data directory also means moving the key material needed to decrypt the vault; keep the directory and its OS keychain entry together. Do not copy only the catalog database.
