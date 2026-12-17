import { describe, expect, it } from 'vitest'
import type { Pool } from '@/lib/api/types'
import { healthLook, poolErrors, priorityError, strategyLabel, toPoolInput, toPoolValues, toggleMember, usedBy } from './pools'

const pool = (over: Partial<Pool> = {}): Pool => ({
  id: 'pol_1',
  name: 'Team',
  strategy: 'priority',
  default: false,
  members: [
    { credential: 'crd_a', name: 'a', health: 'ok', priority: 10 },
    { credential: 'crd_b', name: 'b', health: 'cooldown' },
  ],
  tasks: [],
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  ...over,
})

describe('credential pools', () => {
  it('names strategies and health in words', () => {
    expect(strategyLabel('round_robin')).toBe('Takes turns')
    expect(strategyLabel('priority')).toBe('By priority')
    expect(healthLook('ok')).toEqual({ tone: 'success', label: 'Healthy' })
    expect(healthLook('cooldown')).toEqual({ tone: 'warning', label: 'Cooling down' })
    expect(healthLook('rejected')).toEqual({ tone: 'danger', label: 'Rejected' })
    expect(healthLook('unknown')).toEqual({ tone: 'neutral', label: 'Not used yet' })
    expect(healthLook(undefined).label).toBe('Not used yet')
  })

  it('round-trips a pool through the form', () => {
    const v = toPoolValues(pool())
    expect(v).toEqual({ name: 'Team', strategy: 'priority', default: false, members: [{ credential: 'crd_a', priority: '10' }, { credential: 'crd_b', priority: '0' }] })
    expect(toPoolInput(v)).toEqual({ name: 'Team', strategy: 'priority', default: false, members: [{ credential: 'crd_a', priority: 10 }, { credential: 'crd_b' }] })
  })

  it('starts a new pool as the default only when asked', () => {
    expect(toPoolValues()).toEqual({ name: '', strategy: 'round_robin', default: false, members: [] })
    expect(toPoolValues(undefined, true).default).toBe(true)
    // An existing pool keeps its own.
    expect(toPoolValues(pool({ default: false }), true).default).toBe(false)
  })

  it('sends priorities with either strategy, and trims the name', () => {
    expect(toPoolInput({ name: '  Team ', strategy: 'round_robin', default: true, members: [{ credential: 'x', priority: ' -5 ' }, { credential: 'y', priority: '' }] })).toEqual({
      name: 'Team',
      strategy: 'round_robin',
      default: true,
      members: [{ credential: 'x', priority: -5 }, { credential: 'y' }],
    })
    // What cannot be read is 0; the form refuses it first with the priority strategy.
    expect(toPoolInput({ name: 'T', strategy: 'round_robin', default: false, members: [{ credential: 'x', priority: '1.5' }] }).members).toEqual([{ credential: 'x' }])
  })

  it('checks priorities', () => {
    expect(priorityError('')).toBeUndefined()
    expect(priorityError('0')).toBeUndefined()
    expect(priorityError('-1000')).toBeUndefined()
    expect(priorityError('1000')).toBeUndefined()
    expect(priorityError('1001')).toBe('A whole number from -1000 to 1000')
    expect(priorityError('2.5')).toBeDefined()
    expect(priorityError('ten')).toBeDefined()
  })

  it('ticks members in the order of the credentials, keeping their priority', () => {
    const order = ['a', 'b', 'c']
    let m = toggleMember([], 'c', true, order)
    m = toggleMember(m, 'a', true, order)
    expect(m.map((x) => x.credential)).toEqual(['a', 'c'])
    m = [{ credential: 'a', priority: '7' }, ...m.slice(1)]
    expect(toggleMember(m, 'a', true, order)).toEqual([{ credential: 'a', priority: '7' }, { credential: 'c', priority: '0' }])
    expect(toggleMember(m, 'a', false, order)).toEqual([{ credential: 'c', priority: '0' }])
    // Not in the list: last.
    expect(toggleMember(m, 'z', true, order).map((x) => x.credential)).toEqual(['a', 'c', 'z'])
  })

  it('places what the server refused', () => {
    expect(poolErrors({ name: 'is required', 'members[1].credential': 'no credential "x"', default: 'odd' })).toEqual({
      form: 'default: odd',
      fields: { name: 'is required', members: 'no credential "x"' },
    })
    expect(poolErrors({ strategy: 'must be round_robin or priority' })).toEqual({ fields: { strategy: 'must be round_robin or priority' } })
  })

  it('says which tasks use a pool', () => {
    expect(usedBy({ default: true, tasks: [] })).toBe('Tasks that choose no pool or credential.')
    expect(usedBy({ default: true, tasks: ['a'] })).toBe('Tasks that choose no pool or credential, and these:')
    expect(usedBy({ default: false, tasks: null })).toBe('No task uses it yet.')
    expect(usedBy({ default: false, tasks: ['a'] })).toBe('Used by')
  })
})
