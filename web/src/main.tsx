import { StrictMode } from "react"
import { createRoot } from "react-dom/client"
import { QueryClientProvider } from "@tanstack/react-query"
import { RouterProvider } from "@tanstack/react-router"
import { StudioQueryClient } from "@/lib/query-client"
import { AuthGate } from "./components/auth-gate"
import { bootstrapAuth } from "./lib/auth"
import { openStudio } from "./lib/offline/connection"
import { OfflineError } from "./lib/offline/state"
import { createRouter } from "./router"
import { initTheme, installTextSizeKeys } from "./lib/theme"
import { inApp, installAppLinks } from "./lib/desktop"
import { initChatsSeen } from "./lib/chat-seen"
import "./styles.css"

initTheme()
initChatsSeen()
installAppLinks()
if (inApp) installTextSizeKeys()

// Consume and scrub a launch token before constructing anything that can mount
// route loaders. The promise also exchanges it before checking the cookie.
const authBootstrap = bootstrapAuth()

const queryClient = new StudioQueryClient({
  defaultOptions: {
    queries: {
      staleTime: 1000,
      retry: (failed, error) => failed < 1 && !(error instanceof OfflineError),
    },
    // A change fails at once without a network. By default it would wait for one and go then,
    // long after the tap, when what it answers may have changed.
    mutations: { networkMode: "always" },
  },
})
const router = createRouter(queryClient)

// On a paired device, with what it kept when Studio doesn't answer.
const opened = openStudio(queryClient, authBootstrap)

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <AuthGate bootstrap={opened}>
        <RouterProvider router={router} />
      </AuthGate>
    </QueryClientProvider>
  </StrictMode>
)
