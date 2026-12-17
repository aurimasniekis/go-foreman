import { describe, expect, it } from 'vitest'
import {
  buildColumns,
  buildSeries,
  bucketLabel,
  chartSummary,
  estimate,
  filterKey,
  filterName,
  filtersOf,
  groupName,
  labelEvery,
  parseUsageSearch,
  toggleFilter,
  withGroup,
  withRange,
  type UsageGroup,
  type UsageReport,
} from './usage'

const group = (key: string, name: string, tokens: number, over: Partial<UsageGroup> = {}): UsageGroup => ({
  key,
  name,
  tokens,
  input: tokens,
  output: 0,
  cache_read: 0,
  cache_write: 0,
  requests: 1,
  runs: 1,
  cost: '0.10',
  cost_complete: true,
  ...over,
})

const report = (over: Partial<UsageReport> = {}): UsageReport => ({
  from: '2026-12-10T22:00:00Z',
  to: '2026-12-17T12:00:00Z',
  bucket: 'day',
  group: 'task',
  filters: [],
  totals: { tokens: 600, input: 600, output: 0, cache_read: 0, cache_write: 0, requests: 3, runs: 3, cost: '0.30', cost_complete: true },
  groups: [group('tsk_b', 'Zeta report', 300), group('tsk_a', 'Alpha feed', 200), group('tsk_c', 'Mid task', 100)],
  series: ['tsk_b', 'tsk_a'],
  buckets: [
    { start: '2026-12-15T22:00:00Z', tokens: [0, 0, 0], total: 0 },
    { start: '2026-12-16T22:00:00Z', tokens: [300, 200, 100], total: 600 },
  ],
  ...over,
})

describe('parseUsageSearch', () => {
  it('keeps what it knows and leaves defaults out', () => {
    expect(parseUsageSearch({ range: '30d', group: 'model', task: ' tsk_1 ', model: '', junk: 'x' })).toEqual({ range: '30d', group: 'model', task: 'tsk_1' })
    expect(parseUsageSearch({ range: '7d', group: 'task' })).toEqual({})
    expect(parseUsageSearch({ range: '1y', group: 'space', agent: 5 })).toEqual({})
  })

  it('changes one choice and drops defaults', () => {
    expect(withRange({ range: '30d', task: 'a' }, '7d')).toEqual({ range: undefined, task: 'a' })
    expect(withGroup({}, 'agent')).toEqual({ group: 'agent' })
    expect(withGroup({ group: 'agent' }, 'task')).toEqual({ group: undefined })
  })
})

describe('filters', () => {
  it('toggles a filter by a row', () => {
    const on = toggleFilter({ group: 'model' }, 'model', 'claude-opus-5-5')
    expect(on).toEqual({ group: 'model', model: 'claude-opus-5-5' })
    expect(toggleFilter(on, 'model', 'claude-opus-5-5')).toEqual({ group: 'model', model: undefined })
    // One value a filter: another replaces it.
    expect(toggleFilter(on, 'model', 'claude-haiku-5-5').model).toBe('claude-haiku-5-5')
  })

  it('picks the filters out of the search', () => {
    expect(filtersOf({ range: '24h', group: 'task', task: 'a', trigger: 'webhook' })).toEqual({ task: 'a', trigger: 'webhook' })
  })

  it('names a filter from what is known, else by its key', () => {
    const names = new Map([['task:tsk_1', 'Parse feed']])
    expect(filterName('task', 'tsk_1', names)).toBe('Parse feed')
    expect(filterName('credential', 'crd_1', names)).toBe('crd_1')
    expect(filterName('trigger', 'manual', names)).toBe('Started by hand')
    expect(filterName('credential', 'none', names)).toBe('None')
  })

  it('filters by "none" only where the API can', () => {
    expect(filterKey('task', { key: 'tsk_1' })).toBe('tsk_1')
    expect(filterKey('credential', { key: '' })).toBe('none')
    expect(filterKey('agent', { key: '' })).toBe('none')
    expect(filterKey('task', { key: '' })).toBeUndefined()
    expect(filterKey('model', { key: '' })).toBeUndefined()
  })
})

describe('groupName', () => {
  it('names usage with none, triggers and the rest', () => {
    expect(groupName('credential', { key: '', name: '' })).toBe('None')
    expect(groupName('trigger', { key: 'schedule', name: 'schedule' })).toBe('Schedule')
    expect(groupName('trigger', { key: 'rerun', name: 'rerun' })).toBe('Run again')
    expect(groupName('task', { key: 'tsk_1', name: 'Parse feed' })).toBe('Parse feed')
    expect(groupName('task', { key: 'tsk_1', name: '' })).toBe('tsk_1')
  })
})

describe('buildSeries', () => {
  it('colours the shown groups in the order of their names, then Other', () => {
    const s = buildSeries(report(), 'task')
    expect(s.map((x) => [x.label, x.fill, x.index])).toEqual([
      ['Alpha feed', 'bg-chart1', 1],
      ['Zeta report', 'bg-chart2', 0],
      ['Other', 'bg-chart-other', 2],
    ])
  })

  it('has no Other when everything is shown', () => {
    const r = report({ buckets: [{ start: '2026-12-16T22:00:00Z', tokens: [300, 200, 0], total: 500 }] })
    expect(buildSeries(r, 'task').map((x) => x.label)).toEqual(['Alpha feed', 'Zeta report'])
  })

  it('a colour stays with its group when the ranking changes', () => {
    const a = buildSeries(report(), 'task')
    const b = buildSeries(report({ series: ['tsk_a', 'tsk_b'], buckets: [{ start: 'x', tokens: [5, 1, 0], total: 6 }] }), 'task')
    expect(b.find((s) => s.label === 'Zeta report')?.fill).toBe(a.find((s) => s.label === 'Zeta report')?.fill)
  })

  it('names triggers and usage with none', () => {
    const r = report({ group: 'trigger', groups: [group('manual', 'manual', 2), group('', '', 1)], series: ['manual', ''], buckets: [] })
    expect(buildSeries(r, 'trigger').map((s) => s.label)).toEqual(['None', 'Started by hand'])
  })
})

describe('buildColumns', () => {
  it('makes a column a bucket with the series that have tokens', () => {
    const r = report()
    const cols = buildColumns(r, buildSeries(r, 'task'))
    expect(cols).toHaveLength(2)
    expect(cols[0]).toMatchObject({ total: 0, parts: [] })
    expect(cols[1]!.parts).toEqual([
      { label: 'Alpha feed', fill: 'bg-chart1', value: 200 },
      { label: 'Zeta report', fill: 'bg-chart2', value: 300 },
      { label: 'Other', fill: 'bg-chart-other', value: 100 },
    ])
  })

  it('copes with a report without buckets', () => {
    expect(buildColumns(report({ buckets: null }), [])).toEqual([])
  })
})

describe('labels', () => {
  it('writes a bucket in the browser zone', () => {
    // Midnight in Vilnius is 22:00 UTC the day before.
    expect(bucketLabel('2026-12-16T22:00:00Z', 'day', 'Europe/Vilnius')).toBe('17 Dec')
    expect(bucketLabel('2026-12-16T22:00:00Z', 'day', 'Europe/Vilnius', 'long')).toBe('Thu 17 Dec')
    expect(bucketLabel('2026-12-17T09:00:00Z', 'hour', 'Europe/Vilnius')).toBe('11:00')
    expect(bucketLabel('2026-12-17T09:00:00Z', 'hour', 'Europe/Vilnius', 'long')).toBe('Thu 17 Dec, 11:00')
    expect(bucketLabel('2026-12-17T09:00:00Z', 'hour', 'Not/AZone')).toBe('09:00')
    expect(bucketLabel('nonsense', 'hour', 'UTC')).toBe('nonsense')
  })

  it('labels fewer bars as there are more', () => {
    expect(labelEvery('hour', 24)).toBe(3)
    expect(labelEvery('day', 7)).toBe(1)
    expect(labelEvery('day', 30)).toBe(5)
    expect(labelEvery('day', 90)).toBe(14)
  })

  it('sums the chart up in words', () => {
    const r = report()
    expect(chartSummary(r, buildColumns(r, buildSeries(r, 'task')), 'task', 'Europe/Vilnius')).toBe(
      'Tokens per day, by task: 600 in all. Most by Zeta report with 300. Busiest: Thu 17 Dec with 600.',
    )
    const none = report({ totals: { ...report().totals, tokens: 0 }, groups: [], buckets: [] })
    expect(chartSummary(none, [], 'model', 'UTC')).toBe('Tokens per day, by model: none.')
  })

  it('writes a cost as an estimate', () => {
    expect(estimate('12.345')).toBe('≈ $12.35')
    expect(estimate('0')).toBe('≈ $0.00')
  })
})
