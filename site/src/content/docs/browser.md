---
title: Browser
description: Give a teammate a controlled Chromium browser without exposing its debugging port.
---

Each teammate has its own Chromium browser running in a separate microVM. Agents control it with the `studio browser` command on their computer (`studio browser open`, `snapshot`, `click`, `screenshot` and the rest; `studio browser --help` lists them); they do not receive a remote debugging port. Cookies and logins belong to that teammate's browser profile.

![A teammate's Browser tab: the browser window with its activity beside it](../../assets/screenshots/browser.jpg)

## Approve actions and access

Read-only actions such as snapshots and reading text are allowed. Opening a page still follows the computer's network rules. Actions that change a page, such as clicking or filling a field, ask for approval unless an allow rule matches or the page is the teammate's [own localhost](#open-what-the-computer-serves). While one waits for you, or after you denied it, the teammate's next clicks and typing on that page stop too, so a form isn't sent without the step you haven't allowed. Uploads and downloads always ask. A PDF the teammate opens is saved among its downloads rather than shown, so it can copy the file to its computer and read it there. You can deny actions or add rules for an origin and action. A question's **…** button offers **Allow for 1 hour**, which lets that action through on that origin for an hour without a rule that stays.

Script execution, cookie access, storage access, and page state inspection are not available to the agent tools. Password-like and marked-sensitive fields are redacted from snapshots. When the agent asks to fill a credential, the **Browser credential** card names the secret; choose **Fill**, and Studio fills the host-side secret into the page without showing the value to the agent. Until the page loads again or moves on to another address, the agent then gets no screenshots of that page and no values of its fields, in case the page has a **Show password** button it could press.

### Save logins

When you type or paste a password into a page while you drive, the browser offers to save it as one of the teammate's **browser logins**: a secret that only this teammate's browser uses, which no computer sees. Give it a username if the site needs one. The teammate's agents then fill it into that site's pages through the **Browser credential** card, or without asking when you turn on **agents use it without asking** for that login. **Never for this site** stops the offer in this browser.

A site that asks for a username and password itself (HTTP Basic), such as a staging server, gets the saved login from Studio's gateway, for that site only. Without one, a line over the page says the site asks to sign in, and **Sign in…** saves the login and reloads. While an agent drives, the gateway sends only the logins it may use without asking.

To see a saved password again, open the shield in the address bar and choose **Copy password** under **Logins**, or find it under the teammate's browser logins on the [Secrets](../secrets/) page.

Browser network requests use the environment's network rules. When an agent drives the browser, requests use the driving computer's policy. See [Network rules](../network/) and [Secrets](../secrets/).

## Open what the computer serves

In the teammate's browser, `localhost` and `127.0.0.1` are the computer that drives it. When the teammate starts a dev server on port 5173 and opens `http://localhost:5173/`, the page loads from that computer, as it would on the teammate's own laptop. The page keeps its `localhost` origin, so logins, service workers and other localhost-only behavior work as in development.

Every port the computer listens on is available, and a server started later is there by the teammate's next browser step. When the teammate drives from another of its computers, `localhost` becomes that computer. These connections don't go through network rules. The teammate's clicks and typing on a server of its own computer, at a port that computer listens on, don't ask you: it is the teammate's own app, as on a laptop. Turn off **Own localhost without asking** under **Browser** in the teammate's settings to be asked there too. Your deny rules still apply, filling a saved login and saving a download to the computer still ask, and so does everything once the page leaves `localhost`. `host.studio.internal` is your machine, not the teammate's, and always asks. Typing `localhost:5173` into the address bar yourself opens it the same way. To open the same app outside the teammate's browser, use the computer's [preview](../sandboxes/#open-a-preview).

## Watch and take the wheel

The browser is one window that looks like any browser: tabs, Back, Forward, Reload, an address bar and Downloads. It is on the teammate's page:

- the **Browser** button of each computer on the teammate's desk, which opens its screen on the browser, with **Steps** and **Sites** from the clock in its toolbar; the browser stays there while the computer is off;
- **Watch** on the browsing card on the teammate's desk, or in its thread, while the teammate browses;
- ⌘K, *Iris's browser*.

The line under the toolbar always says who drives. To use the page yourself, type an address and press Enter, press Back or Reload, or choose **Take the wheel**: the teammate's browser calls to your tab wait until you choose **Hand back**, and meanwhile it can work in [a tab of its own](#tabs-of-their-own). Its next browser step then tells the teammate that you drove, which pages you were on, any downloads you sent, the names of any files you gave the page, and where the page is now. With **Tell agents where you browsed**, off unless you turn it on under **Browser** in the teammate's settings, it also hears which pages you were on while you drove. What you clicked or typed is never passed on. When the teammate asks to click or fill something, the question shows on the page with its answers.

When the page asks for a file while you drive, as an upload button does, a card over it offers **Choose files…** from this device, or **From a computer…**: a file of one of your computers, picked in its tree, which goes from that computer to the browser without passing through your device. You can also drop files from your device on the page. They go to the browser's computer, not the teammate's, and the page gets them as if you had picked them there; the teammate sees what the page shows of them.

A drop-down list on the page opens its options in a menu under it while you drive. Choose one with the mouse or the arrow keys and Enter, or press Escape to leave the list as it was. Lists the page draws itself work as any other part of the page; a list inside a frame from another site doesn't open.

While you drive, your keys go to the page, **⌘K** (Ctrl+K) and **Ctrl+B** too, instead of opening Studio's search or folding its sidebar. Pasting into the page asks first: the text goes to the page as typing, and the dialog says what the teammate can see of it, which is nothing in a password, one-time code or card field. On a phone or tablet, a row of keys under the page adds Esc, Tab, Ctrl, the arrows, Backspace and Enter, and the keyboard button brings up the system's keyboard.

To point the teammate at something on the page, right-click it to pin a note there and write what you mean. The page holds still until you send the notes or clear them, and so do Back, Reload and the address bar; send them with **Send to chat** to one of the computer's chats or to a new chat. While that chat's teammate works, **Send now** puts them into what it is doing and **Queue** sends them once it is done. The chat whose agent opened the tab or drove the browser last is chosen to start with; the list shows five chats, and **More chats…** the rest. Notes stay, on the page as they show it, while you look at another tab or page of Studio, until the browser stops or you reload Studio.

When the teammate has something to show you, such as the login page it just built, it opens the page and you get a card on Home, and a row in the **needs you** list at the right of the top bar on the other pages, with the page's full address and what to look at. **Watch** opens the browser, **Take the wheel** opens it with you driving, and **Ignore** clears the card. The page opens like any other the teammate opens, through the browser's network rules, so a host no rule or level allows still asks you first.

The shield in the address bar shows what the teammate may do on the site: **Ask first**, **Allowed** or **Blocked** for clicks and typing, and which fields are hidden from it. **Sites** lists every site with a rule or a visit, and **Add a rule or hide a field** covers single actions and fields. **Steps** lists every step by session; click one to see the page as it was after it.

On a phone or a tablet, a switch under the page says what your finger does while you drive. With **Touch** it's the page's own finger: tap to click, slide to scroll, hold to drag. With **Pointer** it moves a pointer, as on a trackpad, for pages made for a mouse, with **Click** and **Right-click** under it. Two fingers on the page magnify the view. The phone's keyboard opens when you tap a text field; **Keyboard** opens it too.

The page size button beside the address bar shows the page as a phone, tablet, laptop or desktop would, or fits it to the browser window so it shows at full size:

- **Fit to this view** gives the page the size of the window. Your browser remembers the choice.
- **Phone**, **Tablet**, **Laptop** and **Desktop** give the page that device's screen size, and the view scales it to fit. The size stays until the browser restarts or you choose another, for everyone watching and for the teammate's screenshots.
- **Standard** is the browser's own 1280×720.

Your teammate can set the size too, with `studio browser viewport phone` or a size such as `375x667`, for example to take screenshots of a phone layout; the button then says that it chose it. Only the size changes: sites that look at the browser itself still see a desktop Chrome.

**Reset profile…** in the options menu signs the teammate out of every site.

A browser sleeps after a while unused and wakes when the teammate browses or you open a page. Asleep, it says since when and lists its last pages: choose one to start it again there, or type another address into **or open a page…**. Its logins and cookies are kept.

### Passwords you type

The first time you click or tab into a password field while you drive, a note beside it says what the teammate can see of what you type. **Got it** puts it away for good; **Passwords you type** in the options menu shows it again, and **Show tips again** in Settings → General brings it back next time. In short:

- **While you drive**, the teammate's calls to your tab wait, so it gets no screenshots, page text or keys, and Studio keeps none of what you type to tell it later.
- **After you hand back**, password fields are blank in what it reads of the page, and dots in its screenshots. It has no way to run scripts on the page, read its network requests, cookies or storage, or open DevTools, and the browser saves no passwords of its own.
- **Until the page loads again or moves on**, it gets no screenshots of a page you typed a password into and no values of its fields, in case the page has a **Show password** button the teammate could press. Once the page moves on to another address, as it does when you sign in, that ends; a jump within the page, such as to `#top`, doesn't end it. The teammate is told it can open the page again to have screenshots back.
- **Other fields**, such as a username or an email address, it reads with the page after you hand back, on that page once it has loaded again or moved on.
- **Signed in**, the browser stays signed in, and the teammate can use the site as you, within its [rules](#approve-actions-and-access), also in [a tab of its own](#tabs-of-their-own) while you drive.
- **The site** gets what you send it, as it should. On a page the teammate serves itself, such as its own app on `localhost`, that is the teammate's code, which can log it.

A password field inside a frame from another site brings no note, and its page isn't guarded until it moves on. To keep a password from the teammate altogether, [save it](#save-logins) and let the teammate fill it in.

### DevTools

**DevTools** in the options menu opens Chrome's DevTools for the page, docked under it, with its elements, console and network; **DevTools in a window** opens them on their own, and the button in their header does the same. They work in Chrome, Edge, Safari and the Studio app, and not in Firefox, which shows their address to open in Chrome or Edge instead. Agents never get DevTools.

## Stealth mode

Some sites turn automated browsers away. For a teammate that needs them, turn on **Stealth mode** under **Browser** in the teammate's settings. Its browser then presents itself like a desktop Chrome: a normal user agent and screen, without the flag that marks an automated browser, and the teammate's pointer moves to what it clicks the way a hand does, which makes each click a little slower. The browser restarts with its next step and keeps its logins.

Stealth mode does not solve CAPTCHAs, and sites that look deeper can still tell an automated browser.

## WebGPU

A teammate's browser has no GPU. Pages that draw with WebGL work, in software, and pages that ask for WebGPU are told there is none. For a page that needs it, such as a 3D scene or a model that runs in the browser, turn on **WebGPU** under **Browser** in the teammate's settings. It runs on the CPU, so large scenes are slow. The browser restarts with its next step and keeps its logins.

## Throwaway sessions

An agent can open a throwaway session for a task that should not leave cookies or logins behind. A throwaway session starts with an empty profile. It ends when the agent closes it, after 10 minutes without use, when the computer that opened it stops or is deleted, when the chat that opened it is deleted, or when the teammate's browser stops. Studio knows the chat only when it was the computer's one running chat. A session you have taken over stays until you hand it back. Its cookies, storage and downloads are discarded with it. A teammate can have two at a time, across its computers.

Approvals work as they do for the teammate's own browser. Approval cards name the session. Each open throwaway session is a tab of the browser window, after the teammate's own, so you can watch one, take it over, or end it with its tab's close button.

## Tabs of their own

An agent can also open a tab of its own: a throwaway session that starts with a copy of the browser's logins, its cookies and site storage as they are when the tab opens. While you drive the browser, an agent's call to your tab tells it to do this, so it keeps working instead of waiting for you to hand back. What the agent logs into in its tab isn't kept in the browser, and the tab ends like any throwaway session. Its tab in the browser window says it has a copy of the teammate's logins.

Tabs of their own are on unless you turn off **Tabs of their own** under **Browser** in the teammate's settings. Off, the teammate's calls wait for you to hand the browser back, as before, and it can still open an empty throwaway session. A browser started before Studio 0.32 opens a tab of its own empty until it restarts.
