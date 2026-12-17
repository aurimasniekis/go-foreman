import type { Pool, PoolInput } from '@/lib/api/types'

/**
 * Helpers for credential pools: sets of credentials that runs take turns
 * with. Everything here is pure, so it is tested in pools.test.ts.
 */

export type Strategy = Pool['strategy']

export const STRATEGIES: { value: Strategy; label: string; hint: string }[] = [
  { value: 'round_robin', label: 'Takes turns', hint: 'Each run takes the member used least recently.' },
  { value: 'priority', label: 'By priority', hint: 'Each run takes the usable member with the highest priority; among equals, the one used least recently.' },
]

export const strategyLabel = (s: Strategy) => STRATEGIES.find((x) => x.value === s)?.label ?? s

export type Tone = 'success' | 'danger' | 'warning' | 'neutral'

/** healthLook is how a credential's health is shown: what the provider last said about it. */
export function healthLook(health: string | undefined): { tone: Tone; label: string } {
  switch (health) {
    case 'ok':
      return { tone: 'success', label: 'Healthy' }
    case 'rejected':
      return { tone: 'danger', label: 'Rejected' }
    case 'cooldown':
      return { tone: 'warning', label: 'Cooling down' }
    default:
      return { tone: 'neutral', label: 'Not used yet' }
  }
}

export interface MemberValue {
  credential: string
  /** As typed; only the priority strategy uses it. */
  priority: string
}

export interface PoolValues {
  name: string
  strategy: Strategy
  default: boolean
  members: MemberValue[]
}

export const PRIORITY_MIN = -1000
export const PRIORITY_MAX = 1000

export function toPoolValues(p?: Pool, makeDefault = false): PoolValues {
  return {
    name: p?.name ?? '',
    strategy: p?.strategy ?? 'round_robin',
    default: p?.default ?? makeDefault,
    members: (p?.members ?? []).map((m) => ({ credential: m.credential, priority: String(m.priority ?? 0) })),
  }
}

/** priorityError checks a typed priority: a whole number from -1000 to 1000. Empty is 0. */
export function priorityError(s: string): string | undefined {
  const t = s.trim()
  if (t === '') return undefined
  const n = Number(t)
  return /^-?\d+$/.test(t) && n >= PRIORITY_MIN && n <= PRIORITY_MAX ? undefined : `A whole number from ${PRIORITY_MIN} to ${PRIORITY_MAX}`
}

/** toPoolInput is what is sent. Priorities are kept with either strategy, so switching back loses nothing. */
export function toPoolInput(v: PoolValues): PoolInput {
  return {
    name: v.name.trim(),
    strategy: v.strategy,
    default: v.default,
    members: v.members.map((m) => {
      const n = priorityError(m.priority) ? 0 : Number(m.priority.trim() || 0)
      return n ? { credential: m.credential, priority: n } : { credential: m.credential }
    }),
  }
}

/** toggleMember adds a credential to the members or takes it out, keeping the order of `order`. */
export function toggleMember(members: readonly MemberValue[], credential: string, on: boolean, order: readonly string[]): MemberValue[] {
  const rest = members.filter((m) => m.credential !== credential)
  if (!on) return rest
  const next = [...rest, members.find((m) => m.credential === credential) ?? { credential, priority: '0' }]
  const at = (id: string) => {
    const i = order.indexOf(id)
    return i < 0 ? order.length : i
  }
  return next.sort((a, b) => at(a.credential) - at(b.credential))
}

/** poolErrors places what the server refused: members' problems by the list of credentials, the rest above the form. */
export function poolErrors(fields: Record<string, string>): { form?: string; fields: Record<string, string> } {
  const out: { form?: string; fields: Record<string, string> } = { fields: {} }
  const rest: string[] = []
  for (const [k, m] of Object.entries(fields)) {
    const f = k === 'name' || k === 'strategy' ? k : k.startsWith('members') ? 'members' : undefined
    if (f) out.fields[f] ??= m
    else rest.push(`${k}: ${m}`)
  }
  if (rest.length) out.form = rest.join('; ')
  return out
}

/** usedBy says which tasks a run of the pool comes from. */
export function usedBy(p: Pick<Pool, 'default' | 'tasks'>): string {
  const n = p.tasks?.length ?? 0
  if (p.default) return n ? 'Tasks that choose no pool or credential, and these:' : 'Tasks that choose no pool or credential.'
  return n ? 'Used by' : 'No task uses it yet.'
}
