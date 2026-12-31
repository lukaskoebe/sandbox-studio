import { Link } from "@tanstack/react-router"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { SettingsLink } from "@/components/settings/link"
import type { ImportedEnvironment } from "@/lib/api/client"
import { listNames } from "@/lib/secrets"

/** What an import created, and what the file could not carry: keys, secret values and templates. */
export function ImportReport({
  result,
  problems = [],
  from = "file",
  onOpenChange,
  onOpen,
}: {
  result: ImportedEnvironment
  /** What didn't apply, and why. */
  problems?: string[]
  /** What it was made from. */
  from?: "file" | "copy"
  onOpenChange: (open: boolean) => void
  onOpen: () => void
}) {
  const env = result.environment.id
  const toAdd = result.toAdd ?? []
  const templates = result.templates ?? []
  const suggests = result.suggests ?? []
  const keys = toAdd.filter((item) => item.kind === "providerKey")
  const secrets = toAdd.filter((item) => item.kind === "secret")
  const logins = toAdd.filter((item) => item.kind === "providerLogin")
  const forges = toAdd.filter((item) => item.kind === "forge")
  const servers = toAdd.filter((item) => item.kind === "mcp")
  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{result.environment.name} is ready</DialogTitle>
          <DialogDescription>
            {from === "copy"
              ? "The teammates with their memory, tasks and work, and the settings are in place. Add what a copy never holds:"
              : "The file's providers, teammates, rules, secret names and template specs are in place. Add what the file leaves out:"}
          </DialogDescription>
        </DialogHeader>
        <ul className="grid gap-2 text-xs">
          {keys.map((item) => (
            <li key={`key-${item.providerId}`}>
              <SettingsLink
                env={env}
                section="providers"
                className="underline underline-offset-4"
              >
                Add the API key of {item.name}
              </SettingsLink>
            </li>
          ))}
          {logins.map((item) => (
            <li key={`login-${item.providerId}`}>
              <SettingsLink
                env={env}
                section="providers"
                className="underline underline-offset-4"
              >
                Sign in to {item.name}
              </SettingsLink>
            </li>
          ))}
          {secrets.map((item) => (
            <li key={`secret-${item.name}-${(item.teammates ?? []).join(",")}`}>
              <Link
                to="/e/$env/secrets"
                params={{ env }}
                className="underline underline-offset-4"
              >
                Add the value of {item.name}
              </Link>
              <span className="text-muted-foreground">
                {" "}
                for {item.hosts?.join(", ")}
                {item.teammates?.length
                  ? `, the computers of ${listNames(item.teammates)}`
                  : ""}
              </span>
            </li>
          ))}
          {forges.map((item) => (
            <li key={`forge-${item.name}`}>
              <Link
                to="/e/$env/settings/forges"
                params={{ env }}
                className="underline underline-offset-4"
              >
                Add the forge {item.name} with its sign-in
              </Link>
              <span className="wrap-anywhere text-muted-foreground">
                {" "}
                at {item.hosts?.join(", ")}
              </span>
            </li>
          ))}
          {servers.map((item) => (
            <li key={`mcp-${item.name}`}>
              <Link
                to="/e/$env/settings/mcp"
                params={{ env }}
                className="underline underline-offset-4"
              >
                Sign the MCP server {item.name} in
              </Link>
            </li>
          ))}
          {templates.length > 0 && (
            <li>
              <SettingsLink
                env={env}
                section="templates"
                className="underline underline-offset-4"
              >
                Build {templates.length} template
                {templates.length === 1 ? "" : "s"}
              </SettingsLink>
              <span className="text-muted-foreground">
                {" "}
                from the specs in the {from}
              </span>
            </li>
          )}
          {toAdd.length === 0 && templates.length === 0 && (
            <li className="text-muted-foreground">Nothing else is needed.</li>
          )}
        </ul>
        {suggests.length > 0 && (
          <p className="text-xs text-muted-foreground">
            {listNames(suggests)} acted on{" "}
            {suggests.length === 1 ? "its" : "their"} own{" "}
            {from === "copy" ? "before" : "in the file"}. Here{" "}
            {suggests.length === 1 ? "it suggests" : "they suggest"} the next
            step, until you turn Acts on in the teammate&apos;s settings.
          </p>
        )}
        {problems.length > 0 && (
          <div role="alert" className="grid min-w-0 gap-1 text-xs">
            <p className="font-medium">Not applied</p>
            <ul className="grid gap-1 text-muted-foreground">
              {problems.map((p) => (
                <li key={p} className="wrap-anywhere">
                  {p}
                </li>
              ))}
            </ul>
          </div>
        )}
        <DialogFooter>
          <Button onClick={onOpen}>Open {result.environment.name}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
