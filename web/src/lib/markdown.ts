// Markdown as blocks: what components/chat/markdown.tsx renders. GitHub's flavour, by hand and
// without a page or React, so that agent text never becomes HTML and the parser can be tested
// on its own. The inline marks are the renderer's.

export type Align = "left" | "center" | "right" | undefined

export const alertKinds = [
  "note",
  "tip",
  "important",
  "warning",
  "caution",
] as const
export type AlertKind = (typeof alertKinds)[number]

/** One item of a list: its content is markdown of its own, a nested list included. */
export type ListItem = { checked?: boolean; text: string }

export type Block =
  | { kind: "code"; lang: string; text: string }
  | { kind: "heading"; level: number; text: string }
  | {
      kind: "list"
      ordered: boolean
      start: number
      /** Its items are apart: a blank line stands between them. */
      loose: boolean
      items: ListItem[]
    }
  | { kind: "quote"; text: string }
  | { kind: "alert"; alert: AlertKind; text: string }
  | { kind: "details"; open: boolean; summary: string; text: string }
  | { kind: "rule" }
  | { kind: "table"; align: Align[]; head: string[]; rows: string[][] }
  | { kind: "para"; text: string }

/** What a text's reference links and footnotes stand for, collected before it is parsed. */
export type Definitions = {
  links: Map<string, { href: string; title?: string }>
  notes: Map<string, string>
}

/**
 * How a text is read. A chat keeps its writer's line breaks, and what it hides from the reader
 * is nothing; a file is read as GitHub shows a file: lines flow together, a line under a text
 * makes it a heading, four spaces make code, and comments are left out.
 */
export type Reading = { file?: boolean }

/** Quotes and lists nested past this show as text. */
export const maxDepth = 12

const listMarker = /^( {0,3})([-*+]|(\d{1,9})[.)])([ \t]+(?=\S)|\s*$)/
const rule = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/
const fenceStart = /^ {0,3}(`{3,}(?=[^`]*$)|~{3,})\s*([^\s`{]*)/
const headingLine = /^ {0,3}(#{1,6})(?:\s+(.*?))?(?:\s+#+)?\s*$/
const quoteLine = /^ {0,3}>/
const detailsStart = /^ {0,3}<details(\s+open(?:="[^"]*")?)?\s*>/i
const alertLine = /^\[!(note|tip|important|warning|caution)\]\s*$/i

// A table's delimiter row, as in GitHub's markdown: |---|:---:|, with at least one pipe.
const delimiterRow = /^\s{0,3}\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/

/** Whether lines[i] starts a table: a row with pipes over a delimiter row of as many cells. */
function tableAt(lines: string[], i: number) {
  if (i + 1 >= lines.length) return false
  const next = lines[i + 1]
  return (
    lines[i].includes("|") &&
    next.includes("|") &&
    delimiterRow.test(next) &&
    cells(lines[i]).length === cells(next).length
  )
}

/**
 * A table row's cells. \| is a pipe in a cell, and so is one inside a code span, which agents
 * write for shell pipes; the outer pipes are optional.
 */
function cells(line: string, codeSpans = true): string[] {
  let s = line.trim()
  if (s.startsWith("|")) s = s.slice(1)
  if (s.endsWith("|") && !s.endsWith("\\|")) s = s.slice(0, -1)
  const out: string[] = []
  let cell = ""
  let ticks = 0 // the length of the open code span's backtick run
  for (let j = 0; j < s.length; j++) {
    const c = s[j]
    if (c === "\\" && s[j + 1] === "|") {
      cell += "|"
      j++
    } else if (c === "`" && codeSpans) {
      let n = 1
      while (s[j + n] === "`") n++
      if (ticks === 0) ticks = n
      else if (ticks === n) ticks = 0
      cell += "`".repeat(n)
      j += n - 1
    } else if (c === "|" && ticks === 0) {
      out.push(cell.trim())
      cell = ""
    } else cell += c
  }
  out.push(cell.trim())
  // A backtick that never closes isn't a code span: split at every pipe instead.
  return ticks && codeSpans ? cells(line, false) : out
}

function alignOf(delimiter: string): Align {
  const left = delimiter.startsWith(":")
  const right = delimiter.endsWith(":")
  return left && right ? "center" : right ? "right" : left ? "left" : undefined
}

/** How far a line is indented, a tab reaching the next multiple of four. */
function indentOf(line: string) {
  let n = 0
  for (const c of line) {
    if (c === " ") n++
    else if (c === "\t") n += 4 - (n % 4)
    else break
  }
  return n
}

/** The line without up to n columns of its indent. */
function dedent(line: string, n: number) {
  let col = 0
  let i = 0
  while (i < line.length && col < n) {
    if (line[i] === " ") col++
    else if (line[i] === "\t") col += 4 - (col % 4)
    else break
    i++
  }
  return " ".repeat(Math.max(0, col - n)) + line.slice(i)
}

/** Whether a line starts a block of its own, which ends the paragraph above it. */
function startsBlock(lines: string[], i: number) {
  const line = lines[i]
  return (
    fenceStart.test(line) ||
    /^ {0,3}#{1,6}(\s|$)/.test(line) ||
    quoteLine.test(line) ||
    rule.test(line) ||
    /^ {0,3}(?:[-*+]|\d{1,9}[.)])\s+\S/.test(line) ||
    detailsStart.test(line) ||
    tableAt(lines, i)
  )
}

export function splitLines(text: string) {
  return text.replace(/\r\n?/g, "\n").split("\n")
}

const linkDefinition =
  /^ {0,3}\[(?!\^)([^\]\n]{1,200})\]:\s+(?:<([^>\n]*)>|(\S+))(?:\s+(?:"([^"\n]*)"|'([^'\n]*)'|\(([^)\n]*)\)))?\s*$/
const noteDefinition = /^ {0,3}\[\^([^\]\s]{1,100})\]:\s?(.*)$/

/** A reference's name: its case and spacing don't matter. */
export function refName(s: string) {
  return s.trim().replace(/\s+/g, " ").toLowerCase()
}

/**
 * Takes a text's front matter, comments, link definitions and footnotes out of its flow. What
 * stands in a code block stays. In a chat only the definitions go, and only those the text
 * refers to, so nothing an agent wrote disappears without a trace.
 */
export function readDefinitions(
  text: string,
  { file }: Reading = {}
): { front?: string; text: string; defs: Definitions } {
  const defs: Definitions = { links: new Map(), notes: new Map() }
  let src = text.replace(/\r\n?/g, "\n")
  let front: string | undefined
  if (file) {
    const m = /^---[ \t]*\n([\s\S]*?)\n(?:---|\.\.\.)[ \t]*(?:\n|$)/.exec(src)
    if (m && /^[\w-]+\s*:/m.test(m[1])) {
      front = m[1]
      src = src.slice(m[0].length)
    }
  }
  const mayDefine = /^ {0,3}\[[^\]\n]+\]:/m.test(src)
  const mayComment = file && src.includes("<!--")
  if (!mayDefine && !mayComment) return { front, text: src, defs }

  // How often each name stands in brackets: its definition is one of them.
  const named = new Map<string, number>()
  for (const m of src.matchAll(/\[([^[\]\n]{1,200})\]/g)) {
    const name = refName(m[1])
    named.set(name, (named.get(name) ?? 0) + 1)
  }
  const referred = (name: string) => file || (named.get(name) ?? 0) > 1

  const lines = src.split("\n")
  const out: string[] = []
  let fence = ""
  let lastOpen = 0 // from here on no line ends a comment
  for (let i = 0; i < lines.length; i++) {
    let line = lines[i]
    // A fence may stand in a list or a quote, further in than a block's own.
    const f = /^[\s>]*(`{3,}|~{3,})/.exec(line)
    if (fence) {
      if (f && f[1].startsWith(fence)) fence = ""
      out.push(line)
      continue
    }
    if (f) {
      fence = f[1]
      out.push(line)
      continue
    }
    if (mayComment && line.includes("<!--")) {
      const before = line
      line = withoutComments(line)
      const open = openComment(line)
      if (open >= 0) {
        // It goes on over the next lines; one that never closes is no comment.
        let end = Math.max(i + 1, lastOpen)
        while (end < lines.length && !lines[end].includes("-->")) end++
        if (end === lines.length) lastOpen = end
        if (end < lines.length) {
          const rest = lines[end].slice(lines[end].indexOf("-->") + 3)
          line = line.slice(0, open)
          i = end
          // What follows the comment is read as a line of its own.
          if (rest.trim()) lines.splice(i + 1, 0, rest)
        }
      }
      if (line !== before && !line.trim()) {
        // A comment alone on its lines leaves no gap behind, and no paragraph joined.
        if (out.length && out.at(-1)?.trim()) out.push("")
        continue
      }
    }
    const note = noteDefinition.exec(line)
    if (note && referred(refName(`^${note[1]}`))) {
      const body = [note[2]]
      while (i + 1 < lines.length) {
        const next = lines[i + 1]
        if (next.trim() && indentOf(next) >= 2) body.push(dedent(next, 4))
        else if (
          !next.trim() &&
          lines[i + 2]?.trim() &&
          indentOf(lines[i + 2]) >= 2
        )
          body.push("")
        else break
        i++
      }
      const name = refName(note[1])
      if (!defs.notes.has(name)) defs.notes.set(name, body.join("\n"))
      continue
    }
    const link = linkDefinition.exec(line)
    if (link && referred(refName(link[1]))) {
      const name = refName(link[1])
      if (!defs.links.has(name))
        defs.links.set(name, {
          href: link[2] ?? link[3] ?? "",
          title: link[4] ?? link[5] ?? link[6],
        })
      continue
    }
    out.push(line)
  }
  return { front, text: out.join("\n"), defs }
}

function countOf(text: string, part: string) {
  let n = 0
  for (let at = text.indexOf(part); at >= 0; at = text.indexOf(part, at + 1))
    n++
  return n
}

/** The line without the comments that end on it; one in a code span is code. */
function withoutComments(line: string) {
  return line.replace(/(`+)(?:[^`]|(?!\1)`)*?\1|<!--.*?-->/g, (m) =>
    m.startsWith("`") ? m : ""
  )
}

/** Where a comment starts that doesn't end on its line, or -1. */
function openComment(line: string) {
  const at = line.lastIndexOf("<!--")
  if (at < 0) return -1
  // An odd number of backticks before it: it stands in a code span.
  return countOf(line.slice(0, at), "`") % 2 ? -1 : at
}

/** The blocks of a text whose definitions are out of its flow (readDefinitions). */
export function parseBlocks(text: string, { file }: Reading = {}): Block[] {
  const lines = splitLines(text)
  const out: Block[] = []
  let unclosed = 0 // each <details> nothing closes was looked for to the end
  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    if (!line.trim()) {
      i++
      continue
    }
    if (file && indentOf(line) >= 4) {
      const body: string[] = []
      while (i < lines.length && (!lines[i].trim() || indentOf(lines[i]) >= 4))
        body.push(dedent(lines[i++], 4))
      while (body.length && !body.at(-1)?.trim()) body.pop()
      out.push({ kind: "code", lang: "", text: body.join("\n") })
      continue
    }
    const fence = fenceStart.exec(line)
    if (fence) {
      const indent = indentOf(line)
      const body: string[] = []
      const closes = new RegExp(`^\\s*${fence[1][0]}{${fence[1].length},}\\s*$`)
      i++
      while (i < lines.length && !closes.test(lines[i]))
        body.push(dedent(lines[i++], indent))
      i++
      out.push({ kind: "code", lang: fence[2], text: body.join("\n") })
      continue
    }
    const heading = headingLine.exec(line)
    if (heading) {
      out.push({
        kind: "heading",
        level: heading[1].length,
        text: heading[2] ?? "",
      })
      i++
      continue
    }
    if (rule.test(line)) {
      out.push({ kind: "rule" })
      i++
      continue
    }
    if (quoteLine.test(line)) {
      const body: string[] = []
      while (
        i < lines.length &&
        (quoteLine.test(lines[i]) ||
          (file &&
            lines[i].trim() &&
            body.at(-1)?.trim() &&
            !startsBlock(lines, i)))
      )
        body.push(lines[i++].replace(/^ {0,3}> ?/, ""))
      const alert = alertLine.exec(body[0] ?? "")
      const rest = body.slice(1).join("\n")
      out.push(
        alert && rest.trim()
          ? {
              kind: "alert",
              alert: alert[1].toLowerCase() as AlertKind,
              text: rest,
            }
          : { kind: "quote", text: body.join("\n") }
      )
      continue
    }
    const details = detailsStart.exec(line)
    if (details && unclosed < 20) {
      const block = detailsAt(lines, i, details)
      if (!block) unclosed++
      if (block) {
        out.push(block.block)
        // What stands after its closing tag is a line of its own.
        i = block.next
        if (block.rest.trim()) lines[--i] = block.rest
        continue
      }
    }
    if (tableAt(lines, i)) {
      const head = cells(line)
      const align = cells(lines[i + 1]).map(alignOf)
      const rows: string[][] = []
      i += 2
      while (i < lines.length && lines[i].trim() && lines[i].includes("|")) {
        const row = cells(lines[i++])
        rows.push(head.map((_, j) => row[j] ?? ""))
      }
      out.push({ kind: "table", align, head, rows })
      continue
    }
    if (listMarker.test(line)) {
      const { list, next } = listAt(lines, i, !!file)
      out.push(list)
      i = next
      continue
    }
    const body = [line]
    i++
    let level = 0
    while (i < lines.length && lines[i].trim()) {
      const under = file && /^ {0,3}(=+|-+)[ \t]*$/.exec(lines[i])
      if (under) {
        level = under[1][0] === "=" ? 1 : 2
        i++
        break
      }
      if (startsBlock(lines, i)) break
      body.push(lines[i++])
    }
    out.push(
      level
        ? { kind: "heading", level, text: body.map((l) => l.trim()).join(" ") }
        : { kind: "para", text: body.join("\n") }
    )
  }
  return out
}

/** The <details> that starts at lines[i], or undefined when none of its lines closes it. */
function detailsAt(lines: string[], i: number, start: RegExpExecArray) {
  let depth = 0
  for (let end = i; end < lines.length; end++) {
    for (const tag of lines[end].matchAll(/<(\/?)details\b[^>]*>/gi)) {
      depth += tag[1] ? -1 : 1
      if (depth > 0) continue
      const after = tag.index + tag[0].length
      const first = lines[i].slice(start[0].length)
      const body =
        end === i
          ? lines[i].slice(start[0].length, tag.index)
          : [
              first,
              ...lines.slice(i + 1, end),
              lines[end].slice(0, tag.index),
            ].join("\n")
      const summary = /^\s*<summary>([\s\S]*?)<\/summary>/i.exec(body)
      return {
        block: {
          kind: "details",
          open: !!start[1],
          summary: summary ? summary[1].trim() : "",
          text: summary ? body.slice(summary[0].length) : body,
        } satisfies Block,
        next: end + 1,
        rest: lines[end].slice(after),
      }
    }
  }
  return undefined
}

/**
 * The list that starts at lines[i]. An item holds the lines indented under it; agents often
 * indent by two spaces where a number needs three, so its first indented line says how far.
 */
function listAt(lines: string[], i: number, file: boolean) {
  const first = listMarker.exec(lines[i])
  const ordered = first?.[3] !== undefined
  const items: ListItem[] = []
  let loose = false
  let gap = false // the line above is blank
  let body: string[] = []
  let width = 0 // the column the item's text starts at
  let base = 0 // the column its marker stands at
  let cut = 0 // how much indent its lines lose, once one says
  const close = () => {
    while (body.length && !body.at(-1)?.trim()) body.pop()
    const task = /^\[([ xX])\](?:\s+(?=\S)|\s*$)/.exec(body[0] ?? "")
    if (task) body[0] = body[0].slice(task[0].length)
    // A box with nothing beside it is text, as GitHub reads it.
    if (task && !body[0])
      items.push({ text: [task[0].trim(), ...body.slice(1)].join("\n") })
    else
      items.push({
        ...(task ? { checked: task[1] !== " " } : {}),
        text: body.join("\n"),
      })
  }
  let at = i
  for (; at < lines.length; at++) {
    const line = lines[at]
    if (!line.trim()) {
      if (at === i) break
      gap = true
      body.push("")
      continue
    }
    const indent = indentOf(line)
    const inside = at > i && indent >= Math.min(width, base + 2)
    if (inside) {
      if (!cut) cut = Math.min(width, indent)
      // A blank line between an item's own paragraphs sets the list apart as well.
      if (gap && indent < cut + 2 && !listMarker.test(dedent(line, cut)))
        loose = true
      body.push(dedent(line, cut))
      gap = false
      continue
    }
    const m = rule.test(line) ? null : listMarker.exec(line)
    if (m && (m[3] !== undefined) === ordered) {
      if (at > i) {
        close()
        if (gap) loose = true
      }
      base = m[1].length
      const marker = base + m[2].length
      // Text further than four spaces from its marker is code, which starts one space in.
      const spaces =
        m[4].length > 4 || m[4].includes("\t") ? 1 : Math.max(1, m[4].length)
      width = marker + spaces
      cut = 0
      body = [line.slice(marker + spaces).replace(/^\t+/, "")]
      gap = false
      continue
    }
    if (file && !gap && body.at(-1)?.trim() && !startsBlock(lines, at)) {
      body.push(line.trimStart())
      continue
    }
    break
  }
  close()
  return {
    list: {
      kind: "list",
      ordered,
      start: ordered ? Number(first?.[3]) : 1,
      loose: loose && items.length > 0,
      items,
    } satisfies Block,
    next: at,
  }
}

/** A heading's anchor, as GitHub makes it: `#getting-started` for "Getting started". */
export function slugOf(heading: string) {
  return plainText(heading)
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N}\p{Pc} -]/gu, "")
    .replace(/ /g, "-")
}

/** An inline text without its marks. */
export function plainText(text: string) {
  return text
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/<\/?[a-z][^>]*>/gi, "")
    .replace(/(\*\*|__|~~|`+)/g, "")
    .replace(/(^|[^\w*])[*_](\S(?:.*?\S)?)[*_](?![\w*])/g, "$1$2")
    .replace(/\\([!-/:-@[-`{-~])/g, "$1")
    .trim()
}
