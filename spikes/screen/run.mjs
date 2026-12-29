// run.mjs <name> <image> [extra server arguments]: starts the image for each scene, looks at it in
// Chrome, and writes out/<name>.json and pictures. The server and the app have CPUs 0 and 1 for
// themselves; this script and its Chrome run on the others (taskset).
import { execFileSync, spawnSync } from "node:child_process"
import { mkdirSync, writeFileSync } from "node:fs"
import { chromium } from "playwright-core"

const [name, image, extra = "", query = ""] = process.argv.slice(2)
mkdirSync("out", { recursive: true })
const sh = (...a) => execFileSync(a[0], a.slice(1), { encoding: "utf8" }).trim()
const inside = (cmd) => sh("docker", "exec", "bench", "sh", "-c", cmd)
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const scenes = [
  { scene: "text", w: 1280, h: 800, pic: "text", step: 6 },
  { scene: "text", w: 1920, h: 1080, pic: "text", step: 6 },
  { scene: "photo", w: 1280, h: 800, pic: "photo", step: 6 },
  { scene: "photo", w: 1920, h: 1080, pic: "photo", step: 6 },
  { scene: "busy", w: 1920, h: 1080, pic: "photo", step: -1 },
  // 20 Mbit/s and 40 ms there and back, as on a phone away from home.
  { scene: "text, slow link", w: 1280, h: 800, pic: "text", step: 6, slow: true },
  { scene: "still", w: 1920, h: 1080, pic: "text", step: 0 },
]
/** CPU seconds and megabytes (PSS) of the server's processes, the app and this look apart. */
const usage = () => {
  const out = inside(`for p in /proc/[0-9]*; do
    n=$(cat $p/comm 2>/dev/null) || continue
    case "$n" in bench|sh|bash|cat|awk|sleep) continue;; esac
    echo "$n $(sed 's/.*) //' $p/stat | awk '{print $12+$13}') $(awk '/^Pss:/{print $2}' $p/smaps_rollup)"
  done`)
  let cpu = 0, mem = 0
  const by = {}
  for (const l of out.split("\n")) {
    const m = l.match(/^(.*) (\d+) (\d+)$/)
    if (!m) continue
    cpu += m[2] / 100
    mem += m[3] / 1024
    by[m[1]] = [+(m[2] / 100).toFixed(1), Math.round(m[3] / 1024)]
  }
  return { cpu, mem, by }
}
const sent = () => Number(inside("cat /sys/class/net/eth0/statistics/tx_bytes"))
const median = (a, p = 0.5) => a.length ? [...a].sort((x, y) => x - y)[Math.floor((a.length - 1) * p)] : null

/** Runs in the page: reads the squares of each frame shown. */
function watch() {
  const small = new OffscreenCanvas(512, 16).getContext("2d", { willReadFrequently: true })
  const find = () => {
    let best = null, size = 0
    const look = (root) => {
      for (const el of root.querySelectorAll("*")) {
        if (el.shadowRoot) look(el.shadowRoot)
        if (el.tagName === "IFRAME" && el.contentDocument) look(el.contentDocument)
        if (el.tagName !== "CANVAS" && el.tagName !== "VIDEO") continue
        const w = el.videoWidth || el.width, h = el.videoHeight || el.height
        const r = el.getBoundingClientRect()
        if (w * h >= size && r.width > 200) [best, size] = [el, w * h]
      }
    }
    look(document)
    return best
  }
  const read = (el) => {
    small.drawImage(el, 0, 0, 512, 16, 0, 0, 512, 16)
    const d = small.getImageData(0, 8, 512, 1).data
    let code = 0
    for (let i = 0; i < 32; i++) code = (code * 2 + (d[(i * 16 + 8) * 4 + 1] > 128 ? 1 : 0)) >>> 0
    return code >>> 28 === 0xa && ((code >>> 25) & 7) === 0 ? { t: code & 0xffffff, click: (code >>> 24) & 1 } : null
  }
  const s = (window.__bench = { seen: [], late: [], bad: 0, clicks: [], find, read })
  let last = null, down = null, el = null, n = 0
  addEventListener("pointerdown", () => (down = performance.now()), true)
  addEventListener("mousedown", () => (down ??= performance.now()), true)
  const tick = () => {
    requestAnimationFrame(tick)
    if (n++ % 60 === 0 || !el) el = find()
    if (!el) return
    let c
    try { c = read(el) } catch { c = null }
    if (!c) return void s.bad++
    if (last && c.click !== last.click && down != null) {
      s.clicks.push(performance.now() - down)
      down = null
    }
    if (!last || c.t !== last.t) {
      s.seen.push(performance.now())
      s.late.push(((Date.now() & 0xffffff) - c.t + 0x1000000) & 0xffffff)
    }
    last = c
  }
  tick()
}

const results = []
const browser = await chromium.launch({ channel: "chrome", args: ["--disable-lcd-text"] })
for (const sc of scenes) {
  const row = { scene: sc.scene, size: `${sc.w}x${sc.h}` }
  spawnSync("docker", ["rm", "-f", "bench"])
  sh("docker", "run", "-d", "--name", "bench", "--cpuset-cpus=0,1", "--memory=4g", "--shm-size=1g", "--cap-add=NET_ADMIN",
    "-p", "127.0.0.1:6080:6080", "-e", `W=${sc.w}`, "-e", `H=${sc.h}`, "-e", `EXTRA=${extra}`, image)
  try {
    for (let i = 0; ; i++) {
      if (spawnSync("curl", ["-sf", "-m2", "-o", "/dev/null", "http://localhost:6080/"]).status === 0) break
      if (i > 100) throw new Error("the server didn't answer")
      await sleep(200)
    }
    sh("docker", "exec", "-d", "-e", "DISPLAY=:1", "bench", "sh", "-c",
      `bench ${sc.w} ${sc.h} /pics/${sc.pic}-${sc.w}.bgrx ${sc.h * 4} ${sc.step} 2>/tmp/bench.log`)
    if (sc.slow) inside("tc qdisc add dev eth0 root netem delay 40ms rate 20mbit")
    const page = await browser.newPage({ viewport: { width: sc.w, height: sc.h } })
    const log = []
    page.on("console", (m) => m.type() === "error" && log.push(m.text()))
    page.on("pageerror", (e) => log.push(String(e)))
    await page.goto(`http://localhost:6080/${query}`)
    await page.evaluate(watch)
    try {
      await page.waitForFunction(() => window.__bench.seen.length > 0, null, { timeout: 20_000 })
    } catch {
      row.error = `no picture: ${log.slice(0, 3).join(" | ")}`
      await page.screenshot({ path: `out/${name}-${sc.scene}-${sc.w}-nothing.png` })
      results.push(row)
      await page.close()
      continue
    }
    await sleep(6000) // KasmVNC changes to its way of sending video after 5 s
    const [a, bytes] = [usage(), sent()]
    await page.evaluate(() => Object.assign(window.__bench, { seen: [], late: [], bad: 0 }))
    await sleep(10_000)
    const s = await page.evaluate(() => ({ ...window.__bench, find: 0, read: 0 }))
    const b = usage()
    row.mbit = +(((sent() - bytes) * 8) / 10e6).toFixed(1)
    row.cpu = Math.round(((b.cpu - a.cpu) / 10) * 100) // percent of one CPU
    row.mem = Math.round(b.mem)
    row.by = b.by
    if (sc.step) {
      row.fps = +(s.seen.length / 10).toFixed(1)
      row.late = median(s.late)
      row.late95 = median(s.late, 0.95)
      const gaps = s.seen.slice(1).map((t, i) => t - s.seen[i])
      row.gap95 = Math.round(median(gaps, 0.95) ?? 0)
      row.bad = s.bad
      row.drew = inside("tail -1 /tmp/bench.log || true")
    }
    // How long a click takes to show.
    for (let i = 0; i < 15; i++) {
      await page.mouse.click(sc.w / 2 + i, sc.h / 2)
      await sleep(250 + Math.random() * 100)
    }
    const clicks = await page.evaluate(() => window.__bench.clicks)
    row.click = Math.round(median(clicks) ?? -1)
    row.click95 = Math.round(median(clicks, 0.95) ?? -1)
    row.clicks = clicks.length
    if (!sc.step) await sleep(1500)
    const png = await page.evaluate(() => {
      const el = window.__bench.find()
      const c = document.createElement("canvas")
      c.width = el.videoWidth || el.width
      c.height = el.videoHeight || el.height
      c.getContext("2d").drawImage(el, 0, 0)
      return c.toDataURL("image/png")
    })
    writeFileSync(`out/${name}-${sc.scene.replace(/\W+/g, "-")}-${sc.w}.png`, Buffer.from(png.split(",")[1], "base64"))
    await page.screenshot({ path: `out/${name}-${sc.scene.replace(/\W+/g, "-")}-${sc.w}-page.png` })
    row.errors = log.slice(0, 3)
    await page.close()
  } catch (e) {
    row.error = String(e).slice(0, 400)
  }
  row.log = spawnSync("docker", ["logs", "--tail", "15", "bench"], { encoding: "utf8" }).stderr.slice(-1500)
  if (!row.error) delete row.log
  results.push(row)
  console.log(JSON.stringify(row))
}
const installed = inside("echo $(( $(cat /after.kb) - $(cat /before.kb) )) $(diff /before /after | grep -c '^>')").split(" ")
writeFileSync(`out/${name}.json`, JSON.stringify({ name, installedMB: Math.round(installed[0] / 1024), packages: +installed[1], results }, null, 1))
sh("docker", "cp", "bench:/pics/text-1920.png", "out/truth-text-1920.png")
await browser.close()
spawnSync("docker", ["rm", "-f", "bench"])
