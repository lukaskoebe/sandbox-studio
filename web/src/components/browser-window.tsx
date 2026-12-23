import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
  type RefObject,
} from "react"
import { Link } from "@tanstack/react-router"
import { FeatureTip } from "@/components/feature-tip"
import { PasswordNote } from "@/components/browser-password-note"
import { useOnboarding } from "@/lib/onboarding"
import type { FrameAnchor } from "@/lib/browser-coords"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ArrowClockwiseIcon,
  ArrowLeftIcon,
  ArrowRightIcon,
  ArrowSquareOutIcon,
  BrowsersIcon,
  CaretLeftIcon,
  CaretRightIcon,
  ClockCounterClockwiseIcon,
  CursorClickIcon,
  DetectiveIcon,
  DotsThreeIcon,
  DownloadSimpleIcon,
  EyeSlashIcon,
  HandIcon,
  KeyboardIcon,
  KeyIcon,
  MagnifyingGlassIcon,
  MoonIcon,
  PasswordIcon,
  PowerIcon,
  ShieldCheckIcon,
  ShieldWarningIcon,
  SignOutIcon,
  WarningIcon,
  WrenchIcon,
  XIcon,
} from "@phosphor-icons/react"
import {
  BrowserActionDecision,
  BrowserControlDecision,
  BrowserCredentialDecision,
} from "@/components/browser-approval"
import {
  DevToolsPanel,
  popOutDevTools,
  type OpenedDevTools,
} from "@/components/browser-devtools"
import { BrowserDownloads } from "@/components/browser-downloads"
import { BrowserLive } from "@/components/browser-live"
import type { ComputerPick } from "@/components/browser-computer-files"
import { filesQuery } from "@/components/chat/files-tree"
import {
  SaveLoginCard,
  SignInStrip,
  SiteLogins,
} from "@/components/browser-logins"
import {
  NoteMarkers,
  NotesBar,
  useBrowserNotes,
} from "@/components/browser-notes"
import { forgetNotes } from "@/lib/browser-notes"
import { KindChip } from "@/components/kind-chip"
import {
  ResizeHandle,
  useElementHeight,
  useStoredSize,
} from "@/components/resize-handle"
import { TeammateAvatar } from "@/components/teammate-avatar"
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
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover"
import { Spinner } from "@/components/ui/spinner"
import { usePendingApprovals } from "@/hooks/use-pending-approvals"
import {
  $api,
  errorMessage,
  fetchClient,
  errorStatus,
  type Approval,
} from "@/lib/api/client"
import { connected, notHereYet } from "@/lib/connected"
import type { components } from "@/lib/api/schema.gen"
import { ruleClass, tileClass } from "@/lib/accents"
import { useClaimApprovals } from "@/lib/approval-claims"
import { isBrowserAsk } from "@/lib/approval-kinds"
import { normalizeBrowserAddress } from "@/lib/browser-address"
import { neverOffered, type TypedPassword } from "@/lib/browser-logins"
import {
  findInBrowser,
  findText,
  openFind,
  useFindView,
  type Query,
} from "@/lib/find"
import { modKey } from "@/lib/keys"
import { forTeammate } from "@/lib/secrets"
import {
  fitPreferred,
  pageSizes,
  setFitPreferred,
  type PageSize,
} from "@/lib/browser-fit"
import { PageSizeMenu, type SizeChoice } from "@/components/browser-size"
import {
  elementWords,
  hostOf,
  originOf,
  policyWords,
  siteRules,
  sitePolicy,
  useBrowserPatterns,
  useSetSitePolicy,
  type SitePolicy,
} from "@/lib/browser-sites"
import { cn, formatAge } from "@/lib/utils"
import { pasteBrowserFile } from "@/lib/workspace-upload"
import { when } from "@/lib/time"

type BrowserStatus = components["schemas"]["BrowserStatus"]
type BrowserSession = components["schemas"]["BrowserSession"]
export type BrowserAction = components["schemas"]["BrowserAction"]

/** A step of the action log shown in place of the live page, with the steps around it. */
export type BrowserReplay = { steps: BrowserAction[]; at: number }

const statusPath = "/api/environments/{env}/teammates/{teammate}/browser"

export function screenshotURL(env: string, teammate: string, a: BrowserAction) {
  return `/api/environments/${encodeURIComponent(env)}/teammates/${encodeURIComponent(teammate)}/browser/actions/${a.id}/screenshot`
}

/** The page of a step: its own, or the last one before it, as taking the wheel has none. */
function replayURL(replay: BrowserReplay) {
  return (
    replay.steps
      .slice(0, replay.at + 1)
      .reverse()
      .find((a) => a.url)?.url ?? ""
  )
}

/** The newest step at or before `at` that kept a screenshot: not every step has one. */
export function replayShot(replay: BrowserReplay) {
  return replay.steps
    .slice(0, replay.at + 1)
    .reverse()
    .find((a) => a.screenshot)
}

type Props = {
  env: string
  teammate: string
  /** The teammate's computer whose screen shows the window: localhost reaches it while the
   * user drives. */
  computer?: string
  /** Shows or hides the activity and sites beside the window. */
  onActivity?: () => void
  /** Whether they show. */
  activity?: boolean
  /** Shows the list of sites, from the site info's "All sites". */
  onSites?: () => void
  replay?: BrowserReplay | null
  onReplay?: (replay: BrowserReplay | null) => void
  /** The chat open beside the window: notes go there when nothing tells who opened the page. */
  openChat?: string
}

/** The page an approval is about: its ephemeral session, "" for the profile. */
function approvalSession(a: Approval) {
  return (
    a.browserAction?.session ??
    a.browserCredential?.session ??
    a.browserControl?.session ??
    ""
  )
}

/**
 * A teammate's browser as a window: a toolbar like any browser's that also says who drives,
 * the live page with the agent's questions over it, and tabs for the throwaway sessions agents
 * opened, when there are any. It is the Browser tab of the teammate's computer screen
 * (docs/browser.md).
 */
export function BrowserWindow({
  env,
  teammate,
  computer,
  onActivity,
  activity,
  onSites,
  replay = null,
  onReplay,
  openChat,
}: Props) {
  const path = { env, teammate }
  const statusParams = { params: { path } }
  const queryClient = useQueryClient()
  const status = $api.useQuery("get", statusPath, statusParams, {
    refetchInterval: 5000,
  })
  const tm = $api.useQuery("get", "/api/environments/{env}/teammates/{id}", {
    params: { path: { env, id: teammate } },
  })
  const name = tm.data?.name ?? "The teammate"
  const avatar = tm.data?.avatar
  const statusMissing = status.isError && errorStatus(status.error) === 404
  const st = statusMissing ? undefined : status.data
  const running = st?.vm === "running"
  // The window's body shows the live view, rather than the sleeping card, a replay or a notice.
  const liveView = running && !replay

  // The tab the window shows: "" is the profile; a picked session that has ended falls back.
  // It is kept for the teammate while Studio shows another tab or page.
  const tabKey = `${env}/${teammate}`
  const [picked, setPickedState] = useState(() => pickedTabs.get(tabKey) ?? "")
  const setPicked = (id: string) => {
    pickedTabs.set(tabKey, id)
    setPickedState(id)
  }
  const sessions = st?.sessions ?? []
  const session = sessions.find((s) => s.id === picked)
  const sessionID = session?.id ?? ""
  // The page size the session keeps, the user's or an agent's.
  const kept = session ? session.viewport : st?.viewport
  const driving = session ? session.takeover : !!st?.takeover

  // The page the live view reports wins over the status's, which lags behind it.
  const [streamURL, setStreamURL] = useState<string>()
  useEffect(() => setStreamURL(undefined), [sessionID, running])
  const pageURL = streamURL ?? (session ? session.url : st?.url)
  // A deny rule refused the page's host: the window says so, with the rule a click away.
  const refused = session ? session.blocked : st?.blocked
  const blocked =
    !replay && refused && hostname(pageURL) === refused.host
      ? refused
      : undefined
  // A page asks for a username and password, which the browser can't ask the user for.
  const asked = session ? session.signIn : st?.signIn
  const signIn =
    !replay && asked && hostname(pageURL) === asked.host ? asked : undefined
  // A password the user typed into the page, which the window offers to save.
  const [typedPassword, setTypedPassword] = useState<TypedPassword>()
  useEffect(() => setTypedPassword(undefined), [sessionID, running])
  const offerPassword = useCallback((typed: TypedPassword) => {
    if (!neverOffered(typed.host)) setTypedPassword(typed)
  }, [])
  const dismissPassword = useCallback(() => setTypedPassword(undefined), [])
  const passwordField = useCallback(
    async (at: { x: number; y: number }) => {
      const { data } = await fetchClient.GET(
        "/api/environments/{env}/teammates/{teammate}/browser/element",
        {
          params: {
            path: { env, teammate },
            query: { x: at.x, y: at.y, session: sessionID || undefined },
          },
          signal: AbortSignal.timeout(3000),
        }
      )
      return data?.tag === "input" && data.type?.toLowerCase() === "password"
    },
    [env, teammate, sessionID]
  )
  // The note on what the teammate sees of a password the user types: shown once, the first
  // time the user focuses a password field while driving, and again from the menu. A note a
  // field brought goes with the field, when the page or the session changes or the user hands
  // back, and shows again next time until the user has read it.
  const { onboarding, readNote } = useOnboarding(env)
  const optionsButton = useRef<HTMLButtonElement>(null)
  const [passwordNote, setPasswordNote] = useState<{
    anchor: FrameAnchor | Element | null
    first: boolean
    page?: string
    session: string
  }>()
  const onPasswordField = useCallback(
    (anchor: FrameAnchor) => {
      if (onboarding && !onboarding.notes.includes("browser-password"))
        setPasswordNote({
          anchor,
          first: true,
          page: pageURL,
          session: sessionID,
        })
    },
    [onboarding, pageURL, sessionID]
  )
  if (
    passwordNote?.first &&
    (!driving ||
      !liveView ||
      passwordNote.page?.split("#")[0] !== pageURL?.split("#")[0] ||
      passwordNote.session !== sessionID)
  )
    setPasswordNote(undefined)
  // Files of the user's for the page: each goes to the browser's VM, in turn.
  const giveFiles = useCallback(
    async (files: File[]) => {
      const paths: string[] = []
      for (const file of files)
        paths.push(await pasteBrowserFile(env, teammate, sessionID, file))
      return paths
    },
    [env, teammate, sessionID]
  )
  // A computer's files for the page: copied from it to the browser's VM by Studio.
  const computerFiles = useMemo(
    () => ({
      env,
      teammate,
      computer,
      give: async ({ sandboxId, places }: ComputerPick) => {
        const { data, error } = await fetchClient.POST(
          "/api/environments/{env}/teammates/{teammate}/browser/files/from-computer",
          {
            params: { path: { env, teammate } },
            body: {
              session: sessionID || undefined,
              sandboxId,
              files: places.map((p) => filesQuery(p)),
            },
          }
        )
        if (error) throw new Error(errorMessage(error))
        return data.paths ?? []
      },
    }),
    [env, teammate, computer, sessionID]
  )
  // The cursor the page shows under the mouse while the user drives. A 409 is a page busy
  // or showing a credential, which keeps the cursor it had; other errors count as failures.
  const cursorAt = useCallback(
    async (at: { x: number; y: number }) => {
      const { data, response } = await fetchClient.GET(
        "/api/environments/{env}/teammates/{teammate}/browser/cursor",
        {
          params: {
            path: { env, teammate },
            query: { x: at.x, y: at.y, session: sessionID || undefined },
          },
          signal: AbortSignal.timeout(2000),
        }
      )
      if (data) return data.cursor
      if (response.status === 409) return undefined
      throw new Error(`cursor lookup: ${response.status}`)
    },
    [env, teammate, sessionID]
  )
  const cursorMap = useCallback(async () => {
    const { data, response } = await fetchClient.GET(
      "/api/environments/{env}/teammates/{teammate}/browser/cursors",
      {
        params: {
          path: { env, teammate },
          query: { session: sessionID || undefined },
        },
        signal: AbortSignal.timeout(2000),
      }
    )
    if (data) return { ...data, names: data.names ?? [] }
    if (response.status === 409) return undefined
    throw new Error(`cursor map: ${response.status}`)
  }, [env, teammate, sessionID])
  // The gateway logs the refusal as the page fails, after the live view reports its URL.
  const refetchStatus = status.refetch
  useEffect(() => {
    if (!streamURL) return
    const t = setTimeout(() => void refetchStatus(), 1000)
    return () => clearTimeout(t)
  }, [streamURL, refetchStatus])

  // The user's notes on the live view, on the frame they hold; they belong to that view, and
  // stay while Studio shows something else. They go with their page: when the browser stops
  // or their session ends.
  const frame = useRef<HTMLCanvasElement>(null)
  const notes = useBrowserNotes(env, teammate, sessionID, frame)
  const noting = notes.notes.length > 0 && running && !replay
  const vm = st?.vm
  const openSessions = sessions.map((s) => s.id).join(" ")
  useEffect(() => {
    if (!vm) return
    forgetNotes(
      env,
      teammate,
      vm === "running" ? ["", ...openSessions.split(" ")] : []
    )
  }, [env, teammate, vm, openSessions])
  // The keys the page can't get from a keyboard, under the frame while you drive.
  const [keys, setKeys] = useState(false)
  // Whether the page takes the size of the view, a choice of this computer's; the view's
  // body is the room it fits.
  const [fit, setFit] = useState(fitPreferred)
  const [room, setRoom] = useState<HTMLDivElement | null>(null)

  const pending = usePendingApprovals()
  const asks = (pending.data ?? []).filter(
    (a) => a.environmentId === env && isBrowserAsk(a, teammate)
  )
  const asksHere = running
    ? asks.filter((a) => approvalSession(a) === sessionID)
    : []
  // The questions show on the page, so the floating stack leaves them out while it does.
  useClaimApprovals(replay ? [] : asksHere.map((a) => a.id))

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ["get", statusPath] })
    queryClient.invalidateQueries({
      queryKey: ["get", `${statusPath}/actions`],
    })
  }
  const onError = (what: string) => (err: unknown) =>
    toast.error(`Could not ${what}`, { description: errorMessage(err) })
  const control = $api.useMutation("post", `${statusPath}/{action}`, {
    onSettled: refresh,
  })
  const takeover = $api.useMutation("put", `${statusPath}/takeover`, {
    onSettled: refresh,
  })
  const remove = $api.useMutation("delete", statusPath, {
    onSettled: refresh,
    onError: onError("reset the profile"),
  })
  const closeSession = $api.useMutation(
    "delete",
    `${statusPath}/sessions/{session}`,
    { onSettled: refresh, onError: onError("end the session") }
  )
  // A failed fit leaves the page as it was; the view asks again when its frames say so.
  const resize = $api.useMutation("put", `${statusPath}/viewport`)
  const fitPage = (size: PageSize) =>
    resize
      .mutateAsync({ params: { path }, body: { ...size, session: sessionID } })
      .then(
        (got) => got.scale,
        () => undefined
      )
  // A device's size the session keeps, for everyone watching; fitting this view is this
  // browser's own choice, which a kept size wins over.
  const unkeep = $api.useMutation("delete", `${statusPath}/viewport`, {
    onSettled: refresh,
    onError: onError("change the page size"),
  })
  const keep = $api.useMutation("put", `${statusPath}/viewport`, {
    onSettled: refresh,
    onError: onError("change the page size"),
  })
  const chooseSize = (choice: SizeChoice) => {
    if (choice !== "fit" && choice !== "default") {
      keep.mutate({
        params: { path },
        body: {
          ...pageSizes[choice],
          scale: Math.min(4, Math.max(1, window.devicePixelRatio || 1)),
          session: sessionID,
          keep: true,
        },
      })
      return
    }
    setFit(choice === "fit")
    setFitPreferred(choice === "fit")
    // A kept size goes, and the page goes back to its own size, which a fit then changes; the
    // page may also have been fitted by an earlier visit.
    if (!running || (choice === "fit" && !kept)) return
    unkeep.mutate({
      params: { path, query: sessionID ? { session: sessionID } : {} },
    })
  }
  const [addressError, setAddressError] = useState("")
  const landed = (next: BrowserStatus) => {
    queryClient.setQueryData<BrowserStatus>(
      ["get", statusPath, statusParams],
      next
    )
    const url = sessionID
      ? next.sessions?.find((s) => s.id === sessionID)?.url
      : next.url
    if (url) setStreamURL(url)
    setAddressError("")
  }
  const navigate = $api.useMutation("post", `${statusPath}/navigate`, {
    onSuccess: landed,
    onSettled: refresh,
    onError: (err) => setAddressError(errorMessage(err)),
  })
  const move = $api.useMutation("post", `${statusPath}/go`, {
    onSuccess: landed,
    onSettled: refresh,
    onError: (err) => setAddressError(errorMessage(err)),
  })
  const busy =
    navigate.isPending ||
    move.isPending ||
    takeover.isPending ||
    control.isPending ||
    remove.isPending

  const setWheel = async (on: boolean) => {
    try {
      await takeover.mutateAsync({
        params: { path },
        body: { on, session: sessionID },
      })
      return true
    } catch (err) {
      onError("change who drives")(err)
      return false
    }
  }
  // Browsing yourself takes the wheel: there is no separate step before typing an address.
  const takeWheel = async () => driving || (await setWheel(true))
  // Ctrl+F finds in the page the live view shows, and takes the wheel, as it scrolls the page.
  const findRoom = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    findRoom.current = room
  }, [room])
  const findInPage = async (q: Query, go: number) => {
    if (q.text && !(await takeWheel()))
      throw new Error("Take the wheel to find in the page.")
    const { data, error } = await fetchClient.POST(
      "/api/environments/{env}/teammates/{teammate}/browser/find",
      { params: { path }, body: { ...q, go, session: sessionID } }
    )
    if (!data) throw new Error(errorMessage(error))
    return data
  }
  // An open find asks as of now: who drives and the session may have changed since it opened.
  const latestFind = useRef(findInPage)
  useLayoutEffect(() => {
    latestFind.current = findInPage
  })
  useFindView(
    findRoom,
    liveView && !noting
      ? findInBrowser((q, to) => latestFind.current(q, to))
      : findText("Find on this page")
  )
  const open = async (raw: string) => {
    setAddressError("")
    const normalized = normalizeBrowserAddress(raw)
    if (!normalized.value) {
      setAddressError(normalized.error ?? "Enter a valid website address.")
      return false
    }
    if (!(await takeWheel())) return false
    navigate.mutate({
      params: { path },
      body: { url: normalized.value, session: sessionID, computer },
    })
    return true
  }
  const go = async (to: "back" | "forward" | "reload") => {
    if (!(await takeWheel())) return
    move.mutate({
      params: { path },
      body: { to, session: sessionID, computer },
    })
  }
  // Why the last wake failed, on the sleeping browser's card until the next try: a toast
  // that fades left the card as it was, as if waking had done nothing.
  const [wakeError, setWakeError] = useState("")
  // The page a wake goes to, from the card or the address bar, for the card while it wakes.
  const [wakeTarget, setWakeTarget] = useState("")
  useEffect(() => {
    if (running) setWakeError("")
  }, [running])
  const wake = async (raw: string) => {
    setWakeError("")
    setWakeTarget(raw)
    let next: BrowserStatus
    try {
      next = await control.mutateAsync({
        params: { path: { ...path, action: "start" } },
      })
    } catch (err) {
      setWakeError(errorMessage(err))
      return
    }
    // The answer is the browser's state after the start: the card goes at once.
    queryClient.setQueryData<BrowserStatus>(
      ["get", statusPath, statusParams],
      next
    )
    if (next.vm !== "running" && next.vm !== "starting") {
      setWakeError(`It still reports “${vmWords(next.vm)}”.`)
      return
    }
    if (raw.trim()) {
      if (!(await setWheel(true))) return
      const normalized = normalizeBrowserAddress(raw)
      if (normalized.value)
        navigate.mutate({
          params: { path },
          body: { url: normalized.value, computer },
        })
      else setAddressError(normalized.error ?? "Enter a valid website address.")
    }
  }
  const [resetting, setResetting] = useState(false)

  const w: Win = {
    env,
    teammate,
    name,
    avatar,
    st,
    running,
    sessions,
    session,
    sessionID,
    driving,
    pageURL,
    asks,
    asksHere,
    replay,
    busy,
    noting,
    pick: (id) => {
      setPicked(id)
      setAddressError("")
      onReplay?.(null)
    },
    open,
    go,
    setWheel,
    endSession: (id) =>
      closeSession.mutate({ params: { path: { ...path, session: id } } }),
    onReplay,
  }

  // Chrome's DevTools for the page, docked under it, until the session or the run changes.
  const [devtools, setDevtools] = useState<OpenedDevTools>()
  useEffect(() => setDevtools(undefined), [sessionID, running])
  const [devtoolsHeight, setDevtoolsHeight] = useStoredSize(
    devtoolsSplit.key,
    devtoolsSplit.default
  )
  const [setWindowBox, windowHeight] = useElementHeight<HTMLDivElement>()
  const devtoolsMax = Math.max(
    devtoolsSplit.min,
    windowHeight - devtoolsSplit.viewMin
  )
  const openDevTools = $api.useMutation(
    "post",
    "/api/environments/{env}/teammates/{teammate}/browser/devtools"
  )
  const devtoolsWindow = `studio-devtools-${teammate}-${sessionID}`
  const showDevTools = (popOut: boolean) => {
    if (connected())
      return void toast.error("Could not open DevTools", {
        description: notHereYet("DevTools"),
      })
    openDevTools.mutate(
      { params: { path, query: { session: sessionID || undefined } } },
      {
        onSuccess: (opened) => {
          if (!popOut) return setDevtools(opened)
          popOutDevTools(opened.url, devtoolsWindow)
          setDevtools(undefined)
        },
        onError: onError("open DevTools"),
      }
    )
  }

  const live = `${window.location.origin}/api/environments/${encodeURIComponent(env)}/teammates/${encodeURIComponent(teammate)}/browser/live${sessionID ? `?session=${encodeURIComponent(sessionID)}` : ""}`

  return (
    <div
      ref={setWindowBox}
      className="@container/bw relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-background"
    >
      {running && sessions.length > 0 && <TabStrip w={w} />}
      <div className="flex h-10 shrink-0 items-center gap-0.5 border-b px-1.5">
        {replay ? (
          <ReplaySteps w={w} replay={replay} />
        ) : (
          <>
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="Back"
              title={
                noting
                  ? notingTitle
                  : driving
                    ? "Back"
                    : `Back: takes the wheel from ${name}`
              }
              disabled={!running || busy || noting}
              onClick={() => go("back")}
            >
              <ArrowLeftIcon />
            </Button>
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="Forward"
              title={
                noting
                  ? notingTitle
                  : driving
                    ? "Forward"
                    : `Forward: takes the wheel from ${name}`
              }
              disabled={!running || busy || noting}
              className="@max-[34rem]/bw:hidden"
              onClick={() => go("forward")}
            >
              <ArrowRightIcon />
            </Button>
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="Reload"
              title={
                noting
                  ? notingTitle
                  : driving
                    ? "Reload"
                    : `Reload: takes the wheel from ${name}`
              }
              disabled={!running || busy || noting}
              onClick={() => go("reload")}
            >
              {navigate.isPending || move.isPending ? (
                <Spinner />
              ) : (
                <ArrowClockwiseIcon />
              )}
            </Button>
          </>
        )}
        {running ? (
          <Address
            key={`${sessionID}:${replay?.steps[replay.at]?.id ?? "live"}`}
            w={w}
            url={
              replay
                ? replayURL(replay)
                : pageURL === "about:blank"
                  ? ""
                  : (pageURL ?? "")
            }
            onSites={onSites}
          />
        ) : (
          <SleepingAddress
            words={vmWords(st?.vm)}
            disabled={!st || transitioning(st.vm) || control.isPending}
            onOpen={(raw) => {
              const normalized = normalizeBrowserAddress(raw)
              if (!normalized.value) {
                setAddressError(
                  normalized.error ?? "Enter a valid website address."
                )
                return false
              }
              setAddressError("")
              void wake(raw)
              return true
            }}
          />
        )}
        {running && <Driver w={w} />}
        {liveView && driving && !noting && (
          // A phone or a tablet always has the keys (BrowserLive's touchDevice).
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={keys ? "Hide keyboard controls" : "Keyboard controls"}
            aria-expanded={keys}
            title="Keys the page can't get from your keyboard: Ctrl, Esc, Tab, arrows"
            className={cn(
              "[@media(pointer:coarse)_and_(hover:none)]:hidden",
              keys && "bg-muted"
            )}
            onClick={() => setKeys(!keys)}
          >
            <KeyboardIcon />
          </Button>
        )}
        {liveView && (
          <PageSizeMenu
            name={name}
            fit={fit}
            kept={kept}
            disabled={busy || noting || keep.isPending || unkeep.isPending}
            onChoose={chooseSize}
          />
        )}
        {running && <DownloadsButton env={env} teammate={teammate} />}
        {onActivity && (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Activity and sites"
            title="Activity and sites"
            aria-pressed={!!activity}
            className={cn(activity && "bg-muted")}
            onClick={onActivity}
          >
            <ClockCounterClockwiseIcon />
          </Button>
        )}
        <DropdownMenu modal={false}>
          <DropdownMenuTrigger
            ref={optionsButton}
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="Browser options"
                title="Browser options"
              />
            }
          >
            <DotsThreeIcon weight="bold" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-60">
            <DropdownMenuGroup>
              {running ? (
                <DropdownMenuItem
                  disabled={busy}
                  onClick={() =>
                    control.mutate(
                      { params: { path: { ...path, action: "stop" } } },
                      { onError: onError("put the browser to sleep") }
                    )
                  }
                >
                  <MoonIcon />
                  Put to sleep
                </DropdownMenuItem>
              ) : (
                <DropdownMenuItem
                  disabled={busy || !st || transitioning(st.vm)}
                  onClick={() => void wake("")}
                >
                  <PowerIcon />
                  Wake up
                </DropdownMenuItem>
              )}
              <DropdownMenuItem
                render={<Link to="/e/$env/network" params={{ env }} />}
              >
                <ShieldCheckIcon />
                Network rules
              </DropdownMenuItem>
              <DropdownMenuItem
                onClick={() =>
                  setPasswordNote({
                    anchor: optionsButton.current,
                    first: false,
                    session: sessionID,
                  })
                }
              >
                <PasswordIcon />
                Passwords you type
              </DropdownMenuItem>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              {liveView && !noting && (
                <DropdownMenuItem onClick={() => openFind(room)}>
                  <MagnifyingGlassIcon />
                  Find in page
                  <DropdownMenuShortcut>{modKey}F</DropdownMenuShortcut>
                </DropdownMenuItem>
              )}
              {liveView && (
                <DropdownMenuCheckboxItem
                  checked={!!devtools}
                  disabled={openDevTools.isPending}
                  closeOnClick
                  onCheckedChange={(on) =>
                    on ? showDevTools(false) : setDevtools(undefined)
                  }
                  title="Chrome's DevTools for the page: elements, console, network. Agents never get them."
                >
                  <WrenchIcon />
                  DevTools
                </DropdownMenuCheckboxItem>
              )}
              {liveView && (
                <DropdownMenuItem
                  disabled={openDevTools.isPending}
                  onClick={() => showDevTools(true)}
                >
                  <ArrowSquareOutIcon />
                  DevTools in a window
                </DropdownMenuItem>
              )}
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuItem
                variant="destructive"
                disabled={busy || !st || st.vm === "absent"}
                onClick={() => setResetting(true)}
              >
                <SignOutIcon />
                Reset profile…
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
        <PasswordNote
          name={name}
          anchor={passwordNote?.anchor}
          first={!!passwordNote?.first}
          onClose={() => {
            // Back to where the user was: typing into the page, or the menu.
            const back = passwordNote?.first ? frame : optionsButton
            back.current?.focus()
            setPasswordNote(undefined)
            readNote("browser-password")
          }}
        />
      </div>
      {addressError && (
        <p
          role="alert"
          className="shrink-0 border-b bg-destructive/5 px-3 py-1 text-xs text-destructive"
        >
          {addressError}
        </p>
      )}
      {running && blocked && (
        <div
          role="status"
          className="flex shrink-0 items-center gap-2 border-b bg-(--st-waiting)/10 px-3 py-1 text-xs"
        >
          <ShieldWarningIcon className="size-3.5 shrink-0 text-(--st-waiting-fg)" />
          <span className="min-w-0 flex-1">
            A network rule blocks{" "}
            <b className="font-mono font-semibold whitespace-nowrap">
              {blocked.host}
            </b>
            : deny{" "}
            <span className="font-mono whitespace-nowrap">
              {blocked.ruleHost}
            </span>
            .
          </span>
          <Button
            variant="outline"
            size="xs"
            className="shrink-0"
            render={
              <Link
                to="/e/$env/network"
                params={{ env }}
                search={{ rule: blocked.ruleId }}
              />
            }
          >
            Open the rule
          </Button>
        </div>
      )}
      {running && signIn && (
        <SignInStrip
          key={`${signIn.host} ${signIn.login ?? ""} ${signIn.refused}`}
          env={env}
          teammate={teammate}
          name={name}
          signIn={signIn}
          onSignedIn={() => void go("reload")}
        />
      )}
      {liveView && typedPassword && (
        <SaveLoginCard
          key={`${typedPassword.host} ${typedPassword.password}`}
          env={env}
          teammate={teammate}
          name={name}
          typed={typedPassword}
          onDone={dismissPassword}
        />
      )}
      {noting && (
        <NotesBar
          env={env}
          teammate={teammate}
          name={name}
          hints={{
            opener: session ? session.chat : st.driverChat,
            open: openChat,
            driver: session ? session.sandbox : st.driver,
            computer,
          }}
          notes={notes}
          canvas={frame}
        />
      )}
      {status.isRefetchError && !statusMissing && (
        <p
          role="status"
          className="flex shrink-0 items-center gap-1.5 border-b bg-amber-500/5 px-3 py-1 text-xs text-amber-700 dark:text-amber-400"
        >
          <WarningIcon className="size-3 shrink-0" />
          Couldn't refresh the browser's state. Retrying…
        </p>
      )}
      {/* The questions sit above the view, which then has less room, rather than in it, where
          they would push the frame out of its box. */}
      {liveView && asksHere.length > 0 && (
        <div className="grid max-h-[50%] shrink-0 gap-2 overflow-y-auto border-b p-2">
          {asksHere.map((a) => (
            <AskCard key={a.id} approval={a} name={name} />
          ))}
        </div>
      )}
      <div
        ref={setRoom}
        data-testid="browser-view"
        data-live-room
        className={cn(
          // A size container: the live view fits its frame into the room it has (cqw, cqh).
          "[container-type:size] relative flex min-h-0 flex-1 flex-col bg-muted/40",
          // The live view fits by construction, so it never scrolls: clip rather than hidden,
          // which would still let focus or a scrollIntoView scroll it with no way back, takes
          // a sub-pixel of rounding or the frame before the controls under it are measured.
          // The other states can be taller than a short panel and scroll.
          liveView ? "overflow-clip" : "overflow-auto"
        )}
      >
        {statusMissing ? (
          <Notice title="Browser unavailable">
            This teammate no longer exists.
          </Notice>
        ) : !st ? (
          status.isError ? (
            <Notice title="Browser state unavailable">
              {errorMessage(status.error)}
              <Button
                variant="outline"
                size="sm"
                className="mt-2"
                onClick={() => void status.refetch()}
              >
                Retry
              </Button>
            </Notice>
          ) : (
            <div className="flex flex-1 items-center justify-center">
              <Spinner />
            </div>
          )
        ) : !running ? (
          <Asleep
            w={w}
            waking={control.isPending}
            target={wakeTarget}
            error={wakeError}
            onWake={wake}
          />
        ) : replay ? (
          <Replayed w={w} replay={replay} />
        ) : (
          <div className="group relative mx-auto w-fit max-w-full">
            <BrowserLive
              key={sessionID}
              url={live}
              name={name}
              driving={driving}
              inputEnabled={!busy}
              pageURL={pageURL}
              onPageURL={setStreamURL}
              frozen={noting}
              restore={notes.frame}
              onNote={notes.add}
              overlay={<NoteMarkers notes={notes} name={name} />}
              canvasRef={frame}
              controlsOpen={keys}
              onControlsOpen={setKeys}
              fitRoom={fit && !kept ? room : undefined}
              onFit={fitPage}
              passwordField={passwordField}
              onPassword={offerPassword}
              onPasswordField={onPasswordField}
              cursorAt={cursorAt}
              cursorMap={cursorMap}
              onFiles={giveFiles}
              computerFiles={computerFiles}
            />
            {!noting && (
              <span className="pointer-events-none absolute top-2 right-2 rounded-full bg-foreground/75 px-2.5 py-1 text-caption text-background opacity-0 shadow-sm transition group-hover:opacity-100">
                Right-click to add a note for {name}
              </span>
            )}
          </div>
        )}
      </div>
      {liveView && devtools && (
        <>
          <ResizeHandle
            label="DevTools"
            side="bottom"
            size={Math.min(devtoolsHeight, devtoolsMax)}
            min={devtoolsSplit.min}
            max={devtoolsMax}
            defaultSize={devtoolsSplit.default}
            onResize={setDevtoolsHeight}
            className="-my-1"
          />
          <DevToolsPanel
            devtools={devtools}
            name={name}
            height={Math.min(devtoolsHeight, devtoolsMax)}
            onPopOut={() => {
              popOutDevTools(devtools.url, devtoolsWindow)
              setDevtools(undefined)
            }}
            onClose={() => setDevtools(undefined)}
          />
        </>
      )}
      <AlertDialog open={resetting} onOpenChange={setResetting}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Reset {name}'s browser profile?</AlertDialogTitle>
            <AlertDialogDescription>
              {name} is signed out of every site: cookies and site data go, with
              the browser's VM. The activity log and site rules stay.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                remove.mutate({ params: { path } })
                setResetting(false)
              }}
            >
              Reset profile
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

/** DevTools docked under the page: their height, kept in this browser, and what they leave it. */
const devtoolsSplit = {
  key: "studio.devtools-height",
  default: 320,
  min: 140,
  viewMin: 200,
}

/** What the window's parts share. */
// The tab each teammate's window shows, by environment and teammate, kept while it is away.
const pickedTabs = new Map<string, string>()

const notingTitle =
  "Send or clear your notes first: the page stays as they show it"

type Win = {
  env: string
  teammate: string
  name: string
  avatar?: string
  st?: BrowserStatus
  running: boolean
  sessions: BrowserSession[]
  session?: BrowserSession
  sessionID: string
  driving: boolean
  pageURL?: string
  asks: Approval[]
  asksHere: Approval[]
  replay: BrowserReplay | null
  busy: boolean
  /** The user takes notes on the page: it stays where it is until they are sent or cleared. */
  noting: boolean
  pick: (session: string) => void
  open: (raw: string) => Promise<boolean>
  go: (to: "back" | "forward" | "reload") => Promise<void>
  setWheel: (on: boolean) => Promise<boolean>
  endSession: (session: string) => void
  onReplay?: (replay: BrowserReplay | null) => void
}

/** The URL's host name, lower-cased as the gateway logs it; "" for none. */
function hostname(url?: string) {
  try {
    return url ? new URL(url).hostname.toLowerCase() : ""
  } catch {
    return ""
  }
}

function transitioning(vm?: BrowserStatus["vm"]) {
  return vm === "starting" || vm === "draining"
}

function vmWords(vm?: BrowserStatus["vm"]) {
  switch (vm) {
    case "starting":
      return "Waking up…"
    case "draining":
      return "Going to sleep…"
    case "crashed":
      return "Stopped unexpectedly"
    case "absent":
      return "No browser yet"
    case undefined:
      return "…"
    default:
      return "Asleep"
  }
}

function tabLabel(url?: string) {
  if (!url || url === "about:blank") return "New tab"
  return hostOf(url) || url
}

/**
 * The profile and the throwaway sessions agents opened, as tabs: the page's site in each, the
 * teammate's face or a throwaway's mask in front of it, like any browser's tabs. The profile
 * alone needs none.
 */
function TabStrip({ w }: { w: Win }) {
  const waiting = (id: string) => w.asks.some((a) => approvalSession(a) === id)
  const tab = (
    id: string,
    icon: ReactNode,
    url: string | undefined,
    title: string
  ) => {
    const active = w.sessionID === id
    return (
      <div
        key={id || "profile"}
        className={cn(
          "group relative flex h-7 max-w-44 min-w-0 flex-1 items-center gap-1.5 rounded-t-md border border-transparent px-2 text-xs",
          active
            ? "-mb-px border-border border-b-background bg-background text-foreground"
            : "text-muted-foreground hover:bg-background/50 hover:text-foreground"
        )}
      >
        <button
          type="button"
          role="tab"
          aria-selected={active}
          title={title}
          onClick={() => w.pick(id)}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left outline-none after:absolute after:inset-0 focus-visible:underline"
        >
          <span className="flex size-4 shrink-0 items-center justify-center">
            {icon}
          </span>
          <span className="min-w-0 truncate">{tabLabel(url)}</span>
          {!active && waiting(id) && (
            <span
              className="ml-auto size-1.5 shrink-0 rounded-full bg-(--st-waiting)"
              aria-label="Needs you"
            />
          )}
        </button>
        {id && (
          <button
            type="button"
            aria-label="End the throwaway session"
            title="End the session: its cookies and storage are gone"
            onClick={() => w.endSession(id)}
            className="relative z-10 -mr-1 inline-flex size-5 shrink-0 items-center justify-center rounded-full hover:bg-muted"
          >
            <XIcon className="size-3" />
          </button>
        )}
      </div>
    )
  }
  return (
    <div
      role="tablist"
      aria-label="Browser tabs"
      className="flex h-9 shrink-0 items-end gap-1 overflow-x-auto border-b bg-muted/50 px-2"
    >
      {tab(
        "",
        <TeammateAvatar
          name={w.name}
          avatar={w.avatar}
          className="size-4 text-[0.4375rem]"
        />,
        w.sessionID ? w.st?.url : w.pageURL,
        `${w.name}'s own profile: logins and cookies stay between sessions`
      )}
      {w.sessions.map((s) =>
        tab(
          s.id,
          s.logins ? (
            <BrowsersIcon className="size-3.5" />
          ) : (
            <DetectiveIcon className="size-3.5" />
          ),
          w.sessionID === s.id ? w.pageURL : s.url,
          s.logins
            ? `A tab of its own an agent in ${s.sandbox} opened, with a copy of ${w.name}'s logins: a temporary profile that is gone when it closes`
            : `A throwaway session an agent in ${s.sandbox} opened: a temporary profile that is gone when it closes`
        )
      )}
    </div>
  )
}

/**
 * The address bar. Always editable: opening a page while an agent drives takes the wheel, and
 * the bar says so while you type. The shield in front opens what agents may do on the site.
 */
function Address({
  w,
  url,
  onSites,
}: {
  w: Win
  url: string
  onSites?: () => void
}) {
  // What you typed, while you edit; otherwise the bar follows the page.
  const [draft, setDraft] = useState<string | null>(null)
  const [focused, setFocused] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const editable = !w.replay && !w.noting
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!editable || w.busy) return
    if (await w.open(draft ?? url)) {
      setDraft(null)
      input.current?.blur()
    }
  }
  // The value doesn't change on focus: text that arrives as the field focuses (a fast typist,
  // autofill) would land after it instead of replacing it. An address without a scheme opens
  // as https.
  const shown = draft ?? url.replace(/^https:\/\//, "")
  return (
    <form
      onSubmit={submit}
      className={cn(
        "relative mx-1 flex h-7 min-w-0 flex-1 items-center rounded-full border border-transparent bg-muted pr-1 focus-within:border-ring focus-within:bg-background focus-within:ring-2 focus-within:ring-ring/30",
        !editable && "opacity-80"
      )}
    >
      <SiteInfo w={w} url={url} onSites={onSites} />
      <input
        ref={input}
        aria-label="Browser address"
        autoComplete="url"
        inputMode="url"
        placeholder="Search or enter an address"
        value={shown}
        readOnly={!editable}
        title={w.noting ? notingTitle : undefined}
        spellCheck={false}
        onFocus={(e) => {
          setFocused(true)
          const el = e.target
          requestAnimationFrame(() => el.select())
        }}
        onBlur={() => {
          setFocused(false)
          setDraft(null)
        }}
        onChange={(e) => setDraft(e.target.value)}
        className="h-full min-w-0 flex-1 bg-transparent font-mono text-xs text-ellipsis outline-none placeholder:font-sans"
      />
      {focused && editable && !w.driving && (
        <span className="ml-1 shrink-0 rounded bg-muted px-1.5 py-0.5 text-meta whitespace-nowrap text-muted-foreground max-sm:hidden">
          ↵ takes the wheel from {w.name}
        </span>
      )}
      {w.replay && (
        <span className="ml-1 shrink-0 rounded bg-muted px-1.5 py-0.5 text-meta text-muted-foreground">
          Replay
        </span>
      )}
    </form>
  )
}

/** What agents may do on the site in the address bar, like a browser's site info. */
function SiteInfo({
  w,
  url,
  onSites,
}: {
  w: Win
  url: string
  onSites?: () => void
}) {
  const origin = originOf(url)
  const patterns = useBrowserPatterns(w.env, w.teammate)
  const setPolicy = useSetSitePolicy(w.env, w.teammate)
  const [open, setOpen] = useState(false)
  const all = patterns.data ?? []
  const asking = w.asksHere.length > 0
  const rules = siteRules(all, origin)
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            aria-label={origin ? `Site info for ${hostOf(url)}` : "Site info"}
            className={cn(
              "ml-0.5 inline-flex h-6 shrink-0 items-center gap-1 rounded-full px-1.5 hover:bg-background",
              asking ? "text-(--st-waiting)" : "text-muted-foreground"
            )}
          />
        }
      >
        {asking ? (
          <ShieldWarningIcon className="size-3.5" weight="fill" />
        ) : (
          <ShieldCheckIcon className="size-3.5" />
        )}
      </PopoverTrigger>
      <PopoverContent>
        {origin ? (
          <div className="grid gap-3">
            <div>
              <PopoverTitle className="font-mono text-title">
                {hostOf(url)}
              </PopoverTitle>
              <p className="text-muted-foreground">
                Reading pages is always allowed; scripts, cookies and storage
                never.
              </p>
            </div>
            <PolicyPicker
              value={sitePolicy(all, origin)}
              onChange={(p) => void setPolicy(origin, p)}
            />
            <dl className="grid grid-cols-[7.5rem_1fr] gap-y-1.5">
              <dt className="text-muted-foreground">Hidden from {w.name}</dt>
              <dd className="flex flex-wrap gap-1">
                {["Passwords", ...rules.hidden.map(elementWords)].map((f) => (
                  <span
                    key={f}
                    className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5"
                  >
                    <EyeSlashIcon className="size-3" />
                    {f}
                  </span>
                ))}
              </dd>
              {rules.actions.length > 0 && (
                <>
                  <dt className="text-muted-foreground">Other rules</dt>
                  <dd className="grid gap-0.5">
                    {rules.actions.map((p) => (
                      <span key={p.id}>
                        {p.verdict === "allow" ? "Allow" : "Block"}{" "}
                        <span className="font-mono">{p.action}</span> on{" "}
                        {elementWords(p)}
                      </span>
                    ))}
                  </dd>
                </>
              )}
              <dt className="text-muted-foreground">Logins</dt>
              <dd>
                <SiteLogins
                  env={w.env}
                  teammate={w.teammate}
                  name={w.name}
                  host={hostOf(url)}
                />
              </dd>
            </dl>
            {onSites && (
              <button
                type="button"
                className="justify-self-start text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                onClick={() => {
                  setOpen(false)
                  onSites()
                }}
              >
                All sites
              </button>
            )}
          </div>
        ) : (
          <p className="text-muted-foreground">
            Open a website to see what {w.name} may do on it.
          </p>
        )}
      </PopoverContent>
    </Popover>
  )
}

/** Ask first / Allowed / Blocked for clicks and typing on a site. */
export function PolicyPicker({
  value,
  onChange,
}: {
  value: SitePolicy
  onChange: (p: SitePolicy) => void
}) {
  return (
    <div className="grid gap-1">
      <span className="text-muted-foreground">Clicks and typing</span>
      <div
        role="radiogroup"
        aria-label="Clicks and typing"
        className="inline-flex w-fit rounded-md border p-0.5"
      >
        {(Object.keys(policyWords) as SitePolicy[]).map((p) => (
          <button
            key={p}
            type="button"
            role="radio"
            aria-checked={value === p}
            onClick={() => onChange(p)}
            className={cn(
              "rounded px-2 py-0.5",
              value === p
                ? "bg-foreground text-background"
                : "text-muted-foreground hover:text-foreground"
            )}
          >
            {policyWords[p]}
          </button>
        ))}
      </div>
      {value === "block" && (
        <span className="text-xs text-muted-foreground">
          The teammate can't read this site's pages either.
        </span>
      )}
    </div>
  )
}

/** The files the browser saved, each sendable to one of the teammate's sandboxes, once any are. */
function DownloadsButton({ env, teammate }: { env: string; teammate: string }) {
  const downloads = $api.useQuery(
    "get",
    `${statusPath}/downloads`,
    { params: { path: { env, teammate } } },
    { refetchInterval: 10000 }
  )
  const count = downloads.data?.length ?? 0
  if (count === 0) return null
  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={`Downloads, ${count}`}
            title="Downloads"
            className="relative"
          />
        }
      >
        <DownloadSimpleIcon />
        <span className="absolute -top-0.5 -right-0.5 inline-flex size-3.5 items-center justify-center rounded-full bg-primary font-mono text-[0.5625rem] text-primary-foreground">
          {count}
        </span>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-[34rem]">
        <PopoverTitle className="mb-2">Downloads</PopoverTitle>
        <BrowserDownloads env={env} teammate={teammate} />
      </PopoverContent>
    </Popover>
  )
}

/**
 * Who drives, after the address, with the one thing to do about it: take the wheel, or hand
 * it back. A narrow screen keeps the face and the button; the words go to the title. It
 * takes at most about half the bar, so a long name truncates rather than hide the address.
 */
function Driver({ w }: { w: Win }) {
  const words = (children: ReactNode, className?: string) => (
    <span className={cn("min-w-0 truncate @max-[30rem]/bw:hidden", className)}>
      {children}
    </span>
  )
  if (w.replay)
    return (
      <span className="ml-1 flex max-w-[45%] min-w-0 shrink-0 items-center gap-1.5 rounded-full bg-muted py-0.5 pr-0.5 pl-2 text-xs">
        <ClockCounterClockwiseIcon className="size-3.5 shrink-0 text-muted-foreground" />
        {words(
          stepTime(w.replay.steps[w.replay.at]),
          "font-mono text-muted-foreground"
        )}
        <Button
          size="xs"
          className="rounded-full"
          onClick={() => w.onReplay?.(null)}
        >
          Back to live
        </Button>
      </span>
    )
  if (w.driving)
    return (
      <span
        title={`You're driving: ${w.name}'s browser calls wait until you hand back.`}
        className="ml-1 flex max-w-[45%] min-w-0 shrink-0 items-center gap-1.5 rounded-full bg-primary/10 py-0.5 pr-0.5 pl-2 text-xs"
      >
        <HandIcon className="size-3.5 shrink-0 text-primary" weight="fill" />
        {words("You're driving", "font-medium")}
        <Button
          size="xs"
          aria-label={`Hand back to ${w.name}`}
          className="rounded-full"
          disabled={w.busy}
          onClick={() => void w.setWheel(false)}
        >
          Hand back
        </Button>
      </span>
    )

  const waiting = w.asksHere.length > 0
  // A tab of its own has a copy of the logins, so it doesn't look like a throwaway session's.
  const face = w.session?.logins ? (
    <BrowsersIcon className="size-3.5 shrink-0 text-muted-foreground" />
  ) : w.session ? (
    <DetectiveIcon className="size-3.5 shrink-0 text-muted-foreground" />
  ) : (
    <span className="relative shrink-0">
      <TeammateAvatar
        name={w.name}
        avatar={w.avatar}
        className="size-4 text-[0.4375rem]"
      />
      {waiting && (
        <span className="absolute -right-0.5 -bottom-0.5 size-1.5 rounded-full bg-(--st-waiting) ring-1 ring-background" />
      )}
    </span>
  )
  const [said, title] = w.session
    ? [
        words(`From ${w.session.sandbox}`, "text-muted-foreground"),
        w.session.logins
          ? `An agent in ${w.session.sandbox} uses this tab of its own. It started with a copy of ${w.name}'s logins, in a temporary profile, so nothing reaches ${w.name}'s. It ends when closed, with its chat or after a while unused.`
          : `An agent in ${w.session.sandbox} uses this throwaway session: a temporary profile, so nothing reaches ${w.name}'s. It ends when closed, with its chat or after a while unused.`,
      ]
    : waiting
      ? [
          words(`${w.name} needs you`, "font-medium"),
          `${w.name} needs you: answer on the page.`,
        ]
      : w.st?.driver
        ? [
            words(`${w.name} is using it`),
            `${w.name} is using the browser, last from ${w.st.driver}.`,
          ]
        : [
            words(`${w.name} isn't using it`, "text-muted-foreground"),
            `${w.name} isn't using the browser. It sleeps after a while unused.`,
          ]
  return (
    <span
      title={title}
      className={cn(
        "ml-1 flex max-w-[45%] min-w-0 shrink-0 items-center gap-1.5 rounded-full py-0.5 pr-0.5 pl-2 text-xs",
        waiting && "bg-(--st-waiting)/10"
      )}
    >
      {face}
      {said}
      <TakeTheWheel w={w} />
    </span>
  )
}

/** Take the wheel, with the browser's first-time tip beside it (docs/frontend.md#onboarding). */
function TakeTheWheel({ w }: { w: Win }) {
  const button = useRef<HTMLButtonElement>(null)
  return (
    <>
      <Button
        ref={button}
        size="xs"
        variant="ghost"
        aria-label="Take the wheel"
        title="Take the wheel"
        className="rounded-full text-primary hover:text-primary"
        disabled={w.busy}
        onClick={() => void w.setWheel(true)}
      >
        <HandIcon />
        {/* On a phone the address needs the room more than the words. */}
        <span className="@max-[24rem]/bw:hidden">Take the wheel</span>
      </Button>
      <FeatureTip
        env={w.env}
        feature="browser"
        anchor={button}
        active={w.running && !w.session}
        when="its browser is up"
        title={`This is ${w.name}'s own browser`}
        side="bottom"
        align="end"
      >
        You watch it live. Take the wheel to click or log in yourself, then hand
        it back. A right-click on the page pins a note for {w.name}.
      </FeatureTip>
    </>
  )
}

/** In place of back and forward while a step of the log shows: the steps around it. */
function ReplaySteps({ w, replay }: { w: Win; replay: BrowserReplay }) {
  const { steps, at } = replay
  return (
    <span className="flex shrink-0 items-center">
      <Button
        size="icon-sm"
        variant="ghost"
        aria-label="Previous step"
        disabled={at === 0}
        onClick={() => w.onReplay?.({ steps, at: at - 1 })}
      >
        <CaretLeftIcon />
      </Button>
      <span className="font-mono text-caption text-muted-foreground tabular-nums">
        {at + 1}/{steps.length}
      </span>
      <Button
        size="icon-sm"
        variant="ghost"
        aria-label="Next step"
        disabled={at + 1 >= steps.length}
        onClick={() => w.onReplay?.({ steps, at: at + 1 })}
      >
        <CaretRightIcon />
      </Button>
    </span>
  )
}

/** What each action of the log did, and what it would do, before its object. */
const stepVerbs: Partial<Record<string, [done: string, asked: string]>> = {
  open: ["opened", "open"],
  back: ["went back", "go back"],
  forward: ["went forward", "go forward"],
  reload: ["reloaded the page", "reload the page"],
  click: ["clicked", "click"],
  fill: ["typed", "type"],
  type: ["typed", "type"],
  select: ["picked", "pick"],
  press: ["pressed", "press"],
  scroll: ["scrolled", "scroll"],
  get_text: ["read", "read"],
  screenshot: ["took a screenshot", "take a screenshot"],
  wait: ["waited for the page", "wait for the page"],
  fill_credential: ["filled a login into", "fill a login into"],
  "request control": ["asked you for the wheel", "ask you for the wheel"],
  close: ["closed the session", "close the session"],
  takeover: ["took the wheel", "take the wheel"],
  handback: ["handed the wheel back", "hand the wheel back"],
  "send download": ["sent the download", "send the download"],
  "give files": ["gave the page", "give the page"],
}

/** An element of the log, `button "Sign in"`, as its name: “Sign in”; or its role alone. */
function elementName(target?: string) {
  const m = target?.match(/^[^"]*? "(.*)"$/)
  return m ? `“${m[1]}”` : (target ?? "")
}

/** A page's address without its scheme: shop.example.com/login. */
function pageWords(url?: string) {
  if (!url) return ""
  try {
    const u = new URL(url)
    return u.host + (u.pathname === "/" ? "" : u.pathname)
  } catch {
    return url
  }
}

/**
 * A step of the log in words: `Ada clicked “Send”`, `You opened shop.example.com/login`. A
 * step that waits for you or didn't happen says what was asked or tried.
 */
export function stepWords(a: BrowserAction, name: string) {
  const who = a.actor === "user" ? "You" : name
  const verbs = stepVerbs[a.action]
  if (!verbs) return [who, a.action, a.target].filter(Boolean).join(" ")
  const el = elementName(a.target)
  // Typed text and picked options are quoted in the detail; a hidden field's is a count.
  const typed = a.detail?.match(/^(\d+) characters into a sensitive field$/)
  const object =
    a.action === "open"
      ? pageWords(a.url)
      : a.action === "fill" || a.action === "type"
        ? `${typed ? `${typed[1]} hidden characters` : (a.detail ?? "")} into ${el}`
        : a.action === "select"
          ? `${a.detail ?? ""} in ${el}`
          : a.action === "press" || a.action === "scroll"
            ? (a.detail ?? "")
            : a.action === "send download"
              ? (a.target ?? "")
              : a.action === "give files"
                ? `${a.target ?? ""}${a.detail === "dropped" ? ", dropped" : ""}`
                : el
  const verb =
    a.outcome === "pending"
      ? `asked to ${verbs[1]}`
      : a.outcome === "ok"
        ? verbs[0]
        : `tried to ${verbs[1]}`
  return [who, verb, object.trim()].filter(Boolean).join(" ")
}

/**
 * What a step's words leave out: why it was denied or failed, the reason an agent asked for
 * the wheel, why a session closed.
 */
export function stepDetail(a: BrowserAction) {
  if (a.action === "request control" || a.action === "close") return a.detail
  if (a.outcome === "denied" || a.outcome === "failed") return a.detail
  return undefined
}

/** When a step was, to the second. */
function stepTime(a: BrowserAction) {
  return new Date(a.at).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  })
}

/** The question an agent asks, on the page it is about. */
function AskCard({ approval, name }: { approval: Approval; name: string }) {
  const act = approval.browserAction
  const cred = approval.browserCredential
  const control = approval.browserControl
  const Icon = control ? HandIcon : cred ? KeyIcon : CursorClickIcon
  return (
    <div
      role="alertdialog"
      aria-label={`${name} is asking`}
      className={cn(
        "grid animate-[tm-in_.25s_ease-out] gap-2 rounded-lg border border-l-3 bg-popover p-3 text-xs text-popover-foreground shadow-xl",
        ruleClass("browser")
      )}
    >
      <div className="flex items-center gap-2">
        <span
          className={cn(
            "inline-flex size-6 shrink-0 items-center justify-center rounded",
            tileClass("browser")
          )}
        >
          <Icon className="size-3.5" weight="bold" />
        </span>
        <KindChip>
          {control ? "Handback" : cred ? "Login" : "Page action"}
        </KindChip>
        <span className="ml-auto text-muted-foreground">
          {formatAge(approval.createdAt)}
        </span>
      </div>
      <p className="text-xs">
        {control ? (
          <>{name} asks you to hand the browser back.</>
        ) : cred ? (
          <>
            {name} wants Studio to fill <b>{cred.label || "a field"}</b> with{" "}
            <span className="font-mono">{cred.credential}</span>.
          </>
        ) : (
          <>
            {name} wants to {act?.action ?? "act"}
            {act?.label && (
              <>
                {" "}
                <b>“{act.label}”</b>
              </>
            )}{" "}
            on <span className="font-mono">{hostOf(act?.url)}</span>.
          </>
        )}
      </p>
      {control ? (
        <BrowserControlDecision approval={approval} />
      ) : cred ? (
        <BrowserCredentialDecision approval={approval} />
      ) : (
        <BrowserActionDecision approval={approval} />
      )}
    </div>
  )
}

/** A step of the log, as the page looked then, with the step in words over it. */
function Replayed({ w, replay }: { w: Win; replay: BrowserReplay }) {
  const shot = replayShot(replay)
  const step = replay.steps[replay.at]
  return (
    <div
      className={cn(
        "relative mx-auto flex w-full max-w-6xl flex-col",
        !shot && "flex-1"
      )}
    >
      {shot ? (
        <img
          src={screenshotURL(w.env, w.teammate, shot)}
          alt={`The page after ${shot.action}`}
          className="w-full grayscale-[.35]"
        />
      ) : (
        <Notice title="No picture of this step">
          Steps keep a screenshot when they change the page.
        </Notice>
      )}
      <p className="absolute inset-x-3 bottom-3 mx-auto w-fit max-w-[calc(100%-1.5rem)] rounded-full bg-foreground/80 px-3 py-1 text-xs text-background shadow-sm">
        <span className="font-mono opacity-70">{stepTime(step)}</span>{" "}
        {stepWords(step, w.name)}
      </p>
    </div>
  )
}

function Notice({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex flex-1 items-center justify-center p-4">
      <div className="grid max-w-sm justify-items-center gap-1 text-center">
        <p className="text-sm font-medium">{title}</p>
        <div className="grid justify-items-center text-xs text-muted-foreground">
          {children}
        </div>
      </div>
    </div>
  )
}

/** When an action was: the time today, or the day and time before. */
function clockTime(at: string) {
  return when(at)
}

/** The pages the persistent browser last had open, newest first, each once. */
function lastPages(actions: BrowserAction[] | undefined, max = 3) {
  const out: BrowserAction[] = []
  for (const a of actions ?? []) {
    if (a.ephemeral || !a.url || !/^https?:/.test(a.url)) continue
    if (out.some((p) => p.url === a.url)) continue
    out.push(a)
    if (out.length === max) break
  }
  return out
}

/** A page's path and query, short, for a list of pages. */
function pathOf(url: string) {
  try {
    const u = new URL(url)
    return `${u.pathname}${u.search}`
  } catch {
    return url
  }
}

/**
 * The address bar of a browser that isn't running: it says how the browser is, and an address
 * typed into it wakes the browser on that page. `onOpen` says whether it took the address.
 */
function SleepingAddress({
  words,
  disabled,
  onOpen,
}: {
  words: string
  disabled: boolean
  onOpen: (address: string) => boolean
}) {
  const [draft, setDraft] = useState("")
  const [focused, setFocused] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const typed = draft.trim()
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        if (disabled || !typed || !onOpen(typed)) return
        setDraft("")
        input.current?.blur()
      }}
      className="relative mx-1 flex h-7 min-w-0 flex-1 items-center rounded-full border border-transparent bg-muted pr-1 pl-3 focus-within:border-ring focus-within:bg-background focus-within:ring-2 focus-within:ring-ring/30"
    >
      <input
        ref={input}
        aria-label="Browser address"
        autoComplete="url"
        inputMode="url"
        placeholder={focused ? "Enter an address to wake it" : words}
        value={draft}
        disabled={disabled}
        spellCheck={false}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        onChange={(e) => setDraft(e.target.value)}
        className="h-full min-w-0 flex-1 bg-transparent font-mono text-xs text-ellipsis outline-none placeholder:font-sans placeholder:text-muted-foreground"
      />
      {focused && typed && (
        <span className="ml-1 shrink-0 rounded bg-muted px-1.5 py-0.5 text-meta whitespace-nowrap text-muted-foreground max-sm:hidden">
          ↵ wakes the browser
        </span>
      )}
    </form>
  )
}

/**
 * Eases an element from its last width to its new one when `key` changes, instead of jumping;
 * a ResizeObserver keeps the last width, which it reports only after the change is laid out.
 */
function useEasedWidth(ref: RefObject<HTMLElement | null>, key: unknown) {
  const last = useRef(0)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const watch = new ResizeObserver(() => {
      last.current = el.getBoundingClientRect().width
    })
    watch.observe(el)
    return () => watch.disconnect()
  }, [ref])
  useLayoutEffect(() => {
    const el = ref.current
    const from = last.current
    if (!el || !from) return
    for (const a of el.getAnimations()) a.cancel()
    const to = el.getBoundingClientRect().width
    if (
      Math.abs(from - to) < 1 ||
      matchMedia("(prefers-reduced-motion: reduce)").matches
    )
      return
    el.animate([{ width: `${from}px` }, { width: `${to}px` }], {
      duration: 150,
      easing: "cubic-bezier(0.2, 0, 0, 1)",
    })
  }, [key, ref])
}

/**
 * The sleeping browser: its last page faded behind a card that picks up where it left off,
 * with the pages it had open, the logins it keeps, and a way to open any page.
 */
function Asleep({
  w,
  waking,
  target,
  error,
  onWake,
}: {
  w: Win
  waking: boolean
  /** The page the wake goes to, if one was picked or typed. */
  target: string
  /** Why the last wake failed. */
  error: string
  onWake: (url: string) => Promise<void>
}) {
  const [url, setUrl] = useState("")
  const actions = $api.useQuery("get", `${statusPath}/actions`, {
    params: {
      path: { env: w.env, teammate: w.teammate },
      query: { limit: 50 },
    },
  })
  const secrets = $api.useQuery("get", "/api/environments/{env}/secrets", {
    params: { path: { env: w.env } },
  })
  const vm = w.st?.vm
  const shot = actions.data?.find((a) => a.screenshot && !a.ephemeral)
  const pages = lastPages(actions.data ?? undefined)
  const latest = actions.data?.find((a) => !a.ephemeral)
  const logins = [
    ...new Set(
      (secrets.data ?? [])
        .filter((s) => s.browserOnly && forTeammate(s, w.teammate))
        .flatMap((s) => s.hosts ?? [])
    ),
  ].sort()
  const starting = waking || vm === "starting"
  const crashed = vm === "crashed"
  const absent = vm === "absent"
  const wakeOn = (to: string) => void onWake(to)
  const typed = url.trim()
  const resume = pages[0]?.url ?? ""
  const label = typed
    ? "Open"
    : crashed
      ? "Start it again"
      : error
        ? "Try again"
        : resume
          ? `Wake on ${hostOf(resume)}`
          : absent
            ? "Start it"
            : "Wake up"
  const submit = useRef<HTMLButtonElement>(null)
  useEasedWidth(submit, label)
  return (
    <div className="relative flex min-h-80 flex-1 items-center justify-center overflow-hidden">
      {shot && !absent && (
        <img
          aria-hidden
          alt=""
          src={screenshotURL(w.env, w.teammate, shot)}
          className="pointer-events-none absolute inset-x-0 top-0 mx-auto w-full max-w-6xl opacity-35"
        />
      )}
      {starting || vm === "draining" ? (
        <div
          role="status"
          className="relative m-4 flex min-w-0 items-center gap-2.5 rounded-full border bg-background/90 px-4 py-2.5 shadow-sm backdrop-blur-sm"
        >
          <Spinner />
          <p className="min-w-0 truncate text-sm font-medium">
            {vm === "draining"
              ? `${w.name}'s browser is going to sleep…`
              : target
                ? `Waking on ${hostOf(normalizeBrowserAddress(target).value ?? target) || target}…`
                : `Waking ${w.name}'s browser…`}
          </p>
        </div>
      ) : (
        <div
          role="region"
          aria-label={`${w.name}'s browser`}
          className={cn(
            "relative m-4 grid w-full max-w-md grid-cols-1 gap-3 rounded-2xl border bg-background/90 p-5 shadow-sm backdrop-blur-sm",
            crashed && "border-amber-500/40"
          )}
        >
          <div className="flex items-start gap-3">
            <span
              className={cn(
                "inline-flex size-9 shrink-0 items-center justify-center rounded-full",
                crashed
                  ? "bg-amber-500/10 text-amber-700 dark:text-amber-400"
                  : tileClass("browser")
              )}
            >
              {crashed ? (
                <WarningIcon className="size-4" weight="fill" />
              ) : (
                <MoonIcon className="size-4" weight="fill" />
              )}
            </span>
            <div className="min-w-0">
              <p className="text-sm font-medium">
                {crashed
                  ? `${w.name}'s browser stopped unexpectedly`
                  : absent
                    ? `${w.name} has no browser yet`
                    : latest
                      ? `Asleep since ${clockTime(latest.at)}`
                      : `${w.name}'s browser is asleep`}
              </p>
              <p className="mt-1 text-xs text-muted-foreground">
                {crashed
                  ? `Its logins and cookies are kept. Start it again, on its last page or another.`
                  : absent
                    ? `It is made when ${w.name} first browses, or when you open a page. Only Studio reaches it.`
                    : `${w.name}'s browser sleeps while nobody uses it. It wakes in a few seconds, with its logins.`}
              </p>
            </div>
          </div>
          {!absent && pages.length > 0 && (
            <ul aria-label="Last pages" className="grid grid-cols-1">
              {pages.map((p) => (
                <li key={p.id}>
                  <button
                    type="button"
                    onClick={() => wakeOn(p.url!)}
                    title={`Wake on ${p.url}`}
                    className="flex w-full min-w-0 items-baseline gap-2 rounded-md px-2 py-1.5 text-left text-xs hover:bg-muted focus-visible:bg-muted focus-visible:outline-none"
                  >
                    <span className="min-w-0 flex-1 truncate font-mono">
                      {hostOf(p.url)}
                      <span className="text-muted-foreground">
                        {pathOf(p.url!)}
                      </span>
                    </span>
                    <span className="shrink-0 text-caption text-muted-foreground tabular-nums">
                      {clockTime(p.at)}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          <form
            className="flex w-full gap-1.5"
            onSubmit={(e) => {
              e.preventDefault()
              wakeOn(typed || resume)
            }}
          >
            <Button
              ref={submit}
              size="lg"
              type="submit"
              variant={crashed ? "outline" : "default"}
              className="max-w-1/2 shrink-0 overflow-hidden rounded-full px-3"
            >
              {/* A new label fades in as the button eases to its width (useEasedWidth). */}
              <span
                key={label}
                className="animate-in truncate duration-150 fade-in-0 motion-reduce:animate-none"
              >
                {label}
              </span>
            </Button>
            <input
              aria-label="Open a page"
              placeholder={resume ? "or open a page…" : "Open a page…"}
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              className="h-8 min-w-0 flex-1 rounded-full border bg-background px-3 font-mono text-xs outline-none placeholder:font-sans focus:border-ring focus:ring-2 focus:ring-ring/30"
            />
          </form>
          {error && (
            <p
              role="alert"
              className="rounded-md bg-destructive/5 px-2 py-1 text-left text-xs text-destructive"
            >
              Couldn't wake the browser. {error}
            </p>
          )}
          {logins.length > 0 && (
            <div
              aria-label="Logins it keeps"
              className="flex flex-wrap items-center gap-1.5"
            >
              {logins.slice(0, 2).map((h) => (
                <span
                  key={h}
                  className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-caption text-muted-foreground"
                >
                  <KeyIcon className="size-3" />
                  {h}
                </span>
              ))}
              {logins.length > 2 && (
                <span
                  title={logins.slice(2).join(", ")}
                  className="rounded-full border px-2 py-0.5 text-caption text-muted-foreground"
                >
                  +{logins.length - 2}{" "}
                  {logins.length - 2 === 1 ? "login" : "logins"}
                </span>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  )
}
