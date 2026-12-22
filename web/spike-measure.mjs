// Usage: node spike-measure.mjs <label> <url or login link>. Prints one JSON line.
import { chromium } from "@playwright/test"

const [label, link] = process.argv.slice(2)
const origin = new URL(link).origin
const browser = await chromium.launch({ args: ["--disable-webgl"] })
const ctx = await browser.newContext({ viewport: { width: 1400, height: 900 } })
const page = await ctx.newPage()
const started = performance.now()
const out = new Proxy({ label }, {
  set(o, k, v) {
    o[k] = v
    console.log(`PART ${label} ${k} ${JSON.stringify(v)} at ${Math.round(performance.now() - started)} ms`)
    return true
  },
})
const step = (what) => console.log(`PART ${label} … ${what} at ${Math.round(performance.now() - started)} ms`)
page.setDefaultTimeout(20_000)
setTimeout(async () => {
  console.log("RESULT " + JSON.stringify({ ...out, stuckAt: page.url(), text: (await page.locator("body").innerText().catch(() => "")).slice(0, 300) }))
  process.exit(1)
}, 100_000)
const stat = (a) => {
  a.sort((x, y) => x - y)
  const r = (n) => Math.round(n * 10) / 10
  return { p50: r(a[a.length >> 1]), p95: r(a[Math.floor(a.length * 0.95)]) }
}
await ctx.addInitScript(() => {
  // From a key sent on a terminal's socket to the next message of it.
  window.__rtt = []
  const send = WebSocket.prototype.send
  WebSocket.prototype.send = function (d) {
    if (this.url.includes("cols=")) {
      const t = performance.now()
      this.addEventListener("message", () => window.__rtt.push(performance.now() - t), { once: true })
    }
    return send.call(this, d)
  }
})
await page.goto(link)
step("opened")
await page.getByText(/./).first().waitFor()
const post = (path, data, method = "POST") =>
  page.evaluate(
    async ([path, data, method]) => {
      const r = await fetch(path, {
        method,
        headers: data ? { "Content-Type": "application/json" } : {},
        body: data ? JSON.stringify(data) : undefined,
      })
      const t = await r.text()
      if (!r.ok) throw new Error(`${path}: ${r.status} ${t}`)
      return t ? JSON.parse(t) : undefined
    },
    [path, data, method]
  )
const env = (await post("/api/environments", undefined, "GET"))[0].id
await post(`/api/setup?env=${env}`, { steps: {}, dismissed: true }, "PUT")
await post(`/api/onboarding?env=${env}`, { seen: [], dismissed: true, tipsOff: true, notes: [] }, "PUT")
const sb = (await post(`/api/environments/${env}/sandboxes`, { name: "m" + Date.now().toString(36) })).id
for (let i = 0; i < 100; i++) {
  const s = await post(`/api/environments/${env}/sandboxes`, undefined, "GET")
  if (s.find((x) => x.id === sb)?.status === "running") break
  await page.waitForTimeout(200)
}

step("computer runs")
// A page load without a cache.
const loads = []
for (let i = 0; i < 5; i++) {
  const c = await browser.newContext({ storageState: await ctx.storageState() })
  const p = await c.newPage()
  const t = performance.now()
  await p.goto(`${origin}/e/${env}/sandboxes/${sb}`)
  await p.locator(".xterm-rows").first().waitFor()
  loads.push(performance.now() - t)
  await c.close()
}
out.pageLoadMs = stat(loads)

out.requestMs = stat(
  await page.evaluate(async () => {
    const a = []
    for (let i = 0; i < 200; i++) {
      const t = performance.now()
      await (await fetch("/api/auth/status", { cache: "no-store" })).text()
      a.push(performance.now() - t)
    }
    return a
  })
)

await page.goto(`${origin}/e/${env}/sandboxes/${sb}`)
step("terminal")
const term = page.locator(".xterm").filter({ visible: true })
await term.locator(".xterm-rows").filter({ hasText: "$" }).waitFor()
await term.click()
const keys = async (n) => {
  await page.evaluate(() => (window.__rtt.length = 0))
  for (let i = 0; i < n; i++) {
    await page.keyboard.type("a")
    await page.waitForTimeout(25)
  }
  await page.waitForTimeout(300)
  return stat(await page.evaluate(() => [...window.__rtt]))
}
out.keyMs = await keys(100)

step("keys done")
const MB = 32
const up = (name, bytes) =>
  page.evaluate(
    async ([env, sb, name, bytes]) => {
      const b = new Uint8Array(bytes)
      for (let i = 0; i < bytes; i += 65536) crypto.getRandomValues(b.subarray(i, i + 65536))
      const t = performance.now()
      const r = await fetch(`/api/environments/${env}/sandboxes/${sb}/pastes?name=${name}`, {
        method: "POST",
        headers: { "Content-Type": "application/octet-stream" },
        body: new Blob([b]),
      })
      if (!r.ok) throw new Error(`upload: ${r.status} ${await r.text()}`)
      return performance.now() - t
    },
    [env, sb, name, bytes]
  )
try {
  out.uploadMBs = Math.round((MB / (await up("big.bin", MB << 20))) * 1000)
  const [, busy] = await Promise.all([up("big2.bin", MB << 20), keys(60)])
  out.keyMsDuringUpload = busy
  // Downloads: the app's own files, the largest ones and one the size of a live view's frame.
  Object.assign(
    out,
    await page.evaluate(async () => {
      const files = performance
        .getEntriesByType("resource")
        .filter((r) => r.name.includes("/assets/") && r.encodedBodySize > 0)
        .sort((a, b) => b.encodedBodySize - a.encodedBodySize)
      const get = async (f) => {
        const t = performance.now()
        await (await fetch(f.name, { cache: "no-store" })).arrayBuffer()
        return performance.now() - t
      }
      const frame = files.reduce((a, f) => (Math.abs(f.encodedBodySize - 150e3) < Math.abs(a.encodedBodySize - 150e3) ? f : a))
      const times = []
      for (let i = 0; i < 60; i++) times.push(await get(frame))
      times.sort((a, b) => a - b)
      let ms = 0
      for (let i = 0; i < 20; i++) ms += await get(files[0])
      return {
        frame: { kB: Math.round(frame.encodedBodySize / 1e3), p50: Math.round(times[30]), p95: Math.round(times[57]) },
        downloadMBs: Math.round((files[0].encodedBodySize * 20) / 1e3 / ms),
      }
    })
  )
} catch (e) {
  out.transferError = String(e).split("\n")[0]
}
console.log("RESULT " + JSON.stringify(out))
process.exit(0)
