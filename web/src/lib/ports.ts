/** A range of ports a rule covers, both ends included. */
export type PortRange = { from: number; to: number }

/** A rule's ports as people read them: "80, 443, 8000-8100", or "" for none. */
export function portsText(r: {
  ports?: number[] | null
  portRanges?: PortRange[] | null
}) {
  return [
    ...(r.ports ?? []).map(String),
    ...(r.portRanges ?? []).map((p) => `${p.from}-${p.to}`),
  ].join(", ")
}

const isPort = (n: number) => Number.isInteger(n) && n >= 1 && n <= 65535

/**
 * Comma-separated ports and ranges of them, such as "22, 8000-8100"; empty means any port. Null
 * when one is not a port from 1 to 65535, or a range runs backwards.
 */
export function parsePortText(
  text: string
): { ports: number[]; portRanges: PortRange[] } | null {
  const ports: number[] = []
  const portRanges: PortRange[] = []
  for (const part of text
    .split(",")
    .map((p) => p.trim())
    .filter(Boolean)) {
    const range = /^(\d+)\s*-\s*(\d+)$/.exec(part)
    if (range) {
      const from = Number(range[1])
      const to = Number(range[2])
      if (!isPort(from) || !isPort(to) || from > to) return null
      portRanges.push({ from, to })
      continue
    }
    const port = Number(part)
    if (!isPort(port)) return null
    ports.push(port)
  }
  return { ports, portRanges }
}
