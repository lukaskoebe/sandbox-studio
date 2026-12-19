/**
 * How long a paired device's copies of Studio can be read without a connection
 * (docs/design/remote-access.md, "Offline on a device").
 */

/** Whose copies these are, and when Studio last answered. */
export type Kept = {
  /** The paired device they belong to: pairing again makes another one. */
  device: string
  deviceName: string
  /** How many days after the last contact they can be read, as the host says; 0 keeps none. */
  days: number
  /** When Studio last answered this device, by the device's clock. */
  contact: number
  /** The latest time this browser's clock has shown. */
  clock: number
}

export const dayMs = 86_400_000

/** A clock set right by the network moves back by less than this. */
const clockSlack = 10 * 60_000

/**
 * Whether the copies can be read at now. A clock that went back can't say how long ago the last
 * contact was, so then they can't: setting the phone's clock back doesn't keep them alive.
 */
export function readable(kept: Kept, now: number): boolean {
  if (!(kept.days > 0)) return false
  if (now < Math.max(kept.clock, kept.contact) - clockSlack) return false
  return now - kept.contact <= kept.days * dayMs
}

/** The days an /api/auth/status answer allows; 0 for one that says nothing, as from before it did. */
export function daysOf(status: unknown): number {
  const d = (status as { offlineDays?: unknown } | null)?.offlineDays
  return typeof d === "number" && Number.isInteger(d) && d > 0 && d <= 7 ? d : 0
}
