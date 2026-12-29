---
title: Remote access
description: Use Studio from your phone on your home Wi-Fi or over your router's VPN, from a laptop through an SSH tunnel, or from another computer's terminal.
---

Studio answers only on the computer it runs on. There are four ways to use it from elsewhere:

- **From a laptop:** an SSH tunnel gives you all of Studio, previews and DevTools included. Nothing to turn on.
- **From another computer that runs Studio too:** [connect the two](#another-computers-studio-in-this-browser) over SSH, and switch between them in the sidebar.
- **From a phone or tablet:** turn on remote access, and pair the device. It follows your teammates, chats and approves, in its own browser, on your home Wi-Fi or over your router's VPN.
- **From another computer's terminal:** with remote access on, [pair the terminal](#from-another-computers-terminal) once, then run `studio tui` and the CLI's commands against that Studio.

## From a laptop, through SSH

Forward Studio's port to the same port on the laptop:

```sh
ssh -L 7878:127.0.0.1:7878 you@studio-computer
```

Then, in a second terminal, ask the running Studio for a login link:

```sh
ssh you@studio-computer studio login-url
```

Open the link in the laptop's browser. Keep the port the same on both ends: Studio's login belongs to `127.0.0.1:7878`, and previews come through the same tunnel. If Studio runs on another port (`-addr`), forward that one.

For the terminal UI, you don't need a tunnel: `ssh -t you@studio-computer studio tui`.

### Browser sessions

Each login link gives that browser a session for 30 days; opening another one in the same browser replaces its session rather than adding one. **Settings → General → Browser sessions** lists them, on the computer running Studio: this browser's first, marked **This browser**, then the others by when they were last used, with the ones unused for a week folded under **Older**. Programs that aren't browsers, such as the terminal UI, the `studio` command or `curl`, show as **Command line**. **Sign out** on a row ends that one session; **Sign out everywhere** ends every one, the browser you're in too: each needs a new login link then, from `studio login-url` or the Studio app. Paired phones stay paired; revoke them in **Settings → Remote access**.

When a browser's session ends, its page says **Your login ended** and why: it ran out, it was signed out, or an update of Studio ended it. In the Studio app, choose **Log in again**; in a browser, run `studio login-url` on the computer running Studio and open the link. A phone whose pairing ended says so too, and pairs again.

## From a phone

Remote access is off until you turn it on, and only the computer running Studio can turn it on, add devices or change its settings. A paired phone can read everything Studio shows except secret values, chat, answer questions, approve network requests for an exact host, and start and stop computers. With a [passkey](#passkeys), it can also push, change rules and settings, write secrets and delete, after a quick check. Without one, those stay on the computer running Studio; the phone shows them greyed out, with the reason. Secret values, the remote access settings, Ports and LAN, and quitting Studio always stay on the computer.

### Turn it on

1. On the computer running Studio, open **Settings → Remote access**.
2. Under **Listen on**, tick your Wi-Fi, and the VPN you use from outside if it has an interface on this computer (`wg0`, `tailscale0`). Docker's and VMs' bridges wait under **Show all**. Studio listens only on private addresses, never on all of them.

   A tick is for that network, such as `192.168.178.0/24`, not for the Wi-Fi card: when a laptop joins another network, Studio doesn't listen there, and **Listen on** shows it as a new network you can tick. A ticked network the computer isn't on stays ticked and says "not connected now". Leaving a network, or unticking it, closes the pages that came in over it. While remote access is on but listens on no network, Home says so and names the network the computer is on now, with a link here, and `studio doctor` warns.
3. Check **Your network's DNS suffix**. Studio suggests the one your router hands out, such as `lan`. Leave it empty if there is none.
4. Choose **Make the CA and turn on**.

Studio makes a certificate authority of its own for remote access. It can only vouch for names ending in `.local`, `home.arpa` and your suffix, and for private addresses, so even if someone stole it, it couldn't stand in for your bank. The suffix is fixed once the CA is made: changing it later means **Make a new CA**, which every device installs again.

The port is Studio's plus 3, so `7881` by default. The name is your router's name for the computer, such as `my-pc.lan`, when it has one; otherwise `my-pc.local`. Studio remembers the router's name: if the network later hands out no DNS suffix, it keeps answering that name as long as it still leads to this computer. A `.local` name that leads elsewhere, such as to a Docker bridge, isn't used as the address devices open. Use the same address on every device: a device that uses the IP at home and the name away has to pair twice. While one of your teammates' [apps is open to your devices](../apps/#on-your-phone), only the name works.

**Give the computer a fixed address in your router**, so the phone's bookmark keeps working. Studio follows a new address by itself, but the phone only finds it under the name.

### Add a device

Choose **Add a device**. It takes two steps.

**1. Trust Studio's certificate.** Scan the first QR code with the phone's camera. The phone warns about the certificate once; that's expected. Its page shows six words: install the certificate only if they match the ones on the computer.

- **iPhone and iPad:** tap **Download the profile**, then **Allow**. Open **Settings → Profile Downloaded → Install**, and check that the profile's description shows the same words. Then turn on full trust for Sandbox Studio under **Settings → General → About → Certificate Trust Settings**.
- **Android:** tap **Download the certificate**. Open **Settings → Security → Encryption & credentials → Install a certificate → CA certificate**, and pick the file. The menus differ a little between makers: search Settings for "CA certificate". Chrome trusts it then.
- **Firefox** keeps its own list. On Android, tap the Firefox logo in **Settings → About Firefox** five times, then turn on **Settings → Secret Settings → Use third party CA certificates**. On a computer, import the certificate under **Settings → Privacy & Security → View Certificates → Authorities**.

A phone that already trusts the certificate skips this step.

**2. Pair.** Choose **Next** on the computer. Scan the second QR code, or open the address it shows on the phone and type the eight-character code. Name the phone and tap **Pair**. Both screens now show the same two words: choose **Allow** on the computer if they match. The phone offers to add a passkey; tap **Add a passkey**, or **Not now** to open Home.

The code works for five minutes, and five wrong tries close it. One pairing is open at a time.

### Passkeys

On the phone, the bar at the bottom has **Home** with what waits for you, **Threads**, **+** for a new thread, **Computers**, and **More**, a page with your teammates, the environment's pages and the settings. Tap the name at the top to switch to another thread, teammate or computer, or for the options of what is open. In a thread the bar switches between the chat and the computer's changes, browser, terminal and files. In a terminal, slide a finger up or down to scroll, hold it on text to select and copy, and hold an arrow key to repeat it. A terminal open on several screens has the size of the one used last: tap it to fit it to the phone.

A passkey lets a paired phone do more, and keeps it paired:

- **Bigger changes:** pushes and pull requests, rules and security levels, providers, teammates and MCP servers, writing secrets, and deletes. The first time, the phone asks for its passkey: Face ID, Touch ID, a fingerprint or the screen lock. One check lasts 10 minutes.
- **Signing in again:** a phone unused for 14 days, or 90 days after it last checked its passkey, is signed out. Its passkey signs it in again with one tap. Without a passkey, it pairs again.

Add one right after pairing, or later in **Settings → Remote access → Add a passkey** on the phone. Later on, a phone without a passkey needs an OK first: on the computer, choose **Allow a passkey** next to it, then add it on the phone within 10 minutes. A phone that has a passkey adds another in two taps: the first checks a passkey it has, the second makes the new one.

Each passkey check gives the phone a new cookie, so a copy of its old cookie gets none of what the check allows. Removing another device's passkey, or one of several on the same phone, also takes a check.

A passkey belongs to the name the phone opens Studio by, such as `my-pc.lan`. A phone that opened Studio by its address, such as `192.168.178.20`, can't have one; open Studio by its name and pair there.

**Where it lives:** the phone keeps it in its password manager. On an iPhone, iCloud Keychain syncs it to your other Apple devices; on Android, Google Password Manager syncs it to your other devices signed in to the same Google account; 1Password and Bitwarden sync theirs too. That's fine: a synced passkey only works together with this phone's pairing, so it does nothing on another device until that device is paired too, and then it gets a passkey of its own. **Settings → Remote access** shows what keeps each passkey, when the phone says, and whether it may sync.

**Remove** forgets a passkey in Studio; delete it in the phone's password manager too. Revoking a device removes its passkeys.

### Notifications

While a Studio page is open on the phone, it notifies you of new approvals, as on the computer: allow notifications when Studio asks, or in **Settings → Notifications**. On an iPhone, add Studio to the Home Screen first: Safari notifies only for Home Screen apps. Studio doesn't send push notifications to a closed page, since those go through Apple's or Google's push service.

### Share with Studio

On Android, Studio is in the share menu of other apps once it is [installed as an app](#without-a-connection) from Chrome. Share a screenshot, files or a link, choose Studio, and pick where it goes:

- **New thread with** a teammate, or **A thread's next message**: it waits in the message box until you send it, up to 10 MiB of files.
- **Files of a computer**: saved in `/workspace`, under another name if one is taken.
- **A terminal's input**: files as their paths and text as you'd paste it; you press Enter.

What you don't pick a place for is gone after an hour. If you installed the app before v0.58.0, Chrome adds Studio to the menu within a few days, or right away if you install the app again. On an iPhone, web apps can't be in the share menu: attach files with the paperclip in a message.

### Previews on the phone

A phone can open what runs on a computer's port, such as the website your teammate is working on. It is off until you turn it on:

1. On the computer running Studio, tick **Open previews on your devices** in **Settings → Remote access**. Studio needs a name there, such as `my-pc.lan`. [Previews](../sandboxes/#open-a-preview) have to be on too, in **Settings → General**.
2. On the phone, open the computer's **Preview** tab, choose the port, and tap **Open in new tab**. A link to `localhost:3000` in a chat opens it too.

- Each preview gets its own port, from 17900 to 18099. If the computer has a firewall, let these ports in on your home network.
- While this is on, devices reach Studio by its name only, no longer by an address such as `192.168.178.20`. A phone paired by the address pairs again by the name.
- The phone needs Studio's certificate, also if Studio itself uses [your own](#your-own-certificate-such-as-tailscales).
- After eight hours, open the preview from Studio again.
- A page whose script calls another port as `localhost` doesn't reach it from the phone. Let the development server pass those calls on, as Vite's `server.proxy` does. Scripts see no cookies there, and service workers don't run.

What runs in a computer is your teammate's work, so treat it like any other website: it can't reach Studio or the other previews, but don't type a password of yours into it. If you open other services at the same address, such as a home automation server on this computer, the page may be able to read cookies they leave for scripts. Untick the switch to close all previews on all devices at once.

### Without a connection

A paired phone keeps what it last showed, so Studio still opens when the phone has no network or the computer is off. A bar at the top says **Offline: as of 14:02**. You can read Home, what needs you, your teammates and their artifact lists, and the last 200 entries of the 20 most recent chats. Pictures, files, changes, terminals and settings need Studio.

Nothing can be answered or changed while you're offline, and nothing waits to be sent: **Allow**, **Deny** and the rest are greyed out. A message you write stays in its chat as a draft. Once Studio answers again, the bar goes, and you tap **Send** yourself. Files you attached to a draft are gone if the phone closes the app.

Install Studio on the phone for this: **Add to Home Screen** in Safari, **Install app** in Chrome. The phone has to trust Studio's certificate, as in the first step of adding it.

The copies can be read for 3 days after the phone last reached Studio. On the computer running Studio, **Settings → Remote access → Offline copies** changes that to 1 or 7 days, or turns them off. They hold no secret values, but Studio doesn't encrypt them: they are as safe as the phone's lock. They go when you revoke the phone and it next reaches Studio, when it signs out, and when you turn them off. A phone you lost and revoked keeps them on its disk until it reaches Studio or the app opens after their days, so use a screen lock.

When Studio was updated, the app takes the new version by itself while you're elsewhere or have just come back, if nothing is half written. Otherwise the page says so and offers **Reload**. The new version starts with no copies and keeps new ones once it reaches Studio. Your drafts stay.

### Tell me elsewhere

To hear of a request while no Studio page is open, let Studio tell you in a channel you already read, such as a messenger, mail or a webhook. Set that channel up as an [MCP server](../mcp-servers/) of the environment, then open **Settings → Notifications** and, under **Also tell me in**:

1. Pick the **Server** and its **Tool**, such as the one that sends a message.
2. Fill in the tool's fields. Studio puts `{text}` and `Open: {link}` in the field that reads as the message; anything else you write goes as it is, such as the chat to send to. `{text}` becomes a line such as *Iris (web-app) wants to push 3 commits to main on github/acme/web: “Fix coupon rounding”.* and `{link}` the page that answers it, at the phone's address while remote access is on.
3. Choose **What to send**: **What needs me**, **Also proposals** (changes agents propose), or **Also finished work** (a chat's turn that ended with its answer).
4. **Send a test**, then **Save**.

The channel only tells you. You answer in Studio or on your paired phone: nothing written back into the channel is read, so nobody who can write there can approve anything. The message says what the request's card says, never a tool call's arguments or a diff. Several requests at once go in one message ("2 more requests wait."), at most 6 messages a minute. A message that fails is tried once more after a minute; **Messages** shows when the last one went, or why it failed. Studio's messages appear in the server's **Calls** as **Studio notifications**.

The notes Studio shows on top of the page, such as **Copied** or how an allowed call went, leave by themselves after a few seconds. Swipe one up, or sideways, to send it off sooner.

### Devices and the log

**Settings → Remote access** lists the paired devices, with when each was last seen and from where, and their passkeys. **Revoke** signs one out at once: its open pages stop, its next request fails, and its passkeys are removed. **Revoke all** signs every device out and turns remote access off.

The log below shows pairings, denials, revokes, devices coming from a new address, passkeys added, removed and checked, sign-ins, and failed attempts.

To keep remote access off for one run, start Studio with `-remote=off`.

## Another computer's Studio in this browser

If you have Studio on more than one computer and reach the other one with `ssh`, open it from the Studio in front of you. Remote access can stay off there, and there is nothing to set up.

1. Check that `ssh nas` works without asking for a password, with the name you use for that computer, and that Studio runs there.
2. Open **Settings → Other Studios** and choose **Connect a Studio…**.
3. Type the name you use with ssh, and choose **Connect**.

The menu at the top of the sidebar now lists it under **Other Studios**, with a dot for whether it is connected. Choose it and it opens in the same window, at an address such as `http://studio-nas.localhost:7878`, which you can also bookmark. It is that Studio's own page: its teammates, computers, approvals and secrets stay there, and you can do what you could at that computer. **This computer** in the same menu leads back; if the other Studio is older than this one, use your browser's Back.

The other Studio is then part of this one:

- **The sidebar** lists its teammates under *On nas*, with who needs you and who works. Choose one and its page opens there.
- **Home** shows it under **On other computers**, such as *nas: 2 need you · 3 working*, with the newest requests. A connection that is held now can be answered right there, with **Allow once** or **Deny**, for this one time. Everything else, and a lasting answer, opens on that Studio.
- **Search** (Ctrl+K, ⌘K on a Mac) finds its teammates and threads.
- **The terminal** reaches it by the same name: `studio -connect nas tui`, or `studio -connect nas ls`. This Studio has to run for that.

For the lists, the other Studio has to be as new as this one; from an older one you see the counts. To hear of new ones while Studio's window is not in front, turn on **Tell me when something there waits for me** in **Settings → Other Studios**. The count comes from Studios of the same version or newer; an older one shows only that it is connected.

When the connection is gone, **Other Studios** says why, and Studio connects again by itself. When only you can help, such as with a key that isn't accepted, it waits for **Try again**.

- **It asks for the command's path.** Studio looks for `studio` there, then for `~/.local/bin/studio`. Give another place under **It uses another port or place**.
- **It says the key isn't accepted, but ssh works in your terminal.** Studio has no access to your SSH agent. Start Studio from a terminal where ssh works, or on Linux run `systemctl --user import-environment SSH_AUTH_SOCK` and restart Studio.
- **Previews, apps and DevTools** of the other Studio open here too. If a preview's page says to open it again, as after a restart of this Studio, open it from the other Studio once more. When the two Studios use different ports, the other one has to be of the same version or newer than this one. An app that writes its own full address with the other Studio's port into its pages won't find itself here.
- **Signing in to an MCP server** that opens your browser works on the other Studio's own computer only.
- **Safari** needs macOS 26 to open these addresses. Other browsers have no such limit.
- **The Studio app** opens the other Studio in your browser.
- Phones paired with this Studio don't see the others. Pair them with each.

Anyone who can use the Studio on this computer can use the connected ones too. **Disconnect** forgets one; nothing changes there.

## From another computer's terminal

A computer with Studio installed can pair its terminal with another computer's Studio, over remote access. Turn remote access on there first, as for a phone.

```sh
studio pair https://my-pc.lan:7881
```

Use the address **Settings → Remote access** shows. Then:

1. The terminal prints six words. Check that **Settings → Remote access** on the other computer shows the same ones under the certificate, and type `y`. From then on, the terminal trusts only that certificate for that Studio.
2. Choose **Add a device** there, then **Next**, and type the eight-character code into the terminal.
3. Both now show two words. Choose **Allow** there if they match.

The pairing is kept in the system's keychain. Now put `-connect` before the command:

```sh
studio -connect my-pc tui
studio -connect my-pc ls
studio -connect my-pc approve <id>
```

`my-pc` is the first part of the address; the whole address works too. Set `STUDIO_CONNECT=my-pc` to make it the default. `studio pair` alone lists the pairings.

A terminal can't check a passkey, so it does what a phone without one does: read, chat, approve exact hosts, and start, stop and open computers. `studio rm`, `studio restore` and settings stay on the other computer, or a phone with a passkey, and say so.

Quitting doesn't sign the terminal out. `studio unpair my-pc` removes it from the other computer's devices and forgets it here. When the other computer revokes it, the next command says to pair again.

## Away from home, over WireGuard

Over your router's VPN, the phone reaches the computer at the same name. A router's own WireGuard usually sends the phone to the router for names, so `my-pc.lan` works away from home too. With Tailscale or a WireGuard server on the computer itself, tick its interface under **Listen on** as well.

Remote access is meant for your home network and your own VPN. Don't forward its port on your router to the internet.

## Your own certificate, such as Tailscale's

Devices already trust a certificate from a public authority, such as the one `tailscale cert` makes for the computer's tailnet name. Point Studio at it, and devices that open that name need no Studio CA: **Add a device** goes straight to pairing.

1. Turn on HTTPS certificates for your tailnet in Tailscale's admin console, and tick `tailscale0` under **Listen on**.
2. On the computer running Studio, make the files, as the user Studio runs as or readable by it:

   ```sh
   tailscale cert --cert-file ~/certs/studio-host.tail1234.ts.net.crt \
     --key-file ~/certs/studio-host.tail1234.ts.net.key studio-host.tail1234.ts.net
   ```

3. In **Settings → Remote access → Your own certificate**, enter both paths and choose **Use this certificate**.

Studio says why if it can't use them: a file it can't read, a key that isn't the certificate's, an expired certificate, or a name that doesn't lead to an address remote access listens on. Once it takes them, it shows the names and the date the certificate ends. Devices that open one of those names get it; every other name and address keeps Studio's own certificate.

The address Studio shows moves to the certificate's name, unless you set a **Name** yourself. A phone paired by another name, such as `my-pc.lan`, pairs again by the new one and adds its passkey again there: pairings and passkeys belong to the name a device opens. Or it keeps using the old name.

Tailscale's certificates last 90 days at most. Run `tailscale cert` again before then, such as from a weekly timer: Studio checks the files every 30 seconds and serves the new one. If the new files don't read, it keeps serving the old certificate until it ends, and says so in Settings and in `studio doctor`. **Stop using it** goes back to Studio's own certificate for every name.

## Development builds: `pnpm dev:lan`

The web UI's `pnpm dev:lan` serves Studio on all interfaces over plain HTTP. The login and the session cookie cross the network in clear text, and that cookie works against Studio itself. Use it only on a network you trust, for development, never as your phone's daily path.
