import { useEffect, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  BroadcastIcon,
  CertificateIcon,
  CloudSlashIcon,
  DeviceMobileIcon,
  FingerprintIcon,
  ListBulletsIcon,
  PencilSimpleIcon,
  PlusIcon,
  SealCheckIcon,
  TrashIcon,
  WarningIcon,
  WifiHighIcon,
} from "@phosphor-icons/react"
import { SettingsPage } from "@/components/settings/page"
import { SectionHeader } from "@/components/section-header"
import { AddDeviceDialog } from "@/components/remote-add-device"
import { HostOnlyNote } from "@/components/host-only"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import { readAuthStatus } from "@/lib/auth"
import { forgetCopies } from "@/lib/offline/copies"
import {
  PasskeyError,
  passkeysAvailable,
  problemTypes,
  runPasskey,
} from "@/lib/passkey"
import {
  describeAgent,
  setRemoteDevice,
  useOnDevice,
  useRemote,
  type RemotePasskey,
} from "@/lib/remote"
import { ago, clock, when } from "@/lib/time"
import { cn } from "@/lib/utils"

type RemoteAccess = components["schemas"]["Access"]
type RemoteDeviceRow = components["schemas"]["Device"]
type RemoteInterface = components["schemas"]["Interface"]
type RemoteNetwork = components["schemas"]["Network"]
type RemoteLogEntry = components["schemas"]["RemoteLogEntry"]

const remoteKeys = [
  "/api/remote",
  "/api/remote/devices",
  "/api/remote/log",
] as const

/** Makes the remote access queries stale after a change. */
function useRefresh() {
  const queryClient = useQueryClient()
  return () => {
    for (const path of remoteKeys)
      void queryClient.invalidateQueries({ queryKey: ["get", path] })
  }
}

/**
 * Settings → Remote access (docs/design/remote-access.md): the phone's own browser reaches
 * Studio over the home network or a VPN, with Studio's own certificate and a pairing the
 * host allows. On a paired device the page shows only the devices.
 */
export function RemoteSettings() {
  const device = useOnDevice()
  const access = $api.useQuery("get", "/api/remote", {}, { enabled: !device })
  const v = access.data
  return (
    <SettingsPage
      title="Remote access"
      intro={
        device
          ? "You are using Studio from a paired device."
          : v
            ? v.on
              ? `On at ${v.url} · ${v.devices === 1 ? "1 device" : `${v.devices} devices`}`
              : "Off. Studio answers only on this computer."
            : undefined
      }
    >
      {device ? (
        <>
          <HostOnlyNote />
          <PasskeysSection />
          <DevicesSection />
        </>
      ) : access.isPending ? (
        <div className="grid h-24 place-items-center">
          <Spinner />
        </div>
      ) : access.isError || !v ? (
        <p role="alert" className="text-xs text-destructive">
          Could not load remote access: {errorMessage(access.error)}
        </p>
      ) : (
        <>
          {v.offByFlag && (
            <p
              role="note"
              className="flex gap-1.5 text-xs/relaxed text-amber-700 dark:text-amber-400"
            >
              <WarningIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
              Studio started with -remote=off, so remote access stays off until
              it restarts without it.
            </p>
          )}
          {v.byName && (
            <p
              role="note"
              className="max-w-3xl text-xs/relaxed text-muted-foreground"
            >
              Apps or previews are open to your devices at this computer&apos;s
              address, so Studio answers by its name only.
            </p>
          )}
          <ListenSection v={v} />
          {v.ca && <CertificateSection v={v} />}
          {v.ca && <OwnCertificateSection v={v} />}
          <DevicesSection v={v} />
          {v.ca && <PreviewsSection v={v} />}
          <OfflineSection v={v} />
          <LogSection />
        </>
      )}
    </SettingsPage>
  )
}

/** The name in a URL, without its port. */
function urlHost(url: string | undefined) {
  if (!url) return undefined
  try {
    return new URL(url).hostname
  } catch {
    return undefined
  }
}

/** A list Studio sends empty, never null; a null one still mustn't break the page. */
function orEmpty<T>(list: T[] | null | undefined): T[] {
  return list ?? []
}

/** A network as Settings lists it: one an interface is on now, or a ticked one it isn't. */
type NetworkRow = {
  key: string
  iface: string
  /** What the interface is, such as Wi-Fi; empty for an interface that's gone. */
  label: string
  real: boolean
  subnet: string
  addrs: string[]
  bindable: boolean
  /** The computer is on it now. */
  present: boolean
  /** Ticked in the saved settings. */
  saved: boolean
  /** Unticked, on an interface with a ticked network: it joined a new one, such as a café's Wi-Fi. */
  fresh: boolean
}

/** A network's key: its subnet, a space, then its interface, whose name may have spaces. */
function networkKey(n: RemoteNetwork) {
  return `${n.subnet} ${n.interface}`
}

function networkFromKey(key: string): RemoteNetwork {
  const at = key.indexOf(" ")
  return { subnet: key.slice(0, at), interface: key.slice(at + 1) }
}

/**
 * The rows of Listen on: each interface's networks, then its ticked networks the computer
 * isn't on now, so a laptop away from home keeps its home network ticked.
 */
function networkRows(
  interfaces: RemoteInterface[],
  saved: RemoteNetwork[]
): NetworkRow[] {
  const savedKeys = new Set(saved.map(networkKey))
  const rows: NetworkRow[] = []
  const seen = new Set<string>()
  const absent = (n: RemoteNetwork, label: string) => {
    seen.add(networkKey(n))
    rows.push({
      key: networkKey(n),
      iface: n.interface,
      label,
      real: true,
      subnet: n.subnet,
      addrs: [],
      bindable: false,
      present: false,
      saved: true,
      fresh: false,
    })
  }
  for (const i of interfaces) {
    const tickedHere = saved.filter((n) => n.interface === i.name)
    for (const n of orEmpty(i.networks)) {
      const key = networkKey({ interface: i.name, subnet: n.subnet })
      seen.add(key)
      rows.push({
        key,
        iface: i.name,
        label: i.label,
        real: i.real,
        subnet: n.subnet,
        addrs: orEmpty(n.addrs),
        bindable: n.bindable,
        present: true,
        saved: savedKeys.has(key),
        fresh: tickedHere.length > 0 && !savedKeys.has(key) && n.bindable,
      })
    }
    for (const n of tickedHere) {
      if (!seen.has(networkKey(n))) absent(n, i.label)
    }
  }
  // Ticked networks of an interface that's gone, such as a VPN that's down.
  for (const n of saved) {
    if (!seen.has(networkKey(n))) absent(n, "")
  }
  return rows
}

/** The networks, port and name, and the CA's suffix before the first CA is made. */
function ListenSection({ v }: { v: RemoteAccess }) {
  const refresh = useRefresh()
  const savedNetworks = orEmpty(v.settings.networks)
  const [ticked, setTicked] = useState<string[]>(savedNetworks.map(networkKey))
  const [port, setPort] = useState(
    v.settings.port ? String(v.settings.port) : ""
  )
  const [name, setName] = useState(v.settings.name ?? "")
  const [suffix, setSuffix] = useState(v.suggestedSuffix)
  const [showAll, setShowAll] = useState(false)
  const [error, setError] = useState<string>()
  // The saved settings come back after a save, or from another tab: the form follows them.
  const saved = JSON.stringify(v.settings)
  useEffect(() => {
    const s = JSON.parse(saved) as RemoteAccess["settings"]
    setTicked(orEmpty(s.networks).map(networkKey))
    setPort(s.port ? String(s.port) : "")
    setName(s.name ?? "")
  }, [saved])

  const save = $api.useMutation("put", "/api/remote", {
    onSuccess: () => {
      setError(undefined)
      refresh()
    },
    onError: (err) => setError(errorMessage(err)),
  })

  const rows = networkRows(orEmpty(v.interfaces), savedNetworks)
  const virtual = rows.filter((r) => !r.real)
  // A network that hands out no DNS domain, as always on Windows, has none.
  const domain = orEmpty(v.domains).at(0)
  // With no name set, the URL's name is your own certificate's when one leads here.
  const ownName = v.urlTrusted && !v.settings.name ? urlHost(v.url) : undefined
  // A ticked network of a virtual interface stays in view.
  const shown = rows.filter((r) => showAll || r.real || ticked.includes(r.key))
  const portNumber = port.trim() === "" ? 0 : Number(port)
  const portOK =
    Number.isInteger(portNumber) && portNumber >= 0 && portNumber <= 65535
  const needsCA = !v.ca && ticked.length > 0
  const changed =
    JSON.stringify([...ticked].sort()) !==
      JSON.stringify(savedNetworks.map(networkKey).sort()) ||
    portNumber !== (v.settings.port ?? 0) ||
    name.trim() !== (v.settings.name ?? "")

  return (
    <section className="grid gap-2">
      <SectionHeader title="Listen on" icon={WifiHighIcon} area="network" />
      <p className="max-w-3xl text-xs/relaxed text-muted-foreground">
        Tick the networks your phone reaches this computer on: your Wi-Fi, and
        the VPN you use from outside, such as your router&apos;s WireGuard.
        Studio listens only on private addresses in the ticked networks, never
        on all of them, and with nothing ticked it stays off. A laptop that
        joins another Wi-Fi, such as a café&apos;s, doesn&apos;t listen there
        until you tick it.
      </p>
      <form
        className="grid gap-3 rounded-(--radius) border bg-card p-3 text-xs"
        onSubmit={(e) => {
          e.preventDefault()
          if (!portOK) return
          save.mutate({
            body: {
              networks: ticked.map(networkFromKey),
              port: portNumber,
              name: name.trim(),
              ...(needsCA ? { suffix: suffix.trim() } : {}),
            },
          })
        }}
      >
        <fieldset className="grid gap-1.5">
          <legend className="sr-only">Networks</legend>
          {shown.length === 0 && (
            <p className="text-muted-foreground">
              No network with an address. Connect to your Wi-Fi first.
            </p>
          )}
          {shown.map((r) => (
            <NetworkRowItem
              key={r.key}
              row={r}
              checked={ticked.includes(r.key)}
              onChange={(on) =>
                setTicked((prev) =>
                  on ? [...prev, r.key] : prev.filter((k) => k !== r.key)
                )
              }
            />
          ))}
          {virtual.length > 0 && (
            <button
              type="button"
              className="justify-self-start text-muted-foreground underline underline-offset-4"
              onClick={() => setShowAll((s) => !s)}
            >
              {showAll
                ? "Show real networks only"
                : `Show all (${virtual.length} more: Docker, VM and other bridges)`}
            </button>
          )}
        </fieldset>
        <div className="grid gap-3 sm:grid-cols-[8rem_minmax(0,1fr)]">
          <Field data-invalid={!portOK || undefined}>
            <FieldLabel htmlFor="remote-port">Port</FieldLabel>
            <Input
              id="remote-port"
              inputMode="numeric"
              autoComplete="off"
              placeholder={String(v.defaultPort)}
              value={port}
              aria-invalid={!portOK}
              onChange={(e) => setPort(e.target.value)}
            />
            {!portOK && <FieldError>A port from 1 to 65535.</FieldError>}
          </Field>
          <Field>
            <FieldLabel htmlFor="remote-name">Name</FieldLabel>
            <Input
              id="remote-name"
              autoComplete="off"
              spellCheck={false}
              placeholder={
                ownName ||
                v.routerName ||
                (!v.on && domain
                  ? `${v.hostname}.${domain}`
                  : `${v.hostname}.local`)
              }
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
            <FieldDescription>
              {ownName
                ? `Empty uses ${ownName}, your own certificate's name, which devices open without Studio's CA.`
                : v.routerName
                  ? `Empty uses ${v.routerName}, your router's name for this computer, which works over its VPN too.`
                  : !v.on && domain
                    ? `Empty uses ${v.hostname}.${domain}, your router's name for this computer, if it points at a ticked address; else ${v.hostname}.local.`
                    : `Empty uses ${v.hostname}.local, which works on this network only.`}{" "}
              Use the same name on every device: a device that uses the address
              at home and the name away has to pair twice.
              {v.routerNameNote ? ` ${v.routerNameNote}` : ""}
            </FieldDescription>
          </Field>
        </div>
        {needsCA && (
          <Field>
            <FieldLabel htmlFor="remote-suffix">
              Your network&apos;s DNS suffix
            </FieldLabel>
            <Input
              id="remote-suffix"
              autoComplete="off"
              spellCheck={false}
              placeholder="e.g. lan"
              value={suffix}
              onChange={(e) => setSuffix(e.target.value)}
            />
            <FieldDescription>
              Studio makes its own certificate authority for remote access. It
              may only sign names ending in .local, home.arpa and this suffix,
              and private addresses, so it can&apos;t vouch for any other site.
              The suffix is fixed once the CA is made: changing it later means a
              new CA, which every device installs again. Leave it empty if your
              router hands out none.
            </FieldDescription>
          </Field>
        )}
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
        <div className="flex items-center gap-2">
          <Button
            type="submit"
            disabled={!portOK || save.isPending || (!changed && !needsCA)}
          >
            {save.isPending && <Spinner />}
            {needsCA ? "Make the CA and turn on" : "Save"}
          </Button>
          {v.listening.length > 0 && (
            <span className="font-mono text-caption text-muted-foreground">
              Listening on {v.listening.join(", ")}
            </span>
          )}
        </div>
        {v.problems.length > 0 && (
          <ul className="grid gap-1" aria-label="Problems">
            {v.problems.map((p) => (
              <li
                key={p}
                className="flex gap-1.5 text-amber-700 dark:text-amber-400"
              >
                <WarningIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                {p}
              </li>
            ))}
          </ul>
        )}
      </form>
      <p className="max-w-3xl text-caption text-muted-foreground">
        Give this computer a fixed address in your router, so bookmarks keep
        working. Over a router's own WireGuard connection the phone usually asks
        the router for names, so {v.routerName || "the router's name"} works
        away from home too.
      </p>
    </section>
  )
}

function NetworkRowItem({
  row,
  checked,
  onChange,
}: {
  row: NetworkRow
  checked: boolean
  onChange: (on: boolean) => void
}) {
  const off = !row.bindable && !row.saved && !checked
  const dim = !row.present || !row.bindable
  const name = row.label ? `${row.label} (${row.iface})` : row.iface
  return (
    <label
      className={cn(
        "flex items-start gap-2",
        off ? "cursor-not-allowed" : "cursor-pointer"
      )}
    >
      <Checkbox
        checked={checked}
        disabled={off}
        onCheckedChange={(on) => onChange(on === true)}
        className="mt-0.5"
        aria-label={`${name} on ${row.subnet}`}
      />
      <span className="grid gap-0.5">
        <span className={cn(dim && "text-muted-foreground")}>
          {row.label ? (
            <>
              {row.label} <span className="font-mono">({row.iface})</span>
            </>
          ) : (
            <span className="font-mono">{row.iface}</span>
          )}{" "}
          <span className="font-mono text-muted-foreground">
            {row.addrs.join(", ")}
          </span>
        </span>
        <span
          className={cn(
            "text-caption",
            row.fresh
              ? "text-amber-700 dark:text-amber-400"
              : "text-muted-foreground"
          )}
        >
          {row.fresh ? "New network " : "Network "}
          <span className="font-mono">{row.subnet}</span>
          {!row.present
            ? ": not connected now. Studio listens here again when this computer is back on it."
            : row.fresh
              ? ": Studio isn't listening here. Tick it if you trust this network."
              : !row.bindable
                ? ": no private address, so Studio won't listen here."
                : ""}
        </span>
      </span>
    </label>
  )
}

/** The CA's words, dates and suffixes, and Make a new CA. */
function CertificateSection({ v }: { v: RemoteAccess }) {
  const refresh = useRefresh()
  const ca = v.ca!
  const [asking, setAsking] = useState(false)
  const [suffix, setSuffix] = useState(ca.suffix || v.suggestedSuffix)
  const make = $api.useMutation("post", "/api/remote/ca", {
    onSuccess: () => {
      setAsking(false)
      refresh()
      toast.success("Made a new CA", {
        description: "Every device installs it again and pairs again.",
      })
    },
    onError: (err) =>
      toast.error("Could not make a new CA", {
        description: errorMessage(err),
      }),
  })
  return (
    <section className="grid gap-2">
      <SectionHeader title="Certificate" icon={CertificateIcon} />
      <div className="grid gap-2 rounded-(--radius) border bg-card p-3 text-xs">
        <p>
          Devices trust Studio&apos;s own CA. Its words, which a phone shows
          before it installs it:
        </p>
        <p className="font-mono text-sm" aria-label="Certificate words">
          {(ca.words ?? []).join(" ")}
        </p>
        <p className="text-muted-foreground">
          Made {when(ca.createdAt)}, good until {when(ca.expiresAt)}. It signs
          for names ending in {(ca.suffixes ?? []).join(", ")} and for private
          addresses only.
          {v.leafExpires
            ? ` The listener's certificate renews itself before ${when(v.leafExpires)}.`
            : ""}
        </p>
        <div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setAsking(true)}
          >
            Make a new CA…
          </Button>
        </div>
      </div>
      <AlertDialog open={asking} onOpenChange={setAsking}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Make a new CA?</AlertDialogTitle>
            <AlertDialogDescription>
              Every device then has to install the new certificate and pair
              again. Do this to change the suffix, or if a device you no longer
              control installed the old one.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <Field>
            <FieldLabel htmlFor="remote-new-suffix">DNS suffix</FieldLabel>
            <Input
              id="remote-new-suffix"
              autoComplete="off"
              spellCheck={false}
              placeholder="e.g. lan"
              value={suffix}
              onChange={(e) => setSuffix(e.target.value)}
            />
          </Field>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={make.isPending}
              onClick={(e) => {
                e.preventDefault()
                make.mutate({ body: { suffix: suffix.trim() } })
              }}
            >
              {make.isPending && <Spinner />}
              Make a new CA
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}

/**
 * Your own certificate (docs/design/remote-access.md, "Bring your own"): a certificate and key
 * file, such as what tailscale cert writes for a tailnet name. The listener serves it to the
 * devices that open one of its names, which then need no Studio CA.
 */
function OwnCertificateSection({ v }: { v: RemoteAccess }) {
  const refresh = useRefresh()
  const own = v.ownCert
  const [editing, setEditing] = useState(false)
  const [certFile, setCertFile] = useState(own?.certFile ?? "")
  const [keyFile, setKeyFile] = useState(own?.keyFile ?? "")
  const [error, setError] = useState<string>()
  const [removing, setRemoving] = useState(false)
  const use = $api.useMutation("put", "/api/remote/certificate", {
    onSuccess: (data) => {
      setError(undefined)
      setEditing(false)
      refresh()
      toast.success("Studio serves your certificate", {
        description: `Devices that open ${orEmpty(data.ownCert?.names).join(", ")} need no Studio CA.`,
      })
    },
    onError: (err) => setError(errorMessage(err)),
  })
  const remove = $api.useMutation("delete", "/api/remote/certificate", {
    onSuccess: () => {
      setRemoving(false)
      setCertFile("")
      setKeyFile("")
      refresh()
      toast.success("Studio serves its own certificate again")
    },
    onError: (err) =>
      toast.error("Could not stop using your certificate", {
        description: errorMessage(err),
      }),
  })
  const names = orEmpty(own?.names)
  const form = !own || editing
  return (
    <section className="grid gap-2">
      <SectionHeader title="Your own certificate" icon={SealCheckIcon} />
      <p className="max-w-3xl text-xs/relaxed text-muted-foreground">
        Have a certificate devices already trust for a name of this computer,
        such as the one tailscale cert makes for its tailnet name? Point Studio
        at its files. Devices that open that name need no Studio CA; every other
        name keeps Studio&apos;s own. Studio reads the files again when they
        change, as a renewal does.
      </p>
      <div className="grid gap-3 rounded-(--radius) border bg-card p-3 text-xs">
        {own && (
          <div className="grid gap-1">
            <p className="font-mono text-sm" aria-label="Certificate names">
              {names.length > 0 ? names.join(", ") : "No certificate read yet"}
            </p>
            {own.expiresAt && (
              <p className="text-muted-foreground">
                {own.issuer ? `Signed by ${own.issuer}, good` : "Good"} until{" "}
                {when(own.expiresAt)}.
                {own.serving
                  ? " Devices that open one of its names get it."
                  : ""}
              </p>
            )}
            <p className="font-mono text-caption break-all text-muted-foreground">
              {own.certFile} · {own.keyFile}
            </p>
            {own.problem ? (
              <p
                role="alert"
                className="flex gap-1.5 text-amber-700 dark:text-amber-400"
              >
                <WarningIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                {own.problem}
              </p>
            ) : (
              own.expiring && (
                <p className="flex gap-1.5 text-amber-700 dark:text-amber-400">
                  <WarningIcon
                    className="mt-0.5 size-3.5 shrink-0"
                    aria-hidden
                  />
                  It ends soon and hasn&apos;t been renewed. Run tailscale cert
                  again, or renew it the way you got it.
                </p>
              )
            )}
          </div>
        )}
        {form ? (
          <form
            className="grid gap-3"
            onSubmit={(e) => {
              e.preventDefault()
              use.mutate({
                body: { certFile: certFile.trim(), keyFile: keyFile.trim() },
              })
            }}
          >
            <div className="grid gap-3 sm:grid-cols-2">
              <Field>
                <FieldLabel htmlFor="remote-cert-file">
                  Certificate file
                </FieldLabel>
                <Input
                  id="remote-cert-file"
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="~/certs/studio-host.tail1234.ts.net.crt"
                  value={certFile}
                  onChange={(e) => setCertFile(e.target.value)}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="remote-key-file">Key file</FieldLabel>
                <Input
                  id="remote-key-file"
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="~/certs/studio-host.tail1234.ts.net.key"
                  value={keyFile}
                  onChange={(e) => setKeyFile(e.target.value)}
                />
              </Field>
            </div>
            {!v.on && (
              <p className="text-muted-foreground">
                Turn remote access on first: Studio checks the
                certificate&apos;s names against the addresses it listens on.
              </p>
            )}
            {error && (
              <p role="alert" className="text-destructive">
                {error}
              </p>
            )}
            <div className="flex gap-2">
              <Button
                type="submit"
                disabled={
                  !v.on || use.isPending || !certFile.trim() || !keyFile.trim()
                }
              >
                {use.isPending && <Spinner />}
                Use this certificate
              </Button>
              {own && (
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => {
                    setEditing(false)
                    setError(undefined)
                  }}
                >
                  Cancel
                </Button>
              )}
            </div>
          </form>
        ) : (
          <div className="flex flex-wrap gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                setCertFile(own.certFile)
                setKeyFile(own.keyFile)
                setEditing(true)
              }}
            >
              Choose other files…
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setRemoving(true)}
            >
              Stop using it…
            </Button>
          </div>
        )}
      </div>
      <p className="max-w-3xl text-caption text-muted-foreground">
        For a tailnet: tick tailscale0 under Listen on, run tailscale cert for
        this computer&apos;s name, and let the user Studio runs as read both
        files. Pairings and passkeys belong to a name: a device paired under
        another name pairs again under this one, and adds its passkey again.
      </p>
      <AlertDialog open={removing} onOpenChange={setRemoving}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Stop using your certificate?</AlertDialogTitle>
            <AlertDialogDescription>
              Devices that open {names.join(", ") || "its names"} get
              Studio&apos;s own certificate then, which they refuse unless they
              installed Studio&apos;s CA.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault()
                remove.mutate({})
              }}
            >
              {remove.isPending && <Spinner />}
              Stop using it
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}

/**
 * Whether a device has a passkey for one of the listener's names. Without one it may add a
 * passkey only after the host's Allow; with one, after a check with it.
 */
function hasPasskeyHere(d: RemoteDeviceRow, v?: RemoteAccess) {
  const names = v?.names ?? []
  return (d.passkeys ?? []).some((p) => names.includes(p.name))
}

/** A device's passkeys and windows, for its row in Devices. */
function devicePasskeys(d: RemoteDeviceRow) {
  const n = d.passkeys?.length ?? 0
  const parts = [
    n === 0 ? "No passkey" : n === 1 ? "1 passkey" : `${n} passkeys`,
  ]
  if (d.signedOut) parts.push("signed out until its passkey signs it in")
  else if (d.stepUpUntil)
    parts.push(`may make changes until ${clock(d.stepUpUntil)}`)
  else if (d.passkeyWindowUntil)
    parts.push(`may add a passkey until ${clock(d.passkeyWindowUntil)}`)
  return parts.join(" · ")
}

/** What keeps a passkey, and whether it syncs, for its row. */
function passkeyText(p: RemotePasskey) {
  const keeper = p.provider ?? (p.synced ? "A passkey that syncs" : "A passkey")
  const used = p.lastUsed ? `used ${ago(p.lastUsed)}` : "not used yet"
  return `${keeper} · added ${when(p.createdAt)} · ${used}`
}

/**
 * This device's passkeys, on the device: Add a passkey, and Remove. A passkey lets the device
 * make step-up changes after a check and sign in again when its pairing runs out.
 */
function PasskeysSection() {
  const refresh = useRefresh()
  const { device: me, passkeyName, url } = useRemote()
  const list = $api.useQuery("get", "/api/remote/devices")
  const mine = list.data?.find((d) => d.id === me?.id) ?? me
  const passkeys = mine?.passkeys ?? []
  // A device with a passkey for this name adds another in two taps: a check with it, then the
  // new one. Safari asks for a passkey only from a tap, so one tap can't run both.
  const usable = passkeys.some((p) => p.name === passkeyName)
  const [checked, setChecked] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [removing, setRemoving] = useState<RemotePasskey>()
  // Studio lets a check add a passkey for 2 minutes.
  useEffect(() => {
    if (!checked) return
    const id = window.setTimeout(() => setChecked(false), 110_000)
    return () => window.clearTimeout(id)
  }, [checked])
  const remove = $api.useMutation(
    "delete",
    "/api/remote/devices/{id}/passkeys/{passkey}",
    {
      onSuccess: () => {
        setRemoving(undefined)
        refresh()
        void readAuthStatus().catch(() => {})
      },
      onError: (err) =>
        toast.error("Could not remove the passkey", {
          description: errorMessage(err),
        }),
    }
  )

  async function add() {
    setBusy(true)
    setError(undefined)
    try {
      if (usable && !checked) {
        setRemoteDevice(await runPasskey("register-check"))
        setChecked(true)
        return
      }
      setChecked(false)
      setRemoteDevice(await runPasskey("register"))
      toast.success("Passkey added", {
        description: "This device can make changes after a passkey check now.",
      })
      refresh()
    } catch (e) {
      setChecked(false)
      setError(
        e instanceof PasskeyError && e.type === problemTypes.passkeyCheck
          ? "The check ran out. Tap Add a passkey to check again."
          : (e as Error).message
      )
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="grid gap-2">
      <SectionHeader
        title="This device's passkeys"
        icon={FingerprintIcon}
        count={passkeys.length || undefined}
        actions={
          passkeyName && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy || !passkeysAvailable()}
              onClick={() => void add()}
            >
              {busy ? <Spinner /> : <PlusIcon />}
              Add a passkey
            </Button>
          )
        }
      />
      <p className="text-xs/relaxed text-muted-foreground">
        {passkeyName
          ? `With a passkey for ${passkeyName}, this device can push, change settings and allow bigger requests after a quick check, which lasts 10 minutes, and it signs in again when its pairing runs out. iCloud Keychain and Google Password Manager may sync it to your other devices; it still works only with this device's pairing.`
          : `This device opened Studio by its address, and a passkey belongs to a name. Open ${url ?? "Studio by its name"} and pair there to add one.`}
      </p>
      {checked && !error && (
        <p role="status" className="text-xs text-muted-foreground">
          Check passed. Tap Add a passkey again to make the new one.
        </p>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      {passkeys.length > 0 && (
        <ul
          className="divide-y overflow-hidden rounded-(--radius) border bg-card text-xs"
          aria-label="Passkeys"
        >
          {passkeys.map((p) => (
            <li
              key={p.id}
              className="flex min-h-(--wb-row) items-center gap-3 px-3 py-1.5"
            >
              <span className="grid min-w-0 flex-1 gap-0.5">
                <span className="truncate font-medium">{p.name}</span>
                <span className="text-caption text-muted-foreground">
                  {passkeyText(p)}
                </span>
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                title="Remove"
                aria-label={`Remove the passkey for ${p.name}`}
                onClick={() => setRemoving(p)}
              >
                <TrashIcon />
              </Button>
            </li>
          ))}
        </ul>
      )}
      <AlertDialog
        open={!!removing}
        onOpenChange={(open) => !open && setRemoving(undefined)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Remove this passkey?</AlertDialogTitle>
            <AlertDialogDescription>
              Studio forgets it: it no longer signs this device in or allows
              changes. It stays in your password manager until you delete it
              there.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={remove.isPending}
              onClick={(e) => {
                e.preventDefault()
                if (removing && me)
                  remove.mutate({
                    params: { path: { id: me.id, passkey: removing.id } },
                  })
              }}
            >
              {remove.isPending && <Spinner />}
              Remove
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}

/** The paired devices, with Rename and Revoke; on the host also Add a device and Revoke all. */
function DevicesSection({ v }: { v?: RemoteAccess }) {
  const refresh = useRefresh()
  const me = useRemote().device
  const list = $api.useQuery("get", "/api/remote/devices")
  const [adding, setAdding] = useState(false)
  const [renaming, setRenaming] = useState<string>()
  const [newName, setNewName] = useState("")
  const [revoking, setRevoking] = useState<RemoteDeviceRow | "all">()
  const devices = list.data ?? []
  const rename = $api.useMutation("patch", "/api/remote/devices/{id}", {
    onSuccess: () => {
      setRenaming(undefined)
      refresh()
    },
    onError: (err) =>
      toast.error("Could not rename the device", {
        description: errorMessage(err),
      }),
  })
  const revoke = $api.useMutation("delete", "/api/remote/devices/{id}", {
    onSuccess: (_, { params }) => {
      // Signing itself out, the device drops its copies right away.
      if (params.path.id === me?.id) void forgetCopies()
      setRevoking(undefined)
      refresh()
    },
    onError: (err) =>
      toast.error("Could not revoke the device", {
        description: errorMessage(err),
      }),
  })
  const revokeAll = $api.useMutation("post", "/api/remote/devices/revoke-all", {
    onSuccess: () => {
      setRevoking(undefined)
      refresh()
    },
    onError: (err) =>
      toast.error("Could not revoke the devices", {
        description: errorMessage(err),
      }),
  })
  const allow = $api.useMutation(
    "post",
    "/api/remote/devices/{id}/passkey-window",
    {
      onSuccess: (d) => {
        toast.success(`${d.name} may add a passkey now`, {
          description:
            "On the device, open Settings → Remote access → Add a passkey within 10 minutes.",
        })
        refresh()
      },
      onError: (err) =>
        toast.error("Could not allow a passkey", {
          description: errorMessage(err),
        }),
    }
  )
  const host = !!v
  return (
    <section className="grid gap-2">
      <SectionHeader
        title="Devices"
        icon={DeviceMobileIcon}
        count={devices.length || undefined}
        actions={
          host && (
            <>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!v.on}
                title={v.on ? undefined : "Turn remote access on first."}
                onClick={() => setAdding(true)}
              >
                <PlusIcon />
                Add a device
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={devices.length === 0 && !v.on}
                onClick={() => setRevoking("all")}
              >
                Revoke all…
              </Button>
            </>
          )
        }
      />
      <div className="divide-y overflow-hidden rounded-(--radius) border bg-card text-xs">
        {list.isPending ? (
          <div className="grid h-(--wb-row) place-items-center">
            <Spinner />
          </div>
        ) : list.isError ? (
          <p role="alert" className="px-3 py-2.5 text-destructive">
            Could not load the devices: {errorMessage(list.error)}
          </p>
        ) : devices.length === 0 ? (
          <p className="px-3 py-2.5 text-muted-foreground">
            No paired devices.
            {host && v.on && " Add one to use Studio from your phone."}
          </p>
        ) : (
          <ul className="divide-y" aria-label="Devices">
            {devices.map((d) => (
              <li
                key={d.id}
                className="flex min-h-(--wb-row) flex-wrap items-center gap-x-3 gap-y-1 px-3 py-1.5"
              >
                {renaming === d.id ? (
                  <form
                    className="flex flex-1 items-center gap-2"
                    onSubmit={(e) => {
                      e.preventDefault()
                      if (newName.trim())
                        rename.mutate({
                          params: { path: { id: d.id } },
                          body: { name: newName.trim() },
                        })
                    }}
                  >
                    <Input
                      aria-label="Device name"
                      autoFocus
                      value={newName}
                      onChange={(e) => setNewName(e.target.value)}
                      className="h-7 max-w-64"
                    />
                    <Button type="submit" size="sm" disabled={rename.isPending}>
                      Save
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => setRenaming(undefined)}
                    >
                      Cancel
                    </Button>
                  </form>
                ) : (
                  <span className="grid min-w-0 flex-1 gap-0.5">
                    <span className="truncate font-medium">
                      {d.name}
                      {me?.id === d.id && (
                        <span className="font-normal text-muted-foreground">
                          {" "}
                          · this device
                        </span>
                      )}
                    </span>
                    <span className="text-caption text-muted-foreground">
                      {describeAgent(d.userAgent)} · paired {when(d.pairedAt)} ·
                      seen {ago(d.lastSeen)} from{" "}
                      <span className="font-mono">{d.lastIp}</span>
                    </span>
                    <span className="text-caption text-muted-foreground">
                      {devicePasskeys(d)}
                    </span>
                  </span>
                )}
                {renaming !== d.id && (
                  <span className="flex shrink-0 items-center">
                    {host && !hasPasskeyHere(d, v) && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        disabled={allow.isPending}
                        title="Let it add a passkey in the next 10 minutes"
                        onClick={() =>
                          allow.mutate({ params: { path: { id: d.id } } })
                        }
                      >
                        <FingerprintIcon />
                        Allow a passkey
                      </Button>
                    )}
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      title="Rename"
                      aria-label={`Rename ${d.name}`}
                      onClick={() => {
                        setRenaming(d.id)
                        setNewName(d.name)
                      }}
                    >
                      <PencilSimpleIcon />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-xs"
                      title="Revoke"
                      aria-label={`Revoke ${d.name}`}
                      onClick={() => setRevoking(d)}
                    >
                      <TrashIcon />
                    </Button>
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
      {host && adding && (
        <AddDeviceDialog
          access={v}
          onClose={() => {
            setAdding(false)
            refresh()
          }}
        />
      )}
      <AlertDialog
        open={!!revoking}
        onOpenChange={(open) => !open && setRevoking(undefined)}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {revoking === "all"
                ? "Revoke every device?"
                : `Revoke ${revoking?.name}?`}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {revoking === "all"
                ? "Every paired device is signed out now, and remote access turns off. Pair them again to use them."
                : me?.id === revoking?.id
                  ? "This device is signed out now. Pair it again from the host to use it."
                  : "It is signed out now, its open pages stop, and Studio forgets its passkeys. Pair it again to use it."}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={revoke.isPending || revokeAll.isPending}
              onClick={(e) => {
                e.preventDefault()
                if (revoking === "all") revokeAll.mutate({})
                else if (revoking)
                  revoke.mutate({ params: { path: { id: revoking.id } } })
              }}
            >
              {(revoke.isPending || revokeAll.isPending) && <Spinner />}
              {revoking === "all" ? "Revoke all" : "Revoke"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </section>
  )
}

/** Whether paired devices open previews of the ports of computers. */
function PreviewsSection({ v }: { v: RemoteAccess }) {
  const refresh = useRefresh()
  const save = $api.useMutation("put", "/api/remote/previews", {
    onSuccess: refresh,
    onError: (err) =>
      toast.error("Could not change previews on devices", {
        description: errorMessage(err),
      }),
  })
  const on = save.isPending ? save.variables.body.on : v.previews
  return (
    <section className="grid gap-2" aria-label="Previews">
      <SectionHeader title="Previews" icon={BroadcastIcon} />
      <label className="flex items-start gap-2 text-xs/relaxed">
        <Checkbox
          checked={on}
          disabled={save.isPending || (!v.on && !on)}
          onCheckedChange={(next) =>
            save.mutate({ body: { on: next === true } })
          }
          className="mt-0.5"
        />
        <span className="grid gap-0.5">
          <span className="font-medium">Open previews on your devices</span>
          <span className="text-muted-foreground">
            A paired device can then open what runs on a computer&apos;s port,
            in a tab of its own. Each preview gets a port here, from{" "}
            {v.defaultPort + 10019} on, which a firewall has to let in. Devices
            reach Studio by its name only, no longer by its address: one paired
            by the address pairs again.
          </span>
        </span>
      </label>
    </section>
  )
}

/** How long a device keeps its copies, as the setting names it. */
const offlineChoices: Record<string, string> = {
  "0": "Off",
  "1": "1 day",
  "3": "3 days",
  "7": "7 days",
}

/** How long paired devices can show Studio as they last saw it, without a connection. */
function OfflineSection({ v }: { v: RemoteAccess }) {
  const refresh = useRefresh()
  const save = $api.useMutation("put", "/api/remote/offline", {
    onSuccess: refresh,
    onError: (err) =>
      toast.error("Could not change the offline copies", {
        description: errorMessage(err),
      }),
  })
  const days = String(save.isPending ? save.variables.body.days : v.offlineDays)
  return (
    <section className="grid gap-2" aria-label="Offline copies">
      <SectionHeader title="Offline copies" icon={CloudSlashIcon} />
      <p className="text-xs/relaxed text-muted-foreground">
        A paired device keeps what it last showed, to read while Studio
        doesn&apos;t answer: Home, what needs you, teammates and the last chats.
        Nothing can be answered or changed then. The copies are in the
        device&apos;s browser and not encrypted by Studio, so they are as safe
        as the device&apos;s lock.
      </p>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <Select
          value={days}
          disabled={save.isPending}
          onValueChange={(d) => {
            if (d === "0" || d === "1" || d === "3" || d === "7")
              save.mutate({ body: { days: Number(d) as 0 | 1 | 3 | 7 } })
          }}
          items={offlineChoices}
        >
          <SelectTrigger
            aria-label="Keep offline copies for"
            className="w-full sm:w-40"
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {Object.entries(offlineChoices).map(([value, label]) => (
              <SelectItem key={value} value={value}>
                {label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <span className="min-w-0 flex-1 text-xs text-muted-foreground">
          {days === "0"
            ? "Devices keep nothing. Each drops its copies when it next reaches Studio."
            : "Counted from when the device last reached Studio."}
        </span>
      </div>
    </section>
  )
}

const logText: Record<RemoteLogEntry["kind"], string> = {
  paired: "Paired",
  denied: "Pairing denied",
  revoked: "Revoked",
  expired: "Signed out after its time ran out",
  "new-ip": "Came from a new address",
  failed: "Failed attempt",
  "passkey-added": "Passkey added",
  "passkey-removed": "Passkey removed",
  "signed-in": "Signed in with its passkey",
  "step-up": "Passkey check",
}

/** The latest pairings, revokes and failed attempts. */
function LogSection() {
  const log = $api.useQuery("get", "/api/remote/log", {
    params: { query: { limit: 50 } },
  })
  const entries = log.data ?? []
  return (
    <section className="grid gap-2">
      <SectionHeader title="Log" icon={ListBulletsIcon} />
      <div className="overflow-hidden rounded-(--radius) border bg-card text-xs">
        {log.isPending ? (
          <div className="grid h-(--wb-row) place-items-center">
            <Spinner />
          </div>
        ) : entries.length === 0 ? (
          <p className="px-3 py-2.5 text-muted-foreground">Nothing yet.</p>
        ) : (
          <ul className="divide-y" aria-label="Remote access log">
            {entries.map((e) => (
              <li key={e.id} className="flex flex-wrap gap-x-2 px-3 py-1.5">
                <span className="w-24 shrink-0 text-muted-foreground">
                  {ago(e.at)}
                </span>
                <span
                  className={cn(
                    "font-medium",
                    (e.kind === "failed" || e.kind === "denied") &&
                      "text-amber-700 dark:text-amber-400"
                  )}
                >
                  {logText[e.kind]}
                  {e.count > 1 ? ` ×${e.count}` : ""}
                </span>
                {e.device && <span>{e.device}</span>}
                {e.ip && (
                  <span className="font-mono text-muted-foreground">
                    {e.ip}
                  </span>
                )}
                {e.detail && (
                  <span className="text-muted-foreground">{e.detail}</span>
                )}
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}
