import type { Approval } from "@/lib/api/client"

/**
 * The user's edit of a teammate's soul proposal (soul-change.tsx), kept per teammate rather than
 * per card: a newer proposal replaces the card, and the edit comes along to the new one. It lives
 * as long as the page; saving or declining drops it.
 */
export type SoulDraft = {
  /** The card the edit was last made on. */
  approvalId: string
  /** That card's proposal, which the edit began from. */
  base: string
  text: string
  /**
   * The earlier proposal the edit began from, when the edit came to this card from one a newer
   * proposal replaced: the card compares the two.
   */
  carried?: string
}

const drafts = new Map<string, SoulDraft>()

function draftKey(a: Approval) {
  return `${a.environmentId}/${a.soulChange?.teammateId ?? ""}`
}

/** The edit the user began of a proposal of a's teammate, on a's card or one a replaced. */
export function soulDraft(a: Approval): SoulDraft | undefined {
  return a.kind === "teammate.soul" ? drafts.get(draftKey(a)) : undefined
}

export function keepSoulDraft(a: Approval, draft: SoulDraft) {
  drafts.set(draftKey(a), draft)
}

export function dropSoulDraft(a: Approval) {
  drafts.delete(draftKey(a))
}

/**
 * The earlier proposal a's draft began from, if it came from a card a newer proposal replaced:
 * a is that newer proposal.
 */
export function carriedFrom(a: Approval, d = soulDraft(a)) {
  if (!d) return undefined
  return d.approvalId === a.id ? d.carried : d.base
}
