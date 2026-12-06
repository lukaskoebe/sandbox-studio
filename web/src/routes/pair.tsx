import { createFileRoute, redirect } from "@tanstack/react-router"

// A paired device that opens /pair again is already paired: Home. An unpaired one never gets
// here, the auth gate shows the pairing page instead (components/remote-pair.tsx).
export const Route = createFileRoute("/pair")({
  beforeLoad: () => {
    throw redirect({ to: "/" })
  },
})
