import { useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import {
  ChatTextIcon,
  ListChecksIcon,
  PaperPlaneTiltIcon,
} from "@phosphor-icons/react"
import { EnvironmentLabel } from "@/components/page-header"
import { SchemaForm } from "@/components/schema-form"
import { SettingRow, SettingsGroup } from "@/components/setting-row"
import { startArgs } from "@/components/mcp/try-tool"
import { Button } from "@/components/ui/button"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Spinner } from "@/components/ui/spinner"
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group"
import { $api, errorMessage } from "@/lib/api/client"
import type { components } from "@/lib/api/schema.gen"
import {
  checkValue,
  isRecord,
  schemaType,
  sameJson,
  type JsonSchema,
} from "@/lib/json-patch"

type Settings = components["schemas"]["NotifySettings"]
type Status = components["schemas"]["NotifyStatus"]
type What = NonNullable<Settings["what"]>

const whats: { value: What; label: string }[] = [
  { value: "needs", label: "What needs me" },
  { value: "proposals", label: "Also proposals" },
  { value: "finished", label: "Also finished work" },
]

/** The value of the server select that tells nobody elsewhere. */
const nobody = "none"

/** The tool's input schema, from its definition. */
function inputSchema(def: unknown): JsonSchema | undefined {
  const s = isRecord(def) ? def.inputSchema : undefined
  return isRecord(s) ? s : undefined
}

/**
 * A new template for a tool: its required fields, and {text} with the link under it in the
 * field that reads as the message's, or else the first text field.
 */
export function startTemplate(schema: JsonSchema | undefined) {
  const args: Record<string, unknown> = startArgs(schema)
  const props = isRecord(schema?.properties) ? schema.properties : {}
  const texts = Object.keys(props).filter((k) => {
    const p = props[k]
    return (
      schemaType(isRecord(p) ? p : {}) === "string" &&
      !(isRecord(p) && Array.isArray(p.enum))
    )
  })
  const pick =
    texts.find((k) => /message|text|body|content/i.test(k)) ??
    texts.find((k) => k in args) ??
    texts[0]
  if (pick) args[pick] = "{text}\nOpen: {link}"
  return args
}

/** When the last message went, and how: "Last sent 14:02 · failed: …". */
function statusText(st: Status | undefined) {
  if (!st?.lastAt) return "Nothing sent yet."
  const at = new Date(st.lastAt)
  const today = at.toDateString() === new Date().toDateString()
  const when = today
    ? at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : at.toLocaleString([], {
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      })
  const what = st.test ? "Test sent" : "Last sent"
  return st.ok ? `${what} ${when}.` : `${what} ${when} · failed: ${st.error}`
}

/**
 * Also tell me in (docs/notifications.md#also-tell-me-in): Studio calls one tool of an MCP
 * server of the environment, a messenger, mail or a webhook, with what needs the user in a line
 * and a link to it. The tool's arguments are a template made with the tool's own form; {text}
 * and {link} are filled in, the rest goes as written. The channel only tells: the user answers
 * in Studio or on a paired phone.
 */
export function NotifyElsewhere({ env }: { env: string }) {
  const queryClient = useQueryClient()
  const path = { params: { path: { env } } }
  const saved = $api.useQuery(
    "get",
    "/api/environments/{env}/notifications/elsewhere",
    path
  )
  const servers = $api.useQuery("get", "/api/environments/{env}/mcp", path)
  const [draft, setDraft] = useState<Settings>()
  const kept: Settings = saved.data?.settings ?? { what: "needs" }
  const current: Settings = draft ?? kept
  const mcpId = current.mcpId ?? ""
  const tools = $api.useQuery(
    "get",
    "/api/environments/{env}/mcp/{id}/tools",
    { params: { path: { env, id: mcpId } } },
    { enabled: mcpId !== "" }
  )
  const toolList = (tools.data ?? []).filter((t) => t.state !== "removed")
  const tool = toolList.find((t) => t.name === current.tool)
  const schema = inputSchema(tool?.def)
  const args = current.arguments ?? {}
  const problems = tool ? checkValue(schema, args) : []
  const on = !!current.mcpId && !!current.tool
  const noText = on && !JSON.stringify(args).includes("{text}")
  const changed = draft !== undefined && !sameJson(draft, kept)
  const status = saved.data?.status

  const refresh = () =>
    queryClient.invalidateQueries({
      queryKey: ["get", "/api/environments/{env}/notifications/elsewhere"],
    })
  const save = $api.useMutation(
    "put",
    "/api/environments/{env}/notifications/elsewhere",
    {
      onSuccess: (data) => {
        queryClient.setQueryData(
          ["get", "/api/environments/{env}/notifications/elsewhere", path],
          data
        )
        setDraft(undefined)
        void refresh()
        toast.success(
          data.settings.mcpId
            ? "Studio tells you there too"
            : "Studio tells nobody elsewhere"
        )
      },
      onError: (err) =>
        toast.error("Could not keep the settings", {
          description: errorMessage(err),
        }),
    }
  )
  const test = $api.useMutation(
    "post",
    "/api/environments/{env}/notifications/elsewhere/test",
    { onSettled: () => void refresh() }
  )

  const serverItems: Record<string, string> = {
    [nobody]: "Nobody elsewhere",
    ...Object.fromEntries((servers.data ?? []).map((m) => [m.id, m.title])),
  }
  const toolItems = Object.fromEntries(toolList.map((t) => [t.name, t.name]))
  const body = (s: Settings): Settings =>
    s.mcpId && s.tool ? s : { what: s.what ?? "needs" }

  return (
    <SettingsGroup
      label="Also tell me in"
      aside={<EnvironmentLabel env={env} />}
    >
      <SettingRow
        icon={PaperPlaneTiltIcon}
        title="Channel"
        description="Studio calls one tool of an MCP server you set up, such as a messenger, mail or a webhook, with what needs you in a line and a link to it. It only tells: you answer in Studio or on your paired phone, never through the channel, and nothing that comes back is read."
      >
        <div className="grid min-w-0 gap-2 sm:grid-cols-2">
          <label className="grid min-w-0 gap-1">
            <span className="text-muted-foreground">Server</span>
            <Select
              value={mcpId || nobody}
              items={serverItems}
              disabled={!saved.data || !servers.data}
              onValueChange={(v) => {
                if (typeof v !== "string") return
                setDraft({
                  what: current.what,
                  mcpId: v === nobody ? undefined : v,
                })
                test.reset()
              }}
            >
              <SelectTrigger
                size="sm"
                aria-label="Server"
                className="w-full min-w-0"
              >
                <SelectValue placeholder="Nobody elsewhere" />
              </SelectTrigger>
              <SelectContent>
                {Object.entries(serverItems).map(([id, label]) => (
                  <SelectItem key={id} value={id}>
                    {label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </label>
          {mcpId !== "" && (
            <label className="grid min-w-0 gap-1">
              <span className="text-muted-foreground">Tool</span>
              <Select
                value={current.tool ?? ""}
                items={toolItems}
                disabled={!tools.data}
                onValueChange={(v) => {
                  if (typeof v !== "string") return
                  const t = toolList.find((x) => x.name === v)
                  setDraft({
                    ...current,
                    tool: v,
                    arguments: startTemplate(inputSchema(t?.def)),
                  })
                  test.reset()
                }}
              >
                <SelectTrigger
                  size="sm"
                  aria-label="Tool"
                  className="w-full min-w-0 font-mono"
                >
                  <SelectValue placeholder="Pick its tool" />
                </SelectTrigger>
                <SelectContent>
                  {toolList.map((t) => (
                    <SelectItem
                      key={t.name}
                      value={t.name}
                      className="font-mono"
                    >
                      {t.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </label>
          )}
        </div>
        {servers.data?.length === 0 && (
          <p className="text-muted-foreground">
            The environment has no MCP server yet. Add one under MCP servers,
            then pick it here.
          </p>
        )}
        {tool && (
          <section
            aria-label="Message"
            className="grid min-w-0 gap-1.5 rounded-(--radius) border p-3"
          >
            <p className="text-muted-foreground">
              Write{" "}
              <code className="font-mono text-foreground">{"{text}"}</code>{" "}
              where the message goes and{" "}
              <code className="font-mono text-foreground">{"{link}"}</code>{" "}
              where its link goes. Other fields go as you write them, such as
              the chat to send to.
            </p>
            <SchemaForm
              label={`Arguments of ${tool.name}`}
              schema={schema}
              value={args}
              base={kept.tool === tool.name ? kept.arguments : args}
              onChange={(next) => setDraft({ ...current, arguments: next })}
              problems={problems}
              source={serverItems[mcpId]}
              secretNote="A field that looks like a secret can't be part of a message."
            />
            {noText && (
              <p role="alert" className="text-destructive">
                Put {"{text}"} in one of the fields, where the message goes.
              </p>
            )}
          </section>
        )}
      </SettingRow>
      <SettingRow
        icon={ListChecksIcon}
        title="What to send"
        description="Requests that wait for your answer; with proposals, also the changes agents propose; with finished work, also a chat's turn that ended with its answer. Several at once go in one message."
      >
        <ToggleGroup
          aria-label="What to send"
          variant="outline"
          size="sm"
          className="flex-wrap"
          value={[current.what ?? "needs"]}
          onValueChange={(v) => {
            const next = whats.find((w) => w.value === v[0])
            if (next) setDraft({ ...current, what: next.value })
          }}
        >
          {whats.map((w) => (
            <ToggleGroupItem key={w.value} value={w.value}>
              {w.label}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </SettingRow>
      <SettingRow
        icon={ChatTextIcon}
        title="Messages"
        description={`${statusText(status)}${status?.held ? ` ${status.held} waiting: at most ${status.perMinute} messages a minute.` : ""}`}
        control={
          <>
            <Button
              size="sm"
              variant="outline"
              disabled={!on || !tool || noText || test.isPending}
              onClick={() => test.mutate({ ...path, body: body(current) })}
            >
              {test.isPending ? <Spinner /> : <PaperPlaneTiltIcon />}
              Send a test
            </Button>
            <Button
              size="sm"
              disabled={
                !changed ||
                save.isPending ||
                (on && (!tool || noText || problems.length > 0)) ||
                (!!current.mcpId && !current.tool)
              }
              onClick={() => save.mutate({ ...path, body: body(current) })}
            >
              {save.isPending && <Spinner />}
              Save
            </Button>
          </>
        }
      >
        {test.isError && (
          <p role="alert" className="text-destructive">
            {errorMessage(test.error)}
          </p>
        )}
        {test.data &&
          (test.data.ok ? (
            <p role="status">
              Sent.
              {test.data.answer && (
                <span className="text-muted-foreground">
                  {" "}
                  {serverItems[mcpId]} answered: {test.data.answer}
                </span>
              )}
            </p>
          ) : (
            <p role="alert" className="text-destructive">
              Not sent: {test.data.error}
            </p>
          ))}
        {status && !status.ok && status.lastAt && !test.data && (
          <p className="text-muted-foreground">
            Studio tries a failed message once more after a minute, then waits
            for the next one.
          </p>
        )}
      </SettingRow>
    </SettingsGroup>
  )
}
