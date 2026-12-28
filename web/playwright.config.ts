import { availableParallelism } from "node:os"
import { defineConfig, devices } from "@playwright/test"

// End-to-end tests against Studio built with in-process fakes (`make e2e`, see
// CONTRIBUTING.md). Each worker runs its own Studio and browser, so one worker per two
// cores: four on an 8-core machine, two on CI's runners.
export default defineConfig({
  testDir: "e2e",
  globalSetup: "./e2e/global-setup.ts",
  workers: Math.max(2, Math.floor(availableParallelism() / 2)),
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: process.env.CI
    ? [["list"], ["html", { open: "never" }]]
    : [["list"]],
  use: {
    ...devices["Desktop Chrome"],
    trace: "retain-on-failure",
    launchOptions: {
      // PW_CHROMIUM points at an installed Chromium instead of Playwright's download.
      executablePath: process.env.PW_CHROMIUM || undefined,
      // xterm.js falls back to its DOM renderer, so terminal output is readable text.
      args: [
        "--disable-webgl",
        // The tests' pages are on this computer, but for example.com, where a preview test
        // follows a redirect that page.route doesn't see. A full Chromium's own calls to its
        // maker would each ask the user when the tests run in a Studio computer.
        "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE *.localhost, EXCLUDE 127.*, EXCLUDE [::1], EXCLUDE example.com",
      ],
    },
  },
})
