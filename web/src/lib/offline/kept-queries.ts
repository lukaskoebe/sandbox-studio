/**
 * The only answers of Studio's API a paired device keeps to read without a connection. Anything
 * not named here never reaches the disk: kept-queries.test.ts checks that, and that each is in
 * the API's read tier (internal/api/tiers.go). Chats are kept apart (chat-copies.ts).
 */
type Init = {
  params?: { query?: Record<string, unknown>; path?: Record<string, unknown> }
}

type Rule = {
  /** Which queries of the path; all of them without. */
  only?: (init: Init) => boolean
  /** What the copy leaves out. */
  strip?: (data: unknown) => unknown
}

export const keptQueries: Record<string, Rule> = {
  "/api/environments": {},
  // What needs you, in every environment.
  "/api/approvals": {
    only: (i) => i.params?.query?.status === "pending",
    strip: withoutSignIns,
  },
  "/api/environments/{env}/teammates": {},
  "/api/environments/{env}/sandboxes": {},
  "/api/environments/{env}/chats": {},
  // Home's lines and Lead's card, and the threads on a teammate's page.
  "/api/environments/{env}/sessions": {},
  "/api/environments/{env}/lead": {},
  "/api/environments/{env}/teammates/{id}/timeline": {},
  "/api/environments/{env}/teammates/{id}/artifacts": {},
}

/** An MCP server's sign-in carries its provider's one-time address and code: those stay out. */
function withoutSignIns(data: unknown): unknown {
  if (!Array.isArray(data)) return data
  return data.map((a: { mcpLogin?: { broker?: unknown } }) => {
    if (!a.mcpLogin?.broker) return a
    const { broker: _, ...login } = a.mcpLogin
    return { ...a, mcpLogin: login }
  })
}

/** The rule of a query by its key, ["get", path, init] (openapi-react-query), if it is kept. */
export function keptRule(key: readonly unknown[]): Rule | undefined {
  const [method, path, init] = key
  if (method !== "get" || typeof path !== "string" || key.length > 3) return
  if (!Object.hasOwn(keptQueries, path)) return
  const rule = keptQueries[path]
  return !rule.only || rule.only(init ?? {}) ? rule : undefined
}
