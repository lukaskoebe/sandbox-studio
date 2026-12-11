import type { Approval } from "@/lib/api/client"
import { isNetworkApproval } from "@/lib/approval-kinds"

/** Network requests from one sandbox that arrive this close together share a card. */
export const groupWindowSeconds = 3

/** A network scan Studio saw (docs/network.md#scans), as its requests' views carry it. */
export type Scan = NonNullable<Approval["scan"]>

/**
 * A card of the approval stack: one approval, the network requests of one sandbox that came
 * together, or the requests of a scan, whose later attempts Studio refused and counts.
 */
export type ApprovalCard =
  | { kind: "single"; approval: Approval }
  | { kind: "group"; approvals: Approval[] }
  | { kind: "scan"; approvals: Approval[]; scan: Scan }

/** The approval a card is about: its only approval, or the first of a group. */
export function cardApproval(card: ApprovalCard): Approval {
  return card.kind === "single" ? card.approval : card.approvals[0]
}

/** The approvals a card stands for. */
export function cardApprovals(card: ApprovalCard): Approval[] {
  return card.kind === "single" ? [card.approval] : card.approvals
}

/**
 * The top-level site a group's requests belong to, when they are a browser page's requests:
 * the group then reads "<site> wants N hosts". Undefined for a sandbox's own group.
 */
export function groupSite(approvals: Approval[]): string | undefined {
  return approvals[0].network?.site
}

function arrived(a: Approval) {
  return Date.parse(a.createdAt)
}

/**
 * The stack's cards for the approvals, in the order given. A browser's requests group by the
 * page they belong to: one sandbox's pending requests to one top-level site are one card. Other
 * network requests from one sandbox form a group while each arrives within the window of the
 * one before it. A group takes the place of its first request. Requests in `split` were chosen
 * for individual review and stay single cards, and so does a navigation, which needs its own
 * decision: allowing it allows its site for the browser session. A sandbox's write to a curated
 * host needs one too: allowing it with its neighbours would allow every write to that host.
 *
 * A scan's requests are one card, whenever they came, unless they were split.
 *
 * The server records when a request arrived to the second, so the window is approximate.
 */
export function approvalCards(
  list: Approval[],
  split: ReadonlySet<string> = new Set()
): ApprovalCard[] {
  const arrivals = list
    .filter((a) => isNetworkApproval(a) && !split.has(a.id))
    .sort((a, b) => arrived(a) - arrived(b) || a.id.localeCompare(b.id))
  const members = new Map<string, Approval[]>() // by approval ID: the list its group is in
  const open = new Map<string, { last: number; list: Approval[] }>()
  const pages = new Map<string, Approval[]>()
  const scans = new Map<string, Approval[]>()
  for (const a of arrivals) {
    if (a.scan) {
      const key = `${a.environmentId}/${a.scan.id}`
      const scan = scans.get(key) ?? []
      scans.set(key, scan)
      scan.push(a)
      members.set(a.id, scan)
      continue
    }
    const network = a.network
    if (network?.navigation || network?.write) continue
    if (network?.site) {
      const key = `${a.environmentId}/${a.sandboxId ?? ""}/${network.site}`
      let page = pages.get(key)
      if (!page) {
        page = []
        pages.set(key, page)
      }
      page.push(a)
      members.set(a.id, page)
      continue
    }
    const key = `${a.environmentId}/${a.sandboxId ?? ""}`
    let group = open.get(key)
    if (!group || arrived(a) - group.last > groupWindowSeconds * 1000) {
      group = { last: arrived(a), list: [] }
      open.set(key, group)
    }
    group.last = arrived(a)
    group.list.push(a)
    members.set(a.id, group.list)
  }

  const cards: ApprovalCard[] = []
  const emitted = new Set<Approval[]>()
  for (const a of list) {
    const group = members.get(a.id)
    const scan = group?.[0].scan
    if (group && scan && !emitted.has(group)) {
      emitted.add(group)
      // The scan as its newest request reads it: the counts grow as the attempts come.
      const newest = group.reduce((x, y) =>
        (y.scan?.count ?? 0) > (x.scan?.count ?? 0) ? y : x
      )
      cards.push({ kind: "scan", approvals: group, scan: newest.scan ?? scan })
    } else if (group && scan) {
      continue
    } else if (!group || group.length < 2) {
      cards.push({ kind: "single", approval: a })
    } else if (!emitted.has(group)) {
      emitted.add(group)
      cards.push({ kind: "group", approvals: group })
    }
  }
  return cards
}

/** The IDs of every approval the cards show, in order, as one key. */
export function approvalIds(cards: ApprovalCard[]) {
  return cards
    .flatMap(cardApprovals)
    .map((a) => a.id)
    .join(" ")
}

/** A scan's title: "web-app tried 30 addresses on port 8080", "api tried 101 ports of 10.0.4.12". */
export function scanTitle(scan: Scan, who: string | undefined) {
  const name = who ?? "A computer"
  return scan.kind === "ports"
    ? `${name} tried ${scan.count} ports of ${scan.host}`
    : `${name} tried ${scan.count} addresses on port ${scan.port}`
}

/** A scan's line under its title: "198.18.0.1 to 198.18.0.30 · in 4 s · looks like a scan". */
export function scanLine(scan: Scan) {
  const seconds = Math.max(
    1,
    Math.round((Date.parse(scan.lastAt) - Date.parse(scan.firstAt)) / 1000)
  )
  return `${scan.from} to ${scan.to} · in ${seconds} s · looks like a scan`
}
