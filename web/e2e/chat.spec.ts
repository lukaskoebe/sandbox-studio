import {
  addTeammate,
  composingEnter,
  expect,
  sandboxName,
  shoot,
  test,
} from "./fixtures"
import type { Locator } from "@playwright/test"

// The e2e build's guest answers a chat's acp stream with a scripted ACP agent
// (internal/e2e/acp.go) instead of the harness's adapter. Every prompt plays the same turn.
const greeting = "Hello from the scripted agent. I need to run the tests first."
const tool = "Run make test"
const command = "make test 2>&1 | tee test.log"
const done = "The tests passed."

test("a chat's agent answers, asks for a permission and goes on once allowed", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  // Links to the sandbox's servers are buttons only while previews are on.
  await api.json("PUT", "/api/system/previews", { enabled: true })
  const name = `Chatty ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("chat"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main
    .getByRole("textbox", { name: "Message" })
    .fill("Please run the tests")
  await main.getByRole("button", { name: "Send" }).click()

  await expect(main).toContainText(greeting)
  // The step it asks about and the ask are one card, which says what it waits for.
  const ask = main.getByRole("group", { name: `${name} asks before going on` })
  await expect(ask).toContainText(tool)
  await expect(ask.getByTestId("ask-status")).toHaveText(
    /^asks before running · \d+:\d\d$/
  )
  await expect(main.getByText(/^Needs you/)).toHaveCount(0)
  // The card shows what Allow runs, not only the agent's title for it.
  await expect(main.locator("pre", { hasText: command })).toBeVisible()
  // The agent waits for the answer.
  await expect(main).not.toContainText(done)

  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main).toContainText(done)
  // The closing message's markdown table is a table.
  const table = main.getByRole("table")
  await expect(table.getByRole("columnheader")).toHaveText([
    "Package",
    "Result",
  ])
  await expect(table.getByRole("cell")).toHaveText(["./... | tee", "ok"])
  // A link to a server in the sandbox opens its preview, on that page.
  const opened = page.waitForRequest(
    (r) =>
      r.method() === "POST" &&
      r.url().includes(`/sandboxes/${id}/previews/5173/open?path=%2Flogin`)
  )
  const popup = page.waitForEvent("popup")
  await main
    .getByRole("button", { name: "http://localhost:5173/login" })
    .click()
  await opened
  // Closing the popup while it loads can hang in CI; it closes with the context.
  await popup
  await expect(
    main.getByRole("button", { name: "Allow once", exact: true })
  ).toHaveCount(0)
  // Once the agent writes again, its steps fold into a row that opens to them, the answer
  // among them.
  const steps = main.getByRole("button", {
    name: /^Worked for \d+s · 2 steps$/,
  })
  await expect(steps).toBeVisible()
  await expect(main).not.toContainText("Allowed")
  await steps.click()
  await expect(
    main.getByRole("button", { name: `Allowed · ${tool}` })
  ).toBeVisible()

  // The screenshot the message shows is copied out of the computer and shown, larger on a click.
  const shot = main.getByRole("img", {
    name: "The checkout page after the change",
  })
  await expect(shot).toBeVisible()
  await expect
    .poll(() => shot.evaluate((img: HTMLImageElement) => img.naturalWidth))
    .toBe(240)
  await shot.click()
  const large = page.getByRole("dialog", {
    name: "The checkout page after the change",
  })
  const larger = large.getByRole("img", {
    name: "The checkout page after the change",
  })
  await expect(larger).toBeVisible()
  // It downloads under its file's name, and copies as a PNG, from its buttons or its menu.
  const [download] = await Promise.all([
    page.waitForEvent("download"),
    large.getByRole("link", { name: "Download" }).click(),
  ])
  expect(download.suggestedFilename()).toBe("checkout.png")
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"])
  await larger.click({ button: "right" })
  await page.getByRole("menuitem", { name: "Copy image" }).click()
  await expect(page.getByText("Picture copied")).toBeVisible()
  expect(
    await page.evaluate(async () => {
      const [item] = await navigator.clipboard.read()
      return item.types
    })
  ).toContain("image/png")
  await page.keyboard.press("Escape")
  await expect(large).toHaveCount(0)

  // On a phone it is as large as the picture too, not squeezed into half the screen.
  await page.setViewportSize({ width: 390, height: 844 })
  await shot.click()
  await expect(larger).toBeVisible()
  await expect
    .poll(async () => Math.round((await larger.boundingBox())!.width))
    .toBe(240)
  await page.keyboard.press("Escape")
  await expect(large).toHaveCount(0)

  const agents = (await api.guest(id)).acp
  expect(agents).toHaveLength(1)
  expect(agents[0].chat).toBe(chat.id)
  expect(agents[0].prompts).toHaveLength(1)
  expect(JSON.stringify(agents[0].prompts[0])).toContain("Please run the tests")
  expect(agents[0].outcomes).toEqual([
    { outcome: { outcome: "selected", optionId: "allow" } },
  ])
})

// An agent's question with labelled options, as OpenCode's ACP layer asks one, is a card that
// shows the labels and sends back the options' values. A question Studio can't show is
// cancelled, and the chat says so.
test("an agent's question shows its labelled options and answers with their values", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Asker ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("ask"), teammate)
  await api.guestReady(id)
  await api.json("PUT", `/api/e2e/sandboxes/${id}/asks`, { on: true })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Set up the app")
  await main.getByRole("button", { name: "Send" }).click()

  await expect(main).toContainText("asked a question Studio can't show")
  await expect(main).toContainText("Which database should the app use?")
  await expect(main.getByText("A server of its own")).toBeVisible()
  await main.getByRole("radio", { name: /PostgreSQL/ }).click()
  await main.getByRole("button", { name: "Next" }).click()
  await main.getByRole("checkbox", { name: /A job queue/ }).click()
  await main.getByRole("button", { name: "Send answer" }).click()

  await expect(main).toContainText("Thanks, I'll set it up that way.")
  // The answered card folds into the turn's steps, and shows the labels there.
  await main.getByRole("button", { name: /^Worked for/ }).click()
  await main
    .getByRole("button", {
      name: "Answered · Which database should the app use?",
    })
    .click()
  const answered = main.getByRole("definition")
  await expect(answered.first()).toHaveText("PostgreSQL")
  await expect(answered.nth(1)).toHaveText("A job queue")
  const agents = (await api.guest(id)).acp
  expect(agents[0].answers).toEqual([
    { action: "cancel" },
    { action: "accept", content: { db: "pg", extras: ["queue"] } },
  ])
})

test("a message sent while the agent works goes into its turn, or with Alt waits for it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Steered ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("steer"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  await box.fill("Please run the tests")
  // The Enter that ends an input method's composition, as Safari sends it, sends nothing.
  expect(await composingEnter(box)).toBe(true)
  await expect(box).toHaveValue("Please run the tests")
  await box.press("Enter")
  // The turn waits for a permission, so it keeps running; the composer's keys say what
  // sending does meanwhile.
  const ask = main.getByRole("group", { name: `${name} asks before going on` })
  await expect(ask).toBeVisible()
  await expect(box).toHaveAttribute("placeholder", `Steer ${name}…`)
  await expect(main.getByText("Enter steers · Alt+Enter waits")).toBeVisible()
  await expect(
    main.getByRole("button", { name: "Stop", exact: true })
  ).toBeVisible()

  // Enter steers: the message goes into the running turn and shows there.
  await box.fill("Then fix the lint")
  await box.press("Enter")
  await expect(box).toHaveValue("")
  await expect(main.getByText("Then fix the lint")).toBeVisible()
  // The call it asks about hasn't run yet: it is still the card, and no row says it worked.
  await expect(ask).toContainText(tool)
  await expect(main.getByText(/Worked/)).toHaveCount(0)
  const queued = main.getByRole("region", { name: "Queued messages" })
  await expect(queued).toBeHidden()

  // Alt waits for the turn to end.
  await box.fill("Then update the docs")
  await box.press("Alt+Enter")
  await expect(box).toHaveValue("")
  await box.fill("And write a changelog")
  await main
    .getByRole("button", { name: "Send now", exact: true })
    .click({ modifiers: ["Alt"] })
  await expect(queued).toContainText("2 queued")
  await expect(queued).toContainText("Then update the docs")
  await expect(queued).toContainText("And write a changelog")

  // Edit takes a message back into the composer.
  await queued
    .getByRole("listitem")
    .filter({ hasText: "And write a changelog" })
    .getByRole("button", { name: "Edit queued message" })
    .click()
  await expect(box).toHaveValue("And write a changelog")
  await expect(queued).toContainText("Queued: sent when")
  await expect(queued).not.toContainText("And write a changelog")
  await box.fill("")

  // Send now puts a waiting message into the running turn.
  await box.fill("Also bump the version")
  await box.press("Alt+Enter")
  const waiting = queued
    .getByRole("listitem")
    .filter({ hasText: "Also bump the version" })
  await waiting.getByRole("button", { name: "Send queued message now" }).click()
  await expect(waiting).toHaveCount(0)

  // Once the turn ends, the queued message goes as the next turn.
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main).toContainText(done)
  await expect(queued).toBeHidden()
  await expect(
    main.getByRole("button", { name: "Allow once", exact: true })
  ).toHaveCount(1)
  const agents = (await api.guest(id)).acp
  expect(JSON.stringify(agents[0].steers)).toContain("Then fix the lint")
  expect(JSON.stringify(agents[0].steers)).toContain("Also bump the version")
  expect(agents[0].prompts).toHaveLength(2)
  expect(JSON.stringify(agents[0].prompts[1])).toContain("Then update the docs")
  expect(JSON.stringify(agents[0].prompts)).not.toContain("changelog")
})

test("sending in a long chat takes it to its end, and it follows the reply", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  await page.setViewportSize({ width: 1280, height: 640 })
  const name = `Long ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("long"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  const allow = main.getByRole("button", { name: "Allow once", exact: true })
  for (const [i, text] of ["First request", "Second request"].entries()) {
    await box.fill(text)
    await box.press("Enter")
    await expect(allow).toHaveCount(1)
    await allow.click()
    await expect(main.getByText(done)).toHaveCount(i + 1)
  }

  // Sent from further up, a message takes the chat to its end, and the chat stays there as
  // the reply comes: it doesn't hold the message at the top and then jump once the reply
  // fills the screen.
  await page.reload()
  const messages = main.getByRole("region", { name: "Messages" })
  await expect(messages.getByText(done)).toHaveCount(2)
  await messages.evaluate((el) => (el.scrollTop = 0))
  const atEnd = () =>
    messages.evaluate(
      (el) => el.scrollHeight - el.clientHeight - el.scrollTop <= 2
    )
  await box.fill("Third request")
  await box.press("Enter")
  await expect(messages.getByText("Third request")).toBeVisible()
  await expect.poll(atEnd).toBe(true)
  // The agent thinks a moment before it answers, as real ones do.
  await expect(allow).toHaveCount(1)
  await expect(allow).toBeInViewport()
  await expect.poll(atEnd).toBe(true)
  await allow.click()
  await expect(messages.getByText(done)).toHaveCount(3)
  await expect.poll(atEnd).toBe(true)
  await expect(messages.getByText("First request")).not.toBeInViewport()
})

test("a chat keeps what was typed but not sent while the user is elsewhere", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Drafty ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("draft"), teammate)
  await api.guestReady(id)
  const chats = await Promise.all(
    [0, 1].map(
      async () =>
        (await api.json<{ id: string }>(
          "POST",
          `/api/environments/${env}/sandboxes/${id}/chats`
        ))!
    )
  )
  const box = page.getByRole("main").getByRole("textbox", { name: "Message" })

  await page.goto(`/e/${env}/chats/${chats[0].id}`)
  await box.fill("Half a thought")
  // Each chat has its own draft.
  await page.goto(`/e/${env}/chats/${chats[1].id}`)
  await expect(box).toHaveValue("")
  await page.goBack()
  await expect(box).toHaveValue("Half a thought")
  // It outlives a reload of the tab, and a sent message clears it.
  await page.reload()
  await expect(box).toHaveValue("Half a thought")
  await box.press("Enter")
  await expect(box).toHaveValue("")
  await page.reload()
  await expect(page.getByRole("main")).toContainText("Half a thought")
  await expect(box).toHaveValue("")
})

const caretOf = (box: Locator) =>
  box.evaluate((el: HTMLTextAreaElement) => el.selectionStart)

// Up with the caret at the start walks back through what the user sent, as a shell's history
// does, and Down at the end forward again, back to what was being typed; elsewhere they move
// the caret.
test("Up and Down at the composer's ends recall the messages sent before", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Recall ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("recall"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })

  await page.goto(`/e/${env}/chats/${chat.id}`)
  await box.press("ArrowUp")
  await expect(box).toHaveValue("")
  for (const text of ["First question", "Second question"]) {
    await box.fill(text)
    await box.press("Enter")
    await expect(box).toHaveValue("")
    await expect(main).toContainText(text)
  }

  await box.press("ArrowUp")
  await expect(box).toHaveValue("Second question")
  await box.press("ArrowUp")
  await expect(box).toHaveValue("First question")
  // The oldest stays; Down goes forward and at last empties the box.
  await box.press("ArrowUp")
  await expect(box).toHaveValue("First question")
  // The caret follows the text to its end, from where Down goes on.
  await expect.poll(() => caretOf(box)).toBe("First question".length)
  await box.press("ArrowDown")
  await expect(box).toHaveValue("Second question")
  await expect.poll(() => caretOf(box)).toBe("Second question".length)
  await box.press("ArrowDown")
  await expect(box).toHaveValue("")

  // A recalled message that was edited is a draft: the arrows move the caret in it, and only
  // at its very start does Up recall again.
  await box.press("ArrowUp")
  await box.pressSequentially(" again")
  await box.press("ArrowUp")
  await expect(box).toHaveValue("Second question again")
  await expect.poll(() => caretOf(box)).toBe(0)
  // A draft is kept as the newest entry: Up at its start recalls, Down comes back to it.
  await box.fill("Something new")
  await box.press("Home")
  await box.press("ArrowUp")
  await expect(box).toHaveValue("Second question")
  await box.press("ArrowDown")
  await expect(box).toHaveValue("Something new")
  await box.fill("")

  // A recalled message over several lines: right after the recall, Up walks on; once the
  // caret moved, the arrows move it through the lines, and recall only at the very start.
  const long = Array.from({ length: 3 }, (_, i) => `Line ${i + 1}`).join("\n")
  await box.fill(long)
  await box.press("Enter")
  await expect(box).toHaveValue("")
  await box.press("ArrowUp")
  await expect(box).toHaveValue(long)
  await box.press("ArrowUp")
  await expect(box).toHaveValue("Second question")
  await box.press("ArrowDown")
  await expect(box).toHaveValue(long)
  await box.press("ArrowLeft")
  await box.press("ArrowUp")
  await expect(box).toHaveValue(long)
  await box.press("ArrowDown")
  await expect(box).toHaveValue(long)
  await box.press("ArrowUp")
  await box.press("ArrowUp")
  await expect(box).toHaveValue(long)
  await box.press("Home")
  await expect.poll(() => caretOf(box)).toBe(0)
  await box.press("ArrowUp")
  await expect(box).toHaveValue("Second question")
  await box.press("ArrowDown")
  await box.press("ArrowDown")
  await expect(box).toHaveValue("")

  // Another tab has no history of its own: the chat's messages serve.
  await page.evaluate(() => sessionStorage.clear())
  await page.reload()
  await expect(main).toContainText("Line 3")
  await box.press("ArrowUp")
  await expect(box).toHaveValue(long)
  await box.press("ArrowUp")
  await expect(box).toHaveValue("Second question")
})

// The teammate's home is quiet until a thread has something this browser hasn't seen: then its
// card says New, until it is opened.
test("a long chat opens on its last turns and loads the earlier ones", async ({
  page,
  api,
  env,
}) => {
  await page.setViewportSize({ width: 1280, height: 640 })
  const teammate = await addTeammate(
    api,
    env,
    `Paged ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("paged"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/e2e/chats/${chat.id}/turns`, { count: 45 })

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const messages = page
    .getByRole("main")
    .getByRole("region", { name: "Messages" })
  await expect(messages.getByText("Answer 45", { exact: true })).toBeVisible()
  // The last 40 turns are loaded, the 5 before them only counted.
  await expect(messages.getByText("Request 6", { exact: true })).toHaveCount(1)
  await expect(messages.getByText("Request 5", { exact: true })).toHaveCount(0)
  const earlier = messages.getByRole("button", {
    name: "Load earlier · 5 more turns",
  })
  await expect(earlier).toHaveCount(1)
  await expect(messages).toContainText(
    "Scrolling up to this line loads them too"
  )

  // Scrolling up to the row loads them.
  await messages.hover()
  await page.mouse.wheel(0, -100_000)
  await expect(messages.getByText("Request 1", { exact: true })).toHaveCount(1)
  await expect(earlier).toHaveCount(0)

  // So does the button, after a reload, and the reading place stays.
  await page.reload()
  await expect(messages.getByText("Answer 45", { exact: true })).toBeVisible()
  await earlier.click()
  await expect(messages.getByText("Request 1", { exact: true })).toHaveCount(1)
  await expect(earlier).toHaveCount(0)
  await expect(
    messages.getByText("Request 6", { exact: true })
  ).toBeInViewport()
  await expect(
    messages.getByText("Request 1", { exact: true })
  ).not.toBeInViewport()
})

test("a button goes from one of the user's messages to the one before, past what is loaded", async ({
  page,
  api,
  env,
}) => {
  await page.setViewportSize({ width: 1280, height: 640 })
  const teammate = await addTeammate(
    api,
    env,
    `Jump ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("jump"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/e2e/chats/${chat.id}/turns`, { count: 45 })

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const messages = page
    .getByRole("main")
    .getByRole("region", { name: "Messages" })
  await expect(messages.getByText("Answer 45", { exact: true })).toBeVisible()
  const back = page.getByRole("button", { name: "Your message before this" })
  const end = page.getByRole("button", { name: "Scroll to end" })
  // At the end there is nothing to go back from.
  await expect(back).toHaveCount(0)
  // The user's message at the top of the view.
  const top = () =>
    messages.evaluate((box) => {
      const at = box.getBoundingClientRect().top
      return [...box.querySelectorAll("[data-own]")]
        .find((m) => m.getBoundingClientRect().top >= at)
        ?.textContent.match(/Request \d+/)?.[0]
    })

  await messages.hover()
  await page.mouse.wheel(0, -300)
  await expect(back).toBeVisible()
  await shoot(
    page,
    "chat-jump-back",
    async () => {
      await expect(back).toBeVisible()
    },
    test.info().outputDir
  )
  await back.click()
  const from = Number((await top())?.split(" ")[1])
  expect(from).toBeGreaterThan(6)
  expect(from).toBeLessThan(45)
  for (let n = from - 1; n >= 6; n--) {
    await back.click()
    await expect.poll(top).toBe(`Request ${n}`)
  }
  // Request 6 is the first one loaded: the one before comes with the earlier turns.
  await back.click()
  await expect.poll(top).toBe("Request 5")

  await end.click()
  await expect(
    messages.getByText("Answer 45", { exact: true })
  ).toBeInViewport()
  await expect(back).toHaveCount(0)
})

test("the button to the user's message before finds one behind pages of scheduled runs", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Runs ${Math.random().toString(36).slice(2, 6)}`
  )
  const id = await api.createSandbox(sandboxName("runs"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  const turns = `/api/e2e/chats/${chat.id}/turns`
  await api.json("POST", turns, { count: 5 })
  await api.json("POST", turns, { count: 90, runs: true })

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const messages = page
    .getByRole("main")
    .getByRole("region", { name: "Messages" })
  await expect(messages.getByText("Answer 90", { exact: true })).toBeVisible()
  await expect(messages.locator("[data-own]")).toHaveCount(0)
  await messages.hover()
  await page.mouse.wheel(0, -300)
  // 40 turns are loaded, and the next 40 hold none of the user's either.
  await page.getByRole("button", { name: "Your message before this" }).click()
  await expect(
    messages.getByText("Request 5", { exact: true }).first()
  ).toBeInViewport({ timeout: 15_000 })
  await shoot(
    page,
    "chat-jump-past-runs",
    async () => {
      await expect(messages.locator("[data-own]")).toHaveCount(5)
    },
    test.info().outputDir
  )
})

test("the teammate's home marks only the threads with something new", async ({
  page,
  api,
  env,
}) => {
  const name = `Marked ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("marks"), teammate)
  await api.guestReady(id)
  const chats = `/api/environments/${env}/sandboxes/${id}/chats`
  const first = (await api.json<{ createdAt: string }>("POST", chats))!
  // Chats from the second of the first visit count as new, as createdAt has whole seconds, so
  // the visit waits for the next one.
  const next = Date.parse(first.createdAt) + 1000 - Date.now()
  if (next > 0) await page.waitForTimeout(next)

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const cards = page.getByRole("button", { name: /^New chat/ })
  const news = page.getByTitle("New since you last looked")
  await expect(cards).toHaveCount(1)
  await expect(news).toHaveCount(0)

  // A thread that starts while the page is open is new.
  const fresh = (await api.json<{ id: string }>("POST", chats))!
  await expect(cards).toHaveCount(2, { timeout: 15_000 })
  await expect(news).toHaveCount(1)
  await cards.filter({ has: news }).click()
  await expect(page).toHaveURL(new RegExp(`thread=${fresh.id}`))
  await page
    .getByRole("navigation", { name: "Where you are" })
    .getByRole("button", { name, exact: true })
    .click()
  await expect(cards).toHaveCount(2)
  await expect(news).toHaveCount(0)
})

test("the first thread of a teammate without any is new, though the page lists it late", async ({
  page,
  api,
  env,
}) => {
  const name = `Unmarked ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("first"), teammate)
  await api.guestReady(id)

  // The visit: no thread yet, so the page lists none.
  await page.goto(`/e/${env}/teammates/${teammate}`)
  await expect(
    page.getByText(`This is where you and ${name} talk.`)
  ).toBeVisible()
  // The list of threads comes late, a second after the first thread started.
  let release = () => {}
  const held = new Promise<void>((r) => (release = r))
  const list = `/api/environments/${env}/chats`
  await page.route(
    (u) => u.pathname === list,
    async (route) => {
      await held
      await route.continue()
    }
  )
  const fresh = (await api.json<{ createdAt: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  const next = Date.parse(fresh.createdAt) + 1100 - Date.now()
  if (next > 0) await page.waitForTimeout(next)
  release()

  const cards = page.getByRole("button", { name: /^New chat/ })
  await expect(cards).toHaveCount(1, { timeout: 15_000 })
  await expect(page.getByTitle("New since you last looked")).toHaveCount(1)
})

test("a message on the teammate's home starts a thread and opens it", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Opened ${Math.random().toString(36).slice(2, 6)}`
  )
  const sbName = sandboxName("opened")
  await api.guestReady(await api.createSandbox(sbName, teammate))

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const main = page.getByRole("main")
  await expect(main.getByText("Starts a new thread on")).toBeVisible()
  await expect(
    main.getByRole("button", { name: `Computer: ${sbName}` })
  ).toBeVisible()
  const box = main.getByRole("textbox", { name: "Message" })
  await box.fill("Please run the tests")
  await box.press("Enter")

  // The thread opens at once, with the message, and sends it from there.
  await expect(page).toHaveURL(/[?&]thread=/)
  const messages = main.getByLabel("Messages")
  await expect(messages.getByText("Please run the tests")).toBeVisible()
  await expect(main).toContainText(greeting)
  await expect(messages.getByText("Please run the tests")).toHaveCount(1)
  await page.waitForTimeout(1500)
  await expect(page).toHaveURL(/[?&]thread=/)
})

test("the composer says how full the agent's context is, and compacts it", async ({
  page,
  api,
  env,
}) => {
  const name = `Packer ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("packer"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  // Nothing to say before the agent reported its context.
  await expect(box).toBeVisible()
  await expect(main.getByRole("button", { name: /^Context:/ })).toHaveCount(0)

  await box.fill("Please run the tests")
  await box.press("Enter")
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main.getByText(done)).toHaveCount(1)
  const meter = main.getByRole("button", { name: "Context: 26% full" })
  await expect(meter).toBeVisible()
  await meter.click()
  const popover = page.getByRole("dialog", { name: "Context" })
  await expect(popover).toContainText(/52K of 200K tokens/i)
  await popover.getByRole("button", { name: "Compact now" }).click()

  // Compacting is the agent's /compact, sent as a message.
  await expect
    .poll(async () => (await api.guest(id)).acp[0]?.prompts.length)
    .toBe(2)
  expect(JSON.stringify((await api.guest(id)).acp[0].prompts[1])).toContain(
    "/compact"
  )
})

test("a thread's right-click menu in the sidebar renames and deletes it", async ({
  page,
  api,
  env,
}) => {
  const name = `Namer ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("namer"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/teammates/${teammate}?thread=${chat.id}`)
  const threads = page.getByRole("list", { name: `${name}'s threads` })
  const main = page.getByRole("main")

  await threads
    .getByRole("link", { name: /New chat/ })
    .click({ button: "right" })
  await page.getByRole("menuitem", { name: "Rename…" }).click()
  const dialog = page.getByRole("dialog", { name: "Rename thread" })
  await dialog.getByRole("textbox", { name: "Title" }).fill("Flaky test hunt")
  await dialog.getByRole("textbox", { name: "Title" }).press("Enter")
  await expect(dialog).toBeHidden()
  await expect(
    threads.getByRole("link", { name: /Flaky test hunt/ })
  ).toBeVisible()
  await expect(main.getByRole("heading", { level: 1 })).toHaveText(
    "Flaky test hunt"
  )
  await expect(
    page
      .getByRole("navigation", { name: "Where you are" })
      .getByRole("button", { name: "Thread options: Flaky test hunt" })
  ).toBeVisible()
  expect(
    (await api.json<{ chat: { title: string; titleSet: boolean } }>(
      "GET",
      `/api/environments/${env}/chats/${chat.id}`
    ))!.chat
  ).toMatchObject({ title: "Flaky test hunt", titleSet: true })

  // Copy link copies even where the Clipboard API refuses, as outside a secure context.
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"])
  await page.evaluate(() => {
    Object.defineProperty(navigator.clipboard, "writeText", {
      configurable: true,
      value: () =>
        Promise.reject(new DOMException("Denied", "NotAllowedError")),
    })
  })
  await threads
    .getByRole("link", { name: /Flaky test hunt/ })
    .click({ button: "right" })
  await page.getByRole("menuitem", { name: "Copy link" }).click()
  await expect(page.getByText("Link copied")).toBeVisible()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toMatch(
    new RegExp(`/e/${env}/chats/${chat.id}$`)
  )

  // Deleting the open thread goes back to the teammate's home.
  await threads
    .getByRole("link", { name: /Flaky test hunt/ })
    .click({ button: "right" })
  await page.getByRole("menuitem", { name: "Delete…" }).click()
  const ask = page.getByRole("alertdialog", { name: "Delete Flaky test hunt?" })
  await ask.getByRole("button", { name: "Delete" }).click()
  await expect(
    threads.getByRole("link", { name: /Flaky test hunt/ })
  ).toHaveCount(0)
  await expect(page).not.toHaveURL(/[?&]thread=/)
})

test.describe("a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test("a thread of a teammate with a long name keeps its title and options in view", async ({
    page,
    api,
    env,
  }) => {
    const name = `Reviewer Maximiliane-Theodora ${Math.random().toString(36).slice(2, 6)}`
    const teammate = await addTeammate(api, env, name)
    const id = await api.createSandbox(sandboxName("long-name"), teammate)
    await api.guestReady(id)
    const chat = (await api.json<{ id: string }>(
      "POST",
      `/api/environments/${env}/sandboxes/${id}/chats`
    ))!
    await page.goto(`/e/${env}/chats/${chat.id}`)
    // The title and its options are the header's, in view beside the long name.
    const options = page
      .getByRole("navigation", { name: "Where you are" })
      .getByRole("button", { name: /^Thread options:/ })
    await expect(options).toBeVisible()
    const box = (await options.boundingBox())!
    expect(box.x).toBeGreaterThanOrEqual(0)
    expect(box.x + box.width).toBeLessThanOrEqual(390)
    expect(box.width).toBeGreaterThan(40)
    await options.click()
    const sheet = page.getByRole("dialog", { name: /^Thread options:/ })
    await expect(sheet.getByRole("button", { name: "Rename…" })).toBeVisible()
    await expect(
      sheet.getByRole("button", { name: "Delete thread…" })
    ).toBeVisible()
  })
})

// A chat whose sandbox is down says so above the composer, and its button brings it back; the
// teammate's home says it is offline, and the screen of the computer that is off says so.
test("a chat says when its sandbox is suspended or stopped, and starts it", async ({
  page,
  api,
  env,
}) => {
  const name = `Sleepy ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const sbName = sandboxName("asleep")
  const id = await api.createSandbox(sbName, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  const lifecycle = (action: string) =>
    api.json("POST", `/api/environments/${env}/sandboxes/${id}/${action}`)

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const banner = main.getByRole("status").filter({ hasText: sbName })
  await expect(main.getByRole("textbox", { name: "Message" })).toBeVisible()
  await expect(banner).toHaveCount(0)

  await lifecycle("suspend")
  await expect(banner).toContainText(`${sbName} is suspended.`)
  await banner.getByRole("button", { name: "Resume" }).click()
  await expect(banner).toHaveCount(0)

  await lifecycle("stop")
  await expect(banner).toContainText(`${sbName} is stopped.`)

  // The teammate's home says it is offline, and so does its computer's screen on its desk.
  await page.goto(`/e/${env}/teammates/${teammate}`)
  // The top bar says so after its name.
  const header = page
    .getByRole("navigation", { name: "Where you are" })
    .getByRole("group", { name: `${name} now` })
  await expect(header).toContainText("offline")
  await page.goto(`/e/${env}/teammates/${teammate}?tab=terminal`)
  const screen = main.getByRole("region", { name: `${sbName}'s screen` })
  await expect(screen).toContainText(`${sbName} is off`)
  // The teammate's browser has a VM of its own, so its tab stays.
  await expect(screen.getByRole("tab", { name: "Browser" })).toBeVisible()
  // Started again, it is online.
  await lifecycle("start")
  await page.goto(`/e/${env}/teammates/${teammate}`)
  await expect(header).not.toContainText("offline", { timeout: 20_000 })
})

// A computer the machine ended for want of memory says so above the composer, on its screen and
// on the teammate's home, and starts again like any other.
test("a computer ended because the machine ran out of memory says so", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(
    api,
    env,
    `Short ${Math.random().toString(36).slice(2, 6)}`
  )
  const sbName = sandboxName("short")
  const id = await api.createSandbox(sbName, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/environments/${env}/sandboxes/${id}/stop`)

  // No out-of-memory killer runs in the tests: the stopped computer's answers get its reason.
  type Sb = { id: string; status: string; stopReason?: string }
  const ended = (sb: Sb) =>
    sb.id === id && sb.status === "stopped"
      ? { ...sb, stopReason: "memory" }
      : sb
  await page.route(/\/sandboxes(\/[^/?]+)?(\?.*)?$/, async (route) => {
    if (route.request().method() !== "GET") return route.fallback()
    const response = await route.fetch()
    if (!response.ok()) return route.fulfill({ response })
    const body = (await response.json()) as Sb | Sb[]
    await route.fulfill({
      response,
      json: Array.isArray(body) ? body.map(ended) : ended(body),
    })
  })

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const banner = main.getByRole("status").filter({ hasText: sbName })
  await expect(banner).toContainText(
    `${sbName} was ended: this machine ran out of memory.`
  )
  await page.goto(`/e/${env}/teammates/${teammate}`)
  await expect(
    main.getByTestId("computer-card").filter({ hasText: sbName })
  ).toContainText("Ended: this machine ran out of memory")
  await page.goto(`/e/${env}/teammates/${teammate}?tab=terminal`)
  const screen = main.getByRole("region", { name: `${sbName}'s screen` })
  await expect(screen).toContainText(`${sbName} was ended`)
  await expect(screen).toContainText("ran out of memory and ended it")
  await screen.getByRole("button", { name: "Start", exact: true }).click()
  await expect(screen).not.toContainText("ran out of memory", {
    timeout: 20_000,
  })
})

// Each thing shows once on the home: the status in the top bar, what waits under Needs you and
// in words on its thread's row, and the computer card only the computer.
test("a teammate's home says each thing once while a thread waits", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Once ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const sbName = sandboxName("once")
  const id = await api.createSandbox(sbName, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string; title: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main
    .getByRole("textbox", { name: "Message" })
    .fill("Please run the tests")
  await main.getByRole("button", { name: "Send" }).click()
  await expect(
    main.getByRole("group", { name: `${name} asks before going on` })
  ).toBeVisible()

  await page.goto(`/e/${env}/teammates/${teammate}`)
  const crumbs = page.getByRole("navigation", { name: "Where you are" })
  await expect(crumbs.getByRole("group", { name: `${name} now` })).toHaveText(
    "working on 1 chat"
  )
  const needs = main.getByRole("region", { name: "Needs you" })
  await expect(needs.getByRole("heading")).toHaveText("Needs you · 1")
  // The row says what Allow runs.
  await expect(needs.getByTestId("approval-card")).toContainText("make test")
  const threads = main.getByRole("region", { name: `Threads with ${name}` })
  const thread = threads.getByRole("button", { name: /Please run the tests/ })
  await expect(thread).toContainText("Asks to run make test")
  await expect(thread).not.toContainText("Working")
  const computers = main.getByRole("complementary", {
    name: `${name}'s computers`,
  })
  await expect(computers.getByTestId("computer-card")).not.toContainText(
    "Please run the tests"
  )
  await expect(
    computers.getByRole("button", { name: `Give ${name} another computer` })
  ).toHaveText("Another computer")

  // Answered in its row, Needs you lets it go and the thread's row has its last line.
  await needs.getByRole("button", { name: "Allow", exact: true }).click()
  await expect(thread).toContainText("The app runs at", { timeout: 20_000 })
  await expect(thread).not.toContainText("Asks to run")
  await expect(needs).toHaveCount(0)
})

test("a message's changes show each file's diff", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, "Editor")
  const id = await api.createSandbox(sandboxName("changes"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Edit the file")
  await main.getByRole("button", { name: "Send" }).click()
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main).toContainText(done)

  // The scripted agent edits nothing, so the turn comes as if it had.
  const file = {
    path: "src/app.go",
    status: "modified",
    added: 1,
    removed: 1,
  }
  await page.route(/\/chats\/[^/]+(\?.*)?$/, async (route) => {
    const r = await route.fetch()
    const body = await r.json()
    body.turns.at(-1).changes = { files: [file] }
    await route.fulfill({ response: r, json: body })
  })
  await page.route(/\/turns\/[^/]+\/changes/, (route) =>
    route.fulfill({
      json: {
        files: [
          {
            ...file,
            // A snapshot's diff has no diff --git line, and isn't a rename from a/ to b/.
            diff: "--- a/src/app.go\n+++ b/src/app.go\n@@ -1,2 +1,2 @@\n package main\n-var old = 1\n+var fresh = 2\n",
          },
        ],
      },
    })
  )
  await page.reload()
  await main.getByRole("tab", { name: /^Changes/ }).click()
  await main
    .getByRole("region", { name: "This thread", exact: true })
    .getByRole("button", { name: "1 message changed 1 file" })
    .click()
  await main.getByRole("button", { name: /src\/app\.go/ }).click()
  const line = main.locator("[data-line]")
  await expect(line.filter({ hasText: "var fresh = 2" })).toBeVisible()
  await expect(line.filter({ hasText: "var old = 1" })).toBeVisible()
  await expect(line).toHaveCount(3)
  await expect(main.locator("diffs-container")).not.toContainText(
    "a/src/app.go"
  )
})

test("a request's steps fold into a row whose file chip opens the file's diff, unless every step shows", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, "Folder")
  const id = await api.createSandbox(sandboxName("folds"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main.getByRole("textbox", { name: "Message" }).fill("Edit the file")
  await main.getByRole("button", { name: "Send" }).click()
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main).toContainText(done)

  // The scripted agent edits nothing, so its command comes as if it had edited a file, by its
  // full path as agents give them, and the turn as if it had changed it.
  const file = {
    path: "src/app.go",
    status: "modified",
    added: 1,
    removed: 1,
  }
  await page.route(/\/chats\/[^/]+(\?.*)?$/, async (route) => {
    const r = await route.fetch()
    const body = await r.json()
    body.turns.at(-1).changes = { files: [file] }
    for (const item of body.items)
      if (item.kind === "tool")
        item.tool.content = [
          {
            type: "diff",
            path: "/home/agent/project/src/app.go",
            oldText: "package main\nvar old = 1\n",
            newText: "package main\nvar fresh = 2\n",
          },
        ]
    await route.fulfill({ response: r, json: body })
  })
  await page.route(/\/turns\/[^/]+\/changes/, (route) =>
    route.fulfill({
      json: {
        files: [
          {
            ...file,
            diff: "--- a/src/app.go\n+++ b/src/app.go\n@@ -1,2 +1,2 @@\n package main\n-var old = 1\n+var fresh = 2\n",
          },
        ],
      },
    })
  )
  await page.reload()

  // The row names the file with the lines added and removed; the steps stay folded.
  await expect(
    main.getByRole("button", { name: /^Worked for \d+s · 2 steps$/ })
  ).toBeVisible()
  await expect(main).not.toContainText("Allowed")
  await main.getByRole("button", { name: "app.go +1 −1", exact: true }).click()
  // It opens the request's changes at that file.
  const line = main.locator("[data-line]")
  await expect(line.filter({ hasText: "var fresh = 2" })).toBeVisible()
  await expect(line).toHaveCount(3)

  // Settings → General can show every step as its own card again, for everyone.
  try {
    await page.goto(`/e/${env}/settings/general`)
    const every = page.getByRole("switch", { name: "Show every step" })
    await expect(every).not.toBeChecked()
    await every.click()
    await expect(every).toBeChecked()
    await page.goBack()
    await expect(main).toContainText(done)
    await expect(main.getByRole("button", { name: /^Worked for/ })).toHaveCount(
      0
    )
    await expect(main).toContainText("Allowed")
  } finally {
    await api.json("PUT", "/api/system/chat-steps", { every: false })
  }
})

// Typing to an agent whose computer is stopped starts it, and the message goes once it is up.
test("typing in a stopped computer's chat starts it, and the message waits for it", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, sandboxName("Waker"))
  const name = sandboxName("asleep")
  const id = await api.createSandbox(name, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  const base = `/api/environments/${env}/sandboxes/${id}`
  await api.json("POST", `${base}/stop`)
  await expect
    .poll(async () => (await api.json<{ status: string }>("GET", base))!.status)
    .toBe("stopped")

  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await expect(main.getByText("Typing a message starts it.")).toBeVisible()
  const started = page.waitForRequest(
    (r) => r.method() === "POST" && r.url().endsWith(`${base}/start`)
  )
  const box = main.getByRole("textbox", { name: "Message" })
  await box.fill("Please run the tests")
  await started
  await box.press("Enter")
  await expect
    .poll(async () => (await api.json<{ status: string }>("GET", base))!.status)
    .toBe("running")
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main.getByText(done)).toHaveCount(1)
  await expect(main.getByText("Typing a message starts it.")).toBeHidden()
})

test("an answer to an agent's question that can't reach Studio says so and can be sent again", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, `Asker ${sandboxName("")}`)
  const id = await api.createSandbox(sandboxName("asker"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await api.json("POST", `/api/environments/${env}/chats/${chat.id}/prompt`, {
    text: "Please run the tests",
  })
  // The scripted agent asks no questions: the log the page loads gets one.
  await page.route(
    new RegExp(`/api/environments/${env}/chats/${chat.id}\\?`),
    async (route) => {
      const res = await route.fetch()
      const log = (await res.json()) as {
        turns: { id: string }[]
        items: Record<string, unknown>[] | null
      }
      log.items = [
        ...(log.items ?? []),
        {
          id: "question-1",
          chatId: chat.id,
          turnId: log.turns[0].id,
          kind: "question",
          status: "pending",
          seq: 1_000_000,
          rev: 1,
          updatedAt: new Date().toISOString(),
          question: { message: "Shall I go on?", schema: { type: "object" } },
        },
      ]
      await route.fulfill({ response: res, json: log })
    }
  )
  // Studio can't be reached for the answer.
  await page.route("**/items/question-1/answer", (route) =>
    route.abort("internetdisconnected")
  )
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const skip = main.getByRole("button", { name: "Skip this question" })
  await expect(skip).toBeEnabled()
  await skip.click()
  await expect(main.getByRole("alert")).toHaveText(/fetch/i)
  await expect(skip).toBeEnabled()
  await expect(
    main.getByRole("button", { name: "OK", exact: true })
  ).toBeEnabled()
})
