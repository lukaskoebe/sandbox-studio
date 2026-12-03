import { addTeammate, expect, sandboxName, test } from "./fixtures"

type Block = { type: string; text?: string; uri?: string; name?: string }

// Every e2e computer's /workspace has the same few files, coupon.ts changed among them
// (internal/e2e/files.go).
test("@ mentions a workspace file: the agent gets links, and the message opens the files", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Mentioner ${Math.random().toString(36).slice(2, 6)}`
  const teammate = await addTeammate(api, env, name)
  const sb = sandboxName("mentions")
  const id = await api.createSandbox(sb, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!

  const box = page.getByRole("textbox", { name: "Message" })
  // On Changes, so the terminal doesn't take the keys.
  await page.goto(
    `/e/${env}/teammates/${teammate}?thread=${chat.id}&tab=changes`
  )
  await box.click()
  const picker = page.getByRole("listbox", {
    name: "Files and chats to mention",
  })

  // A folder: Tab goes into it, and the picker lists what is there.
  await box.pressSequentially("Why does @we")
  await expect(picker.getByRole("option").first()).toContainText("web/")
  await box.press("Tab")
  await expect(box).toHaveValue("Why does @web/")
  await expect(picker.getByRole("option")).toHaveText([
    /^src\//,
    /^package\.json/,
  ])

  // A file by its name; Enter adds it.
  await box.press("Backspace")
  await box.press("Backspace")
  await box.press("Backspace")
  await box.press("Backspace")
  await box.pressSequentially("check")
  await expect(picker.getByRole("option").first()).toContainText("checkout.tsx")
  await box.press("Enter")
  await expect(box).toHaveValue("Why does @web/src/checkout/checkout.tsx ")

  // Lines, after a colon; a changed file says so.
  await box.pressSequentially("validate before @coup:20-28")
  await expect(picker.getByRole("option").first()).toContainText("changed")
  await box.press("Enter")
  await expect(box).toHaveValue(
    "Why does @web/src/checkout/checkout.tsx validate before @web/src/checkout/coupon.ts:20-28 "
  )
  // Esc closes the picker; Enter then sends.
  await box.pressSequentially("runs? @RE")
  await expect(picker).toBeVisible()
  await box.press("Escape")
  await expect(picker).toBeHidden()
  await box.press("Enter")

  // The agent gets the text as written and a link to each file.
  await expect
    .poll(async () => (await api.guest(id)).acp[0]?.prompts.length ?? 0)
    .toBe(1)
  const blocks = (await api.guest(id)).acp[0].prompts[0] as Block[]
  const text = blocks.find((b) => b.type === "text")!.text!
  expect(text).toContain(
    "Why does @web/src/checkout/checkout.tsx validate before @web/src/checkout/coupon.ts:20-28 runs? @RE"
  )
  expect(
    blocks.filter((b) => b.type === "resource_link").map((b) => [b.uri, b.name])
  ).toEqual([
    ["file:///workspace/web/src/checkout/checkout.tsx", "checkout.tsx"],
    [
      "file:///workspace/web/src/checkout/coupon.ts?start=20&end=28#L20-L28",
      "coupon.ts",
    ],
  ])

  // In the message, the files are links to the computer's Files.
  const message = page.getByRole("log").or(page.getByLabel("Messages"))
  const chip = message.getByRole("button", { name: "coupon.ts:20-28" })
  await expect(chip).toBeVisible()
  await chip.click()
  await expect(page).toHaveURL(/file=web%2Fsrc%2Fcheckout%2Fcoupon\.ts/)
  const screen = page.getByRole("region", { name: `${sb}'s screen` })
  // A review opened before stays mounted, hidden, behind Files.
  await expect(screen.locator("pre:visible")).toContainText("applyCoupon")

  // Files mentions the lines selected in a file.
  await screen.locator('[data-line="3"]:visible').click({ clickCount: 3 })
  await page.evaluate(() => {
    const lines = document.querySelectorAll("[data-line]")
    const range = document.createRange()
    range.setStart(lines[2], 0)
    range.setEnd(lines[3], 1)
    const sel = window.getSelection()!
    sel.removeAllRanges()
    sel.addRange(range)
  })
  await screen.getByRole("button", { name: "Mention in chat" }).click()
  await expect(box).toHaveValue("@web/src/checkout/coupon.ts:3-4 ")
})

// Another chat of the environment, mentioned by its title, goes to the agent as its
// conversation, condensed; in the message it is a link to that chat.
test("@ mentions another chat: the agent gets its conversation", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(
    api,
    env,
    `Referrer ${Math.random().toString(36).slice(2, 6)}`
  )
  const sb = sandboxName("refs")
  const id = await api.createSandbox(sb, teammate)
  await api.guestReady(id)
  const newChat = async () =>
    (await api.json<{ id: string }>(
      "POST",
      `/api/environments/${env}/sandboxes/${id}/chats`
    ))!.id
  const earlier = await newChat()
  // Long on purpose: it truncates inside the picker.
  const title = `Rounding fix ${Math.random().toString(36).slice(2, 6)} for the checkout coupon that rounds the discount down instead of up`
  await api.json("POST", `/api/environments/${env}/chats/${earlier}/prompt`, {
    text: "Round the coupon's discount down",
  })
  await api.json("PUT", `/api/environments/${env}/chats/${earlier}/title`, {
    title,
  })
  const chat = await newChat()

  await page.goto(`/e/${env}/teammates/${teammate}?thread=${chat}&tab=changes`)
  const box = page.getByRole("textbox", { name: "Message" })
  await box.click()
  const picker = page.getByRole("listbox", {
    name: "Files and chats to mention",
  })
  await box.pressSequentially("What did @Rounding")
  const chats = picker.getByRole("group", { name: "Other chats" })
  // Not the chat itself, which has no title yet.
  await expect(chats.getByRole("option")).toHaveText([new RegExp(`^${title}`)])
  const row = chats.getByRole("option")
  const [right, edge] = await row.evaluate((el) => [
    el.getBoundingClientRect().right,
    el.closest(".fixed")!.getBoundingClientRect().right,
  ])
  expect(right).toBeLessThanOrEqual(edge)
  await chats.getByRole("option").click()
  await expect(box).toHaveValue(`What did @"${title}" `)
  await box.pressSequentially("change?")
  await box.press("Enter")

  // The agent gets the text, then the other chat: what it is and what was said in it.
  await expect
    .poll(
      async () =>
        (await api.guest(id)).acp.find((a) => a.chat === chat)?.prompts
          .length ?? 0
    )
    .toBe(1)
  const blocks = (await api.guest(id)).acp.find((a) => a.chat === chat)!
    .prompts[0] as Block[]
  expect(blocks[0].text).toBe(`What did @"${title}" change?`)
  const other = blocks.find((b) => b.text?.startsWith("<studio-chat>"))!.text!
  expect(other).toContain(`The message's @"${title}" is this other chat`)
  expect(other).toContain(`Title: ${title}\n`)
  expect(other).toContain("user: Round the coupon's discount down\n")

  // In the message, the chat is a link to it.
  const message = page.getByRole("log").or(page.getByLabel("Messages"))
  await message.getByRole("link", { name: title, exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`thread=${earlier}`))
})

test("Markdown files the agent names open in Files, found from where it works", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(
    api,
    env,
    `Planner ${Math.random().toString(36).slice(2, 6)}`
  )
  const sb = sandboxName("notes")
  const id = await api.createSandbox(sb, teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(
    `/e/${env}/teammates/${teammate}?thread=${chat.id}&tab=changes`
  )
  const box = page.getByRole("textbox", { name: "Message" })
  await box.fill("Where is the plan?")
  await box.press("Enter")
  // The scripted reply: "The plan is in `launch-plan.md`, next to README.md."
  const message = page.getByRole("log").or(page.getByLabel("Messages"))
  await message.getByRole("button", { name: "Allow once", exact: true }).click()
  const plan = message.getByRole("button", { name: "launch-plan.md" })
  await expect(plan).toHaveAttribute(
    "title",
    "/workspace/launch-plan.md\nOpens in the computer's Files"
  )
  const screen = page.getByRole("region", { name: `${sb}'s screen` })
  // Not in /workspace itself: the one file whose path ends in it.
  await plan.click()
  await expect(page).toHaveURL(/file=wiki%2Flaunch-plan\.md/)
  await expect(screen.locator("pre:visible")).toContainText("Launch plan")
  await message.getByRole("button", { name: "README.md" }).click()
  await expect(page).toHaveURL(/file=README\.md/)
  await expect(screen.locator("pre:visible")).toContainText("Webshop")
})
