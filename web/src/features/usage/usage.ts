import { triggerLabel } from '@/features/runs/labels'
import type { components } from '@/lib/api/schema.gen'
import { formatCount, formatMoney, formatTokens } from '@/lib/format'

/**
 * The Usage page's state and the pure work behind it: what the URL holds,
 * the chart's series and columns, and how groups are named. Tested in
 * usage.test.ts.
 */

export type UsageReport = components['schemas']['RunsUsageReport']
export type UsageGroup = components['schemas']['RunsUsageGroup']

export type RangeKey = '24h' | '7d' | '30d' | '90d'
export type GroupKey = 'task' | 'credential' | 'model' | 'agent' | 'trigger'

export const RANGES: { value: RangeKey; label: string; short: string }[] = [
  { value: '24h', label: 'Last 24 hours', short: '24 hours' },
  { value: '7d', label: 'Last 7 days', short: '7 days' },
  { value: '30d', label: 'Last 30 days', short: '30 days' },
  { value: '90d', label: 'Last 90 days', short: '90 days' },
]

export const GROUPS: { value: GroupKey; label: string }[] = [
  { value: 'task', label: 'Task' },
  { value: 'credential', label: 'Credential' },
  { value: 'model', label: 'Model' },
  { value: 'agent', label: 'Agent' },
  { value: 'trigger', label: 'Trigger' },
]

/** Every grouping is also a filter: a row of the table filters by its key. */
export const FILTER_KEYS: GroupKey[] = GROUPS.map((g) => g.value)

export const DEFAULT_RANGE: RangeKey = '7d'
export const DEFAULT_GROUP: GroupKey = 'task'

/** What the URL holds. Defaults are left out, so a link stays short. */
export interface UsageSearch {
  range?: RangeKey
  group?: GroupKey
  task?: string
  credential?: string
  model?: string
  agent?: string
  trigger?: string
}

export type UsageFilters = Partial<Record<GroupKey, string>>

/** parseUsageSearch reads the URL defensively: anything it does not know is dropped (a URL is user input). */
export function parseUsageSearch(s: Record<string, unknown>): UsageSearch {
  const out: UsageSearch = {}
  if (RANGES.some((r) => r.value === s.range) && s.range !== DEFAULT_RANGE) out.range = s.range as RangeKey
  if (GROUPS.some((g) => g.value === s.group) && s.group !== DEFAULT_GROUP) out.group = s.group as GroupKey
  for (const k of FILTER_KEYS) {
    const v = s[k]
    if (typeof v === 'string' && v.trim()) out[k] = v.trim()
  }
  return out
}

/** filtersOf picks the filters out of the search. */
export function filtersOf(s: UsageSearch): UsageFilters {
  const out: UsageFilters = {}
  for (const k of FILTER_KEYS) if (s[k]) out[k] = s[k]
  return out
}

/** withRange and withGroup change one choice; a default is left out of the URL. */
export const withRange = (s: UsageSearch, range: RangeKey): UsageSearch => ({ ...s, range: range === DEFAULT_RANGE ? undefined : range })
export const withGroup = (s: UsageSearch, group: GroupKey): UsageSearch => ({ ...s, group: group === DEFAULT_GROUP ? undefined : group })

/** toggleFilter filters by a row's key, or removes the filter when it is that key already. The API takes one value per filter. */
export function toggleFilter(s: UsageSearch, key: GroupKey, value: string): UsageSearch {
  return { ...s, [key]: s[key] === value ? undefined : value }
}

// ---- Names -----------------------------------------------------------------------

/** groupName is how a row is called: "None" for usage with no such thing, a readable trigger, or the name the server gave. */
export function groupName(group: GroupKey, g: Pick<UsageGroup, 'key' | 'name'>): string {
  if (g.key === '') return 'None'
  if (group === 'trigger') return triggerLabel(g.key)
  return g.name || g.key
}

/**
 * filterKey is the filter value a row stands for: its key, or "none" for the
 * usage of no credential or no agent. Other rows without a key cannot filter.
 */
export function filterKey(group: GroupKey, g: Pick<UsageGroup, 'key'>): string | undefined {
  if (g.key !== '') return g.key
  return group === 'credential' || group === 'agent' ? 'none' : undefined
}

/** The noun of a grouping in a sentence: "by task". */
export const groupNoun = (g: GroupKey) => GROUPS.find((x) => x.value === g)!.label.toLowerCase()

/**
 * filterName names an active filter for its chip, from the names reports gave
 * for their filters and rows, else its key.
 */
export function filterName(key: GroupKey, value: string, names: Map<string, string>): string {
  if (key === 'trigger') return triggerLabel(value)
  if (value === 'none') return 'None'
  return names.get(`${key}:${value}`) ?? value
}

// ---- Chart -----------------------------------------------------------------------

export const OTHER = 'Other'
const FILLS = ['bg-chart1', 'bg-chart2', 'bg-chart3', 'bg-chart4', 'bg-chart5', 'bg-chart6', 'bg-chart7'] as const
const OTHER_FILL = 'bg-chart-other'

export interface Series {
  /** The group's key; empty for Other and for usage with none. */
  key: string
  label: string
  fill: string
  /** Where its tokens are in a bucket's `tokens`. */
  index: number
}

/**
 * buildSeries lists the chart's series. The server picks the groups with the
 * most tokens; they are drawn and coloured in the order of their names, so a
 * colour follows its group and not its rank. Other comes last, when anything
 * is in it.
 */
export function buildSeries(report: UsageReport, group: GroupKey): Series[] {
  const groups = new Map((report.groups ?? []).map((g) => [g.key, g]))
  const named = (report.series ?? []).map((key, index) => ({ key, index, label: groupName(group, groups.get(key) ?? { key, name: key }) }))
  named.sort((a, b) => a.label.localeCompare(b.label) || a.key.localeCompare(b.key))
  const out: Series[] = named.map((s, i) => ({ ...s, fill: FILLS[i % FILLS.length]! }))
  const other = named.length
  if ((report.buckets ?? []).some((b) => (b.tokens?.[other] ?? 0) > 0)) out.push({ key: '', label: OTHER, fill: OTHER_FILL, index: other })
  return out
}

export interface UsageColumn {
  key: string
  start: string
  total: number
  /** The series with tokens in this bucket, in drawing order. */
  parts: { label: string; fill: string; value: number }[]
}

/** buildColumns is one column a bucket, oldest first, with its segments in the order of the series. */
export function buildColumns(report: UsageReport, series: Series[]): UsageColumn[] {
  return (report.buckets ?? []).map((b) => ({
    key: b.start,
    start: b.start,
    total: b.total,
    parts: series.map((s) => ({ label: s.label, fill: s.fill, value: b.tokens?.[s.index] ?? 0 })).filter((p) => p.value > 0),
  }))
}

/**
 * bucketLabel writes when a bucket starts, in the browser's zone: "14:00" or
 * "14 Dec" under a bar, "Mon 14 Dec, 14:00" or "Mon 14 Dec" in a tooltip.
 */
export function bucketLabel(iso: string, bucket: 'hour' | 'day', zone: string, style: 'axis' | 'long' = 'axis'): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const opts: Intl.DateTimeFormatOptions =
    bucket === 'hour'
      ? style === 'axis'
        ? { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
        : { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
      : style === 'axis'
        ? { day: 'numeric', month: 'short' }
        : { weekday: 'short', day: 'numeric', month: 'short' }
  try {
    return new Intl.DateTimeFormat('en-GB', { ...opts, timeZone: zone }).format(d)
  } catch {
    return new Intl.DateTimeFormat('en-GB', { ...opts, timeZone: 'UTC' }).format(d)
  }
}

/** labelEvery is how many bars apart the axis labels are on wide screens (phones show half as many). */
export function labelEvery(bucket: 'hour' | 'day', bars: number): number {
  if (bucket === 'hour') return 3
  return bars <= 7 ? 1 : bars <= 31 ? 5 : 14
}

/** chartSummary says what the chart shows, for its accessible name. */
export function chartSummary(report: UsageReport, columns: UsageColumn[], group: GroupKey, zone: string): string {
  const unit = report.bucket === 'hour' ? 'hour' : 'day'
  const head = `Tokens per ${unit}, by ${groupNoun(group)}`
  const total = report.totals.tokens
  if (total === 0) return `${head}: none.`
  const top = columns.reduce<UsageColumn | undefined>((b, c) => (c.total > (b?.total ?? 0) ? c : b), undefined)
  const lead = (report.groups ?? [])[0]
  return (
    `${head}: ${formatTokens(total)} in all.` +
    (lead ? ` Most by ${groupName(group, lead)} with ${formatTokens(lead.tokens)}.` : '') +
    (top ? ` Busiest: ${bucketLabel(top.start, report.bucket, zone, 'long')} with ${formatTokens(top.total)}.` : '')
  )
}

// ---- Figures ---------------------------------------------------------------------

/** estimate writes a cost as the estimate it is: "≈ $12.35". */
export const estimate = (cost: string) => `≈ ${formatMoney(cost)}`

/** tokensTip is the exact figure behind a short one. */
export const tokensTip = (n: number) => `${formatCount(n)} tokens`
