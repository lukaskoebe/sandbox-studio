import { mkdir, rm, writeFile } from "node:fs/promises"
import path from "node:path"
import {
  addTeammate,
  expect,
  sandboxName,
  shoot,
  teammateMenu,
  test,
} from "./fixtures"

test("a Claude subscription Studio holds still signs in, and switches to the computer", async ({
  page,
  api,
  env,
}) => {
  // An API-key provider first, so the subscription doesn't become the default teammate's.
  const existing = await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/providers`
  )
  if (!existing?.length)
    await api.json("POST", `/api/environments/${env}/providers`, {
      name: "Anthropic",
      kind: "anthropic_api",
      apiKey: "sk-ant-e2e-fake",
    })
  // The Add provider dialog no longer offers this kind; one made before still works.
  const suffix = Math.random().toString(36).slice(2, 8)
  const added = (await api.json<{ id: string }>(
    "POST",
    `/api/e2e/environments/${env}/legacy-claude`,
    { name: `Claude Max ${suffix}` }
  ))!

  await page.goto(`/e/${env}/settings/providers`)
  const row = page.getByRole("row").filter({ hasText: `Claude Max ${suffix}` })
  await expect(row).toContainText("Claude subscription (held by Studio)")
  await expect(row.getByText("Sign-in needed")).toBeVisible()
  await row.getByRole("button", { name: "Sign in" }).click()
  const dialog = page.getByRole("dialog", {
    name: `Sign in to Claude Max ${suffix}`,
  })
  // The sign-in, with the token a separate, folded-away path.
  await expect(
    dialog.getByRole("button", { name: "Sign in with Claude" })
  ).toBeVisible()
  const fallback = dialog.getByRole("button", {
    name: "Use a token from claude setup-token instead",
  })
  await expect(fallback).toHaveAttribute("aria-expanded", "false")
  await fallback.click()
  await expect(dialog.getByLabel("Claude Code token")).toBeVisible()
  await expect(
    dialog.getByRole("button", { name: "Save token" })
  ).toBeDisabled()
  await page.keyboard.press("Escape")
  await expect(dialog).toBeHidden()

  // The notice offers the switch to signing in on the computer.
  const notice = page.getByRole("region", {
    name: `Claude Max ${suffix} is held by Studio`,
  })
  await expect(notice).toContainText(
    "Claude subscriptions now sign in on the computer."
  )
  await shoot(page, "legacy-claude-notice", async () => {
    await expect(notice).toBeVisible()
  })
  await notice.getByRole("button", { name: "Switch…" }).click()
  await expect(notice).toContainText("Studio deletes the sign-in it holds")
  await notice
    .getByRole("button", { name: `Switch Claude Max ${suffix}` })
    .click()
  await expect(notice).toBeHidden()
  await expect(row).toContainText("Claude subscription")
  await expect(row).not.toContainText("held by Studio")
  await expect(row.getByRole("button", { name: /Sign in/ })).toHaveCount(0)

  await api.request.delete(`/api/environments/${env}/providers/${added.id}`)
})

test("an OpenAI-compatible endpoint suggests the models it lists", async ({
  page,
  env,
}) => {
  await page.goto(`/e/${env}/settings/providers`)
  await page.getByRole("button", { name: "Add provider" }).first().click()
  const dialog = page.getByRole("dialog", { name: "Add provider" })
  await dialog.getByLabel("Kind").click()
  await page.getByRole("option", { name: "OpenAI-compatible endpoint" }).click()
  await dialog.getByLabel("Base URL").fill("https://llm.example.com/v1")
  // Studio asks without a key too, as many local servers take none; the e2e build's fake
  // refuses that, and lists two models with one.
  await expect(dialog.getByText(/Could not list the models/)).toBeVisible()
  await dialog.getByLabel("API key (optional)").fill("sk-e2e-fake")
  await expect(dialog.getByText("The endpoint lists 2 models")).toBeVisible()
  // A click into the field lists them, in the app's own popup, and picks one.
  const model = dialog.getByLabel("Model", { exact: true })
  await model.click()
  const list = page.getByRole("listbox")
  await expect(list.getByRole("option")).toHaveCount(2)
  await list.getByRole("option", { name: "e2e-coder" }).click()
  await expect(model).toHaveValue("e2e-coder")
  // Its context window comes along where the endpoint lists one.
  const context = dialog.getByLabel("Context window")
  await expect(context).toHaveAttribute("placeholder", "131072")
  await expect(
    dialog.getByText(/131,072 tokens, as the endpoint lists/)
  ).toBeVisible()
  // Any other model can still be typed; its window is unknown until the user gives one.
  await model.fill("my-own-model")
  await expect(model).toHaveValue("my-own-model")
  await expect(context).toHaveAttribute("placeholder", "Unknown")
  // An endpoint's model is taken as text only until the user says it sees images.
  await expect(
    dialog.getByRole("checkbox", { name: "The model can see images" })
  ).not.toBeChecked()
  await page.keyboard.press("Escape")
})

test("a server on this computer or the local network needs no key and opens the way to it", async ({
  page,
  api,
  env,
}) => {
  const base = `/api/environments/${env}`
  const ports = (await api.json<number[]>("GET", `${base}/host-ports`)) ?? []
  const hosts =
    (await api.json<unknown[]>("GET", `${base}/private-hosts`)) ?? []
  try {
    await page.goto(`/e/${env}/settings/providers`)
    await page.getByRole("button", { name: "Add provider" }).first().click()
    const dialog = page.getByRole("dialog", { name: "Add provider" })
    await dialog.getByLabel("Name", { exact: true }).fill("Ollama")
    await dialog.getByLabel("Kind").click()
    await page
      .getByRole("option", { name: "OpenAI-compatible endpoint" })
      .click()
    await dialog.getByLabel("Base URL").fill("http://localhost:4532/v1")
    await expect(dialog.getByText(/A server on this machine/)).toBeVisible()
    await expect(dialog.getByLabel("API key (optional)")).toHaveValue("")
    await dialog.getByLabel("Model", { exact: true }).fill("qwen3-coder")
    await dialog.getByRole("button", { name: "Add provider" }).click()
    await expect(dialog).toBeHidden()

    const providers =
      (await api.json<{ id: string; name: string; state: string }[]>(
        "GET",
        `${base}/providers`
      )) ?? []
    const ollama = providers.find((p) => p.name === "Ollama")
    expect(ollama?.state).toBe("ready")
    await expect(
      page.getByRole("row").filter({ hasText: "Ollama" }).getByText("no key")
    ).toBeVisible()
    expect(await api.json<number[]>("GET", `${base}/host-ports`)).toContain(
      4532
    )

    // On the local network it takes no key, and the host joins the local network list.
    await page
      .getByRole("row")
      .filter({ hasText: "Ollama" })
      .getByRole("button", { name: "Edit provider" })
      .click()
    const edit = page.getByRole("dialog", { name: "Edit provider" })
    await edit.getByLabel("Base URL").fill("http://192.168.1.20:8000/v1")
    await expect(edit.getByText(/A server on the local network/)).toBeVisible()
    await expect(edit.getByText(/No key: a server on the local/)).toBeVisible()
    await expect(edit.getByLabel(/API key/)).toHaveCount(0)
    await edit.getByRole("button", { name: "Save" }).click()
    await expect(edit).toBeHidden()
    expect(
      await api.json<{ host: string; ports: number[] }[]>(
        "GET",
        `${base}/private-hosts`
      )
    ).toContainEqual({ host: "192.168.1.20", ports: [8000] })

    if (ollama) await api.json("DELETE", `${base}/providers/${ollama.id}`)
  } finally {
    await api.json("PUT", `${base}/host-ports`, { ports })
    await api.json("PUT", `${base}/private-hosts`, { hosts })
  }
})

test("logins on this computer become providers without copying a sign-in", async ({
  page,
  api,
  env,
  studio,
}) => {
  // The e2e Studio looks for the CLIs' files in a home of its own.
  const hostHome = path.join(studio.home, "e2e-host-home")
  const claims = Buffer.from(
    JSON.stringify({
      email: "ada@example.com",
      "https://api.openai.com/auth": { chatgpt_plan_type: "plus" },
    })
  ).toString("base64url")
  const files: Record<string, unknown> = {
    ".codex/auth.json": {
      tokens: {
        id_token: `aGVhZA.${claims}.c2ln`,
        access_token: "a.b.c",
        refresh_token: "rt-host-e2e",
      },
    },
    ".local/share/opencode/auth.json": {
      anthropic: { type: "api", key: "sk-ant-opencode-e2e" },
      openai: { type: "oauth", refresh: "rt-host-e2e", access: "at" },
    },
  }
  for (const [rel, body] of Object.entries(files)) {
    await mkdir(path.dirname(path.join(hostHome, rel)), { recursive: true })
    await writeFile(path.join(hostHome, rel), JSON.stringify(body))
  }
  const before = new Set(
    (
      (await api.json<{ id: string }[]>(
        "GET",
        `/api/environments/${env}/providers`
      )) ?? []
    ).map((p) => p.id)
  )
  try {
    await page.goto(`/e/${env}/settings/providers`)
    const offers = page.getByRole("region", { name: "On this machine" })
    await expect(offers.getByText("Codex", { exact: true })).toBeVisible()

    // ChatGPT: the dialog names the computer's account, and Studio signs in on its own.
    await offers
      .getByRole("button", { name: "Use ChatGPT subscription" })
      .click()
    const dialog = page.getByRole("dialog", { name: "Add provider" })
    await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue(
      "ChatGPT"
    )
    await expect(dialog.getByText("ada@example.com")).toBeVisible()
    await page.keyboard.press("Escape")
    await expect(dialog).toBeHidden()

    // opencode: its plain key is imported, its OAuth sign-in is not.
    await offers.getByRole("button", { name: "Import keys…" }).click()
    const importer = page.getByRole("dialog", {
      name: "Import keys from opencode",
    })
    const anthropic = importer
      .getByRole("listitem")
      .filter({ hasText: "API key" })
    await expect(importer.getByText(/A subscription sign-in/)).toBeVisible()
    await anthropic.getByRole("button", { name: "Import" }).click()
    await expect(anthropic.getByText("Imported")).toBeVisible()
    await importer.getByRole("button", { name: "Done" }).click()

    const providers =
      (await api.json<{ id: string; kind: string; state: string }[]>(
        "GET",
        `/api/environments/${env}/providers`
      )) ?? []
    const imported = providers.filter((p) => !before.has(p.id))
    expect(imported.map((p) => [p.kind, p.state])).toEqual([
      ["anthropic_api", "ready"],
    ])
  } finally {
    for (const rel of Object.keys(files))
      await rm(path.join(hostHome, rel), { force: true })
    const providers =
      (await api.json<{ id: string }[]>(
        "GET",
        `/api/environments/${env}/providers`
      )) ?? []
    for (const added of providers.filter((p) => !before.has(p.id)))
      await api.request.delete(`/api/environments/${env}/providers/${added.id}`)
  }
})

test("a teammate whose subscription needs a sign-in links to it: its badge, a refused message and its settings", async ({
  page,
  api,
  env,
}) => {
  // An API-key provider first, so addTeammate's default stays one that works.
  const existing = await api.json<{ id: string }[]>(
    "GET",
    `/api/environments/${env}/providers`
  )
  if (!existing?.length)
    await api.json("POST", `/api/environments/${env}/providers`, {
      name: "Anthropic",
      kind: "anthropic_api",
      apiKey: "sk-ant-e2e-fake",
    })
  const suffix = Math.random().toString(36).slice(2, 8)
  const provider = (await api.json<{ id: string }>(
    "POST",
    `/api/e2e/environments/${env}/legacy-claude`,
    { name: `Zed Max ${suffix}` }
  ))!
  const name = `Signer ${suffix}`
  const id = await addTeammate(api, env, name, {
    providerId: provider.id,
    harness: "claude",
  })
  await api.createSandbox(sandboxName("signer"), id)
  const signIn = page.getByRole("dialog", {
    name: `Sign in to Zed Max ${suffix}`,
  })

  // The header's badge opens the sign-in.
  await page.goto(`/e/${env}/teammates/${id}`)
  await page.getByRole("link", { name: "Sign-in needed" }).click()
  await expect(page).toHaveURL(/\/settings\/providers\?signIn=/)
  await expect(signIn).toBeVisible()
  await page.keyboard.press("Escape")
  await expect(signIn).toBeHidden()
  await expect(page).toHaveURL(/\/settings\/providers$/)

  // A message the provider can't run yet says so, with the way to fix it.
  await page.goto(`/e/${env}/teammates/${id}`)
  const composer = page.getByPlaceholder(`Message ${name}…`)
  await composer.fill("hello")
  await composer.press("Enter")
  await expect(
    page.getByText(`provider Zed Max ${suffix} needs a sign-in first`)
  ).toBeVisible()
  await page.getByRole("link", { name: "Fix it in AI providers" }).click()
  await expect(signIn).toBeVisible()
  await page.keyboard.press("Escape")

  // Its settings say so beside the provider, and sign in without leaving them.
  await page.goto(`/e/${env}/teammates/${id}`)
  await teammateMenu(page, name, "Settings")
  const settings = page.getByRole("region", { name: `${name}'s settings` })
  await settings.getByRole("button", { name: /^Model/ }).click()
  await expect(
    settings.getByText(
      `Zed Max ${suffix} needs a sign-in before its agents start.`
    )
  ).toBeVisible()
  await settings.getByRole("button", { name: "Sign in…" }).click()
  await expect(signIn).toBeVisible()
  await page.keyboard.press("Escape")
  await expect(signIn).toBeHidden()
  await expect(settings).toBeVisible()
})

// The sign-in runs Codex in a VM the fake computers don't have, so the page's answers are made here.
test("a ChatGPT sign-in offers a way without a code, and takes the address it ends on", async ({
  page,
  api,
  env,
}, info) => {
  const name = `ChatGPT ${Math.random().toString(36).slice(2, 8)}`
  const base = `/api/environments/${env}/providers`
  const added = (await api.json<{ id: string }>("POST", base, {
    name,
    kind: "chatgpt_subscription",
  }))!
  const idle = {
    state: "idle",
    browser: false,
    paste: false,
    codeSent: false,
    codeRejected: false,
  }
  let login: Record<string, unknown> = idle
  const address = "http://127.0.0.1:1455/auth/callback?code=c1&state=s1"
  let sent = ""
  await page.route(`**${base}/${added.id}/login**`, async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    if (url.pathname.endsWith("/code")) {
      const { code } = req.postDataJSON() as { code: string }
      if (code !== address)
        return route.fulfill({
          status: 422,
          contentType: "application/problem+json",
          json: { status: 422, detail: "that is not the address" },
        })
      sent = code
      login = { ...login, codeSent: true }
    } else if (req.method() === "POST") {
      const browser = url.searchParams.get("browser") === "true"
      login = {
        ...idle,
        state: "waiting",
        browser,
        url: browser
          ? "https://auth.openai.com/oauth/authorize?state=s1"
          : "https://auth.openai.com/codex/device",
        ...(browser ? {} : { code: "ABCD-EFGHJ" }),
      }
    }
    await route.fulfill({ json: login })
  })

  await page.goto(`/e/${env}/settings/providers`)
  await page
    .getByRole("row")
    .filter({ hasText: name })
    .getByRole("button", { name: "Sign in" })
    .click()
  const dialog = page.getByRole("dialog", { name: `Sign in to ${name}` })
  await dialog.getByRole("button", { name: "Sign in with ChatGPT" }).click()
  await expect(dialog.getByText("ABCD-EFGHJ")).toBeVisible()
  await expect(dialog).toContainText("only if device code login is on")
  await shoot(
    page,
    "chatgpt-code",
    async () => {
      await expect(dialog.getByText("ABCD-EFGHJ")).toBeVisible()
    },
    info.outputDir
  )

  await dialog.getByRole("button", { name: "Sign in without a code" }).click()
  const field = dialog.getByLabel("Address the sign-in ended on")
  await expect(field).toBeVisible()
  await expect(dialog.getByText("ABCD-EFGHJ")).toBeHidden()
  await shoot(
    page,
    "chatgpt-address",
    async () => {
      await expect(field).toBeVisible()
    },
    info.outputDir
  )
  await field.fill("https://chatgpt.com/")
  await dialog.getByRole("button", { name: "Submit" }).click()
  await expect(dialog.getByText("that is not the address")).toBeVisible()
  await field.fill(address)
  await field.press("Enter")
  await expect(dialog).toContainText("Address sent")
  expect(sent).toBe(address)

  login = {
    ...idle,
    state: "failed",
    message: "The ChatGPT sign-in failed. Codex says: not allowed",
  }
  await expect(dialog).toContainText("Codex says: not allowed")
  await expect(
    dialog.getByRole("button", { name: "sign in without a code" })
  ).toBeVisible()
  await shoot(
    page,
    "chatgpt-failed",
    async () => {
      await expect(dialog).toContainText("Codex says: not allowed")
    },
    info.outputDir
  )
  await page.keyboard.press("Escape")
  await api.request.delete(`${base}/${added.id}`)
})
