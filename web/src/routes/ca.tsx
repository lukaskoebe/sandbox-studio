import { createFileRoute } from "@tanstack/react-router"
import { CertificatePage } from "@/components/remote-pair"

// The CA's page, for a paired device too, as after Make a new CA.
export const Route = createFileRoute("/ca")({
  component: CertificatePage,
})
