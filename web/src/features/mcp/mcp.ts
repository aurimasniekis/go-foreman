import type { McpServer } from '@/lib/api/types'

/** Like the server's rule: lowercase letters, digits and single dashes, starting with a letter, at most 40. */
export const SLUG = /^[a-z][a-z0-9-]{0,39}$/

export const validSlug = (s: string) => SLUG.test(s) && !s.includes('--') && !s.endsWith('-')

/** slugFrom makes a slug from a name, for a new server: "GitHub Issues" becomes github-issues. */
export function slugFrom(name: string): string {
  return name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^[^a-z]+/, '')
    .slice(0, 40)
    .replace(/-+$/, '')
}

/** typedSlug keeps what is typed into the slug field within the allowed characters. */
export const typedSlug = (v: string) =>
  v
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-{2,}/g, '-')

export type StatusTone = 'success' | 'danger' | 'neutral'

export interface Status {
  tone: StatusTone
  label: string
  /** A second line: the error, or how many tools the server offers. */
  detail?: string
}

export const toolCount = (n: number) => (n === 1 ? '1 tool' : `${n} tools`)

/** status says whether runs can use a server, from what Foreman saw when it last reached it. */
export function status(s: Pick<McpServer, 'enabled' | 'last_error' | 'checked_at' | 'tools'>): Status {
  const tools = toolCount(s.tools?.length ?? 0)
  if (!s.enabled) return { tone: 'neutral', label: 'Disabled', detail: s.last_error || undefined }
  if (s.last_error) return { tone: 'danger', label: 'Unreachable', detail: s.last_error }
  if (!s.checked_at) return { tone: 'neutral', label: 'Not checked yet' }
  return { tone: 'success', label: 'Reachable', detail: tools }
}

export interface HeaderRow {
  name: string
  value: string
}

/** Header names the transport sets itself, as the server refuses them. */
const RESERVED = ['content-type', 'content-length', 'host', 'accept', 'mcp-session-id', 'mcp-protocol-version', 'connection', 'transfer-encoding']
const HEADER = /^[A-Za-z0-9-]{1,64}$/

/** headerProblem is the first thing wrong with the rows, or undefined. Rows left empty are ignored. */
export function headerProblem(rows: readonly HeaderRow[]): string | undefined {
  const seen = new Set<string>()
  for (const r of rows) {
    const name = r.name.trim()
    if (!name && !r.value) continue
    if (!name) return 'A header has a value but no name'
    if (!HEADER.test(name)) return `“${name}” is not a header name: use letters, digits and dashes`
    if (RESERVED.includes(name.toLowerCase())) return `Foreman sets ${name} itself`
    if (seen.has(name.toLowerCase())) return `${name} is listed twice`
    seen.add(name.toLowerCase())
    if (!r.value) return `Enter the value of ${name}`
    if (/[\r\n\0]/.test(r.value)) return `The value of ${name} has a line break`
  }
  return undefined
}

/** headerMap is what is sent: the rows with a name. */
export function headerMap(rows: readonly HeaderRow[]): Record<string, string> {
  return Object.fromEntries(rows.filter((r) => r.name.trim()).map((r) => [r.name.trim(), r.value]))
}

/** urlProblem checks the address like the server does. */
export function urlProblem(raw: string, allowPrivate: boolean): string | undefined {
  const v = raw.trim()
  if (!v) return 'Enter the address of the server'
  let u: URL
  try {
    u = new URL(v)
  } catch {
    return 'Not an address such as https://mcp.example.com/mcp'
  }
  if ((u.protocol !== 'https:' && u.protocol !== 'http:') || !u.hostname || u.username || u.password || u.hash) return 'Not an address such as https://mcp.example.com/mcp'
  if (u.protocol === 'http:' && !allowPrivate) return 'Plain http only works for a server on this machine or a private network. Use https, or turn that on below.'
  return undefined
}
