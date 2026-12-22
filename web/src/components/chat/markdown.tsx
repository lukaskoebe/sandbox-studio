import {
  createContext,
  Fragment,
  memo,
  useContext,
  useDeferredValue,
  useMemo,
  type ReactNode,
} from "react"
import {
  BroadcastIcon,
  ChatCenteredTextIcon,
  FileMdIcon,
  InfoIcon,
  LightbulbIcon,
  WarningIcon,
  WarningOctagonIcon,
  type Icon,
} from "@phosphor-icons/react"
import { useQueryClient, type QueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { StudioLink } from "@/components/chat/studio-link"
import { Tokens } from "@/components/code-view"
import { $api } from "@/lib/api/client"
import { highlightLines, languageOfFence } from "@/lib/highlight"
import {
  maxDepth,
  parseBlocks,
  plainText,
  readDefinitions,
  refName,
  slugOf,
  type AlertKind,
  type Block,
  type Definitions,
} from "@/lib/markdown"
import { openPreviewTab, parseSandboxLocalLink } from "@/lib/previews"
import { useParser } from "@/lib/use-parsers"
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
 * GitHub's markdown, for agent messages and files: the blocks of lib/markdown.ts, task lists,
 * alerts, footnotes and folded <details> among them, and inline code, bold, italics,
 * strikethrough, links and pictures. It builds React elements and never HTML, so agent text
 * can't inject markup: of HTML it knows a few tags without attributes. Anything it doesn't know
 * stays plain text. \`file\` reads the text as GitHub shows a file rather than a comment
 * (Reading in lib/markdown.ts).
 *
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
  file = false,
  className,
}: {
  text: string
  file?: boolean
  className?: string
}) {
  const shown = useDeferredValue(text)
  const parsed = useMemo(() => documentOf(shown, file), [shown, file])
  return (
    <div
      data-md-root=""
      className={cn(
        "grid min-w-0 grid-cols-[minmax(0,1fr)] gap-2 text-xs/relaxed",
        className
      )}
    >
      {parsed}
    </div>
  )
})

/** What the text being rendered brings along: its definitions, how it is read, its slugs. */
type Doc = {
  defs: Definitions
  file: boolean
  depth: number
  /** The footnotes in the order the text refers to them. */
  notes: string[]
  slugs: Map<string, number>
}

function documentOf(text: string, file: boolean): ReactNode[] {
  const { front, text: body, defs } = readDefinitions(text, { file })
  const doc: Doc = { defs, file, depth: 0, notes: [], slugs: new Map() }
  const out = blocks(body, doc)
  if (front) out.unshift(<CodeBlock key="front" text={front} lang="yaml" />)
  // A footnote may refer to another, which then joins the list being rendered.
  const notes: ReactNode[] = []
  for (let i = 0; i < doc.notes.length; i++) {
    const name = doc.notes[i]
    notes.push(
      <li key={name} data-md-anchor={`fn-${name}`} className="space-y-1 pl-0.5">
        {item(defs.notes.get(name) ?? "", doc)}{" "}
        <AnchorLink to={`fnref-${name}`} label="Back to the text">
          ↩
        </AnchorLink>
      </li>
    )
  }
  if (notes.length)
    out.push(
      <section
        key="notes"
        aria-label="Footnotes"
        className="mt-1 border-t pt-2 text-muted-foreground"
      >
        <ol className="list-decimal space-y-1 pl-5">{notes}</ol>
      </section>
    )
  return out
}

/** A list item or a footnote: one paragraph stands without a paragraph's element. */
function item(text: string, doc: Doc): ReactNode {
  const deep = { ...doc, depth: doc.depth + 1 }
  if (deep.depth > maxDepth) return inline(text, doc)
  const parsed = parseBlocks(text, doc)
  if (parsed.length === 1 && parsed[0].kind === "para")
    return inline(parsed[0].text, doc)
  return render(parsed, deep)
}

function blocks(text: string, doc: Doc): ReactNode[] {
  if (doc.depth > maxDepth) return [text]
  return render(parseBlocks(text, doc), { ...doc, depth: doc.depth + 1 })
}

const headingSizes = [
  "mt-3 border-b pb-1 text-lg first:mt-0",
  "mt-3 border-b pb-1 text-base first:mt-0",
  "mt-2 text-[1.075em] first:mt-0",
  "mt-1 text-[1em] first:mt-0",
  "mt-1 text-[1em] first:mt-0",
  "mt-1 text-[1em] text-muted-foreground first:mt-0",
]

function render(parsed: Block[], doc: Doc): ReactNode[] {
  return parsed.map((b, i) => {
    switch (b.kind) {
      case "code":
        return <CodeBlock key={i} text={b.text} lang={b.lang} />
      case "heading": {
        const base = slugOf(b.text)
        const n = doc.slugs.get(base) ?? 0
        doc.slugs.set(base, n + 1)
        return (
          <p
            key={i}
            {...(doc.file ? { role: "heading", "aria-level": b.level } : {})}
            data-md-anchor={n ? `${base}-${n}` : base}
            className={cn(
              "scroll-mt-4 font-semibold",
              doc.file
                ? headingSizes[b.level - 1]
                : b.level <= 2
                  ? "mt-1 text-sm"
                  : "text-xs"
            )}
          >
            {inline(b.text, doc)}
          </p>
        )
      }
      case "list": {
        const items = b.items.map((it, j) =>
          it.checked === undefined ? (
            <li
              key={j}
              className={cn("pl-0.5", b.loose ? "space-y-2" : "space-y-1")}
            >
              {item(it.text, doc)}
            </li>
          ) : (
            // The box stands where the bullet would, as on GitHub.
            <li key={j} className="-ml-5 flex list-none gap-1.5">
              <input
                type="checkbox"
                checked={it.checked}
                disabled
                aria-label={plainText(it.text.split("\n", 1)[0])}
                className="mt-[0.25em] size-3.5 shrink-0 accent-primary disabled:opacity-100"
              />
              <div
                className={cn("min-w-0", b.loose ? "space-y-2" : "space-y-1")}
              >
                {item(it.text, doc)}
              </div>
            </li>
          )
        )
        const className = cn(
          "pl-5 [&_p]:whitespace-normal",
          b.loose && doc.file ? "space-y-2" : "space-y-1"
        )
        return b.ordered ? (
          <ol key={i} start={b.start} className={cn("list-decimal", className)}>
            {items}
          </ol>
        ) : (
          <ul key={i} className={cn("list-disc", className)}>
            {items}
          </ul>
        )
      }
      case "quote":
        return (
          <blockquote
            key={i}
            className="grid gap-2 border-l-2 pl-3 text-muted-foreground"
          >
            {blocks(b.text, doc)}
          </blockquote>
        )
      case "alert": {
        const { title, Icon, line, ink } = alerts[b.alert]
        return (
          <div
            key={i}
            role="note"
            aria-label={title}
            className={cn("grid gap-1 border-l-2 pl-3", line)}
          >
            <p className={cn("flex items-center gap-1.5 font-medium", ink)}>
              <Icon className="size-[1.2em] shrink-0" /> {title}
            </p>
            {blocks(b.text, doc)}
          </div>
        )
      }
      case "details":
        return (
          <details key={i} open={b.open || undefined}>
            <summary className="cursor-pointer font-medium">
              {b.summary ? inline(b.summary, doc) : "Details"}
            </summary>
            <div className="mt-1.5 grid min-w-0 gap-2 pl-3.5">
              {blocks(b.text, doc)}
            </div>
          </details>
        )
      case "rule":
        return <hr key={i} className="border-border" />
      case "table":
        return tableOf(b, doc, i)
      case "para":
        return (
          <p key={i} className={doc.file ? undefined : "whitespace-pre-wrap"}>
            {inline(b.text, doc)}
          </p>
        )
    }
  })
}

const alerts: Record<
  AlertKind,
  { title: string; Icon: Icon; line: string; ink: string }
> = {
  note: {
    title: "Note",
    Icon: InfoIcon,
    line: "border-sky-500",
    ink: "text-sky-700 dark:text-sky-400",
  },
  tip: {
    title: "Tip",
    Icon: LightbulbIcon,
    line: "border-emerald-500",
    ink: "text-emerald-700 dark:text-emerald-400",
  },
  important: {
    title: "Important",
    Icon: ChatCenteredTextIcon,
    line: "border-violet-500",
    ink: "text-violet-700 dark:text-violet-400",
  },
  warning: {
    title: "Warning",
    Icon: WarningIcon,
    line: "border-amber-500",
    ink: "text-amber-700 dark:text-amber-400",
  },
  caution: {
    title: "Caution",
    Icon: WarningOctagonIcon,
    line: "border-destructive",
    ink: "text-destructive",
  },
}

/**
 * A table that scrolls sideways rather than widening the chat. It isn't a component: its
 * footnotes count with the text's, in the order they are read.
 */
function tableOf(
  { align, head, rows }: Extract<Block, { kind: "table" }>,
  doc: Doc,
  key: number
) {
  const cell = "max-w-80 px-2.5 py-1.5 align-top"
  return (
    <div key={key} className="max-w-full overflow-x-auto rounded-md border">
      <table className="min-w-full border-collapse">
        <thead className="bg-muted/60">
          <tr className="border-b">
            {head.map((h, j) => (
              <th
                key={j}
                className={cn(cell, "text-left font-medium")}
                style={{ textAlign: align[j] }}
              >
                {inline(h, doc)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, r) => (
            <tr key={r} className="border-b last:border-b-0">
              {row.map((c, j) => (
                <td key={j} className={cell} style={{ textAlign: align[j] }}>
                  {inline(c, doc)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

// Code longer than this shows plain: a chat highlights it again on each of its events.
const highlightMax = 40 * 1024

/**
 * Preformatted text that scrolls sideways rather than widening the chat, in the colors of its
 * language when that is one Studio knows.
 */
export function CodeBlock({
  text,
  lang,
  className,
}: {
  text: string
  lang?: string
  className?: string
}) {
  const parser = useParser(lang ? languageOfFence(lang) : undefined)
  const lines = useMemo(
    () =>
      parser && text.length <= highlightMax
        ? highlightLines(text, parser)
        : undefined,
    [parser, text]
  )
  return (
    <pre
      className={cn(
        "max-w-full overflow-x-auto rounded-md bg-muted px-2.5 py-2 font-mono text-caption leading-relaxed",
        className
      )}
    >
      <code>
        {lines
          ? lines.map((tokens, i) => (
              <Fragment key={i}>
                {i > 0 && "\n"}
                <Tokens tokens={tokens} />
              </Fragment>
            ))
          : text}
      </code>
    </pre>
  )
}

// What a span holds is capped, at 1000 characters for code and 500 for the rest, so that an
// opener nothing closes looks only that far ahead: unbounded, each scanned to the paragraph's
// end, quadratic in its length. A longer span shows its markers as written.
//
// The parts are tried in this order at each place. Inline code comes before what it may hold, so
// markup inside backticks stays literal. A link's label may hold a picture, as a badge does, and
// its address balanced parentheses. A link to localhost comes before other URLs, so
// http://localhost:5173 is one. A picture is found as the chat service finds it
// (internal/chat/images.go): ![alt](src), ![alt](<src with spaces>), either with a "title"; its
// ! comes before the [ a link would start at. A Markdown file's path, such as docs/plan.md, is
// last: one in a URL or a word is part of those.
const inlinePattern = new RegExp(
  [
    /\\(?<escaped>[!-/:-@[-`{-~])/,
    /(?<ticks>`+)(?<code>[\s\S]{0,1000}?[^`])\k<ticks>(?!`)/,
    /(?<br>(?:(?<! ) {2,}|\\)\n|<br\s*\/?>)/,
    /\*\*\*(?!\s)(?<both>[\s\S]{1,500}?)(?<!\s)\*\*\*/,
    /\*\*(?<bold>[\s\S]{1,500}?)\*\*/,
    /__(?<bold2>[\s\S]{1,500}?)__/,
    /(?<![\w*])\*(?!\s)(?<em>[\s\S]{1,500}?)(?<!\s)\*(?!\w)/,
    /(?<!\w)_(?!\s)(?<em2>[\s\S]{1,500}?)(?<!\s)_(?!\w)/,
    /~~(?!\s)(?<del>[\s\S]{1,500}?)(?<!\s)~~/,
    /<(?<tag>kbd|sub|sup|ins|mark)>(?<tagged>[^<]{1,300})<\/\k<tag>>/,
    /\[\^(?<note>[^\]\s]{1,100})\]/,
    /\[(?<label>(?:\\.|!\[[^[\]\n]{0,300}\]\([^()\s]{1,1000}\)|[^\]\\]){1,500})\]\((?:<(?<angled>[^>\n]+)>|(?<href>(?:[^()\s]|\([^()\s]*\))+))(?:\s+(?:"(?<title>[^"\n]{0,300})"|'(?<title2>[^'\n]{0,300})'))?\s*\)/,
    /<(?<auto>(?:https?:\/\/|mailto:)[^\s<>]{1,2000}|[\w.+-]{1,100}@[\w-]{1,100}(?:\.[\w-]{1,100}){1,5})>/,
    /(?<![\w./@:-])(?<local>(?:https?:\/\/)?(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):\d{1,5}(?:\/(?:[^\s<>()]*[^\s<>().,;:!?'"])?)?)(?![\w:])/,
    /(?<url>https?:\/\/[^\s<>()]+[^\s<>().,;:!?'"])/,
    /(?<![\w./@:-])(?<www>www\.[\w-]+\.[^\s<>()]*[^\s<>().,;:!?'"*_~])/,
    /\[\[(?<wiki>[^[\]|\n]{1,128})(?:\|(?<wikiLabel>[^[\]\n]{1,200}))?\]\]/,
    /!\[(?<alt>[^\]\n]{0,500})\]\((?:<(?<angledSrc>[^>\n]+)>|(?<src>[^)\s]+))(?:\s+"[^"\n]*")?\)/,
    /\[(?<ref>(?:\\.|!\[[^[\]\n]{0,300}\]\([^()\s]{1,1000}\)|[^[\]\\]){1,500})\](?:\[(?<refTo>[^[\]\n]{0,200})\])?/,
    /&(?<entity>#\d{1,7}|#[xX][\da-fA-F]{1,6}|[a-zA-Z]{2,8});/,
    /(?<![\w./~@:%+-])(?<file>(?:~\/|\.{1,2}\/|\/)?(?:[\w@%+-][\w.@%+-]*\/)*[\w@%+-][\w.@%+-]*\.(?:[mM][dD]x?|markdown))(?!\.?[\w/-])/,
  ]
    .map((part) => part.source)
    .join("|"),
  "g"
)

type InlinePart =
  | "escaped"
  | "code"
  | "br"
  | "both"
  | "bold"
  | "bold2"
  | "em"
  | "em2"
  | "del"
  | "tag"
  | "tagged"
  | "note"
  | "label"
  | "angled"
  | "href"
  | "title"
  | "title2"
  | "auto"
  | "local"
  | "url"
  | "www"
  | "wiki"
  | "wikiLabel"
  | "alt"
  | "angledSrc"
  | "src"
  | "ref"
  | "refTo"
  | "entity"
  | "file"

// The entities people write in markdown; any other stays as written.
const entities: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: "\u00a0",
  ensp: "\u2002",
  emsp: "\u2003",
  copy: "©",
  reg: "®",
  trade: "™",
  hellip: "…",
  ndash: "–",
  mdash: "—",
  larr: "←",
  rarr: "→",
  uarr: "↑",
  darr: "↓",
  middot: "·",
  bull: "•",
  times: "×",
  deg: "°",
  check: "✓",
}

function entity(name: string): string | undefined {
  if (!name.startsWith("#")) return entities[name]
  const code = /^#x/i.test(name)
    ? parseInt(name.slice(2), 16)
    : Number(name.slice(1))
  // Control characters and halves of a pair have nothing to show.
  if (code < 32 || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff))
    return undefined
  return String.fromCodePoint(code)
}

// Longer text stays plain: even linear, the pattern takes a while over it, and a paragraph that
// long is a pasted log or file rather than prose.
const inlineMax = 32 * 1024

function inline(text: string, doc: Doc): ReactNode[] {
  if (text.length > inlineMax) return [text]
  const out: ReactNode[] = []
  let at = 0 // what is already shown
  let from = 0 // where to look on
  let key = 0
  for (;;) {
    // The pattern is shared with the calls below for what a span holds.
    inlinePattern.lastIndex = from
    const m = inlinePattern.exec(text)
    if (!m) break
    const k = key++
    const g = (m.groups ?? {}) as Partial<Record<InlinePart, string>>
    const shown = part(g, m[0], k, doc)
    if (shown === undefined) {
      // Not what it looked like: its first character is text, and the rest is read again.
      from = m.index + 1
      continue
    }
    if (m.index > at) out.push(text.slice(at, m.index))
    out.push(shown)
    at = from = m.index + m[0].length
  }
  if (at < text.length) out.push(text.slice(at))
  return out
}

/** One match of the pattern, or undefined when it stands for nothing after all. */
function part(
  g: Partial<Record<InlinePart, string>>,
  raw: string,
  k: number,
  doc: Doc
): ReactNode | undefined {
  if (g.escaped !== undefined) return g.escaped
  if (g.br !== undefined) return <br key={k} />
  if (g.code !== undefined) {
    const code = (
      <code
        key={k}
        className="rounded bg-muted px-1 py-px font-mono text-caption"
      >
        {g.code.trim() || g.code}
      </code>
    )
    const local = parseSandboxLocalLink(g.code)
    const file = local ? undefined : markdownFile(g.code)
    return local ? (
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
  }
  if (g.both !== undefined)
    return (
      <strong key={k}>
        <em>{inline(g.both, doc)}</em>
      </strong>
    )
  const bold = g.bold ?? g.bold2
  if (bold !== undefined) return <strong key={k}>{inline(bold, doc)}</strong>
  const em = g.em ?? g.em2
  if (em !== undefined) return <em key={k}>{inline(em, doc)}</em>
  if (g.del !== undefined) return <del key={k}>{inline(g.del, doc)}</del>
  if (g.tagged !== undefined) {
    const Tag = g.tag as "kbd" | "sub" | "sup" | "ins" | "mark"
    return (
      <Tag
        key={k}
        className={
          Tag === "kbd"
            ? "rounded border bg-muted px-1 py-px font-mono text-caption"
            : undefined
        }
      >
        {inline(g.tagged, doc)}
      </Tag>
    )
  }
  if (g.note !== undefined) {
    const name = refName(g.note)
    if (!doc.defs.notes.has(name)) return undefined
    let n = doc.notes.indexOf(name)
    const first = n < 0
    if (first) n = doc.notes.push(name) - 1
    return (
      <sup key={k} data-md-anchor={first ? `fnref-${name}` : undefined}>
        <AnchorLink to={`fn-${name}`} label={`Footnote ${n + 1}`}>
          {n + 1}
        </AnchorLink>
      </sup>
    )
  }
  if (g.label !== undefined)
    return (
      <Link
        key={k}
        href={unescaped(g.angled ?? g.href ?? "")}
        label={inline(g.label, doc)}
        title={g.title ?? g.title2}
      />
    )
  if (g.ref !== undefined) {
    const def = doc.defs.links.get(refName(g.refTo || g.ref))
    if (!def) return undefined
    return (
      <Link
        key={k}
        href={def.href}
        label={inline(g.ref, doc)}
        title={def.title}
      />
    )
  }
  if (g.auto !== undefined)
    return (
      <SafeLink
        key={k}
        href={/^(https?|mailto):/.test(g.auto) ? g.auto : `mailto:${g.auto}`}
      >
        {g.auto.replace(/^mailto:/, "")}
      </SafeLink>
    )
  if (g.local !== undefined) {
    const local = parseSandboxLocalLink(g.local)
    return local ? (
      <PreviewLink key={k} {...local} href={g.local}>
        {g.local}
      </PreviewLink>
    ) : (
      g.local
    )
  }
  if (g.url !== undefined)
    return (
      <SafeLink key={k} href={g.url}>
        {g.url}
      </SafeLink>
    )
  if (g.www !== undefined)
    return (
      <SafeLink key={k} href={`http://${g.www}`}>
        {g.www}
      </SafeLink>
    )
  if (g.wiki !== undefined)
    return (
      <WikiLink
        key={k}
        target={g.wiki.trim()}
        label={(g.wikiLabel ?? g.wiki).trim()}
        raw={raw}
      />
    )
  if (g.alt !== undefined)
    return (
      <Picture key={k} src={g.angledSrc ?? g.src ?? ""} alt={g.alt} raw={raw} />
    )
  if (g.entity !== undefined) return entity(g.entity)
  if (g.file !== undefined) {
    const file = markdownFile(g.file)
    return file ? (
      <FileLink key={k} path={file}>
        {g.file}
      </FileLink>
    ) : (
      g.file
    )
  }
  return undefined
}

function unescaped(s: string) {
  return s.replace(/\\([!-/:-@[-`{-~])/g, "$1").replace(/&amp;/g, "&")
}

/** A link to wherever its address leads: a chip, a preview, a file, a section or the web. */
function Link({
  href,
  label,
  title,
}: {
  href: string
  label: ReactNode
  title?: string
}) {
  if (/^studio:/i.test(href))
    return <StudioLink href={href}>{label}</StudioLink>
  if (/^#./.test(href))
    return <AnchorLink to={href.slice(1)}>{label}</AnchorLink>
  const local = parseSandboxLocalLink(href)
  const file = local ? undefined : markdownFile(href)
  return (
    <RelativeLink href={href} label={label} title={title}>
      {local ? (
        <PreviewLink {...local} href={href}>
          {label}
        </PreviewLink>
      ) : file ? (
        <FileLink path={file}>{label}</FileLink>
      ) : (
        <SafeLink href={href}>{label}</SafeLink>
      )}
    </RelativeLink>
  )
}

/**
 * Scrolls to a section or footnote of the same text. The page's own address stays: several
 * texts on it may have a section of one name.
 */
function AnchorLink({
  to,
  label,
  children,
}: {
  to: string
  label?: string
  children: ReactNode
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={(e) => {
        const root = e.currentTarget.closest("[data-md-root]")
        let name = to
        try {
          name = decodeURIComponent(to)
        } catch {
          // An address with a stray % is taken as written.
        }
        const target = [
          ...(root?.querySelectorAll<HTMLElement>("[data-md-anchor]") ?? []),
        ].find(
          (el) => el.dataset.mdAnchor?.toLowerCase() === name.toLowerCase()
        )
        if (!target) return
        // A section in a closed <details> opens on the way.
        for (
          let d = target.closest("details");
          d;
          d = d.parentElement?.closest("details") ?? null
        )
          d.open = true
        target.scrollIntoView({ block: "start" })
        target.tabIndex = -1
        target.focus({ preventScroll: true })
      }}
      className="inline cursor-pointer text-left underline underline-offset-3 hover:text-foreground"
    >
      {children}
    </button>
  )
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
