import { mkdirSync, readFileSync, writeFileSync } from "node:fs"
import { test as base, expect, type Frame, type Page } from "@playwright/test"

// The Screen tab on a real VM: start it, show programs on it, and measure how fast they show.
// The numbers and pictures go to test-results/screen. SCREEN_BENCH is spikes/screen/bench.c.

const test = base.extend({
  // eslint-disable-next-line no-empty-pattern
  storageState: async ({}, use) =>
    use(JSON.parse(process.env.STUDIO_LIVE_STATE ?? "{}")),
})

const out = "test-results/screen"

/** Runs in the screen's page: reads the time code bench.c draws from every frame shown. */
function watch() {
  const small = new OffscreenCanvas(512, 16).getContext("2d", {
    willReadFrequently: true,
  })!
  type Seen = HTMLCanvasElement | HTMLVideoElement
  const size = (el: Seen) =>
    el instanceof HTMLVideoElement
      ? [el.videoWidth, el.videoHeight]
      : [el.width, el.height]
  const s = {
    seen: [] as number[],
    clicks: [] as number[],
    size: [0, 0],
    dark: 0,
  }
  Object.assign(window, { __bench: s })
  let last = -1
  let bit = -1
  let down: number | undefined
  addEventListener("pointerdown", () => (down = performance.now()), true)
  const tick = () => {
    requestAnimationFrame(tick)
    // The largest, and of equal ones the last: Selkies' page has more than one.
    let el: Seen | undefined
    let most = 1
    for (const c of document.querySelectorAll<Seen>("canvas,video")) {
      const [cw, ch] = size(c)
      if (cw * ch < most || c.getBoundingClientRect().width < 200) continue
      el = c
      most = cw * ch
    }
    if (!el) return
    s.size = size(el)
    small.drawImage(el, 0, 0, 512, 16, 0, 0, 512, 16)
    const d = small.getImageData(0, 8, 512, 1).data
    let code = 0
    for (let i = 0; i < 32; i++)
      code = (code * 2 + (d[(i * 16 + 8) * 4 + 1] > 128 ? 1 : 0)) >>> 0
    if (code >>> 28 !== 0xa) return void s.dark++
    const t = code & 0xffffff
    const click = (code >>> 24) & 1
    if (bit >= 0 && click !== bit && down !== undefined) {
      s.clicks.push(performance.now() - down)
      down = undefined
    }
    if (t !== last) s.seen.push(performance.now())
    last = t
    bit = click
  }
  tick()
}

type Bench = { seen: number[]; clicks: number[]; size: number[]; dark: number }
const read = (f: Frame) =>
  f.evaluate(() => (window as unknown as { __bench: Bench }).__bench)
const at = (a: number[], p: number) =>
  a.length
    ? Math.round([...a].sort((x, y) => x - y)[Math.floor((a.length - 1) * p)])
    : null

test("the screen shows a graphical program", async ({ page }) => {
  mkdirSync(out, { recursive: true })
  const post = async (path: string, data?: unknown) => {
    const r = await page.request.post(path, { data })
    expect(r.ok(), await r.text()).toBe(true)
    return r.json()
  }
  const [{ id: env }] = await (
    await page.request.get("/api/environments")
  ).json()
  await page.request.put(`/api/environments/${env}/security-level`, {
    data: { level: "open" },
  })
  await page.request.put("/api/system/previews", { data: { enabled: true } })
  const list = async () =>
    (await (
      await page.request.get(`/api/environments/${env}/sandboxes`)
    ).json()) as { id: string; name: string; status: string }[]
  const sb = (await list()).find((s) => s.name === "screen")!
  const base = `/api/environments/${env}/sandboxes/${sb.id}`

  await page.setViewportSize({ width: 1920, height: 1080 })
  await page.goto(`/e/${env}/sandboxes/${sb.id}`)
  const rows = page.locator(".xterm-rows").filter({ visible: true })
  await expect(rows).toContainText("$", { timeout: 5 * 60_000 })
  const run = async (command: string, done?: string, timeout = 5 * 60_000) => {
    await page
      .locator(".xterm-helper-textarea")
      .filter({ visible: true })
      .focus()
    await page.keyboard.type(`clear; ${command}`)
    await page.keyboard.press("Enter")
    if (done) await expect(rows).toContainText(done, { timeout })
  }
  /** Processor seconds and memory (MB) of what the screen runs, by program. */
  const usage = async (): Promise<Record<string, [number, number]>> => {
    const r = await page.request.get(`${base}/files/raw`, {
      params: { path: "usage.txt" },
    })
    const by: Record<string, [number, number]> = {}
    for (const l of (await r.text()).split("\n")) {
      const m = l.match(/^(.*) (\d+) (\d+)$/)
      if (!m) continue
      const [c, k] = by[m[1]] ?? [0, 0]
      by[m[1]] = [c + Number(m[2]) / 100, k + Number(m[3]) / 1024]
    }
    return by
  }
  const report: Record<string, unknown> = {}
  const save = () =>
    writeFileSync(`${out}/screen.json`, JSON.stringify(report, null, 1))

  // The programs to show: the time code, and an ordinary editor and picture viewer.
  const up = await page.request.post(`${base}/files`, {
    params: { name: "bench.c" },
    data: readFileSync(process.env.SCREEN_BENCH!),
    headers: { "Content-Type": "application/octet-stream" },
  })
  expect(up.ok(), await up.text()).toBe(true)
  await run(
    `sudo apt-get update -qq && sudo apt-get install -y -qq --no-install-recommends libx11-dev libxext-dev mousepad xterm python3-pil fonts-dejavu-core >/tmp/apt.log 2>&1; echo "apt=$?"`,
    "apt=0"
  )

  await page.getByRole("tab", { name: "Screen", exact: true }).click()
  const t0 = Date.now()
  await page.getByRole("button", { name: "Start the screen" }).click()
  await page.screenshot({ path: `${out}/1-starting.png` })
  const element = page.locator('iframe[title="The computer\'s screen"]')
  await expect(element).toBeVisible({ timeout: 5 * 60_000 })
  report.firstStartSec = (Date.now() - t0) / 1000
  const frame = async (p: Page = page) =>
    (await p
      .locator('iframe[title="The computer\'s screen"]')
      .elementHandle()
      .then((e) => e.contentFrame()))!
  await page.waitForTimeout(6000)
  await page.screenshot({ path: `${out}/2-desktop.png` })
  save()

  const terminalTab = page.getByRole("tab", { name: /^Terminal/ })
  const screenTab = page.getByRole("tab", { name: "Screen", exact: true })
  const show = async () => {
    await screenTab.click()
    await expect(element).toBeVisible()
    await page.waitForTimeout(4000)
  }
  // An editor, typed into through the screen.
  await terminalTab.click()
  await run(
    `cd /workspace; DISPLAY=:20 setsid mousepad >/dev/null 2>&1 & echo "ed=$?"`,
    "ed=0"
  )
  await show()
  const box = (await element.boundingBox())!
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2)
  await page.keyboard.type("Typed through Studio: Hello @ {screen}", {
    delay: 40,
  })
  await page.waitForTimeout(1500)
  await page.screenshot({ path: `${out}/3-editor.png` })

  // The time code over the whole screen.
  const first = await frame()
  await first.evaluate(watch)
  await page.waitForTimeout(500)
  const [w, h] = (await read(first)).size
  report.size = `${w}x${h}`
  save()
  expect(w, "the screen shows a picture").toBeGreaterThan(1000)
  await terminalTab.click()
  const python = `python3 -c "from PIL import Image,ImageDraw,ImageFont as F;import random;w,h=${w},${h};i=Image.new('RGB',(w,h*4),'white');d=ImageDraw.Draw(i);f=F.truetype('DejaVuSans.ttf',14);[d.text((20+(w//3)*c,y),' '.join(random.choice('request server state answer note order'.split()) for _ in range(8)),fill=random.choice(['black','green','blue']),font=f) for y in range(0,h*4,20) for c in range(3)];open('/tmp/t.bgrx','wb').write(i.tobytes('raw','BGRX'))"`
  await run(
    `pkill mousepad; ${python} && gcc -O2 -o /tmp/bench bench.c -lX11 -lXext; echo "built=$?"`,
    "built=0"
  )
  const measure = async (name: string) => {
    const f = await frame()
    await f.evaluate(watch)
    await page.waitForTimeout(3000)
    await f.evaluate(() => {
      const b = (window as unknown as { __bench: Bench }).__bench
      Object.assign(b, { seen: [], dark: 0 })
    })
    const u0 = await usage()
    await page.waitForTimeout(10_000)
    const s = await read(f)
    const u1 = await usage()
    const area = (await element.boundingBox())!
    for (let i = 0; i < 15; i++) {
      await page.mouse.click(
        area.x + area.width / 2 + i,
        area.y + area.height / 2
      )
      await page.waitForTimeout(250 + Math.random() * 100)
    }
    const { clicks } = await read(f)
    const gaps = s.seen.slice(1).map((t, i) => t - s.seen[i])
    report[name] = {
      fps: s.seen.length / 10,
      gap95: at(gaps, 0.95),
      dark: s.dark,
      click: at(clicks, 0.5),
      click95: at(clicks, 0.95),
      clicks: clicks.length,
      used: Object.fromEntries(
        Object.entries(u1)
          .map(([k, [c, m]]): [string, [number, number]] => [
            k,
            [Math.round((c - (k in u0 ? u0[k][0] : c)) * 10), Math.round(m)],
          ])
          .filter(([, [c, m]]) => c > 0 || m > 15)
      ),
    }
    await page.screenshot({ path: `${out}/${name}.png` })
    save()
    if (name.includes("scrolling"))
      expect(s.seen.length, "frames in 10 s").toBeGreaterThan(100)
    expect(clicks.length).toBeGreaterThan(10)
  }
  // usage.txt: every program's processor time (1/100 s) and memory (KB), once a second.
  const sample = `(while sleep 1; do for p in /proc/[0-9]*; do n=$(cat $p/comm 2>/dev/null) || continue; echo "$n $(sed 's/.*) //' $p/stat 2>/dev/null | awk '{print $12+$13}') $(awk '/^Pss:/{print $2}' $p/smaps_rollup 2>/dev/null)"; done > /tmp/u; mv /tmp/u /workspace/usage.txt; done) >/dev/null 2>&1 &`
  await run(`${sample} echo "sample=$?"`, "sample=0")
  const bench = `DISPLAY=:20 setsid /tmp/bench ${w} ${h} /tmp/t.bgrx ${h * 4}`
  await run(`${bench} 6 >/dev/null 2>/tmp/bench.log & echo "run=$?"`, "run=0")
  await show()
  await measure("4-scrolling-text")
  await terminalTab.click()
  await run(
    `pkill -x bench; sleep 1; ${bench} 0 >/dev/null 2>&1 & echo "still=$?"`,
    "still=0"
  )
  await show()
  await measure("5-still-text")

  // Its page can't be reached by another site's page in the computer.
  await terminalTab.click()
  await run(
    `curl -s -o /dev/null -m 5 -w 'ws=%{http_code}\\n' -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' -H 'Origin: http://evil.example' http://127.0.0.1:17890/api/websockets`,
    "ws="
  )
  report.foreignOrigin = (await rows.innerText()).match(/ws=(\d+)/g)?.at(-1)
  save()

  // Stopping it leaves nothing running, and a second start is quick.
  await screenTab.click()
  await page.getByRole("button", { name: "Stop the screen" }).click()
  await expect(
    page.getByRole("button", { name: "Start the screen" })
  ).toBeVisible({ timeout: 30_000 })
  await terminalTab.click()
  await run(
    `sleep 1; ps -eo comm | grep -iE 'selkies|xvfb|dbus' | sort | tr '\\n' ','; echo "left=$?"`,
    "left="
  )
  report.leftAfterStop = (await rows.innerText())
    .split("\n")
    .filter((l) => l.includes("left="))
    .at(-1)
  await screenTab.click()
  const t1 = Date.now()
  await page.getByRole("button", { name: "Start the screen" }).click()
  await expect(element).toBeVisible({ timeout: 60_000 })
  report.secondStartSec = (Date.now() - t1) / 1000
  save()
  await post(`${base}/screen/stop`)

  // The agent's side: from an off screen, write a file with an editor through its save dialog.
  const steps: Record<string, unknown> = {}
  report.agent = steps
  const picture = async (name: string) => {
    const r = await page.request.get(`${base}/files/raw`, {
      params: { path: "shot.png" },
    })
    expect(r.ok(), await r.text()).toBe(true)
    writeFileSync(`${out}/${name}.png`, await r.body())
  }
  /** Runs a studio screen command and gives what it printed; it must succeed. */
  let count = 0
  const studio = async (args: string) => {
    const key = `s${++count}`
    const t = Date.now()
    await run(`studio screen ${args}; echo "${key}=$?"`, `${key}=0`, 60_000)
    steps[args] = Date.now() - t
    save()
    return rows.innerText()
  }
  const place = async () => {
    await run(
      `DISPLAY=:20 xdotool getmouselocation getdisplaygeometry; echo "at=$?"`,
      "at=0"
    )
    const m = (await rows.innerText()).match(/x:(\d+) y:(\d+)[^]*?(\d+) (\d+)/)!
    return m.slice(1).map(Number)
  }
  await terminalTab.click()
  await run(
    `sudo apt-get install -y -qq xdotool >/dev/null 2>&1; echo "xdo=$?"`,
    "xdo=0"
  )
  await studio("run -- mousepad")
  expect(await studio("screenshot -o /workspace/shot.png")).toContain(
    "1440 x 900"
  )
  await picture("6-agent-editor")
  await studio("click 700 450")
  expect(await place()).toEqual([700, 450, 1440, 900])
  await studio(`type "Written by an agent: Grüße @ {screen}"`)
  await studio("key ctrl+s --shot")
  await studio("type /workspace/agent.txt")
  await studio("key Return")
  await studio("wait 2")
  await studio("screenshot -o /workspace/shot.png")
  await picture("7-agent-saved")
  await run(`cat /workspace/agent.txt; echo "cat=$?"`, "cat=0")
  await expect(rows).toContainText("Written by an agent: Grüße @ {screen}")

  // In a large tab the picture is smaller than the screen: places still fit.
  await page.setViewportSize({ width: 2560, height: 1440 })
  await show()
  await page.screenshot({ path: `${out}/8-agent-tab.png` })
  await terminalTab.click()
  await studio("screenshot -o /workspace/shot.png")
  await picture("9-agent-large")
  await studio("click --right 800 400 --shot")
  const [x, y, sw, sh] = await place()
  steps.large = [x, y, sw, sh]
  save()
  expect(sw).toBeGreaterThan(2000)
  expect(Math.abs(x - (800 * sw) / 1600)).toBeLessThanOrEqual(1)
  expect(Math.abs(y - (400 * sw) / 1600)).toBeLessThanOrEqual(1)
  // Only the guest agent has the key to the screen's controls.
  await run(
    `curl -s -o /dev/null -w 'use=%{http_code}\\n' -H 'Content-Type: application/json' -d '{"action":"cursor_position"}' http://127.0.0.1:17890/api/computer-use; echo "key=$?"`,
    "key=0"
  )
  steps.withoutToken = (await rows.innerText()).match(/use=(\d+)/)?.[1]
  save()
  expect(steps.withoutToken).toMatch(/^40[13]$/)
  await studio("stop")
})
