import type { Delivery, Trigger, TriggerInput } from '@/lib/api/types'

/**
 * Helpers for a task's triggers: schedules, webhooks and Pulse events that
 * start runs. Everything here is pure, so it is tested in triggers.test.ts.
 */

export type Kind = Trigger['kind']

export const KINDS: { value: Kind; label: string; hint: string }[] = [
  { value: 'schedule', label: 'Schedule', hint: 'Starts a run at set times.' },
  { value: 'webhook', label: 'Webhook', hint: 'Starts a run when another system calls its address with the secret.' },
  { value: 'pulse', label: 'Pulse', hint: 'Starts a run when a matching event arrives from Pulse.' },
]

export const kindLabel = (k: Kind) => KINDS.find((x) => x.value === k)?.label ?? k

// ---- Schedules in words ---------------------------------------------------------

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
const DAY_NAMES = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat']
const MONTH_NAMES = ['jan', 'feb', 'mar', 'apr', 'may', 'jun', 'jul', 'aug', 'sep', 'oct', 'nov', 'dec']

const MACROS: Record<string, string> = {
  '@yearly': '0 0 1 1 *',
  '@annually': '0 0 1 1 *',
  '@monthly': '0 0 1 * *',
  '@weekly': '0 0 * * 0',
  '@daily': '0 0 * * *',
  '@midnight': '0 0 * * *',
  '@hourly': '0 * * * *',
}

/** joinWords writes a list as people do: "a", "a and b", "a, b and c". */
export function joinWords(items: string[], last = 'and'): string {
  if (items.length <= 1) return items[0] ?? ''
  return `${items.slice(0, -1).join(', ')} ${last} ${items.at(-1)}`
}

export function ordinal(n: number): string {
  const tens = n % 100
  const suffix = tens >= 11 && tens <= 13 ? 'th' : ({ 1: 'st', 2: 'nd', 3: 'rd' } as Record<number, string>)[n % 10] ?? 'th'
  return `${n}${suffix}`
}

/** value reads one number or name of a field; undefined when it is something else. */
function value(s: string, names?: string[], base = 0): number | undefined {
  if (/^\d+$/.test(s)) return Number(s)
  const i = names?.indexOf(s.toLowerCase()) ?? -1
  return i >= 0 ? i + base : undefined
}

/** values reads a list of numbers and ranges, such as 1,3 or mon-fri; undefined for steps and anything else. */
function values(field: string, lo: number, hi: number, names?: string[], base = 0): number[] | undefined {
  const out = new Set<number>()
  for (const item of field.split(',')) {
    const [a, b, ...rest] = item.split('-')
    if (rest.length || a === undefined) return undefined
    const from = value(a, names, base)
    const to = b === undefined ? from : value(b, names, base)
    if (from === undefined || to === undefined || from > to) return undefined
    for (let v = from; v <= to; v++) {
      if (v < lo || v > hi) return undefined
      out.add(v)
    }
  }
  return [...out].sort((x, y) => x - y)
}

const pad = (n: number) => String(n).padStart(2, '0')

function weekdays(days: number[]): string {
  // 7 is Sunday too.
  const set = [...new Set(days.map((d) => d % 7))].sort((a, b) => a - b)
  if (set.join() === '1,2,3,4,5') return 'every weekday'
  if (set.join() === '0,6') return 'every Saturday and Sunday'
  return `every ${joinWords(set.map((d) => DAYS[d]!))}`
}

/**
 * describeCron says when a cron expression fires, in words, for the common
 * shapes; undefined for the rest, which are shown as they are.
 */
export function describeCron(expr: string): string | undefined {
  const raw = expr.trim()
  const fields = (MACROS[raw.toLowerCase()] ?? raw).split(/\s+/)
  if (fields.length !== 5) return undefined
  const [m, h, dom, mon, dow] = fields as [string, string, string, string, string]
  const any = (f: string) => f === '*'
  const step = (f: string) => /^\*\/(\d+)$/.exec(f)?.[1]

  if (any(h) && any(dom) && any(mon) && any(dow)) {
    if (any(m)) return 'Every minute'
    const n = step(m)
    if (n) return Number(n) === 1 ? 'Every minute' : `Every ${n} minutes`
    const mins = values(m, 0, 59)
    if (mins?.length === 1) return mins[0] === 0 ? 'Every hour, on the hour' : `Every hour at ${mins[0]} past`
    if (mins) return `Every hour at ${joinWords(mins.map((x) => `:${pad(x)}`))}`
    return undefined
  }
  const minute = values(m, 0, 59)
  if (minute?.length !== 1) return undefined
  const mm = minute[0]!
  const every = step(h)
  if (every && any(dom) && any(mon) && any(dow)) return `Every ${Number(every) === 1 ? 'hour' : `${every} hours`}${mm === 0 ? ', on the hour' : ` at ${mm} past`}`
  const hours = values(h, 0, 23)
  if (!hours) return undefined
  const at = `at ${joinWords(hours.map((x) => `${pad(x)}:${pad(mm)}`))}`

  if (any(mon)) {
    if (any(dom) && any(dow)) return `Every day ${at}`
    if (any(dom)) {
      const days = values(dow, 0, 7, DAY_NAMES)
      if (!days) return undefined
      const w = weekdays(days)
      return `${w[0]!.toUpperCase()}${w.slice(1)} ${at}`
    }
    if (any(dow)) {
      const dates = values(dom, 1, 31)
      return dates ? `On the ${joinWords(dates.map(ordinal))} of every month ${at}` : undefined
    }
    return undefined
  }
  const months = values(mon, 1, 12, MONTH_NAMES, 1)
  const dates = values(dom, 1, 31)
  if (months?.length === 1 && dates?.length === 1 && any(dow)) return `Every year on ${dates[0]} ${MONTHS[months[0]! - 1]} ${at}`
  return undefined
}

/** browserZone is the time zone of this browser, which a new schedule starts with. */
export function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** timeZones lists the IANA zones to choose from, with UTC and the current value. */
export function timeZones(current = ''): string[] {
  let zones: string[]
  try {
    zones = Intl.supportedValuesOf('timeZone')
  } catch {
    // An old browser: offer the browser's own and UTC.
    zones = [browserZone()]
  }
  const out = new Set(['UTC', ...zones])
  if (current) out.add(current)
  return [...out]
}

/** atZone writes a time as it is on the wall in a zone: Mon 21 Dec, 09:00. */
export function atZone(iso: string, zone: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  try {
    return new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', timeZone: zone || 'UTC' }).format(d)
  } catch {
    return d.toISOString()
  }
}

// ---- Webhooks -------------------------------------------------------------------

/** hookURL is where a webhook is called: the server's address and the trigger's path. */
export const hookURL = (origin: string, path: string) => origin.replace(/\/+$/, '') + path

/** The headers the server takes as a delivery's identity when the trigger names none. */
export const DEFAULT_DEDUPE = ['Idempotency-Key', 'X-Request-Id', 'X-GitHub-Delivery']

const shellQuote = (s: string) => `'${s.replaceAll("'", `'\\''`)}'`

/**
 * webhookExamples are commands to call a webhook: with the secret as a bearer
 * token, and with the body signed by it.
 */
export function webhookExamples({ url, secret, dedupeHeader, body = '{}' }: { url: string; secret: string; dedupeHeader?: string; body?: string }) {
  const id = `-H ${shellQuote(`${dedupeHeader || DEFAULT_DEDUPE[0]}: delivery-1`)}`
  const bearer = [`curl -X POST ${shellQuote(url)}`, `-H ${shellQuote(`Authorization: Bearer ${secret}`)}`, `-H 'Content-Type: application/json'`, id, `-d ${shellQuote(body)}`].join(' \\\n  ')
  const signed = [
    `BODY=${shellQuote(body)}`,
    `SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac ${shellQuote(secret)} | sed 's/^.* //')`,
    [`curl -X POST ${shellQuote(url)}`, `-H "X-Foreman-Signature: sha256=$SIG"`, `-H 'Content-Type: application/json'`, id, `--data-raw "$BODY"`].join(' \\\n  '),
  ].join('\n')
  return { bearer, signed }
}

// ---- Input mapping --------------------------------------------------------------

const PLACEHOLDER = /\\?\{\{\s*([^{}]*?)\s*\}\}/g
const PATH = /^[A-Za-z_][\w-]*(\.[\w-]+)*$/

/** What a kind fills placeholders from, as internal/triggers and internal/pulsebus do. */
export const ROOTS: Partial<Record<Kind, string[]>> = {
  schedule: ['schedule', 'trigger'],
  webhook: ['payload', 'headers', 'query', 'trigger'],
  pulse: ['event', 'trigger'],
}

function strings(v: unknown, out: string[] = []): string[] {
  if (typeof v === 'string') out.push(v)
  else if (Array.isArray(v)) v.forEach((x) => strings(x, out))
  else if (v && typeof v === 'object') Object.values(v).forEach((x) => strings(x, out))
  return out
}

/** placeholders lists the distinct paths the texts of a value use, as the server's template package reads them. */
export function placeholders(v: unknown): { paths: string[]; bad?: string } {
  const paths: string[] = []
  for (const s of strings(v)) {
    for (const m of s.matchAll(PLACEHOLDER)) {
      if (m[0].startsWith('\\')) continue
      const p = m[1]!
      if (!PATH.test(p)) return { paths, bad: m[0] }
      if (!paths.includes(p)) paths.push(p)
    }
  }
  return { paths }
}

export interface Mapping {
  /** The input to send; undefined when the text is empty. */
  value?: Record<string, unknown>
  error?: string
  /** Placeholders the kind does not fill: they would come out empty. */
  unknown: string[]
}

/** parseMapping reads the input mapping as typed. */
export function parseMapping(text: string, kind: Kind): Mapping {
  if (!text.trim()) return { unknown: [] }
  let v: unknown
  try {
    v = JSON.parse(text)
  } catch (e) {
    return { error: `This is not valid JSON: ${(e as Error).message}`, unknown: [] }
  }
  if (!v || typeof v !== 'object' || Array.isArray(v)) return { error: 'Enter a JSON object, such as {"url": "{{ payload.url }}"}.', unknown: [] }
  const { paths, bad } = placeholders(v)
  if (bad) return { error: `${bad} is not a placeholder such as {{ payload.url }}.`, unknown: [] }
  const roots = ROOTS[kind]
  return { value: v as Record<string, unknown>, unknown: roots ? paths.filter((p) => !roots.includes(p.split('.')[0]!)) : [] }
}

/** samplePayload builds a body that fills the mapping's {{ payload.… }} placeholders, for the examples. */
export function samplePayload(mapping: unknown): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const p of placeholders(mapping).paths) {
    const parts = p.split('.')
    if (parts[0] !== 'payload' || parts.length < 2 || parts.some((x) => /^\d+$/.test(x))) continue
    let cur = out
    for (const [i, part] of parts.slice(1).entries()) {
      if (i === parts.length - 2) cur[part] ??= 'example'
      else {
        if (!cur[part] || typeof cur[part] !== 'object') cur[part] = {}
        cur = cur[part] as Record<string, unknown>
      }
    }
  }
  return out
}

/** suggestMapping starts an input mapping from the task's input schema: each field from the payload, or its example value. */
export function suggestMapping(schema: unknown, kind: Kind): Record<string, unknown> {
  const props = (schema as { properties?: Record<string, { default?: unknown; examples?: unknown[] }> } | undefined)?.properties ?? {}
  const out: Record<string, unknown> = {}
  for (const [k, p] of Object.entries(props)) {
    if (kind === 'webhook') out[k] = `{{ payload.${PATH.test(k) ? k : 'value'} }}`
    else if (p.default !== undefined) out[k] = p.default
    else if (p.examples?.length) out[k] = p.examples[0]
    else out[k] = kind === 'schedule' ? '{{ schedule.time }}' : ''
  }
  return out
}

// ---- Form values ----------------------------------------------------------------

export interface Values {
  kind: Kind
  name: string
  enabled: boolean
  cron: string
  timezone: string
  missed: 'skip' | 'once'
  dedupe: string
  subject: string
  /** The input mapping as JSON text. */
  input: string
  /** An expr-lang expression a delivery must meet to start a run; webhooks and Pulse only. */
  condition: string
}

export const FORM_FIELDS = ['kind', 'name', 'enabled', 'cron', 'timezone', 'missed', 'dedupe', 'subject', 'input', 'condition'] as const

/** hasCondition says whether a kind of trigger may have a condition: schedules have nothing to test. */
export const hasCondition = (k: Kind) => k === 'webhook' || k === 'pulse'

/** CONDITION_EXAMPLES are conditions to show as placeholders. */
export const CONDITION_EXAMPLES: Partial<Record<Kind, string>> = {
  webhook: 'payload.action == "opened" && headers["x-github-event"] == "issues"',
  pulse: 'event.data.value >= 30',
}

export function toValues(t: Trigger | undefined, zone: string): Values {
  return {
    kind: t?.kind ?? 'schedule',
    name: t?.name ?? '',
    enabled: t?.enabled ?? true,
    cron: t?.schedule?.cron ?? '0 9 * * 1-5',
    timezone: t ? (t.schedule?.timezone ?? '') : zone,
    missed: t?.schedule?.missed ?? 'skip',
    dedupe: t?.webhook?.dedupe_header ?? '',
    subject: t?.pulse?.subject ?? '',
    input: t?.input === undefined || t.input === null ? '' : JSON.stringify(t.input, null, 2),
    condition: t?.condition ?? '',
  }
}

/** toInput is what the server is sent: only the kind's own settings. The mapping must have been checked with parseMapping. */
export function toInput(v: Values): TriggerInput {
  const mapping = parseMapping(v.input, v.kind).value
  return {
    name: v.name.trim(),
    kind: v.kind,
    enabled: v.enabled,
    ...(v.kind === 'schedule' ? { schedule: { cron: v.cron.trim(), timezone: v.timezone.trim(), missed: v.missed } } : {}),
    ...(v.kind === 'webhook' ? { webhook: { dedupe_header: v.dedupe.trim() } } : {}),
    ...(v.kind === 'pulse' ? { pulse: { subject: v.subject.trim() } } : {}),
    ...(mapping ? { input: mapping } : {}),
    ...(hasCondition(v.kind) && v.condition.trim() ? { condition: v.condition.trim() } : {}),
  }
}

/** inputOf is a stored trigger as it would be sent back, to change one setting of it. */
export function inputOf(t: Trigger): TriggerInput {
  return {
    name: t.name,
    kind: t.kind,
    enabled: t.enabled,
    ...(t.schedule ? { schedule: t.schedule } : {}),
    ...(t.webhook ? { webhook: t.webhook } : {}),
    ...(t.pulse ? { pulse: t.pulse } : {}),
    ...(t.input !== undefined && t.input !== null ? { input: t.input } : {}),
    ...(t.condition ? { condition: t.condition } : {}),
  }
}

function canonical(v: unknown): string {
  if (Array.isArray(v)) return `[${v.map(canonical).join(',')}]`
  if (v && typeof v === 'object')
    return `{${Object.keys(v)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${canonical((v as Record<string, unknown>)[k])}`)
      .join(',')}}`
  return JSON.stringify(v ?? null)
}

/**
 * sameSettings reports whether two versions of a trigger are configured
 * alike. A trigger's version also changes when it fires; that is no reason
 * to refuse a change made meanwhile.
 */
export const sameSettings = (a: Trigger, b: Trigger) => canonical(inputOf(a)) === canonical(inputOf(b))

/** The form field that shows a problem the server found with a body field. */
const FIELD_OF: [string, (typeof FORM_FIELDS)[number]][] = [
  ['schedule.cron', 'cron'],
  ['schedule.timezone', 'timezone'],
  ['schedule.missed', 'missed'],
  ['schedule', 'cron'],
  ['webhook.dedupe_header', 'dedupe'],
  ['webhook', 'dedupe'],
  ['pulse.subject', 'subject'],
  ['pulse', 'subject'],
  ['input', 'input'],
  ['condition', 'condition'],
  ['name', 'name'],
  ['kind', 'kind'],
  ['enabled', 'enabled'],
]

/** sentence makes a server's message read on its own: "is not a time zone" becomes "This is not a time zone". */
export function sentence(msg: string): string {
  const m = msg.trim()
  if (/^(is|are) /.test(m)) return `This ${m}`
  return m.charAt(0).toUpperCase() + m.slice(1)
}

/** triggerErrors places the server's field problems next to the form's fields; the rest go above the form. */
export function triggerErrors(fields: Record<string, string>): { form?: string; fields: Record<string, string> } {
  const out: { form?: string; fields: Record<string, string> } = { fields: {} }
  const rest: string[] = []
  for (const [k, message] of Object.entries(fields)) {
    const to = FIELD_OF.find(([from]) => k === from || k.startsWith(from + '.') || k.startsWith(from + '['))?.[1]
    if (to) out.fields[to] ??= sentence(message)
    else rest.push(`${k}: ${message}`)
  }
  if (rest.length) out.form = rest.join('; ')
  return out
}

// ---- Deliveries -----------------------------------------------------------------

export function outcome(d: Pick<Delivery, 'status' | 'reason'>): { label: string; tone: 'success' | 'neutral' | 'warning' | 'danger' } {
  switch (d.status) {
    case 'started':
      return { label: 'Started', tone: 'success' }
    case 'skipped':
      return { label: 'Skipped', tone: 'neutral' }
    case 'filtered':
      // A condition that could not be evaluated is worth a look; one that was false is what it is for.
      return { label: 'Filtered', tone: conditionFailed(d.reason) ? 'warning' : 'neutral' }
    default:
      return { label: 'Rejected', tone: 'danger' }
  }
}

/** conditionFailed says whether a filtered delivery's condition could not be evaluated, rather than being false. */
export const conditionFailed = (reason: string | undefined) => !!reason?.startsWith('The condition could not be evaluated')

/** runRef reads a run's name, such as parse-feed/12, for a link to it. */
export function runRef(name: string | undefined): { task: string; number: string } | undefined {
  const m = /^(.+)\/(\d+)$/.exec(name ?? '')
  return m ? { task: m[1]!, number: m[2]! } : undefined
}

/** externalID writes what identified a delivery for people: the header and its value, or the scheduled time. */
export function externalID(d: Pick<Delivery, 'external_id' | 'id'>): string | undefined {
  // Without one the server uses the delivery's own ID, which says nothing more.
  return d.external_id && d.external_id !== d.id ? d.external_id : undefined
}

/** prettyPayload indents a JSON payload; anything else is shown as it came. */
export function prettyPayload(p: string): string {
  try {
    return JSON.stringify(JSON.parse(p), null, 2)
  } catch {
    return p
  }
}
