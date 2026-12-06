---
title: Remote access
description: Use Studio from your phone on your home Wi-Fi or over your router's VPN, or from a laptop through an SSH tunnel.
---

Studio answers only on the computer it runs on. There are two ways to use it from elsewhere:

- **From a laptop:** an SSH tunnel gives you all of Studio, previews and DevTools included. Nothing to turn on.
- **From a phone or tablet:** turn on remote access, and pair the device. It follows your teammates, chats and approves, in its own browser, on your home Wi-Fi or over your router's VPN.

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

## From a phone

Remote access is off until you turn it on, and only the computer running Studio can turn it on, add devices or change its settings. A paired phone can read everything Studio shows except secret values, chat, answer questions, approve network requests for an exact host, and start and stop computers. Pushes, rules, settings, secrets and deletes stay on the computer running Studio; the phone shows them greyed out, with the reason.

### Turn it on

1. On the computer running Studio, open **Settings → Remote access**.
2. Under **Listen on**, tick your Wi-Fi, and the VPN you use from outside if it has an interface on this computer (`wg0`, `tailscale0`). Docker's and VMs' bridges wait under **Show all**. Studio listens only on private addresses, never on all of them.
3. Check **Your network's DNS suffix**. Studio suggests the one your router hands out, such as `fritz.box`. Leave it empty if there is none.
4. Choose **Make the CA and turn on**.

Studio makes a certificate authority of its own for remote access. It can only vouch for names ending in `.local`, `home.arpa` and your suffix, and for private addresses, so even if someone stole it, it couldn't stand in for your bank. The suffix is fixed once the CA is made: changing it later means **Make a new CA**, which every device installs again.

The port is Studio's plus 3, so `7881` by default. The name is your router's name for the computer, such as `my-pc.fritz.box`, when it has one; otherwise `my-pc.local`. Use the same address on every device: a device that uses the IP at home and the name away has to pair twice.

**Give the computer a fixed address in your router**, so the phone's bookmark keeps working. Studio follows a new address by itself, but the phone only finds it under the name.

### Add a device

Choose **Add a device**. It takes two steps.

**1. Trust Studio's certificate.** Scan the first QR code with the phone's camera. The phone warns about the certificate once; that's expected. Its page shows six words: install the certificate only if they match the ones on the computer.

- **iPhone and iPad:** tap **Download the profile**, then **Allow**. Open **Settings → Profile Downloaded → Install**, and check that the profile's description shows the same words. Then turn on full trust for Sandbox Studio under **Settings → General → About → Certificate Trust Settings**.
- **Android:** tap **Download the certificate**. Open **Settings → Security → Encryption & credentials → Install a certificate → CA certificate**, and pick the file. The menus differ a little between makers: search Settings for "CA certificate". Chrome trusts it then.
- **Firefox** keeps its own list. On Android, tap the Firefox logo in **Settings → About Firefox** five times, then turn on **Settings → Secret Settings → Use third party CA certificates**. On a computer, import the certificate under **Settings → Privacy & Security → View Certificates → Authorities**.

A phone that already trusts the certificate skips this step.

**2. Pair.** Choose **Next** on the computer. Scan the second QR code, or open the address it shows on the phone and type the eight-character code. Name the phone and tap **Pair**. Both screens now show the same two words: choose **Allow** on the computer if they match. The phone opens Home.

The code works for five minutes, and five wrong tries close it. One pairing is open at a time.

### Devices and the log

**Settings → Remote access** lists the paired devices, with when each was last seen and from where. **Revoke** signs one out at once: its open pages stop, and its next request fails. **Revoke all** signs every device out and turns remote access off. A device unseen for 14 days, or paired 90 days ago, pairs again.

The log below shows pairings, denials, revokes, devices coming from a new address, and failed attempts.

To keep remote access off for one run, start Studio with `-remote=off`.

## Away from home, over WireGuard

Over your router's VPN, the phone reaches the computer at the same name. A FRITZ!Box's WireGuard sends the phone to the box for names, so `my-pc.fritz.box` works away from home too. With Tailscale or a WireGuard server on the computer itself, tick its interface under **Listen on** as well.

Remote access is meant for your home network and your own VPN. Don't forward its port on your router to the internet.

## Development builds: `pnpm dev:lan`

The web UI's `pnpm dev:lan` serves Studio on all interfaces over plain HTTP. The login and the session cookie cross the network in clear text, and that cookie works against Studio itself. Use it only on a network you trust, for development, never as your phone's daily path.
