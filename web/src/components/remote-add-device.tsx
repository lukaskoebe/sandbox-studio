import { useEffect, useRef, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { describeAgent } from "@/lib/remote"

type PairingView = components["schemas"]["PairingView"]
type RemoteAccess = components["schemas"]["Access"]

/** A QR code the server drew, as an image: its SVG never becomes part of the page. */
export function QRCode({ svg, label }: { svg: string; label: string }) {
  return (
    <img
      src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`}
      alt={label}
      className="size-48 rounded-sm border bg-white"
    />
  )
}

/** Seconds until at, counted down each second. */
function useCountdown(at: string | undefined) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!at) return
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [at])
  return at ? Math.max(0, Math.ceil((Date.parse(at) - now) / 1000)) : 0
}

function mmss(seconds: number) {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`
}

/**
 * Add a device: QR 1 for the CA's page, then QR 2 and the code, and the Allow or Deny prompt
 * with the match words once a phone claims the pairing. Only the host opens it.
 */
export function AddDeviceDialog({
  access,
  onClose,
}: {
  access: RemoteAccess
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  // A device that opens a name of your own certificate needs no Studio CA: no first step.
  const trusted = access.urlTrusted
  const [step, setStep] = useState<"ca" | "pair">(trusted ? "pair" : "ca")
  const [pairing, setPairing] = useState<PairingView>()
  const [error, setError] = useState<string>()
  const open = $api.useMutation("post", "/api/remote/pairings")
  const cancel = $api.useMutation("delete", "/api/remote/pairings/{id}")
  const allow = $api.useMutation("post", "/api/remote/pairings/{id}/allow")
  const deny = $api.useMutation("post", "/api/remote/pairings/{id}/deny")
  // The pairing to close when the dialog does, unless it's done.
  const live = useRef<string>(undefined)

  const current = $api.useQuery(
    "get",
    "/api/remote/pairings/{id}",
    { params: { path: { id: pairing?.id ?? "" } } },
    {
      enabled: !!pairing && pairing.state !== "allowed",
      // Events say when a phone claims it; the poll is for a missed one.
      refetchInterval: 2000,
    }
  )
  const p = current.data ?? pairing
  const left = useCountdown(p?.state === "closed" ? undefined : p?.expiresAt)

  useEffect(() => {
    live.current =
      p && (p.state === "open" || p.state === "claimed") ? p.id : undefined
  }, [p])

  const start = () => {
    setError(undefined)
    open.mutate(
      {},
      {
        onSuccess: (view) => {
          setPairing(view)
          setStep("pair")
        },
        onError: (err) => setError(errorMessage(err)),
      }
    )
  }

  // Without the CA step the pairing opens with the dialog.
  const opened = useRef(false)
  useEffect(() => {
    if (!trusted || opened.current) return
    opened.current = true
    start()
  })

  const close = () => {
    if (live.current) cancel.mutate({ params: { path: { id: live.current } } })
    onClose()
  }

  const decide = (yes: boolean) => {
    if (!p) return
    const m = yes ? allow : deny
    m.mutate(
      { params: { path: { id: p.id } } },
      {
        onSuccess: (view) => {
          setPairing(view)
          queryClient.setQueryData(
            [
              "get",
              "/api/remote/pairings/{id}",
              { params: { path: { id: p.id } } },
            ],
            view
          )
          if (yes) {
            toast.success(`Paired ${p.claim?.name ?? "the device"}`)
            onClose()
          }
        },
        onError: (err) => setError(errorMessage(err)),
      }
    )
  }

  const words = access.ca?.words ?? []
  return (
    <Dialog open onOpenChange={(o) => !o && close()}>
      <DialogContent className="sm:max-w-lg">
        {step === "ca" ? (
          <>
            <DialogHeader>
              <DialogTitle>Add a device · 1 of 2</DialogTitle>
              <DialogDescription>
                First the phone trusts Studio&apos;s certificate. Scan this with
                its camera. A phone that already trusts it skips this step.
              </DialogDescription>
            </DialogHeader>
            <div className="grid justify-items-center gap-3 text-xs">
              {access.caQr && (
                <QRCode
                  svg={access.caQr}
                  label="QR code of the certificate page"
                />
              )}
              <p className="font-mono">{access.url}/ca</p>
              <p className="text-center">
                The phone warns about the certificate once: that&apos;s
                expected. Its page shows these words. Install the certificate
                only if they match:
              </p>
              <p className="font-mono text-sm" aria-label="Certificate words">
                {words.join(" ")}
              </p>
              <ul className="grid gap-1 text-muted-foreground">
                <li>
                  iPhone and iPad: install the profile, then turn on full trust
                  under Settings → General → About → Certificate Trust Settings.
                </li>
                <li>
                  Android: Settings → Security → Encryption &amp; credentials →
                  Install a certificate → CA certificate.
                </li>
              </ul>
            </div>
            {error && (
              <p role="alert" className="text-xs text-destructive">
                {error}
              </p>
            )}
            <DialogFooter>
              <Button type="button" variant="ghost" onClick={close}>
                Cancel
              </Button>
              <Button type="button" disabled={open.isPending} onClick={start}>
                {open.isPending && <Spinner />}
                Next
              </Button>
            </DialogFooter>
          </>
        ) : p?.state === "claimed" && p.claim ? (
          <>
            <DialogHeader>
              <DialogTitle>Allow this device?</DialogTitle>
              <DialogDescription>
                {p.claim.name} ({describeAgent(p.claim.userAgent)}, {p.claim.ip}
                ) wants to pair. Does it show these words?
              </DialogDescription>
            </DialogHeader>
            <p
              className="text-center font-mono text-2xl"
              aria-label="Match words"
            >
              {(p.claim.words ?? []).join(" ")}
            </p>
            <p className="text-center text-xs text-muted-foreground">
              Allow only if the phone in your hand shows the same words. Answer
              within {mmss(left)}.
            </p>
            {error && (
              <p role="alert" className="text-xs text-destructive">
                {error}
              </p>
            )}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={deny.isPending || allow.isPending}
                onClick={() => decide(false)}
              >
                Deny
              </Button>
              <Button
                type="button"
                disabled={deny.isPending || allow.isPending}
                onClick={() => decide(true)}
              >
                {allow.isPending && <Spinner />}
                Allow
              </Button>
            </DialogFooter>
          </>
        ) : p?.state === "closed" || (p && left === 0) ? (
          <>
            <DialogHeader>
              <DialogTitle>The pairing closed</DialogTitle>
              <DialogDescription>
                {p.reason || "The code ran out."} Start again to get a new code.
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button type="button" variant="ghost" onClick={close}>
                Close
              </Button>
              <Button type="button" disabled={open.isPending} onClick={start}>
                {open.isPending && <Spinner />}
                Start again
              </Button>
            </DialogFooter>
          </>
        ) : (
          <>
            <DialogHeader>
              <DialogTitle>
                {trusted ? "Add a device" : "Add a device · 2 of 2"}
              </DialogTitle>
              <DialogDescription>
                Scan this with the phone, or open the address and type the code.
                {trusted &&
                  " Your own certificate covers this name, so the phone needs no Studio CA."}
              </DialogDescription>
            </DialogHeader>
            {!p && (
              <div className="grid h-48 place-items-center">
                {error ? (
                  <p role="alert" className="text-xs text-destructive">
                    {error}
                  </p>
                ) : (
                  <Spinner />
                )}
              </div>
            )}
            {p && (
              <div className="grid justify-items-center gap-3 text-xs">
                <QRCode svg={p.qr} label="QR code to pair the phone" />
                <p className="font-mono">{p.pairUrl}</p>
                <p
                  className="font-mono text-3xl tracking-widest"
                  aria-label="Pairing code"
                >
                  {p.code}
                </p>
                <p className="text-muted-foreground" role="timer">
                  The code works for {mmss(left)}.
                  {p.wrongCodes > 0 &&
                    ` ${p.wrongCodes} wrong ${p.wrongCodes === 1 ? "try" : "tries"} of 5.`}
                </p>
                <p className="flex items-center gap-1.5 text-muted-foreground">
                  <Spinner /> Waiting for the phone…
                </p>
              </div>
            )}
            <DialogFooter>
              <Button type="button" variant="ghost" onClick={close}>
                Cancel
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
