---
title: Apps
description: Small tools your teammates build for you, open from Studio and keep up to date, as a page or as a program on their computer.
---

A teammate can build you a small tool and look after it: a page that follows prices, a form that files your receipts, a board of what is left to do. You open it from **Apps** in the sidebar, and it stays there.

## Get one

Ask for it, for example "make an app that shows this week's prices, and update it every morning". Your teammate builds it and proposes it. The card on Home shows what the app is, and for one with a program the command, its port and when it runs. **Add app** puts it on the Apps page; **Decline…** takes a note that says why. Nothing is there before you add it.

A teammate whose [settings live in its Studio repository](../teammates-providers/) proposes the app's file instead. The card then says **Merge**.

Your teammate can improve the app at any time without asking: its page, its code and the command that runs it. It asks again when it wants to change what the app is called, what it opens, or when it runs. A teammate keeps up to eight apps.

## Two kinds of apps

- **A page.** It is a file of the teammate's Studio repository, and the app shows the newest one. It opens at once, with the teammate's computer off, and also on a [paired phone](../remote-access/). It can't reach the internet or anything else in Studio. The teammate updates its numbers by pushing them.
- **A program.** It runs on the teammate's computer, under that computer's [network rules](../network/), and can save what you enter. Opening it starts the computer if it is off, then the program; that takes a moment, and the app says **Starting…**. It opens on the machine that runs Studio; [let your devices open it too](#on-your-phone) if you want.

Either way Studio's own bar above it says **App by** your teammate, so you always know whose page you are looking at.

## When a program runs

Most start when you open them and stop half an hour after you last used them, or after the time the card said. Only the program stops, not the teammate's computer. The next time you open the app, it starts again.

Some run for as long as the computer does, for example to collect something in the background. They start with the computer and stop with it. They don't keep the computer on: if you stop it, or your machine sleeps, the app is off until the computer runs again.

Under **⋯** in the bar are **Restart**, **Stop** and **Logs**, and the line that says when the app runs.

If a program fails, the app says why, such as *It exited with code 1 before it answered on port 8000*, with **Restart** and **Logs**. Studio starts one that crashes again by itself, a few times in a row, and then tells your teammate in the chat it was made in, so it can mend it.

The program opens as a [preview](../sandboxes/#open-a-preview), so previews have to be on under **Settings → General**. If they are off, the app's page offers to turn them on.

## On your phone

An app that is a page opens on a [paired device](../remote-access/) like anything else in Studio.

An app with a program opens there once you allow it: on the computer running Studio, open the app and tick **Also on paired devices** under **⋯**. [Remote access](../remote-access/) has to be on, with a name such as `my-pc.lan`. On the phone, the app's page then has **Open**, which opens it in a tab of its own.

- Each app gets its own port, from 7900 on. If the computer has a firewall, let that port in on your home network.
- While an app is open to your devices, they reach Studio by its name only, no longer by an address such as `192.168.178.20`. A phone paired by the address pairs again by the name.
- The phone needs Studio's certificate, also if Studio itself uses [your own](../remote-access/#your-own-certificate-such-as-tailscales).
- After eight hours, open the app from Studio again.

Your teammate wrote that page, so treat it like any other website: it can't reach Studio or your other apps, but don't type a password of yours into it. If you open other services at the same address, such as a home automation server on this computer, the page may be able to read cookies they leave for scripts. Open those by their name, or leave the switch off.

Untick it to close the app to all devices at once.

## Remove one

**Remove the app…** under **⋯** takes it out of Studio and stops its program. Its code and what it saved stay with your teammate, who can propose it again.
