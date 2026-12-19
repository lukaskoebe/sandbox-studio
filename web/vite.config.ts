import { hostname } from "node:os"
import type { IncomingMessage } from "node:http"
import { defineConfig } from "vite"
import { tanstackRouter } from "@tanstack/router-plugin/vite"
import viteReact from "@vitejs/plugin-react"
import tailwindcss from "@tailwindcss/vite"
import { shellFiles } from "./shell-files.ts"

// STUDIO_URL points the dev server at another Studio, such as an e2e build on its own port.
const studio = process.env.STUDIO_URL ?? "http://127.0.0.1:7878"

// Studio only accepts loopback hosts and same-origin writes. The dev proxy presents
// requests from this dev page as Studio's own origin, and leaves any other origin intact
// so Studio still refuses cross-site requests.
function sameOriginAsStudio(
  proxyReq: { setHeader: (k: string, v: string) => void },
  req: IncomingMessage
) {
  const origin = req.headers.origin
  if (origin && new URL(origin).host === req.headers.host)
    proxyReq.setHeader("origin", studio)
}

export default defineConfig({
  resolve: { tsconfigPaths: true },
  plugins: [
    tanstackRouter({ target: "react", autoCodeSplitting: true }),
    tailwindcss(),
    viteReact(),
    shellFiles(),
  ],
  build: { outDir: "../internal/webui/static/app", emptyOutDir: true },
  // The highlighting worker loads each language's parser when it needs it.
  worker: { format: "es" },
  server: {
    port: 3000,
    // `pnpm dev:lan` listens on all interfaces; IP addresses and this machine's name work.
    // Use it only on a LAN you trust: it's plain HTTP, so the login ticket and the session
    // cookie cross the network in clear text, and since the proxy presents Studio's own Host
    // and Origin, that cookie works against the real Studio too. A phone's daily path is
    // remote access (docs/design/remote-access.md).
    allowedHosts: [hostname(), `${hostname()}.local`],
    proxy: {
      "/api": {
        target: studio,
        ws: true,
        changeOrigin: true,
        configure: (proxy) => {
          proxy.on("proxyReq", sameOriginAsStudio)
          proxy.on("proxyReqWs", sameOriginAsStudio)
        },
      },
    },
  },
})
