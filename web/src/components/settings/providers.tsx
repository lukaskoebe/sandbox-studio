import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  PencilSimpleIcon,
  PlusIcon,
  SignInIcon,
  SparkleIcon,
  TrashIcon,
} from "@phosphor-icons/react"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { EmptyState } from "@/components/empty-state"
import { Spinner } from "@/components/ui/spinner"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Ident } from "@/components/ident"
import { SettingsPage } from "@/components/settings/page"
import { HostLoginOffers, type HostOffer } from "@/components/host-logins"
import { ProviderDialog } from "@/components/provider-dialog"
import { ModelPrices } from "@/components/settings/model-prices"
import { StudioModelSetting } from "@/components/settings/studio-model"
import { LegacyClaudeNotice } from "@/components/terminal-only"
import { $api, errorMessage, type Provider } from "@/lib/api/client"
import {
  harnessLabels,
  isSubscription,
  isTerminalOnly,
  kindLabels,
} from "@/lib/teammates"
import { formatAge } from "@/lib/utils"

const explanation =
  "Providers give teammates access to a model. An API key is stored as a secret bound to the provider's API host, so computers see only its placeholder."

/**
 * Settings → AI providers. signIn opens that provider's sign-in, or its key, once the list has
 * it; onSignInClosed is called when that dialog closes.
 */
export function ProvidersSettings({
  env,
  signIn,
  onSignInClosed,
}: {
  env: string
  signIn?: string
  onSignInClosed?: () => void
}) {
  // The open dialog: an empty object adds a provider, an offer adds one from a login on this
  // computer, a provider edits it, null is closed.
  const [dialog, setDialog] = useState<{
    provider?: Provider
    offer?: HostOffer
  } | null>(null)
  const providers = $api.useQuery("get", "/api/environments/{env}/providers", {
    params: { path: { env } },
  })
  const list = providers.data ?? []
  const linked = signIn ? list.find((p) => p.id === signIn) : undefined
  const shown = dialog ?? (linked ? { provider: linked } : null)

  return (
    <>
      <SettingsPage
        title="AI providers"
        actions={
          // While there are none, the empty list has the one button.
          list.length > 0 && (
            <Button size="sm" onClick={() => setDialog({})}>
              <PlusIcon />
              Add provider
            </Button>
          )
        }
        intro={explanation}
      >
        {providers.data && (
          // Empty when no login on this computer is left to offer.
          <div className="max-w-2xl empty:hidden">
            <HostLoginOffers
              env={env}
              providers={list}
              onUse={(offer) => setDialog({ offer })}
            />
          </div>
        )}
        {list
          .filter((p) => p.kind === "claude_subscription")
          .map((p) => (
            <LegacyClaudeNotice key={p.id} env={env} provider={p} />
          ))}
        {providers.isPending ? (
          <Spinner className="mx-auto block" />
        ) : list.length ? (
          <div className="rounded-lg ring-1 ring-foreground/10">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Kind</TableHead>
                  <TableHead>Key</TableHead>
                  <TableHead>Agents</TableHead>
                  <TableHead>Updated</TableHead>
                  <TableHead>
                    <span className="sr-only">Actions</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.map((p) => (
                  <TableRow key={p.id}>
                    <TableCell className="font-medium">{p.name}</TableCell>
                    <TableCell>
                      <div>{kindLabels[p.kind]}</div>
                      {p.baseUrl && (
                        // A long URL is cut, not wrapped mid-word; the title has all of it.
                        <div className="grid max-w-72 font-mono text-caption text-muted-foreground">
                          <span className="truncate" title={p.baseUrl}>
                            {p.baseUrl}
                          </span>
                          {p.model && (
                            <span className="truncate" title={p.model}>
                              {p.model}
                            </span>
                          )}
                        </div>
                      )}
                    </TableCell>
                    <TableCell>
                      {p.state === "login_required" ? (
                        <Badge variant="outline">Sign-in needed</Badge>
                      ) : p.state === "expired" ? (
                        <Badge variant="destructive">Sign-in expired</Badge>
                      ) : p.state === "key_required" ? (
                        <Badge variant="outline">Key required</Badge>
                      ) : (
                        <div className="whitespace-normal">
                          {p.envVar && <Ident>{p.envVar}</Ident>}
                          <div className="text-muted-foreground">
                            {p.secretName ? (
                              <>
                                as <Ident>{p.secretName}</Ident>
                              </>
                            ) : (
                              p.kind === "openai_compatible" && "no key"
                            )}
                          </div>
                        </div>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1">
                        {(p.harnesses ?? []).map((h) => (
                          <Badge key={h} variant="secondary">
                            {harnessLabels[h]}
                          </Badge>
                        ))}
                      </div>
                    </TableCell>
                    <TableCell className="text-muted-foreground">
                      {formatAge(p.updatedAt)}
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center justify-end gap-0.5">
                        {isTerminalOnly(p.kind) ? null : isSubscription(
                            p.kind
                          ) ? (
                          <Button
                            variant={p.state === "ready" ? "ghost" : "outline"}
                            size="sm"
                            onClick={() => setDialog({ provider: p })}
                          >
                            <SignInIcon />
                            {p.state === "ready" ? "Sign in again" : "Sign in"}
                          </Button>
                        ) : (
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            title="Edit provider"
                            onClick={() => setDialog({ provider: p })}
                          >
                            <PencilSimpleIcon />
                          </Button>
                        )}
                        <DeleteProvider env={env} provider={p} />
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ) : (
          <EmptyState
            icon={SparkleIcon}
            title="No providers yet"
            action={
              <Button size="sm" onClick={() => setDialog({})}>
                <PlusIcon />
                Add provider
              </Button>
            }
          >
            A provider is the account a teammate's model runs on: Anthropic,
            OpenAI, or a model server of your own.
          </EmptyState>
        )}
        {providers.data && <StudioModelSetting env={env} providers={list} />}
        <ModelPrices env={env} />
      </SettingsPage>
      <ProviderDialog
        env={env}
        provider={shown?.provider}
        offer={shown?.offer}
        open={shown !== null}
        onOpenChange={(open) => {
          if (open) return
          setDialog(null)
          if (signIn !== undefined) onSignInClosed?.()
        }}
      />
    </>
  )
}

function DeleteProvider({
  env,
  provider,
}: {
  env: string
  provider: Provider
}) {
  const queryClient = useQueryClient()
  const remove = $api.useMutation(
    "delete",
    "/api/environments/{env}/providers/{id}",
    {
      onSettled: () => {
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/providers"],
        })
        queryClient.invalidateQueries({
          queryKey: ["get", "/api/environments/{env}/secrets"],
        })
      },
      onError: (err) =>
        toast.error("Could not delete the provider", {
          description: errorMessage(err),
        }),
    }
  )

  return (
    <AlertDialog>
      <AlertDialogTrigger
        render={
          <Button variant="ghost" size="icon-sm" title="Delete provider" />
        }
      >
        <TrashIcon />
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Delete {provider.name}?</AlertDialogTitle>
          <AlertDialogDescription>
            {provider.secretName
              ? `Its key ${provider.secretName} is deleted too. `
              : ""}
            Teammates using it must be changed or deleted first.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={remove.isPending}
            onClick={() =>
              remove.mutate({ params: { path: { env, id: provider.id } } })
            }
          >
            {remove.isPending && <Spinner />}
            Delete
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
