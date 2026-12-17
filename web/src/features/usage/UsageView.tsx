import * as React from 'react'
import { Link } from '@tanstack/react-router'
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChartColumnStacked } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { BarChart, type BarColumn } from '@/components/ui/bar-chart'
import { Card } from '@/components/ui/card'
import { Chip } from '@/components/ui/chip'
import { DataTable, type Column } from '@/components/ui/data-table'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { Notice } from '@/components/ui/notice'
import { Segmented } from '@/components/ui/segmented'
import { StatTile } from '@/components/ui/stat-tile'
import { niceScale, plural } from '@/features/home/home'
import { browserZone } from '@/features/triggers/triggers'
import { agentsQuery, credentialsQuery, tasksQuery, usageQuery, type UsageParams } from '@/lib/api/queries'
import { formatCount, formatTokens } from '@/lib/format'
import { useIsMobile } from '@/lib/platform'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import {
  DEFAULT_GROUP,
  DEFAULT_RANGE,
  FILTER_KEYS,
  GROUPS,
  RANGES,
  buildColumns,
  buildSeries,
  bucketLabel,
  chartSummary,
  estimate,
  filterName,
  filtersOf,
  groupName,
  groupNoun,
  labelEvery,
  toggleFilter,
  withGroup,
  withRange,
  type GroupKey,
  type UsageGroup,
  type UsageReport,
  type UsageSearch,
} from './usage'

/**
 * UsageView is the Usage page: tokens, requests and cost over a range, split
 * by task, credential, model, agent or trigger. Its state is the URL's
 * search, so a view can be linked to. While another view loads, the last one
 * stays on screen, dimmed.
 */
export function UsageView({ search, onSearch }: { search: UsageSearch; onSearch: (next: UsageSearch) => void }) {
  const zone = React.useMemo(browserZone, [])
  const range = search.range ?? DEFAULT_RANGE
  const group = search.group ?? DEFAULT_GROUP
  const filters = filtersOf(search)
  const params: UsageParams = { range, group, tz: zone, ...filters }
  const q = useQuery({ ...usageQuery(params), placeholderData: keepPreviousData })
  const names = useFilterNames(search)
  const mobile = useIsMobile()
  const filtered = Object.keys(filters).length > 0
  const report = q.data
  const stale = q.isPlaceholderData

  return (
    <div className="flex flex-col gap-4 pb-8">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented
          label="Time range"
          value={range}
          onValueChange={(v) => onSearch(withRange(search, v))}
          options={RANGES.map((r) => ({ value: r.value, label: mobile ? r.short : r.label }))}
        />
        <Segmented label="Group by" value={group} onValueChange={(v) => onSearch(withGroup(search, v))} options={GROUPS} />
      </div>

      {filtered ? (
        <ul aria-label="Filters" className="flex flex-wrap items-center gap-2">
          {FILTER_KEYS.filter((k) => filters[k]).map((k) => {
            const name = filterName(k, filters[k]!, names)
            const noun = GROUPS.find((g) => g.value === k)!.label
            return (
              <li key={k} className="min-w-0">
                <Chip tone="primary" onRemove={() => onSearch(toggleFilter(search, k, filters[k]!))} removeLabel={`filter ${noun}: ${name}`}>
                  {noun}: {name}
                </Chip>
              </li>
            )
          })}
        </ul>
      ) : (
        <p className="text-meta font-normal text-muted">Select a task, credential, model, agent or trigger in the table to filter by it.</p>
      )}

      {q.isError && !report ? (
        <ErrorState title="The usage could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : !report ? (
        <Loading />
      ) : (
        <div aria-busy={stale || undefined} className={cn('flex flex-col gap-4 transition-opacity', stale && 'opacity-60')}>
          <Tiles report={report} />
          {!report.totals.cost_complete && <UnpricedNotice />}
          <Card className="p-4 md:p-5">
            <UsageChart report={report} zone={zone} filtered={filtered} />
          </Card>
          {report.totals.tokens > 0 && <UsageTable report={report} search={search} onSearch={onSearch} />}
        </div>
      )}
    </div>
  )
}

function Loading() {
  return (
    <div className="flex flex-col gap-4">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <Skeleton key={i} className="h-[92px] rounded-lg" />
        ))}
      </div>
      <Skeleton className="h-72 rounded-lg" />
    </div>
  )
}

/**
 * useFilterNames names the IDs an active filter can hold: from every usage
 * report already loaded, then from the lists of tasks, credentials and agents
 * the session may read.
 */
function useFilterNames(search: UsageSearch): Map<string, string> {
  const qc = useQueryClient()
  const canTasks = useCan('tasks:read')
  const canCredentials = useCan('credentials:read')
  const canAgents = useCan('agents:read')
  const tasks = useQuery({ ...tasksQuery, enabled: canTasks && !!search.task })
  const credentials = useQuery({ ...credentialsQuery, enabled: canCredentials && !!search.credential })
  const agents = useQuery({ ...agentsQuery, enabled: canAgents && !!search.agent })
  const names = new Map<string, string>()
  for (const t of tasks.data ?? []) names.set(`task:${t.id}`, t.spec.name)
  for (const c of credentials.data ?? []) names.set(`credential:${c.id}`, c.name)
  for (const a of agents.data ?? []) names.set(`agent:${a.id}`, a.name)
  for (const [key, data] of qc.getQueriesData<UsageReport>({ queryKey: ['runs', 'usage'] })) {
    const g = (key[2] as UsageParams | undefined)?.group
    if (!g || !data) continue
    for (const row of data.groups ?? []) if (row.key) names.set(`${g}:${row.key}`, row.name)
  }
  return names
}

// ---- Tiles -----------------------------------------------------------------------

function Tiles({ report }: { report: UsageReport }) {
  const t = report.totals
  return (
    <ul aria-label="Totals" className="grid grid-cols-2 gap-3 lg:grid-cols-4">
      {/* On phones the tokens and the cost take a row each: their figures are long. */}
      <StatTile label="Tokens" value={formatCount(t.tokens)} className="max-sm:col-span-2">
        input, output and cache
      </StatTile>
      <StatTile label="Input / Output" value={`${formatTokens(t.input)} / ${formatTokens(t.output)}`}>
        tokens in {formatCount(t.requests)} {t.requests === 1 ? 'request' : 'requests'}
      </StatTile>
      <StatTile label="Cache read / write" value={`${formatTokens(t.cache_read)} / ${formatTokens(t.cache_write)}`}>
        tokens
      </StatTile>
      <StatTile label="Estimated cost" value={estimate(t.cost)} className="max-sm:col-span-2">
        {t.cost_complete ? 'at the prices of the time, not a bill' : <span className="text-warning-fg">partly unpriced</span>}
      </StatTile>
    </ul>
  )
}

function UnpricedNotice() {
  const canPrices = useCan('settings:read')
  return (
    <Notice tone="warning">
      Some usage was of a model without a price, so the cost leaves it out.{' '}
      {canPrices ? (
        <>
          Add its price under{' '}
          <Link to="/settings/prices" className="rounded-xs font-medium underline">
            Model Prices
          </Link>
          .
        </>
      ) : (
        'An administrator can add its price.'
      )}
    </Notice>
  )
}

// ---- Chart -----------------------------------------------------------------------

function UsageChart({ report, zone, filtered }: { report: UsageReport; zone: string; filtered: boolean }) {
  const group = report.group as GroupKey
  const title = `Tokens per ${report.bucket}, by ${groupNoun(group)}`
  const zoneNote = `${report.bucket === 'hour' ? 'Hours' : 'Days'} follow your browser's time zone, ${zone.replaceAll('_', ' ')}.`
  if (report.totals.tokens === 0)
    return (
      <div>
        <p className="text-[13px] font-medium text-primary">{title}</p>
        <EmptyState
          icon={ChartColumnStacked}
          title={filtered ? 'No usage matches these filters' : 'No usage in this range'}
          description={filtered ? 'Remove a filter or choose a longer range.' : 'Tokens appear here as runs use a model.'}
          className="py-10"
        />
      </div>
    )
  const series = buildSeries(report, group)
  const columns = buildColumns(report, series)
  const bars: BarColumn[] = columns.map((c) => ({
    key: c.key,
    axis: bucketLabel(c.start, report.bucket, zone),
    tip: (
      <div className="flex min-w-40 flex-col gap-0.5 py-0.5">
        <span className="font-medium">{bucketLabel(c.start, report.bucket, zone, 'long')}</span>
        <span className="text-secondary tabular">{c.total === 0 ? 'No usage' : `${formatCount(c.total)} tokens`}</span>
        {c.parts
          .slice()
          .reverse()
          .map((p) => (
            <span key={p.label} className="flex items-center gap-1.5 font-normal">
              <span aria-hidden="true" className={cn('size-2 shrink-0 rounded-[2px]', p.fill)} />
              <span className="min-w-0 flex-1 truncate">{p.label}</span>
              <span className="text-secondary tabular">{formatTokens(p.value)}</span>
            </span>
          ))}
      </div>
    ),
    segments: c.parts.map((p) => ({ value: p.value, fill: p.fill })),
  }))
  const scale = niceScale(Math.max(0, ...columns.map((c) => c.total)))
  return (
    <div className="flex flex-col gap-4">
      <BarChart
        title={title}
        summary={chartSummary(report, columns, group, zone)}
        columns={bars}
        scale={scale}
        tick={(n) => formatTokens(n)}
        legend={series.map((s) => ({ label: s.label, fill: s.fill }))}
        labelEvery={labelEvery(report.bucket, columns.length)}
        note={zoneNote}
        tall
      />
      <details>
        <summary className="w-fit cursor-pointer rounded-xs text-meta text-secondary hover:text-primary">Show as table</summary>
        {/* tabIndex: a scrollable region must be reachable by keyboard. */}
        {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
        <div tabIndex={0} role="region" aria-label={`${title}, as a table`} className="mt-2 max-h-96 overflow-auto rounded-md border border-subtle outline-none focus-visible:ring-[3px] focus-visible:ring-accent/25">
          <table className="w-full text-[13px] tabular">
            <caption className="sr-only">{title}</caption>
            <thead className="text-meta text-muted">
              <tr className="border-b border-subtle">
                <th scope="col" className="px-3 py-1.5 text-left font-medium">
                  {report.bucket === 'hour' ? 'Hour' : 'Day'}
                </th>
                {series.map((s) => (
                  <th key={s.label} scope="col" className="max-w-40 truncate px-3 py-1.5 text-right font-medium">
                    {s.label}
                  </th>
                ))}
                <th scope="col" className="px-3 py-1.5 text-right font-medium">
                  Total
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle">
              {columns
                .slice()
                .reverse()
                .map((c) => (
                  <tr key={c.key}>
                    <th scope="row" className="px-3 py-1.5 text-left font-normal whitespace-nowrap text-secondary">
                      {bucketLabel(c.start, report.bucket, zone, 'long')}
                    </th>
                    {series.map((s) => (
                      <td key={s.label} className="px-3 py-1.5 text-right text-secondary">
                        {formatCount(c.parts.find((p) => p.label === s.label)?.value ?? 0)}
                      </td>
                    ))}
                    <td className="px-3 py-1.5 text-right text-primary">{formatCount(c.total)}</td>
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
      </details>
    </div>
  )
}

// ---- Table -----------------------------------------------------------------------

function UsageTable({ report, search, onSearch }: { report: UsageReport; search: UsageSearch; onSearch: (next: UsageSearch) => void }) {
  const group = report.group as GroupKey
  const noun = GROUPS.find((g) => g.value === group)!.label
  const active = search[group]
  const num = (v: (g: UsageGroup) => number) => (g: UsageGroup) => formatCount(v(g))
  const columns: Column<UsageGroup>[] = [
    { id: 'name', header: noun, cell: (g) => <NameCell row={g} group={group} active={active === g.key} onFilter={() => onSearch(toggleFilter(search, group, g.key))} /> },
    { id: 'tokens', header: 'Tokens', width: '6.75rem', align: 'right', className: 'tabular font-medium text-primary', cell: num((g) => g.tokens) },
    { id: 'input', header: 'Input', width: '7rem', align: 'right', from: 'md', className: 'tabular', cell: num((g) => g.input) },
    { id: 'output', header: 'Output', width: '7rem', align: 'right', from: 'md', className: 'tabular', cell: num((g) => g.output) },
    { id: 'cache_read', header: 'Cache read', width: '7.5rem', align: 'right', from: 'xl', className: 'tabular', cell: num((g) => g.cache_read) },
    { id: 'cache_write', header: 'Cache write', width: '7.5rem', align: 'right', from: 'xl', className: 'tabular', cell: num((g) => g.cache_write) },
    { id: 'requests', header: 'Requests', width: '6rem', align: 'right', from: 'xl', className: 'tabular', cell: num((g) => g.requests) },
    { id: 'runs', header: 'Runs', width: '4.5rem', align: 'right', from: 'xl', className: 'tabular', cell: num((g) => g.runs) },
    {
      id: 'cost',
      header: 'Estimated cost',
      width: '8rem',
      align: 'right',
      from: 'sm',
      className: 'tabular whitespace-nowrap text-primary',
      cell: (g) => (
        <span className="inline-flex flex-col items-end">
          {estimate(g.cost)}
          {!g.cost_complete && <span className="text-meta font-normal text-muted">+ unpriced</span>}
        </span>
      ),
    },
  ]
  return <DataTable label={`Usage by ${groupNoun(group)}`} columns={columns} rows={report.groups ?? []} rowId={(g) => g.key || '(none)'} selectedId={active} rowHeight={52} />
}

/**
 * NameCell names a row and filters by it. Usage with no task, credential or
 * agent cannot be filtered by. On narrower screens the figures without a
 * column of their own are written under the name.
 */
function NameCell({ row, group, active, onFilter }: { row: UsageGroup; group: GroupKey; active: boolean; onFilter: () => void }) {
  const name = groupName(group, row)
  const mono = group === 'model' || (row.deleted && row.name === row.key)
  const counts = `${plural(row.requests, 'request')} · ${plural(row.runs, 'run')}`
  const cache = `cache ${formatTokens(row.cache_read)} read, ${formatTokens(row.cache_write)} written`
  const meta = 'text-meta font-normal break-words text-muted tabular'
  return (
    <div className="flex min-w-0 flex-col py-1">
      <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
        {row.key === '' ? (
          <span className="text-muted">{name}</span>
        ) : (
          <button
            type="button"
            onClick={onFilter}
            aria-label={active ? `Remove filter ${name}` : `Filter by ${name}`}
            className={cn('min-w-0 rounded-xs text-left font-medium break-words hover:underline', row.deleted ? 'text-muted' : 'text-primary', mono && 'font-mono text-[12.5px] break-all')}
          >
            {name}
          </button>
        )}
        {row.deleted && <Badge>Deleted</Badge>}
      </span>
      {row.deleted && row.name !== row.key && <span className="font-mono text-micro font-normal break-all text-muted">{row.key}</span>}
      {/* What has no column of its own at this width. */}
      <span className={cn(meta, 'md:hidden')}>
        In {formatTokens(row.input)} · out {formatTokens(row.output)} · {cache}
      </span>
      <span className={cn(meta, 'md:hidden')}>
        <span className="sm:hidden">
          {estimate(row.cost)}
          {!row.cost_complete && ' + unpriced'} ·{' '}
        </span>
        {counts}
      </span>
      <span className={cn(meta, 'max-md:hidden xl:hidden')}>
        {cache[0]!.toUpperCase() + cache.slice(1)} · {counts}
      </span>
    </div>
  )
}
