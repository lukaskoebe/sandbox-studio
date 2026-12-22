---
title: Getting started
description: Install Sandbox Studio, sign in to its local UI, and prepare a coding agent.
---

## Status

Sandbox Studio is an alpha. Its author uses it every day, but you will find rough edges, and features still change. Until 1.0, any release can change how something works or drop it; [each release's notes](https://github.com/lukaskoebe/sandbox-studio/releases) say what changed. [Back up Studio](../troubleshooting/#back-up-and-restore-studio) before you upgrade. Windows support is a preview: it gets less use than Linux and macOS. If something doesn't work, [open an issue](https://github.com/lukaskoebe/sandbox-studio/issues).

## Before you install

Studio runs each computer as a microVM on your machine, so the host needs hardware virtualization:

- **Linux:** amd64 or arm64 with KVM, and readable and writable access to `/dev/kvm`.
- **macOS:** Apple silicon, which has Hypervisor.framework. Intel Macs are not supported.
- **Windows:** Windows 11 on amd64 with Windows Hypervisor Platform (WHP) turned on. Windows support is a preview.

It also needs:

- **Memory:** 8 GB at least, 16 GB recommended. Each computer takes 4 GiB by default, which you can change per computer, and a teammate's browser runs in a VM of its own with 2 GiB more. `studio doctor` warns on a machine with less than 7 GiB, and Studio warns when a computer you start takes the running ones past 90% of the machine's memory.
- **Disk:** 15 GB free, for the runtime, the images, and the computers' disks and checkpoints. Under 15 GB Home warns, and under 5 GB Studio makes no new computers until you free some space; running computers keep going.
- **Internet access for the first downloads**, about 2.3 GB compressed in all. Studio downloads the microsandbox runtime on its first start, the base image (about 1.3 GB) when the first computer needs it, the browser image (about 0.6 GB) the first time a teammate opens a browser, and the embedding model for memory (about 0.3 GB) the first time something is stored in memory. [Network and privacy](../network-and-privacy/) lists every connection Studio itself makes.

## Install

On Linux and macOS, run the installer:

```sh
curl -fsSL https://raw.githubusercontent.com/lukaskoebe/sandbox-studio/main/install.sh | sh
```

The script downloads the latest release for your platform, checks it against the release's `checksums.txt` (and its build provenance, when the GitHub CLI `gh` is installed and signed in), and installs `studio` to `~/.local/bin` without sudo. If that directory is not on your `PATH`, it prints the line to add to your shell profile. It then checks KVM or Hypervisor.framework access and tells you what to fix; it never installs other software. Set `SANDBOX_STUDIO_VERSION` (for example `v0.38.0`) to pick a release and `SANDBOX_STUDIO_INSTALL_DIR` to change the directory. Run it as the user who will use Studio: as root it refuses, unless you set `SANDBOX_STUDIO_ALLOW_ROOT=1` for a machine where only root runs Studio.

On Windows, or to install by hand, download the archive for your platform from [GitHub Releases](https://github.com/lukaskoebe/sandbox-studio/releases) and verify it against `checksums.txt`. Each archive contains the `studio` executable (`studio.exe` on Windows); put it anywhere on your `PATH`. Next to it is `studio-app`, the [Studio app](#studio-in-a-window-of-its-own) (on macOS `Sandbox Studio.app`), and in the Windows archive also `studiow.exe`, the tray launcher; keep them in the same folder as `studio`.

### Unsigned builds

Studio's macOS and Windows builds aren't signed yet, so macOS and Windows warn about them the first time they run. Signed builds come in a later release. Until then, each release's files carry GitHub's build attestation and a line in `checksums.txt`, which say that GitHub's release workflow built them from this repository.

- **macOS:** the install script downloads with `curl`, which doesn't mark files as downloaded from the internet, so Gatekeeper doesn't stop them. An archive you download in a browser is marked (quarantined), and so is everything you unpack from it: macOS then refuses to open `studio` and `Sandbox Studio.app` because it can't check who made them. Verify the archive as below, unpack it, and clear the mark from the unpacked folder before you run anything in it:

  ```sh
  xattr -dr com.apple.quarantine ~/Downloads/sandbox-studio_v0.43.0_darwin_arm64
  ```

- **Windows:** the first time you run `studio.exe` or `studiow.exe` from a downloaded archive, SmartScreen may say *Windows protected your PC*. Choose **More info**, check that the file is the one you verified, and choose **Run anyway**.

To verify a download by hand, check it against the release's `checksums.txt`, from the same release page: `sha256sum -c checksums.txt --ignore-missing` on Linux, `shasum -a 256 <file>` on macOS or `Get-FileHash <file>` in PowerShell, compared with the file's line in `checksums.txt`. With the [GitHub CLI](https://cli.github.com/) signed in, also check its build attestation:

```sh
gh attestation verify sandbox-studio_v0.43.0_darwin_arm64.tar.gz --repo lukaskoebe/sandbox-studio
```

The install script runs both checks itself, the attestation when `gh` is installed and signed in, and so does Studio when it updates itself.

### Build from source

From a terminal with Go 1.26, Node 22 with pnpm 11, a C toolchain, and Docker installed, run:

```sh
git clone https://github.com/lukaskoebe/sandbox-studio.git
cd sandbox-studio
make web
make build
make image
make image-browser
```

`make image` builds the local base image needed for new computers. `make image-browser` builds the separate image for teammates' browsers; both development images must be loaded locally. The binary is `./bin/studio`.

## Start Studio

Open a terminal and check the host:

```sh
studio doctor
```

Then start the app:

```sh
studio
```

Studio opens in the [Studio app](#studio-in-a-window-of-its-own) when it is installed next to `studio`, and otherwise in your browser at `http://127.0.0.1:7878`. It prints a one-time link too: open that link in a browser on the same machine. It expires after ten minutes and can be used once. If you need another link while Studio is running, run `studio login-url`, or start `studio` again: a second start opens the running Studio. To only print the link, start it with `studio -no-browser`.

On Windows, double-click `studio.exe` or `studiow.exe`: either runs Studio in the background, without a console window, and opens it in the Studio app, whose icon in the notification area has the menu. Without the app, `studiow.exe` opens Studio in your browser and puts an icon of its own in the notification area: click it to open Studio, or right-click it for **Logs**, **Start at login** and **Quit**. **Quit** stops Studio; your computers keep running. With `studiow.exe` next to `studio.exe`, **Start at login** in Settings starts the tray too, and its icon opens the app when there is one. `studio.exe` started from a terminal runs in that terminal, as on Linux and macOS.

This is the sign-in for your local Studio app. It does not sign an agent into an AI provider. For agent sessions, add a provider in the environment first: an API key, or a Claude Pro/Max or ChatGPT subscription sign-in.

Studio listens on loopback, so other machines on your network cannot open its UI. The UI and the computers' services stay on the machine running Studio.

Studio is square by default, with titles, buttons and labels in mono. For a soft, rounded look in sans, set **Style** to **Quiet** under **Settings → Appearance**. Each browser keeps its own style, text size and light or dark; the buttons at the bottom of the sidebar also pick light or dark.

To stop Studio, run `studio quit` or pick **Quit Studio…** in the Studio menu, which the version line at the foot of the sidebar opens, or in the command palette (Ctrl+K); the Studio app closes with it, and computers keep running. `studio restart`, or **Restart Studio…** in the same menu, stops Studio and starts it again. Installing a new version restarts a running Studio by itself. To remove Studio and everything it created, run `studio uninstall`, which lists what goes and asks you to confirm.

To start Studio when you log in, turn on **Start at login** under **Settings → General**, or run `studio autostart enable`. It is off by default.

On a first start, Studio opens a guided setup at `/setup`. It checks the host, adds an AI provider, adds a first teammate named Iris, connects a git forge if you have one, picks a network security level, and creates a first computer. Each step can be skipped. Until the setup is complete or dismissed, Home shows a card with the steps still open, and you can resume the setup from there. After it, Home shows **Get to know Studio**: a first task to give a teammate, and five features that tick off as you use them. The first time each one happens, a tip beside it explains it; **Stop tips** closes them all, and **Settings → General → Tips** shows them again.

![The guided setup with the host check done](../../assets/screenshots/setup.jpg)

### Studio in a window of its own

```sh
studio app
```

`studio app` opens Studio in a window of its own, with an icon in the tray or menu bar and the system's notifications. On Linux it is also in the desktop's launcher. It starts Studio in the background if it isn't running, and leaves it running when you close the app, so the browser keeps working beside it. The tray menu has **Open Studio**, **Open in browser**, **Close the app** and **Quit Studio**, which stops Studio too; your computers keep running. Links to other sites, sign-ins and previews open in your browser.

The window has no system title bar on Linux and macOS. On Linux a slim bar at the top of the page moves the window, and a double click maximises it; on macOS the window's buttons sit over the top of the sidebar. Set `SANDBOX_STUDIO_TITLEBAR=system` to bring the system's title bar back. `studio uninstall` also removes the launcher entry.

On Linux the app needs GTK 3 and WebKitGTK 4.1 (`libwebkit2gtk-4.1-0` on Debian and Ubuntu, `webkit2gtk4.1` on Fedora). Without them, or without a display, `studio app` opens Studio in your browser instead and says why. On NixOS the prebuilt app finds its libraries through [nix-ld](https://github.com/nix-community/nix-ld): enable `programs.nix-ld` with `programs.nix-ld.libraries = [ pkgs.gtk3 pkgs.webkitgtk_4_1 pkgs.libsoup_3 pkgs.glib pkgs.gdk-pixbuf pkgs.xorg.libX11 ]`. The install script puts `studio-app` next to `studio`.

Or install Studio as a web app: in Chrome or Edge, choose **Install Sandbox Studio** in the address bar or the browser menu; in Safari, choose **File → Add to Dock**. The web app shows the number of approvals waiting on its icon. It belongs to the address you installed it from, so keep Studio on the same port.

## Update Studio

Studio checks GitHub for a newer release once a day. **Settings → Updates** shows it, and **Settings** in the sidebar says **Update available**. **Check for updates** looks right away, and **Update now** installs the release. Set **Updates** to **Off** to stop the check, or to **Install automatically** to have Studio install releases itself: it downloads the release, verifies it against `checksums.txt` and its GitHub build attestation, and restarts into it once no chat, template build or sign-in is running. If the new version doesn't start, the old one and its database come back. Studio can install itself only where it may write to the folder its binary is in, as with `install.sh`. Running the install script again also updates Studio.

Before a new version upgrades Studio's database, it keeps a copy of the database as it was, so you can [go back to the older version](../troubleshooting/#go-back-to-an-older-version-of-studio). For a copy of everything, [back up Studio](../troubleshooting/#back-up-and-restore-studio) first.

Updates are supported from Studio 0.20.0 or later. To move from an older version, carry your work over by hand:

1. In the old Studio, export what you want to keep: each environment, each computer and, if you want it, the memory. See [Export and import an environment](../environments/#export-and-import-an-environment), [Export a workspace](../sandboxes/#export-a-workspace) and [Memory](../memory/).
2. Quit it, and remove it with `studio uninstall`, or move its [data directory](#where-studio-stores-data) aside.
3. Install the current release and start it.
4. Import the environments first, then the computers and the memory. Add each provider's key and each secret's value again, as the import lists them.

## Find your way around

![Home: a network request that needs you above the computers' timelines](../../assets/screenshots/home.jpg)

**Home** opens with **Needs you**, what waits for your answer, such as a network request or a push to review. Then come notices, and **Continue where you left off**: the last three threads, computers or reviews you had open in this browser, each on the tab you left it on; **Proposed** lists the changes to settings your teammates suggest, which nobody waits on; and **Today so far** says what your teammates did today, from [Lead](../lead/). Then comes each computer on one line: what it does now and since when. **Show the lines** draws them as a timeline, where its chats, terminals, browser sessions and previews branch off its line as they open and rejoin it as they close. **Earlier** lists what happened before. The sidebar lists, from the top:

- the environment you are in, which switches to [another](../environments/);
- **Search** (⌘K or Ctrl+K), which finds teammates, computers, threads, settings and actions;
- **Home**, with the number of requests that wait for you;
- **Teammates**: [Lead](../lead/) first, then each teammate with its threads, a terminal button and **+** for a new thread, and **All teammates** for the list of them;
- **Your computers**, the [computers](../sandboxes/) without a teammate;
- **Environment**: **Computers**, [**Network**](../network/), [**Secrets**](../secrets/), [**Memory**](../memory/) and **Activity**, which lists what was decided and what happened;
- **Settings**, the version, and the theme.

![Search Studio with "ada" typed: the teammate, its tasks, memory, browser and settings, and a new thread](../../assets/screenshots/search.jpg)

The bar at the top names where you are; each part of it opens a menu that switches teammate, computer or settings section. Alt+← and Alt+→ go back and forward through Studio's pages, and so do ⌘[ and ⌘] on a Mac.

**Ctrl+F** (**⌘F** on a Mac) finds text in the view you are in: a chat, changes and reviews, a file, an artifact, the page a teammate's browser shows, or any other page. **Enter** goes to the next match, **Shift+Enter** to the one before, **Aa** matches case, and **Esc** closes it. In a long chat, **Search them too** looks in the earlier turns as well. In the agents' browser it takes the wheel. Folded steps and pages shown in a frame, such as a preview, aren't searched, and in a terminal the key goes to the program there.

## Prepare your first agent

The guided setup adds the provider, adds a teammate named Iris on it, and gives Iris the first computer. To do the same by hand:

1. In **Settings → AI providers**, sign in with a Claude Pro/Max or ChatGPT subscription, or add an Anthropic API key, an OpenAI API key, or a supported OpenAI-compatible endpoint.
2. Choose **+** next to **Teammates** in the sidebar. Give the teammate a name, optionally what it does, and pick its model. Its instructions and who it commits as can come later, in its settings. Without a provider, the same dialog adds one first.
3. Open the teammate and choose **Give Iris a computer**, or pick the teammate in **New computer**. You can change a computer's teammate later, while it is stopped, on its **Details** tab.
4. Write to the teammate in the box on its home. Each message starts a thread, which runs the agent on the computer named under the box. To work beside it, open a **New shell** (**+** in the terminal's tabs) and start the agent there yourself, or press `T` in the [terminal UI](../tui/).

See [Teammates and providers](../teammates-providers/) for supported combinations, and [Network rules](../network/) for how the first outbound request is handled.

## Where Studio stores data

The default data directory is:

| Host | Location |
| --- | --- |
| Linux | `~/.local/share/sandbox-studio` |
| macOS | `~/Library/Application Support/Sandbox Studio` |
| Windows | `%LOCALAPPDATA%\Sandbox Studio` |

On Linux, a set `XDG_DATA_HOME` puts it at `$XDG_DATA_HOME/sandbox-studio` instead. This directory holds the catalog and local Studio data. On Windows, Studio's log is in its `logs` folder, and the console window shows only warnings and errors; [Find Studio's log](../troubleshooting/#find-studios-log) lists where it is elsewhere. Set `SANDBOX_STUDIO_HOME` before starting Studio to use another location. The encrypted vault's master key is kept in the OS keychain where available; on systems without one, Studio uses an owner-only file. The computers' disks are not here: microsandbox keeps them in its own home. See [Back up and restore Studio](../troubleshooting/#back-up-and-restore-studio).

## Host-specific help

- On Linux at a desktop session, systemd-logind usually grants `/dev/kvm` access. Over SSH or on a headless host, you may need to add your user to the `kvm` group and sign in again. Inside a VM, nested virtualization must be enabled.
- On Windows, enable **Windows Hypervisor Platform** and reboot. Windows is still a preview.
- If a check fails, `studio doctor` and **Settings → Runtime** show the finding and a suggested fix. See [Troubleshooting](../troubleshooting/).
