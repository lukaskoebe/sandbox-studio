import { useState } from "react"
import { Link, useParams } from "@tanstack/react-router"
import { FingerprintIcon } from "@phosphor-icons/react"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogMedia,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Spinner } from "@/components/ui/spinner"
import { runPasskey } from "@/lib/passkey"
import { setRemoteDevice } from "@/lib/remote"
import { useStepUpAsk } from "@/lib/step-up"

/**
 * Asks a paired device for a passkey check when Studio refused a step-up operation without
 * one (docs/design/remote-access.md); the operation runs again once it passed. A device with
 * no passkey is told how to add one. The check needs a tap: Safari asks for a passkey only
 * then, so it can't start by itself after the refusal.
 */
export function StepUpDialog() {
  const ask = useStepUpAsk()
  const { env } = useParams({ strict: false })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  const close = (passed: boolean) => {
    setBusy(false)
    setError(undefined)
    ask?.done(passed)
  }

  async function check() {
    setBusy(true)
    setError(undefined)
    try {
      setRemoteDevice(await runPasskey("step-up"))
      close(true)
    } catch (err) {
      setBusy(false)
      setError((err as Error).message)
    }
  }

  return (
    <AlertDialog
      open={!!ask}
      onOpenChange={(open) => !open && !busy && close(false)}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogMedia>
            <FingerprintIcon />
          </AlertDialogMedia>
          <AlertDialogTitle>
            {ask?.kind === "no-passkey"
              ? "This needs a passkey"
              : "Check your passkey"}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {ask?.kind === "no-passkey"
              ? "This device has no passkey yet, so pushes, rules, secrets and other changes work only on the computer running Studio. Add a passkey in Settings → Remote access, then try again."
              : ask?.detail ||
                "This change needs a passkey check on this device. One check lasts 10 minutes."}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>
            {ask?.kind === "no-passkey" ? "Close" : "Cancel"}
          </AlertDialogCancel>
          {ask?.kind === "no-passkey" ? (
            env && (
              <Button
                render={<Link to="/e/$env/settings/remote" params={{ env }} />}
                onClick={() => close(false)}
              >
                Remote access
              </Button>
            )
          ) : (
            <AlertDialogAction
              disabled={busy}
              onClick={(e) => {
                e.preventDefault()
                void check()
              }}
            >
              {busy ? <Spinner /> : <FingerprintIcon />}
              Use passkey
            </AlertDialogAction>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
