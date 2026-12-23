import { useCallback, useEffect, useRef, useState } from "react"
import { Link } from "@tanstack/react-router"
import { ArrowClockwiseIcon } from "@phosphor-icons/react"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { WindowBar } from "@/components/window-bar"
import { $api, errorMessage, fetchClient } from "@/lib/api/client"
import { inApp, openExternal } from "@/lib/desktop"
import { hostOnly, useOnDevice } from "@/lib/remote"
import { asSentence } from "@/lib/studios"

/**
 * Opens another computer's Studio in this tab: connects to it when it isn't, and says why when
 * that fails. It goes on by itself once the connection is back.
 */
export function OpenStudio({ id, next }: { id: string; next?: string }) {
  const device = useOnDevice()
  const [problem, setProblem] = useState<string>()
  const [outside, setOutside] = useState(false)
  const going = useRef(false)
  const studios = $api.useQuery("get", "/api/studios", {}, { enabled: !device })
  const studio = studios.data?.find((s) => s.id === id)
  const name = studio?.name ?? id

  const open = useCallback(async () => {
    if (going.current) return
    going.current = true
    setProblem(undefined)
    try {
      const { data, error } = await fetchClient.POST("/api/studios/{id}/open", {
        params: { path: { id } },
        body: { next, browser: inApp || undefined },
      })
      if (error) throw new Error(errorMessage(error))
      // The app's window has its own buttons, which only this Studio's pages can use.
      if (inApp) {
        openExternal(data.url)
        setOutside(true)
      } else window.location.replace(data.url)
    } catch (e) {
      setProblem(errorMessage(e))
    } finally {
      going.current = false
    }
  }, [id, next])

  const first = useRef(true)
  useEffect(() => {
    if (device || !first.current) return
    first.current = false
    void open()
  }, [device, open])

  // It came back while the page said why it couldn't be reached.
  const state = studio?.state
  const was = useRef(state)
  useEffect(() => {
    const back = was.current !== "connected" && state === "connected"
    was.current = state
    if (back && problem) void open()
  }, [state, problem, open])

  const title = device
    ? "Open it on the computer running Studio"
    : outside
      ? `${name} opened in your browser`
      : problem
        ? `${name} can't be reached`
        : `Opening ${name}…`
  return (
    <>
      <WindowBar />
      <main className="flex min-h-svh items-center justify-center bg-background p-6 text-foreground">
        <section className="w-full max-w-sm space-y-5 rounded-lg border bg-card p-6 shadow-sm">
          <div className="space-y-2" role="status">
            <h1 className="flex items-center gap-2 font-heading text-lg font-semibold">
              {!device && !outside && !problem && <Spinner />}
              <span className="min-w-0 wrap-anywhere">{title}</span>
            </h1>
            {(device || problem) && (
              <p className="text-sm wrap-anywhere text-muted-foreground">
                {device ? hostOnly : asSentence(problem ?? "")}
              </p>
            )}
            {problem && studio && !studio.waits && (
              <p className="text-sm text-muted-foreground">
                Studio keeps trying, and this page goes on by itself.
              </p>
            )}
          </div>
          <div className="flex flex-wrap gap-2">
            {(problem || outside) && (
              <Button onClick={() => void open()}>
                <ArrowClockwiseIcon />
                {outside ? "Open again" : "Try again"}
              </Button>
            )}
            <Button
              variant="outline"
              nativeButton={false}
              render={<Link to="/" />}
            >
              Back to Studio
            </Button>
          </div>
        </section>
      </main>
    </>
  )
}
