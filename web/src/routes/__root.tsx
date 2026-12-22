import { useEffect } from "react"
import {
  Link,
  Outlet,
  createRootRouteWithContext,
} from "@tanstack/react-router"
import type { QueryClient } from "@tanstack/react-query"
import { ApprovalNotices } from "@/components/approval-stack"
import { FindHost } from "@/components/find-host"
import { LoginWindowHost } from "@/components/mcp/login-window"
import { StepUpDialog } from "@/components/step-up-dialog"
import { registerWorker } from "@/lib/notifications"
import { registerHostShell } from "@/lib/offline/shell"
import { onDevice } from "@/lib/remote"
import { WindowBar, WindowEdges } from "@/components/window-bar"
import { TooltipProvider } from "@/components/ui/tooltip"
import { Toaster } from "@/components/ui/sonner"
import { useEvents } from "@/hooks/use-events"
import { useHistoryKeys } from "@/hooks/use-history-keys"
import { RouteError } from "@/components/route-error"

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()(
  {
    // The page draws the window's bar, so its error page does too.
    errorComponent: (props) => <RouteError {...props} bar />,
    component: RootLayout,
    notFoundComponent: () => (
      <>
        <WindowBar />
        <main className="flex flex-col items-start gap-2 p-6 text-sm">
          <h1 className="font-medium">Not found</h1>
          <p className="text-muted-foreground">
            This page doesn't exist, or what it showed was removed.
          </p>
          {/* The app has no address bar, so this is the only way out. */}
          <Link to="/" className="underline underline-offset-4">
            Back to Studio
          </Link>
        </main>
      </>
    ),
  }
)

function RootLayout() {
  useEvents()
  useHistoryKeys()
  // The service worker keeps the app's files, to open without Studio. A paired device's
  // notifications go through it too (lib/notifications.ts).
  useEffect(() => {
    if (onDevice()) registerWorker()
    else return registerHostShell()
  }, [])
  return (
    <TooltipProvider>
      <Outlet />
      <WindowEdges />
      <ApprovalNotices />
      <FindHost />
      <LoginWindowHost />
      <StepUpDialog />
      <Toaster position="top-center" closeButton />
    </TooltipProvider>
  )
}
