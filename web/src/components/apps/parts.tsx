import {
  AppWindowIcon,
  BookOpenIcon,
  CalendarBlankIcon,
  ChartLineIcon,
  ChatCircleIcon,
  ClockIcon,
  CodeIcon,
  CoinsIcon,
  DatabaseIcon,
  EnvelopeSimpleIcon,
  FileTextIcon,
  GaugeIcon,
  HouseLineIcon,
  ImageIcon,
  ListChecksIcon,
  MapTrifoldIcon,
  MusicNotesIcon,
  NotepadIcon,
  ShoppingCartIcon,
  TableIcon,
  WrenchIcon,
  type Icon,
} from "@phosphor-icons/react"
import { StatusDot, type Status } from "@/components/status-dot"
import { runsWhen, type App, type AppChange, type AppView } from "@/lib/apps"
import { cn } from "@/lib/utils"

/** The icons an app's file may name (internal/agentproto AppIcons). */
const icons: Record<string, Icon> = {
  app: AppWindowIcon,
  book: BookOpenIcon,
  calendar: CalendarBlankIcon,
  cart: ShoppingCartIcon,
  chart: ChartLineIcon,
  chat: ChatCircleIcon,
  clock: ClockIcon,
  code: CodeIcon,
  database: DatabaseIcon,
  file: FileTextIcon,
  gauge: GaugeIcon,
  home: HouseLineIcon,
  image: ImageIcon,
  list: ListChecksIcon,
  mail: EnvelopeSimpleIcon,
  map: MapTrifoldIcon,
  money: CoinsIcon,
  music: MusicNotesIcon,
  note: NotepadIcon,
  table: TableIcon,
  tool: WrenchIcon,
}

/** An app's icon on its tile. */
export function AppIcon({
  icon,
  className,
}: {
  icon?: string
  className?: string
}) {
  const I = icons[icon ?? "app"] ?? AppWindowIcon
  return (
    <span
      aria-hidden
      className={cn(
        "inline-flex size-8 shrink-0 items-center justify-center rounded-(--radius) border bg-muted text-foreground [&>svg]:size-4.5",
        className
      )}
    >
      <I />
    </span>
  )
}

const states: Record<
  Exclude<App["state"], "ready">,
  { status: Status; label: string }
> = {
  running: { status: "running", label: "Running" },
  starting: { status: "running", label: "Starting…" },
  asleep: { status: "stopped", label: "Asleep" },
  failed: { status: "failed", label: "Failed" },
}

/** How an app stands, as a dot and its word; a page that is there needs none. */
export function AppStatus({ app: a }: { app: App }) {
  if (a.state === "ready") return null
  const s = states[a.state]
  return (
    <StatusDot
      status={s.status}
      label={s.label}
      pulse={a.state === "starting"}
    />
  )
}

/** The fields of an app a proposal shows, each with what it says. */
function fields(v: AppView): Record<string, string> {
  return {
    Title: v.title,
    Icon: v.icon ?? "",
    Page: v.page ?? "",
    Program: v.command ?? "",
    In: v.dir ?? "",
    Port: v.port ? String(v.port) : "",
    Computer: v.computer ?? "",
    Runs: runsWhen(v),
  }
}

const code = new Set(["Page", "Program", "In", "Port", "Computer"])

/**
 * A proposed app, or a change to one: what it shows, and for a served one the program, its port
 * and when it runs. A change marks what was there before.
 */
export function AppChangeView({ change }: { change: AppChange }) {
  const before = change.before ? fields(change.before) : undefined
  const after = change.after ? fields(change.after) : undefined
  const shown = change.after ?? change.before
  if (!shown) return null
  return (
    <div className="grid min-w-0 gap-2" data-testid="app-change">
      <p className="flex min-w-0 items-center gap-2.5">
        <AppIcon icon={shown.icon} />
        <span className="grid min-w-0">
          <span className="truncate text-sm font-medium">{shown.title}</span>
          <span className="text-muted-foreground">
            {shown.page
              ? "A page of its Studio repository, shown as main has it"
              : "A program in its computer, which serves its own pages"}
          </span>
        </span>
      </p>
      <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
        {Object.keys(after ?? before ?? {}).map((name) => {
          const was = before?.[name] ?? ""
          const is = after?.[name] ?? ""
          if (!was && !is) return null
          const changed = !!before && !!after && was !== is
          if (!changed && name === "Title") return null
          if (!changed && name === "Icon") return null
          return (
            <div key={name} className="contents">
              <dt className="text-muted-foreground">{name}</dt>
              <dd
                className={cn(
                  "min-w-0 [overflow-wrap:anywhere]",
                  code.has(name) && "font-mono"
                )}
              >
                {(changed || !after) && was && (
                  <del className="mr-2 text-destructive">{was}</del>
                )}
                {after && (is || "none")}
              </dd>
            </div>
          )
        })}
      </dl>
    </div>
  )
}
