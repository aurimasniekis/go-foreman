import type { Agent, Credential, Run, Task, Trigger } from '@/lib/api/types'

/**
 * Helpers of the Home page: what needs attention, the next scheduled starts
 * and the scale of the day charts. Everything here is pure, so it is tested
 * in home.test.ts.
 */

/** The states a run ends in that count as failed. */
export const FAILED_STATES = ['failed', 'timed_out', 'budget_exceeded', 'lost'] as const

/** The states a run is in once an agent has it, until it ends. */
const BUSY_STATES = ['assigned', 'preparing', 'starting', 'running', 'finalizing']

const DAY_MS = 86_400_000

export interface OutcomeGroups {
  succeeded: number
  failed: number
  /** Cancelled, and anything else that is neither. */
  other: number
  total: number
}

/** groupOutcomes sums runs that ended, by state, into succeeded, failed and other. */
export function groupOutcomes(outcomes: Record<string, number> | null | undefined): OutcomeGroups {
  const g = { succeeded: 0, failed: 0, other: 0, total: 0 }
  for (const [state, n] of Object.entries(outcomes ?? {})) {
    if (state === 'succeeded') g.succeeded += n
    else if ((FAILED_STATES as readonly string[]).includes(state)) g.failed += n
    else g.other += n
    g.total += n
  }
  return g
}

/** activeCounts splits unfinished runs into those waiting for an agent and those an agent has. */
export function activeCounts(active: Record<string, number> | null | undefined): { queued: number; busy: number } {
  const a = active ?? {}
  return { queued: a.queued ?? 0, busy: BUSY_STATES.reduce((n, s) => n + (a[s] ?? 0), 0) }
}

// ---- Needs attention -------------------------------------------------------------

export type AttentionItem =
  | { kind: 'run'; id: string; run: Run }
  | { kind: 'credential'; id: string; credential: Credential }
  | { kind: 'no-credential'; id: string }
  | { kind: 'no-agent'; id: string; agents: number; queued: number }

export interface AttentionInput {
  now: number
  /** Recent runs that ended badly, newest first; undefined when they may not be read. */
  failures?: Run[]
  /** undefined when they may not be read. */
  credentials?: Credential[]
  /** undefined when they may not be read. */
  agents?: Agent[]
  /** Runs waiting for an agent. */
  queued?: number
  /** Whether any task exists; a fresh install has nothing to fix yet. */
  hasTasks: boolean
}

/** recentFailures keeps the runs that ended badly in the last 24 hours. */
export function recentFailures(runs: Run[] | undefined, now: number): Run[] {
  return (runs ?? []).filter((r) => (FAILED_STATES as readonly string[]).includes(r.state) && r.finished_at && now - Date.parse(r.finished_at) < DAY_MS)
}

/**
 * buildAttention lists what someone has to look at, most pressing first:
 * nothing can run (no agent online, no usable credential), credentials the
 * provider refuses or slows down, then runs that failed in the last 24 hours.
 */
export function buildAttention({ now, failures, credentials, agents, queued = 0, hasTasks }: AttentionInput): AttentionItem[] {
  const out: AttentionItem[] = []
  if (agents && hasTasks && !agents.some((a) => a.online && a.enabled && !a.draining)) out.push({ kind: 'no-agent', id: 'no-agent', agents: agents.length, queued })
  if (credentials) {
    const usable = credentials.filter((c) => c.enabled)
    if (hasTasks && usable.length === 0) out.push({ kind: 'no-credential', id: 'no-credential' })
    // Rejected first: it does not recover by itself.
    for (const c of usable.filter((c) => c.health === 'rejected')) out.push({ kind: 'credential', id: `credential-${c.id}`, credential: c })
    for (const c of usable.filter((c) => c.health === 'cooldown' && (!c.cooldown_until || Date.parse(c.cooldown_until) > now)))
      out.push({ kind: 'credential', id: `credential-${c.id}`, credential: c })
  }
  for (const r of recentFailures(failures, now)) out.push({ kind: 'run', id: `run-${r.id}`, run: r })
  return out
}

// ---- Execution health ------------------------------------------------------------

export interface AgentSummary {
  online: number
  offline: number
  draining: number
  disabled: number
  /** Runs on online agents, and how many they take at once. */
  running: number
  capacity: number
}

/** summarizeAgents counts agents by what they do now; disabled and draining ones are counted apart from online. */
export function summarizeAgents(agents: Agent[]): AgentSummary {
  const s = { online: 0, offline: 0, draining: 0, disabled: 0, running: 0, capacity: 0 }
  for (const a of agents) {
    if (!a.enabled) s.disabled++
    else if (!a.online) s.offline++
    else if (a.draining) s.draining++
    else s.online++
    if (a.online) s.running += a.running
    if (a.online && a.enabled && !a.draining) s.capacity += a.max_runs
  }
  return s
}

export interface CredentialSummary {
  healthy: number
  unused: number
  cooldown: number
  rejected: number
  disabled: number
}

export function summarizeCredentials(credentials: Credential[]): CredentialSummary {
  const s = { healthy: 0, unused: 0, cooldown: 0, rejected: 0, disabled: 0 }
  for (const c of credentials) {
    if (!c.enabled) s.disabled++
    else if (c.health === 'ok') s.healthy++
    else if (c.health === 'cooldown') s.cooldown++
    else if (c.health === 'rejected') s.rejected++
    else s.unused++
  }
  return s
}

// ---- Upcoming starts -------------------------------------------------------------

export interface UpcomingStart {
  key: string
  /** The schedule's next start. */
  at: string
  /** The one after it, if known. */
  then?: string
  trigger: Trigger
  /** The task's name, or its slug when the task is not known. */
  taskName: string
}

/**
 * upcomingStarts lists the enabled schedules by their next start, soonest
 * first, one row each. Schedules of disabled tasks start nothing; times that
 * have passed since the list was read are dropped.
 */
export function upcomingStarts(triggers: Trigger[] | undefined, tasks: Task[] | undefined, now: number, limit = 5): UpcomingStart[] {
  const bySlug = new Map((tasks ?? []).map((t) => [t.slug, t]))
  const out: UpcomingStart[] = []
  for (const t of triggers ?? []) {
    if (t.kind !== 'schedule' || !t.enabled) continue
    const task = bySlug.get(t.task_slug)
    if (task && !task.enabled) continue
    const [at, then] = (t.upcoming ?? []).filter((x) => Date.parse(x) > now).sort((a, b) => Date.parse(a) - Date.parse(b))
    if (at) out.push({ key: t.id, at, then, trigger: t, taskName: task?.spec.name ?? t.task_slug })
  }
  return out.sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).slice(0, limit)
}

// ---- Day charts ------------------------------------------------------------------

/**
 * niceScale rounds the largest value up to 1, 2 or 5 times a power of ten and
 * splits it into even steps, so gridlines fall on round numbers. With `whole`
 * (counts) a step is never a fraction.
 */
export function niceScale(max: number, { steps = 4, whole = false }: { steps?: number; whole?: boolean } = {}): { max: number; ticks: number[] } {
  if (!Number.isFinite(max) || max <= 0) return { max: whole ? steps : 1, ticks: Array.from({ length: steps + 1 }, (_, i) => (whole ? i : i / steps)) }
  const raw = max / steps
  const pow = 10 ** Math.floor(Math.log10(raw))
  let step = [1, 2, 5, 10].map((m) => m * pow).find((s) => s >= raw - 1e-12) ?? 10 * pow
  if (whole) step = Math.max(1, Math.ceil(step))
  // Fewer steps when a round step already covers the largest value.
  const n = Math.max(1, Math.ceil(max / step - 1e-9))
  const ticks = Array.from({ length: n + 1 }, (_, i) => Number((i * step).toPrecision(12)))
  return { max: ticks.at(-1)!, ticks }
}

/** dayLabel writes a YYYY-MM-DD day for the chart's axis and table: "Mon 14 Dec". */
export function dayLabel(date: string, style: 'short' | 'axis' = 'short'): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date)
  if (!m) return date
  // Noon UTC is the same date in every zone.
  const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]), 12))
  if (style === 'axis') return String(d.getUTCDate())
  return new Intl.DateTimeFormat('en-GB', { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' }).format(d)
}

/** costNumber reads the API's decimal string for scaling a chart; amounts are shown with formatMoney. */
export const costNumber = (v: string | null | undefined) => {
  const n = Number(v)
  return Number.isFinite(n) ? n : 0
}

/** sumDecimals adds the API's exact decimal strings without floats. */
export function sumDecimals(values: string[]): string {
  const places = Math.max(0, ...values.map((v) => v.split('.')[1]?.length ?? 0))
  let sum = 0n
  for (const v of values) {
    const m = /^(-?)(\d+)(?:\.(\d+))?$/.exec(v)
    if (!m) continue
    const n = BigInt(m[2]! + (m[3] ?? '').padEnd(places, '0'))
    sum += m[1] ? -n : n
  }
  const neg = sum < 0n
  const s = (neg ? -sum : sum).toString().padStart(places + 1, '0')
  return `${neg ? '-' : ''}${places ? `${s.slice(0, -places)}.${s.slice(-places)}` : s}`
}

/** plural writes "1 run", "3 runs". */
export const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`
