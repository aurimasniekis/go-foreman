import { describe, expect, it } from 'vitest'
import type { Agent, Credential, Run, Task, Trigger } from '@/lib/api/types'
import { activeCounts, buildAttention, dayLabel, groupOutcomes, niceScale, recentFailures, sumDecimals, summarizeAgents, summarizeCredentials, upcomingStarts } from './home'

const NOW = Date.parse('2026-12-17T12:00:00Z')
const ago = (ms: number) => new Date(NOW - ms).toISOString()
const H = 3_600_000

const run = (over: Partial<Run> = {}): Run =>
  ({
    id: 'run_1',
    task_id: 'tsk_1',
    task_slug: 'parse-feed',
    task_name: 'Parse feed',
    number: 1,
    name: 'parse-feed/1',
    revision: 1,
    state: 'failed',
    trigger: { kind: 'manual' },
    attempt: 1,
    created_at: ago(2 * H),
    finished_at: ago(H),
    usage: { input: 0, output: 0, cache_read: 0, cache_write: 0 },
    tokens: 0,
    cost: '0',
    cost_complete: true,
    turns: 0,
    mcp_calls: 0,
    last_seq: 0,
    ...over,
  }) as Run

const agent = (over: Partial<Agent> = {}): Agent => ({ id: 'agt_1', name: 'host-1', online: true, enabled: true, draining: false, running: 0, max_runs: 2, ...over }) as Agent
const credential = (over: Partial<Credential> = {}): Credential =>
  ({ id: 'crd_1', name: 'Main key', kind: 'api_key', hint: '…abcd', enabled: true, models: [], max_runs: 0, health: 'ok', created_at: ago(H), updated_at: ago(H), ...over }) as Credential

describe('groupOutcomes', () => {
  it('sums the failed states and leaves the rest as other', () => {
    expect(groupOutcomes({ succeeded: 5, failed: 1, timed_out: 2, lost: 1, budget_exceeded: 1, cancelled: 3 })).toEqual({ succeeded: 5, failed: 5, other: 3, total: 13 })
    expect(groupOutcomes(undefined)).toEqual({ succeeded: 0, failed: 0, other: 0, total: 0 })
  })
})

describe('activeCounts', () => {
  it('splits waiting runs from those an agent has', () => {
    expect(activeCounts({ queued: 3, assigned: 1, preparing: 1, starting: 0, running: 2, finalizing: 1 })).toEqual({ queued: 3, busy: 5 })
    expect(activeCounts({})).toEqual({ queued: 0, busy: 0 })
  })
})

describe('recentFailures', () => {
  it('keeps runs that ended badly in the last 24 hours', () => {
    const runs = [run({ id: 'a' }), run({ id: 'b', finished_at: ago(25 * H) }), run({ id: 'c', state: 'succeeded' }), run({ id: 'd', state: 'lost' }), run({ id: 'e', finished_at: undefined })]
    expect(recentFailures(runs, NOW).map((r) => r.id)).toEqual(['a', 'd'])
  })
})

describe('buildAttention', () => {
  it('says nothing when all is well', () => {
    expect(buildAttention({ now: NOW, failures: [], credentials: [credential()], agents: [agent()], hasTasks: true })).toEqual([])
  })

  it('says nothing about setup before any task exists', () => {
    expect(buildAttention({ now: NOW, failures: [], credentials: [], agents: [], hasTasks: false })).toEqual([])
  })

  it('puts what stops every run first, then credentials, then failed runs', () => {
    const items = buildAttention({
      now: NOW,
      failures: [run({ id: 'r1' })],
      credentials: [credential({ id: 'cool', health: 'cooldown', cooldown_until: ago(-H) }), credential({ id: 'bad', health: 'rejected' }), credential({ id: 'off', enabled: false, health: 'rejected' })],
      agents: [agent({ online: false }), agent({ id: 'agt_2', draining: true })],
      queued: 4,
      hasTasks: true,
    })
    expect(items.map((i) => i.id)).toEqual(['no-agent', 'credential-bad', 'credential-cool', 'run-r1'])
    expect(items[0]).toMatchObject({ agents: 2, queued: 4 })
  })

  it('reports a missing credential and a cooldown that has passed is not', () => {
    const items = buildAttention({ now: NOW, credentials: [credential({ enabled: false }), credential({ id: 'x', enabled: false })], hasTasks: true })
    expect(items.map((i) => i.id)).toEqual(['no-credential'])
    expect(buildAttention({ now: NOW, credentials: [credential({ health: 'cooldown', cooldown_until: ago(H) })], hasTasks: true })).toEqual([])
  })

  it('leaves out what may not be read', () => {
    expect(buildAttention({ now: NOW, failures: [run()], hasTasks: true }).map((i) => i.kind)).toEqual(['run'])
  })
})

describe('summaries', () => {
  it('counts agents by what they do and their load', () => {
    const s = summarizeAgents([agent({ running: 1 }), agent({ draining: true, running: 1, max_runs: 4 }), agent({ online: false, max_runs: 8 }), agent({ enabled: false, online: true })])
    expect(s).toEqual({ online: 1, offline: 1, draining: 1, disabled: 1, running: 2, capacity: 2 })
  })

  it('counts credentials by health', () => {
    expect(summarizeCredentials([credential(), credential({ health: 'unknown' }), credential({ health: 'cooldown' }), credential({ health: 'rejected' }), credential({ enabled: false })])).toEqual({
      healthy: 1,
      unused: 1,
      cooldown: 1,
      rejected: 1,
      disabled: 1,
    })
  })
})

describe('upcomingStarts', () => {
  const trigger = (over: Partial<Trigger>): Trigger => ({ id: 't', task_id: 'tsk_1', task_slug: 'parse-feed', kind: 'schedule', name: 'Mornings', enabled: true, created_at: ago(H), updated_at: ago(H), ...over }) as Trigger
  const task = (slug: string, name: string, enabled = true) => ({ slug, enabled, spec: { name } }) as Task

  it('lists each schedule by its next start, soonest first, without past times, disabled schedules or disabled tasks', () => {
    const triggers = [
      trigger({ id: 'a', upcoming: [ago(-3 * H), ago(-27 * H)] }),
      trigger({ id: 'b', task_slug: 'digest', upcoming: [ago(H), ago(-H)] }),
      trigger({ id: 'c', enabled: false, upcoming: [ago(-2 * H)] }),
      trigger({ id: 'd', task_slug: 'paused', upcoming: [ago(-2 * H)] }),
      trigger({ id: 'e', kind: 'webhook' }),
    ]
    const tasks = [task('parse-feed', 'Parse feed'), task('digest', 'Daily digest'), task('paused', 'Paused', false)]
    const out = upcomingStarts(triggers, tasks, NOW)
    expect(out.map((u) => [u.trigger.id, u.taskName, u.at, u.then])).toEqual([
      ['b', 'Daily digest', ago(-H), undefined],
      ['a', 'Parse feed', ago(-3 * H), ago(-27 * H)],
    ])
    expect(upcomingStarts(triggers, tasks, NOW, 1)).toHaveLength(1)
    // Without the tasks, the slug names it.
    expect(upcomingStarts([trigger({ upcoming: [ago(-H)] })], undefined, NOW)[0]?.taskName).toBe('parse-feed')
  })
})

describe('niceScale', () => {
  it('rounds the top up to a round number with even steps', () => {
    expect(niceScale(7, { whole: true })).toEqual({ max: 8, ticks: [0, 2, 4, 6, 8] })
    expect(niceScale(13, { whole: true })).toEqual({ max: 15, ticks: [0, 5, 10, 15] })
    expect(niceScale(1, { whole: true })).toEqual({ max: 1, ticks: [0, 1] })
    expect(niceScale(100)).toEqual({ max: 100, ticks: [0, 50, 100] })
    expect(niceScale(0.37)).toEqual({ max: 0.4, ticks: [0, 0.1, 0.2, 0.3, 0.4] })
  })

  it('has a scale with nothing to show', () => {
    expect(niceScale(0, { whole: true })).toEqual({ max: 4, ticks: [0, 1, 2, 3, 4] })
    expect(niceScale(Number.NaN).max).toBe(1)
  })

  it('always covers the largest value', () => {
    for (const v of [1, 3, 9, 11, 49, 51, 99, 101, 999, 0.012, 2.5, 1234.5]) {
      const s = niceScale(v)
      expect(s.max).toBeGreaterThanOrEqual(v)
      expect(s.ticks.length).toBeLessThanOrEqual(6)
    }
  })
})

describe('dayLabel', () => {
  it('writes the date the same in every zone', () => {
    expect(dayLabel('2026-12-14')).toBe('Mon 14 Dec')
    expect(dayLabel('2026-12-04', 'axis')).toBe('4')
    expect(dayLabel('nonsense')).toBe('nonsense')
  })
})

describe('sumDecimals', () => {
  it('adds exact decimals', () => {
    expect(sumDecimals(['0.1', '0.2', '1.005'])).toBe('1.305')
    expect(sumDecimals(['0', '12'])).toBe('12')
    expect(sumDecimals([])).toBe('0')
    expect(sumDecimals(['-0.5', '0.25'])).toBe('-0.25')
  })
})
