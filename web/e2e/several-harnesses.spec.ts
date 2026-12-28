import type { Page } from "@playwright/test"
import { addTeammate, expect, sandboxName, test, type Api } from "./fixtures"

// A teammate runs on several agents (docs/teammates.md#also-runs-on): its settings list them, and
// a chat picks one with a model of it. The fake agent (internal/e2e/acp.go) says which harness it
// was started as.

const phone = { width: 390, height: 800 }
const wide = { width: 1280, height: 800 }

/**
 * The environment's Anthropic provider, for the default, and its OpenAI one, which runs Codex; each
 * added once. Anthropic comes first, so other specs' teammates (addTeammate) don't land on OpenAI.
 */
async function providers(api: Api, env: string) {
  const path = `/api/environments/${env}/providers`
  const all = (await api.json<{ id: string; name: string; kind: string }[]>(
    "GET",
    path
  ))!
  const add = async (name: string, kind: string, apiKey: string) =>
    all.find((p) => p.kind === kind && p.name === name) ??
    (await api.json<{ id: string; name: string }>("POST", path, {
      name,
      kind,
      apiKey,
    }))!
  const claude = await add("Anthropic", "anthropic_api", "sk-ant-e2e-fake")
  const codex = await add("Zed OpenAI", "openai_api", "sk-openai-e2e-fake")
  return { codex, onClaude: { harness: "claude", providerId: claude.id } }
}

/** Nothing is wider than the page. */
async function expectFits(page: Page) {
  await expect
    .poll(() =>
      page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth
      )
    )
    .toBeLessThanOrEqual(0)
}

test("a teammate's settings list what it also runs on", async ({
  page,
  api,
  env,
}, testInfo) => {
  const { codex: provider, onClaude } = await providers(api, env)
  const teammate = await addTeammate(api, env, sandboxName("Several"), onClaude)
  const saved = async () =>
    (await api.json<{
      harnesses: {
        id: string
        harness: string
        model: string
        models: string[]
      }[]
    }>("GET", `/api/environments/${env}/teammates/${teammate}`))!.harnesses

  await page.goto(`/e/${env}/teammates/${teammate}?profile=settings&open=agent`)
  const add = page.getByRole("button", { name: "Add another agent" })
  await add.click()
  const list = page.getByRole("list", { name: "Also runs on" })
  const entry = list.getByRole("listitem")
  await expect(entry).toHaveCount(1)
  await entry.getByRole("combobox", { name: "Agent and provider" }).click()
  await page.getByRole("option", { name: `Codex · ${provider.name}` }).click()
  await expect(entry).toContainText("needs a model before this is saved")
  await entry.getByLabel("Model", { exact: true }).fill("gpt-6.1-sol")
  await entry.getByLabel("Also offered in chats").fill("gpt-6-luna ")
  await expect
    .poll(saved)
    .toMatchObject([
      { harness: "codex", model: "gpt-6.1-sol", models: ["gpt-6-luna"] },
    ])
  const [{ id }] = await saved()

  // A change keeps the entry, and so the chats on it.
  await entry.getByLabel("Model", { exact: true }).fill("gpt-6.2")
  await expect.poll(async () => (await saved())[0].model).toBe("gpt-6.2")
  expect((await saved())[0].id).toBe(id)

  await page.setViewportSize(phone)
  await entry.scrollIntoViewIfNeeded()
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath("also-runs-on-phone.png") })
  await page.setViewportSize(wide)
  await entry.scrollIntoViewIfNeeded()
  await page.screenshot({ path: testInfo.outputPath("also-runs-on.png") })

  await page.reload()
  await list
    .getByRole("button", { name: `Remove Codex · ${provider.name}` })
    .click()
  await expect.poll(saved).toEqual([])
})

test("a new thread runs on the agent picked for it, beside one on the default", async ({
  page,
  api,
  env,
}, testInfo) => {
  const { codex: provider, onClaude } = await providers(api, env)
  const teammate = await addTeammate(api, env, sandboxName("Both"), {
    ...onClaude,
    harnesses: [
      {
        harness: "codex",
        providerId: provider.id,
        model: "gpt-6.1-sol",
        models: ["gpt-6-luna"],
      },
    ],
  })
  const sb = await api.createSandbox(sandboxName("both"), teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  const main = page.getByRole("main")
  const picker = main.getByRole("button", { name: /^Model: / })
  const send = async (text: string) => {
    await main.getByRole("textbox", { name: "Message" }).fill(text)
    await main.getByRole("button", { name: "Send" }).click()
    await expect(main).toContainText("Nothing new since the last run.")
  }

  await page.goto(`/e/${env}/teammates/${teammate}`)
  await expect(picker).toHaveAccessibleName(
    "Model: claude-sonnet-5-5 on Claude Code"
  )
  await send("On the default")

  await page.setViewportSize(phone)
  await page.goto(`/e/${env}/teammates/${teammate}`)
  await picker.click()
  const menu = page.getByRole("menu")
  const codex = menu.getByRole("group", { name: "Codex", exact: true })
  await expect(codex.getByRole("menuitemradio")).toHaveCount(2)
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath("picker-phone.png") })
  await codex.getByRole("menuitemradio", { name: "gpt-6-luna" }).click()
  await expect(picker).toHaveAccessibleName("Model: gpt-6-luna on Codex")
  await expectFits(page)
  await send("On the other agent")
  await expect(page).toHaveURL(/[?&]thread=/)
  await expect(picker).toHaveAccessibleName("Model: gpt-6-luna on Codex")
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath("thread-phone.png") })
  await page.setViewportSize(wide)

  const agents = (await api.guest(sb)).acp
  expect(agents.map((a) => a.harness).sort()).toEqual(["claude", "codex"])
})

test("an open thread goes on with another agent, which gets the conversation, and back", async ({
  page,
  api,
  env,
}, testInfo) => {
  const { codex: provider, onClaude } = await providers(api, env)
  const teammate = await addTeammate(api, env, sandboxName("Mover"), {
    ...onClaude,
    harnesses: [
      { harness: "codex", providerId: provider.id, model: "gpt-6.1-sol" },
    ],
  })
  const sb = await api.createSandbox(sandboxName("mover"), teammate)
  await api.guestReady(sb)
  await api.json("PUT", `/api/e2e/sandboxes/${sb}/quiet`, { on: true })
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${sb}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const picker = main.getByRole("button", { name: /^Model: / })
  const answers = main.getByText("Nothing new since the last run.")
  const send = async (text: string, count: number) => {
    await main.getByRole("textbox", { name: "Message" }).fill(text)
    await main.getByRole("textbox", { name: "Message" }).press("Enter")
    await expect(answers).toHaveCount(count)
  }
  const pick = async (agent: string) => {
    await picker.click()
    await page
      .getByRole("menu")
      .getByRole("group", { name: agent, exact: true })
      .getByRole("menuitemradio")
      .first()
      .click()
  }
  const notice = main.getByText("which gets the conversation so far")

  await send("Remember the blue door", 1)
  await expect(notice).toHaveCount(0)

  await page.setViewportSize(phone)
  await pick("Codex")
  await expect(picker).toHaveAccessibleName("Model: gpt-6.1-sol on Codex")
  await expect(notice).toHaveText(
    `Your next message goes to Codex on ${provider.name}, which gets the conversation so far.`
  )
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath("notice-phone.png") })
  await send("Go on from there", 2)
  await expect(notice).toHaveCount(0)
  await expect(main).toContainText("Now on Codex · gpt-6.1-sol")
  // What the agent was told besides isn't shown as the user's.
  await expect(main).not.toContainText("studio-handoff")
  await expectFits(page)
  await page.screenshot({ path: testInfo.outputPath("moved-phone.png") })

  await page.setViewportSize(wide)
  await pick("Claude Code")
  await expect(notice).toBeVisible()
  await send("And back", 3)
  await expect(main).toContainText("Now on Claude Code · claude-sonnet-5-5")
  await page.screenshot({ path: testInfo.outputPath("moved-back.png") })

  const agents = (await api.guest(sb)).acp
  expect(agents.map((a) => a.harness)).toEqual(["claude", "codex", "claude"])
  const told = agents.map((a) => JSON.stringify(a.prompts[0]))
  expect(told[0]).not.toContain("studio-handoff")
  expect(told[1]).toContain("user: Remember the blue door")
  expect(told[2]).toContain("user: Go on from there")
  expect(told[2]).not.toContain("blue door")
})
