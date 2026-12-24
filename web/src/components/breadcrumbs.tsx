import {
  Fragment,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react"
import { useMatches, useNavigate } from "@tanstack/react-router"
import {
  CalendarBlankIcon,
  CaretDownIcon,
  CheckIcon,
  DesktopTowerIcon,
  GearIcon,
  GitForkIcon,
  LinkIcon,
  ListChecksIcon,
  MagnifyingGlassIcon,
  PencilSimpleIcon,
  PlusIcon,
  RepeatIcon,
  TerminalWindowIcon,
  TrashIcon,
  TrayIcon,
} from "@phosphor-icons/react"
import { CreateSandboxDialog } from "@/components/create-sandbox-dialog"
import { EnvironmentIcon } from "@/components/environment-icon"
import {
  environmentPages,
  settingsGroups,
  settingsPaths,
} from "@/components/settings/link"
import { phase, phaseDot } from "@/components/status-badge"
import { StatusDot } from "@/components/status-dot"
import { TeammateAvatar } from "@/components/teammate-avatar"
import { ThreadDot, ThreadStatusChip } from "@/components/thread-status"
import { Button } from "@/components/ui/button"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { ApprovalsButton } from "@/components/approval-stack"
import { PhoneHeader } from "@/components/phone-header"
import { useTerminalOnly } from "@/components/terminal-only"
import { TopBarSlot } from "@/components/top-bar-slot"
import { LeadGlyph } from "@/components/lead/glyph"
import { dayName, leadToday } from "@/lib/lead"
import { $api, type Sandbox, type Teammate } from "@/lib/api/client"
import { chatTitle } from "@/lib/chats"
import {
  forkTree,
  lastComputer,
  screenComputer,
  type TeammateSearch,
} from "@/lib/computer"
import { newThreadWith } from "@/lib/new-thread"
import { usePhoneBack } from "@/lib/phone-back"
import { teammateSettings } from "@/lib/teammate-settings"
import { useIsMobile } from "@/hooks/use-mobile"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import { useThreadActions } from "@/lib/thread-actions"
import {
  chatApprovals,
  chatStatus,
  statusLabels,
  type ThreadStatus,
} from "@/lib/threads"
import { cn } from "@/lib/utils"

/** One entry of a crumb's menu: a heading, a rule, or a place to go or thing to do. */
export type MenuEntry =
  | { heading: string }
  | { rule: true }
  | {
      label: string
      lead?: ReactNode
      right?: ReactNode
      /** A line under the label, such as when an action can happen. */
      hint?: string
      mono?: boolean
      inset?: boolean
      current?: boolean
      disabled?: boolean
      destructive?: boolean
      run: () => void
    }

type SettingsId = (typeof settingsGroups)[number]["sections"][number]["id"]

type Crumb = {
  key: string
  label: string
  lead?: ReactNode
  mono?: boolean
  /** The crumb's neighbours, which its menu opens. */
  menu?: MenuEntry[]
  /** The menu button's name, which says what it switches rather than repeating the label. */
  switches?: string
  /**
   * Where the crumb goes. With a menu as well, the name goes there and the caret beside it opens
   * the menu, unless the crumb is where you are.
   */
  run?: () => void
}

/** The computer a teammate's page shows, said after the crumbs: "on ● docs-site". */
type Chip = { sandbox: Sandbox; menu: MenuEntry[] }

const dot = (sb: Sandbox) => <StatusDot {...phaseDot(phase(sb))} compact />

/** How many threads the thread crumb's menu lists before "All threads". */
const menuThreads = 8

/**
 * The row above every page that says where it is (docs/design/teammate-computer.md): Home, an
 * environment page, Settings › a section, or a teammate › the open thread, followed on its desk
 * and in a thread by the computer it shows ("on ● docs-site"); each part with a caret opens its
 * neighbours. What the computer's tabs show is on the computer, not up here. On a phone it is
 * the header with the last of them as its title (components/phone-header.tsx).
 */
export function Breadcrumbs({ env }: { env: string }) {
  const matches = useMatches()
  const navigate = useNavigate()
  const [giving, setGiving] = useState<string>()
  const teammates = $api.useQuery("get", "/api/environments/{env}/teammates", {
    params: { path: { env } },
  })
  const sandboxes = $api.useQuery(
    "get",
    "/api/environments/{env}/sandboxes",
    { params: { path: { env } } },
    { refetchInterval: 5000 }
  )
  const chats = $api.useQuery(
    "get",
    "/api/environments/{env}/chats",
    { params: { path: { env } } },
    { refetchInterval: 10000 }
  )
  const lead = $api.useQuery("get", "/api/environments/{env}/lead", {
    params: { path: { env } },
  })
  const pending = usePendingApprovals()
  const leaf = matches.at(-1)
  const routeId = (leaf?.routeId ?? "") as string
  const params = (leaf?.params ?? {}) as Record<string, string>
  const search = (leaf?.search ?? {}) as TeammateSearch
  const threadActions = useThreadActions(search.thread)
  const onSettingsList = routeId === "/e/$env/settings/"
  const onPlan = routeId === "/e/$env/lead/plans/$plan"
  const planId = onPlan ? params.plan : ""
  const plan = $api.useQuery(
    "get",
    "/api/environments/{env}/lead/plans/{plan}",
    { params: { path: { env, plan: planId } } },
    { enabled: !!planId }
  )
  const mcpId = routeId === "/e/$env/settings/mcp/$id" ? params.id : ""
  const mcpServer = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp/{id}",
    { params: { path: { env, id: mcpId } } },
    { enabled: !!mcpId }
  )
  const apps = $api.useQuery(
    "get",
    "/api/environments/{env}/apps",
    { params: { path: { env }, query: undefined } },
    { enabled: routeId === "/e/$env/apps/$id" }
  )
  const allTeammates = teammates.data ?? []
  // A terminal-only teammate's page is its computer's terminal, with nothing under it.
  const { terminalOnly } = useTerminalOnly(
    env,
    allTeammates.find((t) => t.id === params.id)
  )
  const allSandboxes = sandboxes.data ?? []
  const allChats = chats.data ?? []

  const goTeammate = (id: string, s: TeammateSearch = {}, replace = false) =>
    void navigate({
      to: "/e/$env/teammates/$id",
      params: { env, id },
      search: s,
      replace,
    })
  const goComputer = (sb: Sandbox) => {
    if (sb.teammateId && allTeammates.some((t) => t.id === sb.teammateId))
      goTeammate(sb.teammateId, { computer: sb.id, tab: "terminal" })
    else
      void navigate({
        to: "/e/$env/sandboxes/$id",
        params: { env, id: sb.id },
        search: {},
      })
  }
  const go = (to: string) => void navigate({ to, params: { env } })
  const goComputers = () =>
    void navigate({ to: "/e/$env/computers", params: { env } })
  const environmentMenu = (current: string): MenuEntry[] => [
    {
      label: "Computers",
      lead: <DesktopTowerIcon />,
      current: current === "computers",
      run: goComputers,
    },
    ...environmentPages.map((p) => ({
      label: p.label,
      lead: <EnvironmentIcon page={p.id} />,
      current: p.id === current,
      run: () => go(settingsPaths[p.id]),
    })),
  ]

  const teammateCrumb = (t: Teammate): Crumb => ({
    key: "teammate",
    switches: "Switch teammate",
    label: t.name,
    run: () => goTeammate(t.id),
    lead: <TeammateAvatar name={t.name} avatar={t.avatar} className="size-4" />,
    menu: [
      { heading: "Teammates" },
      ...allTeammates.map((x) => ({
        label: x.name,
        lead: (
          <TeammateAvatar name={x.name} avatar={x.avatar} className="size-4" />
        ),
        current: x.id === t.id,
        run: () => goTeammate(x.id),
      })),
      { rule: true as const },
      { heading: t.name },
      {
        label: "Threads",
        right: String(allChats.filter((c) => c.teammateId === t.id).length),
        run: () => goTeammate(t.id),
      },
      {
        label: "Settings",
        lead: <GearIcon />,
        current: search.profile === "settings",
        run: () => goTeammate(t.id, { profile: "settings" }),
      },
    ],
  })

  // Lead's crumb opens its pages, as a teammate's opens its settings.
  const leadName = lead.data?.settings.name ?? "Lead"
  const leadCrumb = (
    current: "today" | "orders" | "settings" | "other"
  ): Crumb => ({
    key: "lead",
    switches: `${leadName}'s pages`,
    label: leadName,
    lead: <LeadGlyph className="size-4" />,
    run:
      current === "today"
        ? undefined
        : () => void navigate({ to: "/e/$env/lead", params: { env } }),
    menu: [
      { heading: leadName },
      {
        label: "Today",
        lead: <CalendarBlankIcon />,
        current: current === "today",
        run: () => void navigate({ to: "/e/$env/lead", params: { env } }),
      },
      {
        label: "Standing orders",
        lead: <RepeatIcon />,
        current: current === "orders",
        run: () =>
          void navigate({ to: "/e/$env/lead/orders", params: { env } }),
      },
      {
        label: "Settings",
        lead: <GearIcon />,
        current: current === "settings",
        run: () =>
          void navigate({ to: "/e/$env/lead/settings", params: { env } }),
      },
    ],
  })

  // A fork sits under the computer it came from, as on the Computers page.
  const computerItem = (
    sb: Sandbox,
    current: Sandbox,
    depth = 0,
    owner?: Teammate
  ) => ({
    label: sb.name,
    mono: true,
    lead:
      depth > 0 ? <GitForkIcon className="text-muted-foreground" /> : dot(sb),
    inset: depth > 0,
    current: sb.id === current.id,
    right: owner?.name ?? phaseDot(phase(sb)).label,
    run: () => goComputer(sb),
  })

  /** A computer of the user's own, as the crumb after Computers; its menu has the others. */
  const plainCrumb = (sb: Sandbox): Crumb => {
    const others = allSandboxes.filter(
      (s) => !s.teammateId || !allTeammates.some((t) => t.id === s.teammateId)
    )
    return {
      key: "computer",
      switches: "Switch computer",
      label: sb.name,
      mono: true,
      lead: dot(sb),
      menu: [
        { heading: "Your computers" },
        ...forkTree(others).map(({ sandbox: s, depth }) =>
          computerItem(s, sb, depth)
        ),
        { rule: true },
        {
          label: "All computers",
          lead: <DesktopTowerIcon />,
          run: goComputers,
        },
      ],
    }
  }
  const computersCrumb: Crumb = {
    key: "computers",
    label: "Computers",
    lead: <DesktopTowerIcon />,
    run: goComputers,
  }
  let chip: Chip | undefined
  // The open thread's state, said once, after its title.
  let threadStatus: ThreadStatus | undefined

  const crumbs: Crumb[] = (() => {
    if (routeId === "/e/$env/")
      return [{ key: "home", label: "Home", lead: <TrayIcon /> }]
    // A top-level page has no parent: the environment switcher already names it.
    if (routeId === "/e/$env/computers")
      return [
        {
          key: "page",
          switches: "Switch page",
          label: "Computers",
          lead: <DesktopTowerIcon />,
          menu: environmentMenu("computers"),
        },
      ]
    if (routeId === "/e/$env/apps/$id") {
      const app = apps.data?.find((a) => a.id === params.id)
      return [
        {
          key: "page",
          label: "Apps",
          lead: <EnvironmentIcon page="apps" />,
          run: () => go(settingsPaths.apps),
        },
        {
          key: "item",
          switches: "Switch app",
          label: app?.title ?? "App",
          menu: (apps.data ?? []).map((a) => ({
            label: a.title,
            right: a.teammateName,
            current: a.id === params.id,
            run: () =>
              void navigate({
                to: "/e/$env/apps/$id",
                params: { env, id: a.id },
              }),
          })),
        },
      ]
    }
    const page = environmentPages.find(
      (p) => routeId === `/e/$env/${p.id}` || routeId === `/e/$env/${p.id}/`
    )
    if (page || routeId === "/e/$env/memory/conflicts/$id")
      return [
        {
          key: "page",
          switches: "Switch page",
          label: page?.label ?? "Memory",
          lead: <EnvironmentIcon page={page?.id ?? "memory"} />,
          menu: environmentMenu(page?.id ?? "memory"),
        },
        ...(page ? [] : [{ key: "item", label: "Conflict" }]),
      ]
    if (
      routeId.startsWith("/e/$env/settings") ||
      routeId === "/e/$env/builds/$id"
    ) {
      const all = settingsGroups.flatMap<{ id: SettingsId; label: string }>(
        (g) => [...g.sections]
      )
      const section =
        routeId === "/e/$env/builds/$id"
          ? all.find((s) => s.id === "templates")
          : all.find(
              (s) =>
                routeId === `/e/$env/settings/${s.id}` ||
                routeId.startsWith(`/e/$env/settings/${s.id}/`)
            )
      if (onSettingsList)
        return [{ key: "settings", label: "Settings", lead: <GearIcon /> }]
      return [
        { key: "settings", label: "Settings", lead: <GearIcon /> },
        {
          key: "section",
          switches: "Switch section",
          label: section?.label ?? "General",
          menu: settingsGroups.flatMap((g) => [
            { heading: g.title },
            ...g.sections.map((s) => ({
              label: s.label,
              current: s.id === (section?.id ?? "general"),
              run: () => go(settingsPaths[s.id]),
            })),
          ]),
        },
        ...(routeId === "/e/$env/builds/$id"
          ? [{ key: "item", label: "Build" }]
          : routeId === "/e/$env/settings/mcp/$id"
            ? [{ key: "item", label: mcpServer.data?.title ?? "Server" }]
            : []),
      ]
    }
    if (routeId === "/e/$env/teammates/$id") {
      const t = allTeammates.find((x) => x.id === params.id)
      if (!t) return []
      const head = teammateCrumb(t)
      if (search.profile === "settings") {
        const row = teammateSettings
          .flatMap((g) => g.rows)
          .find((r) => r.id === search.open)
        return [
          head,
          {
            key: "settings",
            switches: "Switch section",
            label: "Settings",
            lead: <GearIcon />,
            menu: teammateSettings.flatMap((g, i) => [
              ...(i ? [{ rule: true as const }] : []),
              ...(g.title ? [{ heading: g.title }] : []),
              ...g.rows.map(({ id, label }) => ({
                label: id === "delete" ? `Delete ${t.name}` : label,
                current: id === search.open,
                // Moving between the settings' rows is no step in the history, as on the
                // page: Back leaves the settings.
                run: () =>
                  goTeammate(t.id, { profile: "settings", open: id }, true),
              })),
            ]),
          },
          ...(row
            ? [
                {
                  key: "item",
                  label: row.id === "delete" ? `Delete ${t.name}` : row.label,
                },
              ]
            : []),
        ]
      }
      if (search.profile === "tasks" || search.profile === "memory")
        return [
          head,
          {
            key: "profile",
            label: search.profile === "tasks" ? "Tasks" : "Memory",
          },
        ]
      const owned = allSandboxes.filter((s) => s.teammateId === t.id)
      const mine = [...allChats]
        .filter((c) => c.teammateId === t.id)
        .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
      const thread = mine.find((c) => c.id === search.thread)
      const sb = screenComputer(
        owned,
        mine,
        search.computer,
        thread?.sandboxId,
        lastComputer(env, t.id)
      )
      // The home (no thread, the screen folded) lists its computers itself.
      if (sb && (search.thread || terminalOnly || (search.tab && !search.fold)))
        chip = {
          sandbox: sb,
          menu: [
            { heading: `${t.name}'s computers` },
            ...forkTree(owned).map(({ sandbox: s, depth }) => ({
              ...computerItem(s, sb, depth),
              right:
                s.id === thread?.sandboxId && s.id !== sb.id
                  ? "this thread's"
                  : phaseDot(phase(s)).label,
              run: () =>
                void navigate({
                  to: "/e/$env/teammates/$id",
                  params: { env, id: t.id },
                  // The chip shows on the teammate's page: prev is its search.
                  search: (prev) => ({
                    ...(prev as TeammateSearch),
                    computer: s.id,
                    fold: undefined,
                    tab: (prev as TeammateSearch).tab ?? "terminal",
                  }),
                }),
            })),
            { rule: true },
            {
              label: `Give ${t.name} another computer…`,
              lead: <PlusIcon />,
              run: () => setGiving(t.id),
            },
            {
              label: "All computers",
              lead: <DesktopTowerIcon />,
              run: goComputers,
            },
          ],
        }
      if (!search.thread) return [head]
      if (thread)
        threadStatus = chatStatus(
          thread,
          chatApprovals(
            thread,
            (pending.data ?? []).filter((a) => a.environmentId === env)
          ).length
        )
      const a = threadActions
      const another = () => {
        newThreadWith(t.id)
        goTeammate(t.id)
      }
      return [
        head,
        {
          key: "thread",
          switches: "Thread options",
          label: thread ? chatTitle(thread) : "Thread",
          menu: [
            { label: "New thread", lead: <PlusIcon />, run: another },
            ...(a
              ? [
                  {
                    label: "Rename…",
                    lead: <PencilSimpleIcon />,
                    run: a.rename,
                  },
                  { label: "Copy link", lead: <LinkIcon />, run: a.copyLink },
                  {
                    label: "Find in chat…",
                    lead: <MagnifyingGlassIcon />,
                    run: a.find,
                  },
                  {
                    label: "Continue in the terminal",
                    lead: <TerminalWindowIcon />,
                    hint: a.running
                      ? "Once the agent is done, or stopped"
                      : "In the agent's own interface",
                    disabled: !a.handable || a.handing,
                    run: a.toTerminal,
                  },
                  {
                    label: "Delete thread…",
                    lead: <TrashIcon />,
                    destructive: true,
                    run: a.remove,
                  },
                ]
              : []),
            { rule: true as const },
            { heading: `${t.name}'s threads` },
            ...mine.slice(0, menuThreads).map((c) => ({
              label: chatTitle(c),
              lead: <ThreadDot status={chatStatus(c, 0)} />,
              current: c.id === search.thread,
              run: () => goTeammate(t.id, { thread: c.id }),
            })),
            ...(mine.length > menuThreads
              ? [
                  { rule: true as const },
                  {
                    label: `All ${mine.length} threads`,
                    run: () => goTeammate(t.id),
                  },
                ]
              : []),
          ],
        },
      ]
    }
    if (routeId === "/e/$env/lead/orders") {
      return [
        leadCrumb("orders"),
        { key: "orders", label: "Standing orders", lead: <RepeatIcon /> },
      ]
    }
    if (routeId.startsWith("/e/$env/lead/plans/")) {
      return [
        leadCrumb("other"),
        {
          key: "plan",
          label: onPlan ? plan.data?.title || "Plan" : "New plan",
          lead: <ListChecksIcon />,
        },
      ]
    }
    if (routeId.startsWith("/e/$env/lead")) {
      const t = leadToday(lead.data)
      const day =
        routeId === "/e/$env/lead/$day"
          ? params.day
          : routeId === "/e/$env/lead/"
            ? t
            : undefined
      const days = [
        t,
        ...(lead.data?.days ?? []).map((d) => d.day).filter((d) => d !== t),
      ].slice(0, 15)
      const goDay = (d: string) =>
        d === t
          ? void navigate({ to: "/e/$env/lead", params: { env } })
          : void navigate({ to: "/e/$env/lead/$day", params: { env, day: d } })
      return [
        leadCrumb(day === t ? "today" : day ? "other" : "settings"),
        day
          ? {
              key: "day",
              switches: "Switch day",
              label: dayName(day, { short: true, today: t }),
              menu: days.map((d) => ({
                label: dayName(d, { short: true, today: t }),
                current: d === day,
                run: () => goDay(d),
              })),
            }
          : { key: "settings", label: "Settings", lead: <GearIcon /> },
      ]
    }
    if (routeId === "/e/$env/sandboxes/$id") {
      const sb = allSandboxes.find((s) => s.id === params.id)
      return sb ? [computersCrumb, plainCrumb(sb)] : [computersCrumb]
    }
    const named: Record<string, string> = {
      "/e/$env/more": "More",
      "/e/$env/teammates/": "Teammates",
      "/e/$env/chats/": "Chats",
      "/e/$env/chats/$chat": "Chat",
      "/e/$env/git/reviews/$id": "Git review",
      "/e/$env/merges/$merge": "Memory merge",
    }
    return named[routeId] ? [{ key: "page", label: named[routeId] }] : []
  })()

  // The thread's teammate, while one is open.
  const threadOf =
    routeId === "/e/$env/teammates/$id" && search.thread
      ? allTeammates.find((t) => t.id === params.id)
      : undefined
  const phone = useIsMobile()
  const back = usePhoneBack(env, routeId)
  const giveDialog = giving && (
    <CreateSandboxDialog
      env={env}
      teammate={giving}
      open
      onOpenChange={(open) => !open && setGiving(undefined)}
    />
  )

  /** Where the phone's Back leads: to what the page belongs to, else to the page before it. */
  const up = () => {
    if (routeId === "/e/$env/teammates/$id") {
      // What covers the chat goes first, as with the phone's own Back.
      if (search.thread && search.tab && !search.fold)
        return goTeammate(params.id, { ...search, fold: true }, true)
      if (search.thread) return back.fromThread()
      if (search.profile === "settings" && search.open)
        return goTeammate(params.id, { profile: "settings" }, true)
      if (terminalOnly && !search.profile)
        return !search.tab || search.tab === "terminal"
          ? back.toRoot()
          : goTeammate(params.id)
      if (search.profile || chip) return goTeammate(params.id)
      return back.toRoot()
    }
    if (routeId === "/e/$env/settings/mcp/$id") return go(settingsPaths.mcp)
    if (routeId === "/e/$env/builds/$id") return go(settingsPaths.templates)
    if (routeId === "/e/$env/memory/conflicts/$id")
      return go(settingsPaths.memory)
    if (routeId.startsWith("/e/$env/settings/") && !onSettingsList)
      return go("/e/$env/settings")
    const parent = crumbs.at(-2)
    if (parent?.run) parent.run()
    else back.toRoot()
  }

  // On a narrow window the row scrolls; keep its end, where you are, in view.
  const row = useRef<HTMLOListElement>(null)
  const trail = [...crumbs.map((c) => c.label), chip?.sandbox.name].join(
    "\u0000"
  )
  // The row narrows too, as the approvals button comes and goes.
  useLayoutEffect(() => {
    const ol = row.current
    if (!ol) return
    const end = () => (ol.scrollLeft = ol.scrollWidth)
    end()
    const resized = new ResizeObserver(end)
    resized.observe(ol)
    return () => resized.disconnect()
  }, [trail])

  if (phone) {
    const here = crumbs.at(-1)
    const parent = crumbs.at(-2)
    const parents = crumbs.slice(0, -1).filter((c) => c.key !== "teammate")
    const own = here?.menu ?? []
    // In a thread its actions come first, then the computer, then the other threads.
    const cut = threadOf ? own.findIndex((e) => "rule" in e) : own.length
    return (
      <>
        <PhoneHeader
          env={env}
          more={routeId === "/e/$env/more"}
          // As the bar below names it.
          title={routeId === "/e/$env/chats/" ? "Threads" : (here?.label ?? "")}
          mono={here?.mono}
          sub={
            threadOf ? (
              <>
                {threadStatus && <ThreadDot status={threadStatus} />}
                <span className="truncate">
                  {threadOf.name}
                  {chip && (
                    <>
                      {" on "}
                      <span className="font-mono">{chip.sandbox.name}</span>
                    </>
                  )}
                  {threadStatus && ` · ${statusLabels[threadStatus]}`}
                </span>
              </>
            ) : (
              (chip ?? parent) && (
                <span className="flex min-w-0 items-center gap-1.5">
                  {chip && dot(chip.sandbox)}
                  <span className={cn("truncate", chip && "font-mono")}>
                    {chip?.sandbox.name ?? parent?.label}
                  </span>
                </span>
              )
            )
          }
          options={here?.switches ?? "Options"}
          entries={[
            ...own.slice(0, cut),
            ...(chip?.menu ?? []),
            ...own.slice(cut),
            ...parents.flatMap((c) => c.menu ?? []),
          ]}
          head={
            threadOf &&
            ((close) => (
              <div className="flex shrink-0 items-center gap-3 border-b px-4 pb-3">
                <TeammateAvatar
                  name={threadOf.name}
                  avatar={threadOf.avatar}
                  className="size-10"
                />
                <p className="min-w-0 flex-1 truncate text-base font-semibold">
                  {threadOf.name}
                </p>
                <Button
                  variant="outline"
                  className="h-11 px-4"
                  onClick={() => {
                    close()
                    goTeammate(threadOf.id)
                  }}
                >
                  Page
                </Button>
              </div>
            ))
          }
          onBack={back.isRoot ? undefined : up}
          search={!chip && !search.thread}
        />
        {giveDialog}
      </>
    )
  }

  return (
    <nav
      aria-label="Where you are"
      data-slot="breadcrumbs"
      className="flex h-(--wb-header) shrink-0 items-center gap-1 border-b px-2.5 text-xs font-medium"
    >
      <ol
        ref={row}
        className="flex h-full min-w-0 flex-1 [scrollbar-width:none] items-center gap-px overflow-x-auto whitespace-nowrap"
      >
        {crumbs.map((c, i) => {
          const last = i === crumbs.length - 1
          const inner = (
            <>
              {c.lead}
              <span className={cn("truncate", c.mono && "font-mono")}>
                {c.label}
              </span>
            </>
          )
          const cls = cn(
            "inline-flex h-6 max-w-80 shrink-0 items-center gap-1.5 rounded-md px-1.5 text-muted-foreground [&_svg]:size-3.5 [&_svg]:shrink-0",
            // Where you are shortens before the row scrolls, so its start stays in view.
            last && "min-w-0 shrink font-semibold text-foreground"
          )
          return (
            <Fragment key={c.key}>
              {i > 0 && (
                <li
                  aria-hidden
                  className="shrink-0 px-px text-muted-foreground/55"
                >
                  ›
                </li>
              )}
              <li
                className={cn("flex", last ? "min-w-0 shrink" : "shrink-0")}
                aria-current={last ? "page" : undefined}
              >
                {c.menu && c.run && !last ? (
                  <span className="inline-flex shrink-0 items-center">
                    <button
                      type="button"
                      onClick={c.run}
                      className={cn(
                        cls,
                        "pr-1 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 [&>span]:underline-offset-2 hover:[&>span]:underline"
                      )}
                    >
                      {inner}
                    </button>
                    <DropdownMenu>
                      <DropdownMenuTrigger
                        aria-label={`${c.switches}: ${c.label}`}
                        title={c.switches}
                        className="grid size-6 shrink-0 place-items-center rounded-md text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 data-popup-open:bg-accent data-popup-open:text-foreground"
                      >
                        <CaretDownIcon className="size-2.5 opacity-70" />
                      </DropdownMenuTrigger>
                      <CrumbMenu entries={c.menu} />
                    </DropdownMenu>
                  </span>
                ) : c.menu ? (
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      aria-label={`${c.switches}: ${c.label}`}
                      className={cn(
                        cls,
                        "outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 data-popup-open:bg-accent data-popup-open:text-foreground"
                      )}
                    >
                      {inner}
                      <CaretDownIcon className="size-2.5! opacity-70" />
                    </DropdownMenuTrigger>
                    <CrumbMenu entries={c.menu} />
                  </DropdownMenu>
                ) : c.run ? (
                  <button
                    type="button"
                    onClick={c.run}
                    className={cn(
                      cls,
                      "outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
                    )}
                  >
                    {inner}
                  </button>
                ) : (
                  <span className={cls}>{inner}</span>
                )}
              </li>
            </Fragment>
          )
        })}
        {/* Work in the background has its strip above the composer, with what runs and its
            controls: the sidebar marks the thread, the top bar doesn't say it a third time. */}
        {threadStatus && threadStatus !== "background" && (
          <li className="ml-1.5 flex shrink-0">
            <ThreadStatusChip status={threadStatus} compact />
          </li>
        )}
        <TopBarSlot name="status" />
        {chip && (
          <li className="ml-1.5 flex shrink-0">
            <DropdownMenu>
              <DropdownMenuTrigger
                aria-label={`Switch computer: ${chip.sandbox.name}`}
                className="inline-flex h-6 max-w-64 items-center gap-1.5 rounded-full border px-2 text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 data-popup-open:bg-accent data-popup-open:text-foreground"
              >
                <span>on</span>
                {dot(chip.sandbox)}
                <span className="truncate font-mono text-foreground">
                  {chip.sandbox.name}
                </span>
                <CaretDownIcon className="size-2.5 shrink-0 opacity-70" />
              </DropdownMenuTrigger>
              <CrumbMenu entries={chip.menu} />
            </DropdownMenu>
          </li>
        )}
        <TopBarSlot name="tabs" />
      </ol>
      {/* The approvals wait up here, where they cover nothing; then the page's own controls,
          such as a teammate's layout switch. */}
      <ApprovalsButton />
      <TopBarSlot />
      {giveDialog}
    </nav>
  )
}

function CrumbMenu({ entries }: { entries: MenuEntry[] }) {
  // Headings belong to the items under them, as a group each.
  const groups: { heading?: string; items: MenuEntry[]; rule?: boolean }[] = []
  for (const e of entries) {
    if ("heading" in e) groups.push({ heading: e.heading, items: [] })
    else if ("rule" in e) groups.push({ items: [], rule: true })
    else {
      if (!groups.length) groups.push({ items: [] })
      groups[groups.length - 1].items.push(e)
    }
  }
  return (
    <DropdownMenuContent className="w-auto max-w-80 min-w-48">
      {groups.map((g, i) => (
        <Fragment key={i}>
          {g.rule && <DropdownMenuSeparator />}
          <DropdownMenuGroup>
            {g.heading && <DropdownMenuLabel>{g.heading}</DropdownMenuLabel>}
            {g.items.map(
              (e, j) =>
                "run" in e && (
                  <DropdownMenuItem
                    key={j}
                    onClick={e.run}
                    disabled={e.disabled}
                    variant={e.destructive ? "destructive" : undefined}
                    className={cn(e.inset && "pl-5")}
                  >
                    {e.lead}
                    {e.hint ? (
                      <span className="grid min-w-0 flex-1">
                        <span className="truncate">{e.label}</span>
                        <span className="truncate text-caption text-muted-foreground">
                          {e.hint}
                        </span>
                      </span>
                    ) : (
                      <span
                        className={cn(
                          "min-w-0 flex-1 truncate",
                          e.mono && "font-mono"
                        )}
                      >
                        {e.label}
                      </span>
                    )}
                    {e.current ? (
                      <CheckIcon className="text-muted-foreground" />
                    ) : (
                      e.right && (
                        <span className="text-muted-foreground">{e.right}</span>
                      )
                    )}
                  </DropdownMenuItem>
                )
            )}
          </DropdownMenuGroup>
        </Fragment>
      ))}
    </DropdownMenuContent>
  )
}
