import { useState } from "react"
import { useNavigate } from "@tanstack/react-router"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowLeftIcon,
  CaretUpDownIcon,
  CheckIcon,
  DesktopTowerIcon,
  GearIcon,
  PlusIcon,
} from "@phosphor-icons/react"
import { useOtherStudios } from "@/components/other-studios"
import { StatusDot } from "@/components/status-dot"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Field, FieldLabel } from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { $api, errorMessage } from "@/lib/api/client"
import { useConnected } from "@/lib/connected"
import { useOnDevice } from "@/lib/remote"
import { needYou, studioCounts, studioDot, studioHome } from "@/lib/studios"
import { cn } from "@/lib/utils"

/**
 * The environment on show, whose menu opens another or makes one, and the Studios on other
 * computers: the sidebar's first row, and the title of a phone's More page.
 */
export function EnvironmentSwitcher({
  env,
  className,
}: {
  env: string
  className?: string
}) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState("")
  const envs = $api.useQuery("get", "/api/environments")
  const current = envs.data?.find((e) => e.id === env)
  const device = useOnDevice()
  const there = useConnected()
  const create = $api.useMutation("post", "/api/environments", {
    onSuccess: (e) => {
      // The environment's page checks the cached list, so it has to be in it before going there.
      queryClient.setQueryData<(typeof e)[]>(
        ["get", "/api/environments"],
        (old) => (old?.some((o) => o.id === e.id) ? old : [...(old ?? []), e])
      )
      queryClient.invalidateQueries({ queryKey: ["get", "/api/environments"] })
      setAdding(false)
      setName("")
      navigate({ to: "/e/$env", params: { env: e.id } })
    },
    onError: (err) =>
      toast.error("Could not create the environment", {
        description: errorMessage(err),
      }),
  })
  const initials =
    current?.name
      .split(/\s+/)
      .filter(Boolean)
      .slice(0, 2)
      .map((word) => word.slice(0, 1))
      .join("")
      .toUpperCase() || "·"

  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <SidebarMenuButton
                size="sm"
                className={cn(
                  "font-mono group-data-[collapsible=icon]:p-1.5! data-popup-open:bg-sidebar-accent",
                  className
                )}
              />
            }
          >
            <span className="flex size-5 shrink-0 items-center justify-center rounded-sm bg-primary font-mono text-meta font-bold text-primary-foreground">
              {initials}
            </span>
            <span className="flex min-w-0 flex-1 items-baseline gap-1.5">
              <span className="min-w-0 truncate font-medium">
                {current?.name ?? "…"}
              </span>
              {there && (
                <span className="max-w-1/2 shrink-0 truncate text-caption text-muted-foreground">
                  on {there.name}
                </span>
              )}
            </span>
            <CaretUpDownIcon className="size-3.5 text-muted-foreground" />
          </DropdownMenuTrigger>
          <DropdownMenuContent className="min-w-56" align="start">
            <DropdownMenuGroup>
              <DropdownMenuLabel>Environments</DropdownMenuLabel>
              {envs.data?.map((e) => (
                <DropdownMenuItem
                  key={e.id}
                  onClick={() =>
                    navigate({ to: "/e/$env", params: { env: e.id } })
                  }
                >
                  {e.name}
                  {e.id === env && <CheckIcon className="ml-auto" />}
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={() => setAdding(true)}>
              <PlusIcon />
              New environment
            </DropdownMenuItem>
            {!device && (
              <>
                <DropdownMenuSeparator />
                <OtherStudios env={env} />
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
      <Dialog open={adding} onOpenChange={setAdding}>
        <DialogContent>
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault()
              if (name.trim()) create.mutate({ body: { name: name.trim() } })
            }}
          >
            <DialogHeader>
              <DialogTitle>New environment</DialogTitle>
              <DialogDescription>
                Environments don't share computers, network rules, secrets or
                memory.
              </DialogDescription>
            </DialogHeader>
            <Field>
              <FieldLabel htmlFor="env-name">Name</FieldLabel>
              <Input
                id="env-name"
                autoFocus
                autoComplete="off"
                placeholder="Client project"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <DialogFooter>
              <Button type="submit" disabled={!name.trim() || create.isPending}>
                Create
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </SidebarMenu>
  )
}

/** The Studios on other computers, or on one of theirs, the way back to this computer's. */
function OtherStudios({ env }: { env: string }) {
  const navigate = useNavigate()
  const there = useConnected()
  const studios = useOtherStudios()
  if (there)
    return (
      <DropdownMenuGroup>
        <DropdownMenuLabel>Studios</DropdownMenuLabel>
        <DropdownMenuItem render={<a href={there.home} />}>
          <ArrowLeftIcon />
          This computer
        </DropdownMenuItem>
        <DropdownMenuItem disabled>
          <DesktopTowerIcon />
          <span className="min-w-0 truncate">{there.name}</span>
          <CheckIcon className="ml-auto" />
        </DropdownMenuItem>
      </DropdownMenuGroup>
    )
  return (
    <DropdownMenuGroup>
      <DropdownMenuLabel>Other Studios</DropdownMenuLabel>
      {studios.data?.map((s) => (
        <DropdownMenuItem
          key={s.id}
          onClick={() =>
            void navigate({
              to: "/studios/$id",
              params: { id: s.id },
              search: { next: studioHome(s) },
            })
          }
        >
          <DesktopTowerIcon />
          <span className="min-w-0 truncate">{s.name}</span>
          <span className="ml-auto flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground">
            {!!studioCounts(s)?.waiting && (
              <span className="text-foreground">
                {needYou(studioCounts(s)?.waiting ?? 0)}
              </span>
            )}
            <StatusDot
              {...studioDot(s.state)}
              compact={s.state !== "down"}
              className="text-caption text-muted-foreground"
            />
          </span>
        </DropdownMenuItem>
      ))}
      <DropdownMenuItem
        onClick={() =>
          void navigate({ to: "/e/$env/settings/studios", params: { env } })
        }
      >
        {studios.data?.length ? <GearIcon /> : <PlusIcon />}
        {studios.data?.length ? "Manage…" : "Connect a Studio…"}
      </DropdownMenuItem>
    </DropdownMenuGroup>
  )
}
