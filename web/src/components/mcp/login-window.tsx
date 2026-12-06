import { useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowSquareOutIcon,
  LockSimpleIcon,
  ShieldCheckIcon,
  XIcon,
} from "@phosphor-icons/react"
import { BrowserLive } from "@/components/browser-live"
import { Ident } from "@/components/ident"
import { refreshMcp } from "@/components/mcp/tools"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import {
  dropLoginWindow,
  useLoginWindow,
  type LoginWindowTarget,
} from "@/lib/login-window"

const windowPath =
  "/api/environments/{env}/mcp/{id}/login/{attempt}/window" as const

/** The host of an address, or "" for one that has none. */
function hostOf(raw: string | undefined) {
  if (!raw) return ""
  try {
    return new URL(raw).host
  } catch {
    return ""
  }
}

/**
 * Studio's login window (docs/mcp.md#the-login-window), mounted once at the root so it stays
 * when the card that opened it closes. It shows the sign-in openLoginWindow names.
 */
export function LoginWindowHost() {
  const target = useLoginWindow()
  if (!target) return null
  return <LoginWindow key={target.attempt} target={target} />
}

/**
 * A browser Studio started for one sign-in of a local server's program, streamed into a dialog
 * of Studio's own. Studio draws everything around the page: the server's name, the provider,
 * the address the page is on and what the window reaches, so no page can pass for it.
 */
function LoginWindow({ target }: { target: LoginWindowTarget }) {
  const queryClient = useQueryClient()
  const { env, server, attempt } = target
  const params = { path: { env, id: server.id, attempt } }
  const url = `${window.location.origin}/api/environments/${encodeURIComponent(env)}/mcp/${encodeURIComponent(server.id)}/login/${encodeURIComponent(attempt)}/window`
  const [streamURL, setStreamURL] = useState<string>()
  const ended = useRef(false)

  const open = $api.useMutation("post", windowPath, {
    onError: (err) => {
      toast.error("The login window didn't open", {
        description: errorMessage(err),
      })
      dropLoginWindow(attempt)
    },
  })
  const close = $api.useMutation("delete", windowPath, {
    onSettled: () => dropLoginWindow(attempt),
  })
  const openWindow = open.mutate
  useEffect(() => {
    // Asking twice gives the same window, as React's development mode does.
    openWindow({ params: { path: { env, id: server.id, attempt } } })
  }, [openWindow, env, server.id, attempt])
  const state = $api.useQuery(
    "get",
    windowPath,
    { params },
    {
      enabled: open.isSuccess,
      refetchInterval: 1500,
      retry: false,
    }
  )
  const w = state.data ?? open.data

  // A window that ended takes itself off the page, and says why unless the user closed it.
  const why = state.isError ? "gone" : w?.state === "ended" ? w.ended : ""
  useEffect(() => {
    if (!why || ended.current) return
    ended.current = true
    refreshMcp(queryClient)
    switch (why) {
      case "signed-in":
        toast.success(`Signed in to ${server.title}`, {
          description:
            "Its program took the sign-in. The login window closed, and its browser went with everything it kept.",
        })
        break
      case "expired":
        toast.info(`${server.title}'s sign-in ran out`, {
          description:
            "The login window closed. The program asks again when an agent next uses the server.",
        })
        break
      case "idle":
        toast.info("The login window closed", {
          description: "Nobody watched it for two minutes.",
        })
        break
      case "failed":
        toast.error("The login window didn't open", {
          description: w?.problem,
        })
        break
    }
    dropLoginWindow(attempt)
  }, [why, w?.problem, server.title, attempt, queryClient])

  // A page that goes away closes the window, rather than leaving it to idle out.
  useEffect(() => {
    const leave = () => {
      if (!ended.current) void fetch(url, { method: "DELETE", keepalive: true })
    }
    window.addEventListener("pagehide", leave)
    return () => window.removeEventListener("pagehide", leave)
  }, [url])

  const shut = () => {
    ended.current = true
    close.mutate({ params })
  }
  const page = streamURL ?? w?.page
  const pageHost = hostOf(page) || target.host
  const secure = !page || page.startsWith("https://")
  const sites = w?.sites ?? []
  const live = w?.state === "open"

  return (
    <Dialog open disablePointerDismissal onOpenChange={() => {}}>
      <DialogContent
        bare
        showCloseButton={false}
        className="flex max-h-[calc(100dvh-2rem)] flex-col overflow-hidden sm:max-w-[min(72rem,calc(100%-2rem))]"
      >
        <header className="flex items-start gap-3 border-b bg-muted/40 px-4 py-3">
          <ShieldCheckIcon
            className="mt-0.5 size-5 shrink-0 text-primary"
            aria-hidden
          />
          <div className="grid min-w-0 flex-1 gap-0.5">
            <p className="text-caption font-medium tracking-wide text-muted-foreground uppercase">
              Studio's login window
            </p>
            <DialogTitle>Sign in to {server.title}</DialogTitle>
            <DialogDescription>
              A browser Studio started for this sign-in alone, at{" "}
              <Ident>{target.host}</Ident>. It reaches only the sites the
              sign-in goes through, and forgets everything when it closes.
            </DialogDescription>
          </div>
          <Button
            size="sm"
            variant="ghost"
            disabled={close.isPending}
            onClick={shut}
          >
            {close.isPending ? <Spinner /> : <XIcon />}
            Close
          </Button>
        </header>
        <div
          className="flex items-center gap-2 border-b px-4 py-1.5 text-xs"
          aria-label="The page's address"
        >
          {secure ? (
            <LockSimpleIcon
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-label="Secure connection"
            />
          ) : (
            <span className="text-destructive">Not secure</span>
          )}
          <span
            className="min-w-0 truncate font-mono"
            data-testid="login-window-host"
          >
            {pageHost}
          </span>
          {pageHost !== target.host && (
            <span className="shrink-0 text-muted-foreground">
              started at <Ident>{target.host}</Ident>
            </span>
          )}
        </div>
        <div className="[container-type:size] relative h-[min(36rem,calc(100dvh-14rem))] min-h-48 bg-muted/40">
          {live ? (
            <BrowserLive
              url={`${url.replace(/^http/, "ws")}/live`}
              name="The login window"
              driving
              onPageURL={setStreamURL}
              className="mx-auto w-fit max-w-full"
            />
          ) : (
            <p className="absolute inset-0 flex items-center justify-center gap-2 text-sm text-muted-foreground">
              <Spinner />
              Starting a browser for this sign-in…
            </p>
          )}
        </div>
        <footer className="flex flex-wrap items-center gap-x-4 gap-y-2 border-t px-4 py-2.5 text-xs text-muted-foreground">
          <span className="min-w-0 flex-1">
            {sites.length > 0 && (
              <>
                Reaches {sites.length === 1 ? "the site" : "the sites"}{" "}
                {sites.map((s, i) => (
                  <span key={s}>
                    {i > 0 && ", "}
                    <Ident>{s}</Ident>
                  </span>
                ))}
                , and {server.title}'s program for the answer. Nothing else.
              </>
            )}
          </span>
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              window.open(target.url, "_blank", "noopener,noreferrer")
              shut()
            }}
          >
            <ArrowSquareOutIcon />
            Open in my own browser instead
          </Button>
        </footer>
      </DialogContent>
    </Dialog>
  )
}
