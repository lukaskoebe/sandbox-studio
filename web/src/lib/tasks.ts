import type { components } from "@/lib/api/schema.gen"

export type Task = components["schemas"]["Task"]
export type TaskInput = components["schemas"]["TaskInput"]
export type Beat = components["schemas"]["Beat"]
export type Heartbeat = components["schemas"]["Heartbeat"]

/** The schedule a teammate starts with when its check-ins are turned on. */
export const defaultHeartbeat: Heartbeat = {
  everyHours: 4,
  fromHour: 9,
  toHour: 18,
}

export const taskStatusLabels: Record<Task["status"], string> = {
  open: "Open",
  in_progress: "In progress",
  done: "Done",
}

/** Task details are markdown, at most 8 KiB, as the server enforces. */
export const maxTaskDetailsBytes = 8 << 10

/** A local hour as the schedule words it: 9 is "09:00", and the window may end at 24:00. */
export function hourLabel(hour: number) {
  return `${String(hour).padStart(2, "0")}:00`
}

/**
 * A check-in schedule as a sentence, such as "Every 4 hours, 09:00 to 18:00 local time". With
 * around, the start is "around 09:00": a teammate's check-ins start the same few minutes past
 * the hour every day (up to 20), so that teammates don't all start at once.
 */
export function heartbeatSentence(h: Heartbeat, around = false) {
  const every = h.everyHours === 1 ? "hour" : "hours"
  return `Every ${h.everyHours} ${every}, ${around ? "from around " : ""}${hourLabel(h.fromHour)} to ${hourLabel(h.toHour)} local time`
}

/** A logged check-in as the activity list words it. */
export function beatLabel(b: Beat) {
  switch (b.outcome) {
    case "started":
      return b.quiet ? "Checked in, quiet" : "Checked in"
    case "queued":
      return "Queued the check-in behind the turn in its thread"
    case "skipped":
      return `Skipped a check-in: ${b.reason}`
  }
}

export type TaskSchedule = components["schemas"]["TaskSchedule"]
export type TaskRun = components["schemas"]["TaskRun"]
export type Weekday = NonNullable<TaskSchedule["days"]>[number]

/** The weekdays in the order the week shows them, with their short names. */
export const weekdays: [Weekday, string][] = [
  ["mon", "Mon"],
  ["tue", "Tue"],
  ["wed", "Wed"],
  ["thu", "Thu"],
  ["fri", "Fri"],
  ["sat", "Sat"],
  ["sun", "Sun"],
]

/** A day and time as a run's chat names it, such as "Fri 24 Oct 14:00", in local time. */
export function runTime(at: string | Date) {
  const d = typeof at === "string" ? new Date(at) : at
  const day = d.toLocaleDateString("en-GB", {
    weekday: "short",
    day: "numeric",
    month: "short",
  })
  const time = d.toLocaleTimeString("en-GB", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  })
  return `${day.replace(",", "")} ${time}`
}

/** The days of a schedule as words: "weekday", "day", "weekend day" or "Mon, Wed and Fri". */
function daysLabel(days: Weekday[]) {
  const set = new Set(days)
  const has = (list: Weekday[]) =>
    list.length === set.size && list.every((d) => set.has(d))
  if (set.size === 7) return "day"
  if (has(["mon", "tue", "wed", "thu", "fri"])) return "weekday"
  if (has(["sat", "sun"])) return "weekend day"
  const names = weekdays.filter(([d]) => set.has(d)).map(([, name]) => name)
  return names.length === 1
    ? names[0]
    : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`
}

/**
 * A task's schedule as a sentence: "Every weekday at 09:00", "Once, Fri 24 Oct at 14:00",
 * "Every 4 hours, 08:00–20:00". With around, a repeating schedule's times are approximate,
 * "Every weekday around 09:00": its runs start the same few minutes off every time (up to 10
 * early for days, 20 late for hours), so that tasks set to a round hour don't all start at once.
 */
export function scheduleSentence(s: TaskSchedule, around = false) {
  switch (s.repeat) {
    case "once":
      return `Once, ${dayLabel(s.date ?? "")} at ${s.time}`
    case "days":
      return `Every ${daysLabel(s.days ?? [])} ${around ? "around" : "at"} ${s.time}`
    case "hours": {
      const every = s.everyHours === 1 ? "hour" : `${s.everyHours} hours`
      return `Every ${every}, ${hourLabel(s.fromHour ?? 0)}–${hourLabel(s.toHour ?? 24)}${around ? ", a few minutes past the hour" : ""}`
    }
    case "cron": {
      // A schedule file's cron line, in the words Studio reads it in.
      const text = s.text || `at the times of ${s.cron}`
      return text.charAt(0).toUpperCase() + text.slice(1)
    }
  }
}

/** A day, YYYY-MM-DD, as a schedule words it: "Fri 30 Oct". */
export function dayLabel(day: string) {
  const at = new Date(`${day}T12:00`)
  return Number.isNaN(at.getTime())
    ? day
    : runTime(at).split(" ").slice(0, 3).join(" ")
}

/**
 * How a repeating schedule ends, after its sentence: ", until Fri 30 Oct", ", 3 of 5 runs"
 * (with runs, the runs it made), or nothing for one that doesn't.
 */
export function scheduleEnd(s: TaskSchedule, runs?: number) {
  const parts = []
  if (s.until) parts.push(`until ${dayLabel(s.until)}`)
  if (s.runs)
    parts.push(
      runs === undefined
        ? `${s.runs} ${s.runs === 1 ? "run" : "runs"}`
        : `${runs} of ${s.runs} runs`
    )
  return parts.map((p) => `, ${p}`).join("")
}

/** A logged run as the activity list words it, after the task's title. */
export function runLabel(r: TaskRun, title: string) {
  switch (r.outcome) {
    case "started":
      return r.quiet ? `Ran “${title}”, quiet` : `Ran “${title}”`
    case "done":
      return `Ran “${title}”, done`
    case "queued":
      return `Queued the run of “${title}” behind the turn in its thread`
    case "skipped":
      return `Skipped the run of “${title}”: ${r.reason}`
    case "missed":
      return `Missed the run of “${title}”${r.dueAt ? ` at ${runTime(r.dueAt)}` : ""}: ${r.reason}`
  }
}
