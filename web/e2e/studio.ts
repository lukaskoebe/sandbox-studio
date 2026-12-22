import { execFile, spawn } from "node:child_process"
import { access, mkdtemp, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import path from "node:path"
import { promisify } from "node:util"
import type {
  APIRequestContext,
  APIResponse,
  BrowserContext,
} from "@playwright/test"

/** The Studio binary built with `-tags e2e` (`make e2e-bin`). */
export const studioBinary = path.resolve(
  import.meta.dirname,
  "../../bin/studio-e2e"
)

/**
 * The listen port of a test Studio. Studio also takes the next two ports (gateway and
 * template registry), so slots are 10 apart, from 18400 or STUDIO_E2E_PORT_BASE, which lets
 * runs in two worktrees go on at once.
 */
export function studioPort(slot: number) {
  return (Number(process.env.STUDIO_E2E_PORT_BASE) || 18400) + slot * 10
}

export type Studio = {
  url: string
  /** The data directory; its e2e-host-home stands in for the home of the user Studio runs as. */
  home: string
  /** A fresh one-time login link, from `studio login-url`. */
  loginURL: () => Promise<string>
  /** Runs `studio quit` against it. */
  quit: () => Promise<void>
  stop: () => Promise<void>
  /** Unlocks the keychain of a Studio started with keychainLocked. */
  unlockKeychain: () => Promise<void>
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

/**
 * Logs a browser context or request context in to a Studio with a fresh login link, and puts
 * the guided setup and the onboarding away, so tests start on the app's pages rather than on
 * /setup. notes are the onboarding's notes to count as seen. It returns the first environment's ID.
 */
export async function logInTo(
  studio: Studio,
  ctx: BrowserContext | APIRequestContext,
  notes: string[] = []
): Promise<string> {
  const req = "request" in ctx ? ctx.request : ctx
  const link = new URL(await studio.loginURL())
  const token = new URLSearchParams(link.hash.slice(1)).get("studio-login")
  const ok = async (what: string, res: Promise<APIResponse>) => {
    const r = await res
    if (!r.ok()) throw new Error(`${what}: ${r.status()} ${await r.text()}`)
    return r
  }
  await ok(
    "exchange",
    req.post(`${studio.url}/api/auth/exchange`, { data: { token } })
  )
  const envs = (await (
    await ok("environments", req.get(`${studio.url}/api/environments`))
  ).json()) as { id: string }[]
  const env = envs[0].id
  await ok(
    "setup",
    req.put(`${studio.url}/api/setup?env=${env}`, {
      data: { steps: {}, dismissed: true },
    })
  )
  await ok(
    "onboarding",
    req.put(`${studio.url}/api/onboarding?env=${env}`, {
      data: { seen: [], dismissed: true, tipsOff: true, notes },
    })
  )
  return env
}

/**
 * Starts a Studio with its own data directory on port. The invalid D-Bus address keeps
 * it away from the OS keychain: its vault key must land in a file in the data directory.
 * With keychainLocked, the e2e build's keychain is locked (cmd/studio/runtime_e2e.go), and
 * Studio waits for it until unlockKeychain. inner is a Studio in a computer of another.
 */
export async function startStudio(
  port: number,
  {
    keychainLocked = false,
    inner = false,
  }: { keychainLocked?: boolean; inner?: boolean } = {}
): Promise<Studio> {
  const home = await mkdtemp(path.join(tmpdir(), "studio-e2e-"))
  const lock = path.join(home, "e2e-keychain-locked")
  if (keychainLocked) await writeFile(lock, "")
  const addr = `127.0.0.1:${port}`
  const url = `http://${addr}`
  const env = {
    ...process.env,
    SANDBOX_STUDIO_HOME: home,
    // The suite may run in a computer itself.
    STUDIO_IN_STUDIO: inner ? "1" : "0",
    DBUS_SESSION_BUS_ADDRESS:
      "unix:path=/nonexistent/sandbox-studio-scratch-bus",
  }
  const proc = spawn(studioBinary, ["-addr", addr], {
    env,
    stdio: ["ignore", "pipe", "pipe"],
  })
  let log = ""
  proc.stdout.on("data", (d: Buffer) => (log += d.toString()))
  proc.stderr.on("data", (d: Buffer) => (log += d.toString()))
  // A test that ran out of time never gets to stop(): the worker's end takes its Studio along, or
  // the retry finds the port taken.
  const kill = () => proc.kill("SIGKILL")
  process.once("exit", kill)
  const exited = new Promise<void>((resolve) =>
    proc.on("exit", () => {
      process.off("exit", kill)
      resolve()
    })
  )

  const stop = async () => {
    if (proc.exitCode === null && proc.signalCode === null) {
      proc.kill("SIGINT")
      const killed = await Promise.race([
        exited.then(() => false),
        sleep(10_000).then(() => true),
      ])
      if (killed) {
        proc.kill("SIGKILL")
        await exited
      }
    }
    await rm(home, { recursive: true, force: true })
  }

  const deadline = Date.now() + 30_000
  for (;;) {
    if (proc.exitCode !== null) {
      await stop()
      throw new Error(`Studio on ${addr} exited:\n${log}`)
    }
    try {
      const res = await fetch(`${url}/api/auth/status`)
      if (res.ok) break
      if (keychainLocked && res.headers.get("X-Studio-Waiting") === "keychain")
        break
    } catch {
      // not listening yet
    }
    if (Date.now() > deadline) {
      await stop()
      throw new Error(`Studio on ${addr} did not start:\n${log}`)
    }
    await sleep(100)
  }
  try {
    if (!keychainLocked) await access(path.join(home, "vault.key"))
  } catch {
    await stop()
    throw new Error(
      `Studio on ${addr} has no vault.key file; it must not use the OS keychain:\n${log}`
    )
  }

  // Spike: the tests reach this Studio through spike/near, over ssh.
  let farURL = url
  if (process.env.SPIKE_SSH_HOST && !keychainLocked && !inner) {
    const login = `SANDBOX_STUDIO_HOME=${home} DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent/bus ${studioBinary} -addr ${addr} login-url`
    const near = spawn(
      process.env.SPIKE_NEAR!,
      ["-listen", `127.0.0.1:${port + 5}`, "-host", process.env.SPIKE_SSH_HOST, "-far", addr, "-login", login],
      { stdio: ["ignore", "pipe", "inherit"], detached: true }
    )
    const killNear = () => {
      try {
        process.kill(-near.pid!, "SIGKILL")
      } catch {
        // gone
      }
    }
    process.once("exit", killNear)
    proc.once("exit", killNear)
    farURL = await new Promise<string>((resolve, reject) => {
      near.stdout.on("data", (d: Buffer) => {
        const m = /ready (\S+)/.exec(d.toString())
        if (m) resolve(m[1])
      })
      near.once("exit", () => reject(new Error("near ended")))
    })
  }

  return {
    url: farURL,
    home,
    stop,
    unlockKeychain: () => rm(lock, { force: true }),
    loginURL: async () => {
      const { stdout } = await promisify(execFile)(
        studioBinary,
        ["-addr", addr, "login-url"],
        { env }
      )
      return stdout.trim()
    },
    quit: async () => {
      await promisify(execFile)(studioBinary, ["-addr", addr, "quit"], { env })
    },
  }
}
