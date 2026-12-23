// Stands in for ssh in the e2e tests of connected Studios: the "other computer" is this one, and
// its Studio's data is in $STUDIO_E2E_SSH_HOME. While that folder has a file named e2e-ssh-fails,
// every connection ends with what the file says, as ssh does.
import { spawn } from "node:child_process"
import { existsSync, readFileSync } from "node:fs"
import { createConnection, createServer } from "node:net"
import path from "node:path"

const home = process.env.STUDIO_E2E_SSH_HOME
const fails = path.join(home, "e2e-ssh-fails")
const failWhenTold = () => {
  if (!existsSync(fails)) return
  process.stderr.write(readFileSync(fails, "utf8") + "\n", () =>
    process.exit(255)
  )
}
failWhenTold()

const args = process.argv.slice(2)
const forward = args.indexOf("-L")
if (existsSync(fails)) {
  // on its way out
} else if (forward >= 0) {
  const [, local, host, port] = /^(.*):([\d.]+):(\d+)$/.exec(args[forward + 1])
  createServer((near) => {
    const far = createConnection(Number(port), host)
    near.pipe(far).pipe(near)
    near.on("error", () => far.destroy())
    far.on("error", () => near.destroy())
  }).listen(local)
  setInterval(failWhenTold, 100)
} else {
  // -- host studio -addr 127.0.0.1:port login-url
  const command = args.slice(args.indexOf("--") + 3)
  spawn(process.env.STUDIO_E2E_SSH_BINARY, command, {
    env: { ...process.env, SANDBOX_STUDIO_HOME: home },
    stdio: "inherit",
  }).on("exit", (code) => process.exit(code ?? 1))
}
