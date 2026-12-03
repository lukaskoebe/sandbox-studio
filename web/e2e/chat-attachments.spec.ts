import { crc32, deflateSync } from "node:zlib"
import type { Locator } from "@playwright/test"
import { addTeammate, expect, sandboxName, test } from "./fixtures"

/** A width × height PNG of a gradient. */
function png(width: number, height: number) {
  const chunk = (type: string, data: Buffer) => {
    const body = Buffer.concat([Buffer.from(type), data])
    const out = Buffer.alloc(body.length + 8)
    out.writeUInt32BE(data.length, 0)
    body.copy(out, 4)
    out.writeUInt32BE(crc32(body), body.length + 4)
    return out
  }
  const rows = Buffer.alloc((width * 3 + 1) * height)
  for (let y = 0; y < height; y++)
    for (let x = 0; x < width; x++)
      rows.set([40 + x * 4, 90 + y * 4, 200], y * (width * 3 + 1) + 1 + x * 3)
  const header = Buffer.alloc(13)
  header.writeUInt32BE(width, 0)
  header.writeUInt32BE(height, 4)
  header.set([8, 2, 0, 0, 0], 8)
  return Buffer.concat([
    Buffer.from("\x89PNG\r\n\x1a\n", "latin1"),
    chunk("IHDR", header),
    chunk("IDAT", deflateSync(rows)),
    chunk("IEND", Buffer.alloc(0)),
  ])
}

const loaded = (img: Locator) =>
  expect
    .poll(() => img.evaluate((e: HTMLImageElement) => e.naturalWidth))
    .toBe(48)

test("attached pictures show as thumbnails in the composer and the thread, and large on a click", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, `Looker ${sandboxName("")}`)
  const id = await api.createSandbox(sandboxName("pics"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  await main.locator('input[type="file"]').setInputFiles([
    { name: "shot.png", mimeType: "image/png", buffer: png(48, 32) },
    { name: "other.png", mimeType: "image/png", buffer: png(48, 32) },
    {
      name: "notes-from-the-checkout-run.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("hi"),
    },
  ])

  // A picture is a thumbnail with its ✕; another file stays a chip with its size.
  const shot = main.getByRole("img", { name: "shot.png" })
  await loaded(shot)
  await expect(main.getByText("notes-from-the-checkout-run.txt")).toBeVisible()
  await expect(main.getByText("2 B")).toBeVisible()
  await main.getByRole("button", { name: "Remove other.png" }).click()
  await expect(main.getByRole("img", { name: "other.png" })).toHaveCount(0)
  await main.getByRole("button", { name: "Show shot.png large" }).click()
  const large = page.getByRole("dialog", { name: "shot.png" })
  await loaded(large.getByRole("img", { name: "shot.png" }))
  await page.keyboard.press("Escape")
  await expect(large).toBeHidden()

  await main
    .getByRole("textbox", { name: "Message" })
    .fill("What's wrong here?")
  await main.getByRole("button", { name: "Send" }).click()
  // Once sent, the thread shows the picture Studio kept, after a reload too.
  const sent = main.getByRole("img", { name: "shot.png" })
  await expect(sent).toHaveAttribute("src", /\/image\?src=attachment%3A0$/)
  await loaded(sent)
  await expect(main.getByText("notes-from-the-checkout-run.txt")).toBeVisible()
  await page.reload()
  await loaded(sent)
  // On a phone the files run past the message's width; the row scrolls from the first one.
  await page.setViewportSize({ width: 390, height: 844 })
  const strip = main.locator("[data-slot=attachment-group]").last()
  await expect
    .poll(() =>
      strip.evaluate((el) => {
        const [row, message] = [
          el.getBoundingClientRect(),
          el.parentElement!.getBoundingClientRect(),
        ]
        const first = el.firstElementChild!.getBoundingClientRect()
        return [
          el.scrollWidth > el.clientWidth,
          row.left >= message.left - 1 && first.left >= row.left - 1,
        ]
      })
    )
    .toEqual([true, true])
  await page.setViewportSize({ width: 1280, height: 800 })
  await main.getByRole("button", { name: "Show shot.png large" }).click()
  await loaded(large.getByRole("img", { name: "shot.png" }))
  await page.keyboard.press("Escape")

  // The scripted turn asks before it goes on.
  await main.getByRole("button", { name: "Allow once", exact: true }).click()
  await expect(main).toContainText("The tests passed.")
})

test("a screenshot pasted where the paste brings no files, as in the Linux app, still attaches", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, `Paster ${sandboxName("")}`)
  const id = await api.createSandbox(sandboxName("paste"), teammate)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  // WebKitGTK hands a paste neither files nor text; its clipboard API has the screenshot.
  await page.evaluate((b64) => {
    const w = window as unknown as { reads: number }
    w.reads = 0
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
    Object.defineProperty(navigator.clipboard, "read", {
      value: async () => {
        w.reads++
        return [
          new ClipboardItem({
            "image/png": new Blob([bytes], { type: "image/png" }),
          }),
        ]
      },
    })
  }, png(48, 32).toString("base64"))
  const paste = (text?: string) =>
    box.evaluate((ta, text) => {
      const data = new DataTransfer()
      if (text) data.setData("text/plain", text)
      ta.dispatchEvent(
        new ClipboardEvent("paste", {
          clipboardData: data,
          bubbles: true,
          cancelable: true,
        })
      )
    }, text)
  const reads = () =>
    page.evaluate(() => (window as unknown as { reads: number }).reads)

  // Text is the paste's own: the clipboard isn't asked.
  await paste("plain words")
  expect(await reads()).toBe(0)
  await expect(main.getByRole("img", { name: "image.png" })).toHaveCount(0)

  await paste()
  await loaded(main.getByRole("img", { name: "image.png" }))
  expect(await reads()).toBe(1)
})

test("cells pasted from a spreadsheet paste as text, not as the picture of them that comes along", async ({
  page,
  api,
  env,
}) => {
  const teammate = await addTeammate(api, env, `Cells ${sandboxName("")}`)
  const id = await api.createSandbox(sandboxName("cells"), teammate)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  await expect(box).toBeVisible()
  /** Pastes a picture with text, as text and HTML; resolves whether the paste was left to the box. */
  const paste = (b64: string, name: string, text: string, html?: string) =>
    box.evaluate(
      (ta, [b64, name, text, html]) => {
        const data = new DataTransfer()
        const bytes = Uint8Array.from(atob(b64!), (c) => c.charCodeAt(0))
        data.items.add(new File([bytes], name!, { type: "image/png" }))
        data.setData("text/plain", text!)
        if (html) data.setData("text/html", html)
        return ta.dispatchEvent(
          new ClipboardEvent("paste", {
            clipboardData: data,
            bubbles: true,
            cancelable: true,
          })
        )
      },
      [b64, name, text, html]
    )
  const picture = png(48, 32).toString("base64")

  // A spreadsheet's cells: their text, their table, and an image of them. The text goes in.
  expect(
    await paste(
      picture,
      "cells.png",
      "Name\tTotal\nAda\t12",
      "<table><tr><td>Name</td><td>Total</td></tr><tr><td>Ada</td><td>12</td></tr></table>"
    )
  ).toBe(true)
  await expect(main.getByText("cells.png")).toHaveCount(0)

  // A picture copied in a file manager comes with its name only: it attaches.
  expect(await paste(picture, "shot.png", "shot.png")).toBe(false)
  await loaded(main.getByRole("img", { name: "shot.png" }))
})

test("files attached on a teammate's home go with a task, and teaching says they can't", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const name = `Tasker ${sandboxName("")}`
  const teammate = await addTeammate(api, env, name)
  const id = await api.createSandbox(sandboxName("task-files"), teammate)
  await api.guestReady(id)
  await page.goto(`/e/${env}/teammates/${teammate}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  await expect(box).toBeVisible()
  await main.locator('input[type="file"]').setInputFiles([
    {
      name: "failing-login.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("TypeError at login.ts:12"),
    },
  ])
  await expect(main.getByText("failing-login.txt")).toBeVisible()

  // A fact is text: Remember says so and keeps the message and its file.
  const mode = main.getByRole("group", { name: "Mode" })
  await mode.getByRole("button", { name: "Teach" }).click()
  await box.fill("Logins fail in Safari")
  await main.getByRole("button", { name: "Remember" }).click()
  await expect(main.getByRole("alert")).toContainText(
    `${name}'s memory keeps text only`
  )
  await expect(box).toHaveValue("Logins fail in Safari")
  await expect(main.getByText("failing-login.txt")).toBeVisible()

  // A task starts its thread with the file.
  await mode.getByRole("button", { name: "Task" }).click()
  await box.fill("Fix the Safari login\nThe log is attached.")
  await main.getByRole("button", { name: "Add task", exact: true }).click()
  await expect(page).toHaveURL(/thread=/)
  await expect
    .poll(async () => JSON.stringify((await api.guest(id)).acp[0]?.prompts))
    .toContain("file:///attachments/failing-login.txt")
  const prompt = JSON.stringify((await api.guest(id)).acp[0].prompts[0])
  expect(prompt).toContain("Fix the Safari login")
  expect(prompt).toContain("TypeError at login.ts:12")
})

test("what is typed while a message's files are read stays in the box", async ({
  page,
  api,
  env,
}) => {
  await api.dismissApprovals()
  const teammate = await addTeammate(api, env, `Typer ${sandboxName("")}`)
  const id = await api.createSandbox(sandboxName("typer"), teammate)
  await api.guestReady(id)
  const chat = (await api.json<{ id: string }>(
    "POST",
    `/api/environments/${env}/sandboxes/${id}/chats`
  ))!
  await page.goto(`/e/${env}/chats/${chat.id}`)
  const main = page.getByRole("main")
  const box = main.getByRole("textbox", { name: "Message" })
  await expect(box).toBeVisible()
  // A large file takes its time to read.
  await page.evaluate(() => {
    const read = FileReader.prototype.readAsDataURL
    FileReader.prototype.readAsDataURL = function (this: FileReader, b) {
      setTimeout(() => read.call(this, b), 1500)
    }
  })
  await main
    .locator('input[type="file"]')
    .setInputFiles([
      { name: "big.log", mimeType: "text/plain", buffer: Buffer.from("log") },
    ])
  await box.fill("Look at this log")
  await box.press("Enter")
  // The next message is typed at once, while the file is read.
  await box.pressSequentially("And at the config")
  await expect(main.getByText("Look at this log").first()).toBeVisible()
  await expect
    .poll(async () => JSON.stringify((await api.guest(id)).acp[0]?.prompts))
    .toContain("file:///attachments/big.log")
  await expect(box).toHaveValue("And at the config")
})
