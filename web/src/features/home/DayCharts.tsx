import * as React from 'react'
import { Tooltip } from '@/components/ui/tooltip'
import type { components } from '@/lib/api/schema.gen'
import { formatCount, formatMoney, formatTokens } from '@/lib/format'
import { cn } from '@/lib/utils'
import { costNumber, dayLabel, groupOutcomes, niceScale, plural, sumDecimals } from './home'

type Day = components['schemas']['RunsDayTotals']

/** The series of the runs chart. Status colours: what each means is also in the legend and the table. */
const OUTCOMES = [
  { key: 'succeeded', label: 'Succeeded', fill: 'bg-success' },
  { key: 'failed', label: 'Failed', fill: 'bg-danger' },
  { key: 'other', label: 'Cancelled', fill: 'bg-faint' },
] as const

interface Column {
  key: string
  axis: string
  tip: string
  segments: { value: number; fill: string }[]
}

/**
 * DayCharts shows the last 14 days: runs by outcome as stacked bars, and
 * what they cost as a chart of its own, never on a second axis. Each has a
 * summary as its accessible name; the table below holds every number.
 */
export function DayCharts({ days }: { days: Day[] }) {
  const rows = days.map((d) => ({ d, g: groupOutcomes(d.outcomes) }))
  const unpriced = days.some((d) => !d.cost_complete)
  const runs = rows.map(({ d, g }) => ({
    key: d.date,
    axis: dayLabel(d.date, 'axis'),
    tip: `${dayLabel(d.date)}: ${g.total === 0 ? 'no runs' : OUTCOMES.map((o) => `${g[o.key]} ${o.label.toLowerCase()}`).join(', ')}`,
    segments: OUTCOMES.map((o) => ({ value: g[o.key], fill: o.fill })),
  }))
  const costs = rows.map(({ d }) => ({
    key: d.date,
    axis: dayLabel(d.date, 'axis'),
    tip: `${dayLabel(d.date)}: ${formatMoney(d.cost)}${d.cost_complete ? '' : ' and unpriced usage'} · ${formatTokens(d.tokens)} tokens`,
    segments: [{ value: costNumber(d.cost), fill: 'bg-accent' }],
  }))
  const totals = rows.reduce((t, { g }) => ({ succeeded: t.succeeded + g.succeeded, failed: t.failed + g.failed, other: t.other + g.other }), { succeeded: 0, failed: 0, other: 0 })
  const busiest = rows.reduce<(typeof rows)[number] | undefined>((b, r) => (r.g.total > (b?.g.total ?? 0) ? r : b), undefined)
  const costTotal = formatMoney(sumDecimals(days.map((d) => d.cost)))
  const priciest = rows.reduce<(typeof rows)[number] | undefined>((b, r) => (costNumber(r.d.cost) > costNumber(b?.d.cost) ? r : b), undefined)

  const runsSummary =
    totals.succeeded + totals.failed + totals.other === 0
      ? 'Runs per day over the last 14 days: no run ended.'
      : `Runs per day over the last 14 days: ${totals.succeeded} succeeded, ${totals.failed} failed, ${totals.other} cancelled.${busiest ? ` Busiest: ${dayLabel(busiest.d.date)} with ${plural(busiest.g.total, 'run')}.` : ''}`
  const costSummary = `Cost per day over the last 14 days: ${costTotal} in all${unpriced ? ', with some usage unpriced' : ''}.${priciest ? ` Highest: ${dayLabel(priciest.d.date)} with ${formatMoney(priciest.d.cost)}.` : ''}`
  const runScale = niceScale(Math.max(0, ...rows.map((r) => r.g.total)), { whole: true })
  const costScale = niceScale(Math.max(0, ...costs.map((c) => c.segments[0]!.value)))

  return (
    <div className="flex flex-col gap-4">
      <div className="grid gap-x-8 gap-y-6 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <Chart
          title="Runs per day"
          summary={runsSummary}
          columns={runs}
          scale={runScale}
          tick={(n) => formatCount(n)}
          legend={OUTCOMES.map((o) => ({ label: o.label, fill: o.fill }))}
        />
        <Chart title="Cost per day" summary={costSummary} columns={costs} scale={costScale} tick={(n) => formatMoney(n.toFixed(8))} note={unpriced ? 'Some days have usage of models without a price.' : undefined} />
      </div>
      <details className="group">
        <summary className="w-fit cursor-pointer rounded-xs text-meta text-secondary hover:text-primary">Show as table</summary>
        {/* tabIndex: a scrollable region must be reachable by keyboard. */}
        {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
        <div tabIndex={0} role="region" aria-label="The last 14 days as a table" className="mt-2 overflow-x-auto rounded-md border border-subtle outline-none focus-visible:ring-[3px] focus-visible:ring-accent/25">
          <table className="w-full text-[13px] tabular">
            <caption className="sr-only">Runs and cost per day over the last 14 days</caption>
            <thead className="text-meta text-muted">
              <tr className="border-b border-subtle">
                <th scope="col" className="px-3 py-1.5 text-left font-medium">
                  Day
                </th>
                {['Succeeded', 'Failed', 'Cancelled', 'Tokens', 'Cost'].map((h) => (
                  <th key={h} scope="col" className="px-3 py-1.5 text-right font-medium">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-subtle">
              {rows
                .slice()
                .reverse()
                .map(({ d, g }) => (
                  <tr key={d.date}>
                    <th scope="row" className="px-3 py-1.5 text-left font-normal whitespace-nowrap text-secondary">
                      {dayLabel(d.date)}
                    </th>
                    <td className="px-3 py-1.5 text-right text-primary">{g.succeeded}</td>
                    <td className="px-3 py-1.5 text-right text-primary">{g.failed}</td>
                    <td className="px-3 py-1.5 text-right text-primary">{g.other}</td>
                    <td className="px-3 py-1.5 text-right text-secondary">{formatTokens(d.tokens)}</td>
                    <td className="px-3 py-1.5 text-right whitespace-nowrap text-primary">
                      {formatMoney(d.cost)}
                      {!d.cost_complete && <span className="ml-1 text-meta text-muted">+ unpriced</span>}
                    </td>
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
      </details>
    </div>
  )
}

function Chart({
  title,
  summary,
  columns,
  scale,
  tick,
  legend,
  note,
}: {
  title: string
  summary: string
  columns: Column[]
  scale: { max: number; ticks: number[] }
  tick: (n: number) => string
  legend?: { label: string; fill: string }[]
  note?: string
}) {
  const id = React.useId()
  return (
    <figure aria-labelledby={id} className="min-w-0">
      <figcaption className="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <span id={id} className="text-[13px] font-medium text-primary">
          {title}
        </span>
        {legend && (
          <ul aria-label="Legend" className="flex flex-wrap gap-x-3 gap-y-1 text-meta font-normal text-secondary">
            {legend.map((l) => (
              <li key={l.label} className="flex items-center gap-1.5">
                <span aria-hidden="true" className={cn('size-2.5 rounded-[3px]', l.fill)} />
                {l.label}
              </li>
            ))}
          </ul>
        )}
      </figcaption>
      <div role="img" aria-label={summary} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2">
        {/* The axis: gridlines on round numbers, labelled on the left. */}
        <div className="relative h-36 text-right text-micro font-normal text-muted tabular">
          {scale.ticks.map((t) => (
            <span key={t} className="block -translate-y-1/2 leading-none whitespace-nowrap" style={{ position: 'absolute', right: 0, top: `${(1 - t / scale.max) * 100}%` }}>
              {tick(t)}
            </span>
          ))}
          {/* Keeps the column as wide as its widest label. */}
          <span className="invisible block h-0 overflow-hidden whitespace-nowrap">{tick(scale.max)}</span>
        </div>
        <div className="relative h-36">
          {scale.ticks.map((t) => (
            <div key={t} className={cn('absolute inset-x-0 border-t', t === 0 ? 'border-default' : 'border-subtle')} style={{ top: `${(1 - t / scale.max) * 100}%` }} />
          ))}
          <div className="absolute inset-0 flex items-end gap-[2px] sm:gap-1">
            {columns.map((c) => (
              <Bar key={c.key} column={c} max={scale.max} />
            ))}
          </div>
        </div>
        <div />
        <div className="mt-1 flex gap-[2px] text-center text-micro font-normal text-muted tabular sm:gap-1">
          {columns.map((c, i) => (
            // Every day on wide screens, every other one on phones; today always.
            <span key={c.key} className={cn('min-w-0 flex-1', i % 2 !== (columns.length - 1) % 2 && 'max-sm:invisible')}>
              {c.axis}
            </span>
          ))}
        </div>
      </div>
      {note && <p className="mt-2 text-meta font-normal text-muted">{note}</p>}
    </figure>
  )
}

/** Bar is one day: its segments stacked from the baseline, 2 px apart, the top rounded. The whole column is the hover target. */
function Bar({ column, max }: { column: Column; max: number }) {
  const total = column.segments.reduce((n, s) => n + s.value, 0)
  return (
    <Tooltip content={column.tip}>
      <div className="group flex h-full min-w-0 flex-1 items-end justify-center rounded-xs hover:bg-surface-hover">
        {total > 0 && (
          <div className="flex w-full max-w-7 flex-col-reverse gap-[2px] overflow-hidden rounded-t-[4px]" style={{ height: `max(${(total / max) * 100}%, 3px)` }}>
            {column.segments.map(
              (s, i) => s.value > 0 && <div key={i} className={cn('min-h-[2px] w-full', s.fill)} style={{ flexGrow: s.value, flexBasis: 0 }} />,
            )}
          </div>
        )}
      </div>
    </Tooltip>
  )
}
