// Which addresses under .localhost are one site to a browser? A page of a preview tries to reach
// a far Studio's address, which has a SameSite=Strict login, and to plant a cookie on it.
import { spawn } from "node:child_process"
import http from "node:http"
import * as pw from "@playwright/test"

const PORT = 7900
let log = []
const server = http.createServer((req, res) => {
  const url = new URL(req.url, "http://x")
  const host = req.headers.host.split(":")[0]
  log.push({ host, path: url.pathname, cookie: req.headers.cookie ?? "", site: req.headers["sec-fetch-site"] ?? "-" })
  if (url.pathname === "/login") {
    res.setHeader("Set-Cookie", ["studio_session=secret; Path=/; HttpOnly; SameSite=Strict", "lax=1; Path=/; SameSite=Lax"])
    res.setHeader("Content-Type", "text/html")
    return res.end("<title>in</title>in")
  }
  if (url.pathname === "/attack") {
    const to = url.searchParams.get("to")
    res.setHeader("Content-Type", "text/html")
    return res.end(`<title>run</title><script>
      document.cookie = "planted=1; Path=/; Domain=localhost"
      document.cookie = "planted2=1; Path=/; Domain=.localhost"
      const wait = (ms) => new Promise((r) => setTimeout(r, ms));
      (async () => {
        await fetch("${to}/seen-fetch", { mode: "no-cors", credentials: "include" }).catch(() => {})
        const f = document.createElement("iframe"); f.src = "${to}/seen-frame"; document.body.append(f)
        const i = new Image(); i.src = "${to}/seen-img"
        await wait(1500)
        document.title = "done"
      })()
    </script><body>`)
  }
  res.setHeader("Content-Type", "text/html")
  res.end("<title>ok</title>ok")
})
await new Promise((r) => server.listen(PORT, r)) // both families, as a browser may pick either

const far = `http://studio-nas.localhost:${PORT}`
const pages = [`http://3000-k2x9.localhost:${PORT}`, `http://localhost:${PORT}`, `http://127.0.0.1:${PORT}`]
async function run(name, goto) {
  const say = (o) => console.log("SITES " + JSON.stringify({ browser: name, ...o }))
  try {
    await goto(`${far}/login`, "in")
  } catch (e) {
    return say({ resolves: false, error: String(e).split("\n")[0] })
  }
  say({ resolves: true })
  for (const from of pages) {
    log = []
    try {
      await goto(`${from}/attack?to=${encodeURIComponent(far)}`, "done")
    } catch (e) {
      say({ from, error: String(e).split("\n")[0] })
      continue
    }
    const seen = log.filter((l) => l.path.startsWith("/seen") && l.host === "studio-nas.localhost")
    say({ from, seen: Object.fromEntries(seen.map((l) => [l.path.slice(6), `${l.site}; cookies: ${l.cookie || "none"}`])) })
  }
  log = []
  await goto(`${far}/own`, "ok")
  say({ ownPageAfterwards: log.find((l) => l.path === "/own")?.cookie })
}

for (const type of ["chromium", "firefox", "webkit"]) {
  let browser
  try {
    browser = await pw[type].launch()
  } catch (e) {
    console.log("SITES " + JSON.stringify({ browser: type, error: String(e).split("\n")[0] }))
    continue
  }
  const page = await (await browser.newContext()).newPage()
  await run(`${type} ${browser.version()}`, async (url, title) => {
    await page.goto(url, { timeout: 10_000 })
    await page.waitForFunction((t) => document.title === t, title, { timeout: 8_000 })
  })
  await browser.close()
}

if (process.platform === "darwin") {
  const driver = spawn("safaridriver", ["-p", "4999"], { stdio: "inherit" })
  await new Promise((r) => setTimeout(r, 2000))
  const call = async (method, path, body) => {
    const r = await fetch(`http://127.0.0.1:4999${path}`, { method, body: body && JSON.stringify(body), signal: AbortSignal.timeout(40_000) })
    const j = await r.json()
    if (!r.ok) throw new Error(JSON.stringify(j.value))
    return j.value
  }
  try {
    const s = await call("POST", "/session", { capabilities: { alwaysMatch: { browserName: "safari" } } })
    const base = `/session/${s.sessionId}`
    await run(`safari ${s.capabilities.browserVersion}`, async (url, title) => {
      await call("POST", `${base}/url`, { url })
      for (let i = 0; i < 20; i++) {
        if ((await call("GET", `${base}/title`)) === title) return
        await new Promise((r) => setTimeout(r, 300))
      }
      throw new Error(`no title ${title} at ${await call("GET", `${base}/url`)}`)
    })
    await call("DELETE", base)
  } catch (e) {
    console.log("SITES " + JSON.stringify({ browser: "safari", error: String(e).slice(0, 300) }))
  }
  driver.kill()
}
server.close()
process.exit(0)
