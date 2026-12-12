import {
  createContext,
  memo,
  useContext,
  useDeferredValue,
  useMemo,
  type ReactNode,
} from "react"
import { BroadcastIcon, FileMdIcon } from "@phosphor-icons/react"
import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { StudioLink } from "@/components/chat/studio-link"
import { $api } from "@/lib/api/client"
import { openPreviewTab, parseSandboxLocalLink } from "@/lib/previews"
import { cn } from "@/lib/utils"

/**
 * The sandbox whose servers a chat's links to localhost point at. Inside it they open as
 * Studio previews, or stay plain text while previews are off; elsewhere they stay as written.
 */
export const PreviewSandbox = createContext<{
  env: string
  sandboxId: string
  enabled: boolean
} | null>(null)

/**
 * Opens a file of the chat's computer where the chat is: the teammate page's computer shows
 * it in Files. The path is relative to /workspace, or absolute outside it. Without it, a
 * mention or a file the agent names links to the sandbox's page.
 */
export const OpenWorkspaceFile = createContext<((path: string) => void) | null>(
  null
)

/**
 * Renders [[slug]] and [[slug|text]] links, as memory pages write them. Without it they stay
 * as written.
 */
export const WikiLinks = createContext<
  ((target: string, label: string) => ReactNode) | null
>(null)

/**
 * Opens the relative links of a file of a repository, such as a report's [notes](../notes.md),
 * where the file is shown: href as written, title its "title" if it has one. It returns null
 * for a link it leaves as other links are. Without it, they are.
 */
export const RelativeLinks = createContext<
  ((href: string, label: ReactNode, title?: string) => ReactNode | null) | null
>(null)

/**
 * Shows the pictures a message writes as ![what it shows](src), src as written. It returns null
 * for one it doesn't show, which then stays a link when src is a web address and as written
 * otherwise, as every picture does without it.
 */
export const Pictures = createContext<
  ((src: string, alt: string) => ReactNode) | null
>(null)

/**
 * A small markdown renderer for agent messages: headings, paragraphs, lists, quotes, code
 * blocks, tables, rules, and inline code, bold, italics, links and pictures. It builds React elements and
 * never HTML, so agent text can't inject markup. Anything it doesn't know stays plain text.
 * Links to localhost:<port> open the sandbox's preview inside a PreviewSandbox, the
 * Markdown files it names, such as `docs/plan.md`, open in its Files, and `studio:` links
 * become chips inside StudioLinks (studio-link.tsx).
 *
 * A chat renders again on every event its stream sends, so a message parses only when its own
 * text changes, and the message being written parses behind what the user does, a frame late
 * when it must. The contexts above reach the links and pictures without a parse.
 */
export const Markdown = memo(function MarkdownText({
  text,
  className,
}: {
  text: string
  className?: string
}) {
  const shown = useDeferredValue(text)
  const parsed = useMemo(() => blocks(shown), [shown])
  return (
    <div className={cn("grid min-w-0 gap-2 text-xs/relaxed", className)}>
      {parsed}
    </div>
  )
})

type Block =
  | { kind: "code"; lang: string; text: string }
  | { kind: "heading"; level: number; text: string }
  | { kind: "list"; ordered: boolean; start: number; items: string[] }
  | { kind: "quote"; text: string }
  | { kind: "rule" }
  | { kind: "table"; align: Align[]; head: string[]; rows: string[][] }
  | { kind: "para"; text: string }

type Align = "left" | "center" | "right" | undefined

/** A match's groups; a group that did not take part is undefined. */
type Groups = (string | undefined)[] & { index: number }

const listItem = /^\s{0,3}(?:([-*+])|(\d{1,9})[.)])\s+(.*)$/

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

function parse(text: string): Block[] {
  const lines = text.replace(/\r\n?/g, "\n").split("\n")
  const out: Block[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    const fence = /^\s{0,3}(```+|~~~+)\s*([\w+-]*)/.exec(line)
    if (fence) {
      const body: string[] = []
      i++
      while (i < lines.length && !lines[i].trimStart().startsWith(fence[1]))
        body.push(lines[i++])
      i++
      out.push({ kind: "code", lang: fence[2], text: body.join("\n") })
      continue
    }
    if (!line.trim()) {
      i++
      continue
    }
    const heading = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line)
    if (heading) {
      out.push({ kind: "heading", level: heading[1].length, text: heading[2] })
      i++
      continue
    }
    if (/^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(line)) {
      out.push({ kind: "rule" })
      i++
      continue
    }
    if (/^\s{0,3}>/.test(line)) {
      const body: string[] = []
      while (i < lines.length && /^\s{0,3}>/.test(lines[i]))
        body.push(lines[i++].replace(/^\s{0,3}>\s?/, ""))
      out.push({ kind: "quote", text: body.join("\n") })
      continue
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
    const first: Groups | null = listItem.exec(line)
    if (first) {
      const ordered = first[2] !== undefined
      const items: string[] = []
      while (i < lines.length) {
        const m: Groups | null = listItem.exec(lines[i])
        if (m && (m[2] !== undefined) === ordered) {
          items.push(m[3] ?? "")
        } else if (/^\s{2,}\S/.test(lines[i]) && items.length) {
          // A continuation line belongs to the item above.
          items[items.length - 1] += "\n" + lines[i].trim()
        } else break
        i++
      }
      out.push({
        kind: "list",
        ordered,
        start: ordered ? Number(first[2]) : 1,
        items,
      })
      continue
    }
    const body: string[] = []
    while (
      i < lines.length &&
      lines[i].trim() &&
      !/^\s{0,3}(```|~~~|#{1,6}\s|>)/.test(lines[i]) &&
      !listItem.test(lines[i]) &&
      !tableAt(lines, i)
    )
      body.push(lines[i++])
    out.push({ kind: "para", text: body.join("\n") })
  }
  return out
}

function blocks(text: string): ReactNode[] {
  return parse(text).map((b, i) => {
    switch (b.kind) {
      case "code":
        return <CodeBlock key={i} text={b.text} />
      case "heading":
        return (
          <p
            key={i}
            className={cn(
              "font-semibold",
              b.level <= 2 ? "mt-1 text-sm" : "text-xs"
            )}
          >
            {inline(b.text)}
          </p>
        )
      case "list": {
        const items = b.items.map((it, j) => (
          <li key={j} className="pl-0.5">
            {inline(it)}
          </li>
        ))
        return b.ordered ? (
          <ol key={i} start={b.start} className="list-decimal space-y-1 pl-5">
            {items}
          </ol>
        ) : (
          <ul key={i} className="list-disc space-y-1 pl-5">
            {items}
          </ul>
        )
      }
      case "quote":
        return (
          <blockquote key={i} className="border-l-2 pl-3 text-muted-foreground">
            {blocks(b.text)}
          </blockquote>
        )
      case "rule":
        return <hr key={i} className="border-border" />
      case "table":
        return <Table key={i} {...b} />
      case "para":
        return (
          <p key={i} className="whitespace-pre-wrap">
            {inline(b.text)}
          </p>
        )
    }
  })
}

/** A table that scrolls sideways rather than widening the chat. */
function Table({
  align,
  head,
  rows,
}: {
  align: Align[]
  head: string[]
  rows: string[][]
}) {
  const cell = "max-w-80 px-2.5 py-1.5 align-top"
  return (
    <div className="max-w-full overflow-x-auto rounded-md border">
      <table className="min-w-full border-collapse">
        <thead className="bg-muted/60">
          <tr className="border-b">
            {head.map((h, j) => (
              <th
                key={j}
                className={cn(cell, "text-left font-medium")}
                style={{ textAlign: align[j] }}
              >
                {inline(h)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, r) => (
            <tr key={r} className="border-b last:border-b-0">
              {row.map((c, j) => (
                <td key={j} className={cell} style={{ textAlign: align[j] }}>
                  {inline(c)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/** Preformatted text that scrolls sideways rather than widening the chat. */
export function CodeBlock({
  text,
  className,
}: {
  text: string
  className?: string
}) {
  return (
    <pre
      className={cn(
        "max-w-full overflow-x-auto rounded-md bg-muted px-2.5 py-2 font-mono text-caption leading-relaxed",
        className
      )}
    >
      <code>{text}</code>
    </pre>
  )
}

// Inline code first, so markup inside backticks stays literal. A link to localhost comes before
// other URLs, so http://localhost:5173 is one. A picture, last, is found as the chat service
// finds it (internal/chat/images.go): ![alt](src), ![alt](<src with spaces>), either with a
// "title"; its ! comes before the [ a link would start at. A Markdown file's path, such as
// docs/plan.md, is last: one in a URL or a word is part of those. What a span holds is capped, at
// 1000 characters for code and 500 for the rest, so that an opener nothing closes looks only
// that far ahead: unbounded, each scanned to the paragraph's end, quadratic in its length.
// A longer span shows its markers as written.
const inlinePattern =
  /(`+)([\s\S]{0,1000}?[^`])\1(?!`)|\*\*([\s\S]{1,500}?)\*\*|__([\s\S]{1,500}?)__|(?<![\w*])\*(?!\s)([\s\S]{1,500}?)(?<!\s)\*(?!\w)|(?<!\w)_(?!\s)([\s\S]{1,500}?)(?<!\s)_(?!\w)|\[([^\]]{1,500})\]\(([^)\s]+)(?:\s+"[^"\n]{0,300}")?\)|(?<![\w./@:-])((?:https?:\/\/)?(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):\d{1,5}(?:\/(?:[^\s<>()]*[^\s<>().,;:!?'"])?)?)(?![\w:])|(https?:\/\/[^\s<>()]+[^\s<>().,;:!?'"])|\[\[([^[\]|\n]{1,128})(?:\|([^[\]\n]{1,200}))?\]\]|!\[([^\]\n]{0,500})\]\((?:<([^>\n]+)>|([^)\s]+))(?:\s+"[^"\n]*")?\)|(?<![\w./~@:%+-])((?:~\/|\.{1,2}\/|\/)?(?:[\w@%+-][\w.@%+-]*\/)*[\w@%+-][\w.@%+-]*\.(?:[mM][dD]x?|markdown))(?!\.?[\w/-])/

// Longer text stays plain: even linear, the pattern takes a while over it, and a paragraph that
// long is a pasted log or file rather than prose.
const inlineMax = 32 * 1024

function inline(text: string): ReactNode[] {
  if (text.length > inlineMax) return [text]
  const out: ReactNode[] = []
  let rest = text
  let key = 0
  while (rest) {
    const m: Groups | null = inlinePattern.exec(rest)
    if (!m) {
      out.push(rest)
      break
    }
    if (m.index > 0) out.push(rest.slice(0, m.index))
    const k = key++
    if (m[2] !== undefined) {
      const code = (
        <code
          key={k}
          className="rounded bg-muted px-1 py-px font-mono text-caption"
        >
          {m[2].trim() || m[2]}
        </code>
      )
      const local = parseSandboxLocalLink(m[2])
      const file = local ? undefined : markdownFile(m[2])
      out.push(
        local ? (
          <PreviewLink key={k} {...local}>
            {code}
          </PreviewLink>
        ) : file ? (
          <FileLink key={k} path={file}>
            {code}
          </FileLink>
        ) : (
          code
        )
      )
    } else if (m[3] !== undefined || m[4] !== undefined) {
      out.push(<strong key={k}>{inline(m[3] ?? m[4] ?? "")}</strong>)
    } else if (m[5] !== undefined || m[6] !== undefined) {
      out.push(<em key={k}>{inline(m[5] ?? m[6] ?? "")}</em>)
    } else if (m[7] !== undefined && /^studio:/i.test(m[8] ?? "")) {
      out.push(
        <StudioLink key={k} href={m[8] ?? ""}>
          {inline(m[7])}
        </StudioLink>
      )
    } else if (m[7] !== undefined) {
      const local = parseSandboxLocalLink(m[8] ?? "")
      const file = local ? undefined : markdownFile(m[8] ?? "")
      const label = inline(m[7])
      const title = /\s+"([^"\n]*)"\)$/.exec(m[0] ?? "")?.[1]
      out.push(
        <RelativeLink key={k} href={m[8] ?? ""} label={label} title={title}>
          {local ? (
            <PreviewLink {...local} href={m[8]}>
              {label}
            </PreviewLink>
          ) : file ? (
            <FileLink path={file}>{label}</FileLink>
          ) : (
            <SafeLink href={m[8] ?? ""}>{label}</SafeLink>
          )}
        </RelativeLink>
      )
    } else if (m[9] !== undefined) {
      const local = parseSandboxLocalLink(m[9])
      out.push(
        local ? (
          <PreviewLink key={k} {...local} href={m[9]}>
            {m[9]}
          </PreviewLink>
        ) : (
          m[9]
        )
      )
    } else if (m[10] !== undefined) {
      out.push(
        <SafeLink key={k} href={m[10]}>
          {m[10]}
        </SafeLink>
      )
    } else if (m[16] !== undefined) {
      const file = markdownFile(m[16])
      out.push(
        file ? (
          <FileLink key={k} path={file}>
            {m[16]}
          </FileLink>
        ) : (
          m[16]
        )
      )
    } else if (m[13] !== undefined) {
      out.push(
        <Picture
          key={k}
          src={(m[14] ?? "") + (m[15] ?? "")}
          alt={m[13]}
          raw={m[0] ?? ""}
        />
      )
    } else {
      out.push(
        <WikiLink
          key={k}
          target={(m[11] ?? "").trim()}
          label={(m[12] ?? m[11] ?? "").trim()}
          raw={m[0] ?? ""}
        />
      )
    }
    rest = rest.slice(m.index + (m[0] ?? "").length)
  }
  return out
}

/** A link as RelativeLinks opens it, or else as children render it. */
function RelativeLink({
  href,
  label,
  title,
  children,
}: {
  href: string
  label: ReactNode
  title?: string
  children: ReactNode
}) {
  const open = useContext(RelativeLinks)
  return <>{open?.(href, label, title) ?? children}</>
}

function WikiLink({
  target,
  label,
  raw,
}: {
  target: string
  label: string
  raw: string
}) {
  const render = useContext(WikiLinks)
  return <>{render ? render(target.toLowerCase(), label) : raw}</>
}

function Picture({ src, alt, raw }: { src: string; alt: string; raw: string }) {
  const render = useContext(Pictures)
  const shown = render?.(src, alt)
  if (shown) return <>{shown}</>
  // A picture on the web isn't loaded: that would tell its server who reads the chat.
  if (/^https?:/i.test(src)) return <SafeLink href={src}>{alt || src}</SafeLink>
  return <>{raw}</>
}

/** Links open in a new tab; anything but http(s) and mailto stays text. */
function SafeLink({ href, children }: { href: string; children: ReactNode }) {
  if (!/^(https?:|mailto:)/i.test(href)) return <>{children}</>
  return (
    <a
      href={href}
      target="_blank"
      rel="noreferrer noopener"
      className="underline underline-offset-3 hover:text-foreground"
    >
      {children}
    </a>
  )
}

/**
 * A link to a server in the sandbox, such as localhost:5173/login. The user's own localhost
 * is not the sandbox, so inside a chat it opens the port's preview, on that page, while
 * previews are on; elsewhere it stays as written, a link if it was one.
 */
function PreviewLink({
  port,
  path,
  href,
  children,
}: {
  port: number
  path?: string
  href?: string
  children: ReactNode
}) {
  const sandbox = useContext(PreviewSandbox)
  if (!sandbox)
    return href ? <SafeLink href={href}>{children}</SafeLink> : <>{children}</>
  // The user's own localhost is not the sandbox, so with previews off the link goes nowhere.
  if (!sandbox.enabled) return <>{children}</>
  return (
    <button
      type="button"
      title={`Open port ${port} of the computer in Studio's preview`}
      onClick={() =>
        void openPreviewTab(sandbox.env, sandbox.sandboxId, port, false, path)
      }
      className="inline-flex max-w-full items-center gap-1 rounded-md border bg-muted/40 px-1 align-baseline underline-offset-3 hover:bg-muted hover:underline [&_code]:bg-transparent [&_code]:p-0"
    >
      <BroadcastIcon className="size-3 shrink-0 text-muted-foreground" />
      <span className="min-w-0 truncate">{children}</span>
    </button>
  )
}

/**
 * The path Files opens for a Markdown file an agent names: relative to /workspace, where
 * agents work, or absolute outside it. A link's file:// and #section, and a :line, go; a
 * URL, a command or any other file gives undefined.
 */
export function markdownFile(raw: string): string | undefined {
  const p = raw
    .trim()
    .replace(/^file:\/\//i, "")
    .replace(/#.*$/, "")
    .replace(/:\d+(?::\d+)?$/, "")
  if (!/\.(?:mdx?|markdown)$/i.test(p) || /\s/.test(p)) return undefined
  if (/^[a-z][\w+.-]*:/i.test(p)) return undefined
  const from = p.startsWith("~/")
    ? `/home/agent/${p.slice(2)}`
    : p.startsWith("/")
      ? p
      : `/workspace/${p}`
  const parts: string[] = []
  for (const part of from.split("/")) {
    if (part === "..") parts.pop()
    else if (part && part !== ".") parts.push(part)
  }
  const path = "/" + parts.join("/")
  return path.startsWith("/workspace/")
    ? path.slice("/workspace/".length)
    : path
}

/**
 * Where a file named from /workspace is: there, or else, as an agent names a file from the
 * repository it works in, the workspace file whose path ends in it (the shortest of several).
 * A file the workspace's index doesn't list opens as named, for Files to say so.
 */
async function locateFile(
  queryClient: QueryClient,
  env: string,
  sandbox: string,
  file: string
): Promise<string> {
  if (file.startsWith("/")) return file
  const index = await queryClient
    .fetchQuery({
      ...$api.queryOptions(
        "get",
        "/api/environments/{env}/sandboxes/{id}/files/index",
        { params: { path: { env, id: sandbox } } }
      ),
      staleTime: 30_000,
      retry: false,
    })
    .catch(() => undefined)
  const paths = index?.paths ?? []
  if (paths.includes(file)) return file
  const ends = paths.filter((p) => p.endsWith(`/${file}`))
  return ends.sort((a, b) => a.length - b.length)[0] ?? file
}

/**
 * A Markdown file the agent names, which opens in the computer's Files: beside the chat on
 * a teammate's page, or on the computer's own page. Outside a chat it stays as written.
 */
function FileLink({ path, children }: { path: string; children: ReactNode }) {
  const sandbox = useContext(PreviewSandbox)
  const open = useContext(OpenWorkspaceFile)
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  if (!sandbox) return <>{children}</>
  const go = async () => {
    const file = await locateFile(
      queryClient,
      sandbox.env,
      sandbox.sandboxId,
      path
    )
    if (open) return open(file)
    void navigate({
      to: "/e/$env/sandboxes/$id",
      params: { env: sandbox.env, id: sandbox.sandboxId },
      search: { tab: "files", file },
    })
  }
  return (
    <button
      type="button"
      title={`${path.startsWith("/") ? path : `/workspace/${path}`}\nOpens in the computer's Files`}
      onClick={() => void go()}
      className="inline-flex max-w-full items-center gap-1 rounded-md border bg-muted/40 px-1 align-baseline underline-offset-3 hover:bg-muted hover:underline [&_code]:bg-transparent [&_code]:p-0"
    >
      <FileMdIcon className="size-3 shrink-0 text-muted-foreground" />
      <span className="min-w-0 truncate">{children}</span>
    </button>
  )
}
