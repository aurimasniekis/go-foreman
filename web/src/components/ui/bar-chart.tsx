import * as React from 'react'
import { cn } from '@/lib/utils'
import { Tooltip } from './tooltip'

/** BarColumn is one bar: its segments are stacked from the baseline in order. */
export interface BarColumn {
  key: string
  /** The label under the bar. */
  axis: string
  /** What hovering the bar shows. */
  tip: React.ReactNode
  /** `fill` is a background utility, such as bg-success or bg-chart1. */
  segments: { value: number; fill: string }[]
}

export interface BarLegendItem {
  label: string
  fill: string
}

interface BarChartProps {
  title: string
  /** The chart's accessible name: what it shows, in words. Every number is in a table next to it. */
  summary: string
  columns: BarColumn[]
  /** From niceScale. */
  scale: { max: number; ticks: number[] }
  tick: (n: number) => string
  legend?: BarLegendItem[]
  note?: React.ReactNode
  /**
   * Label every this many bars, counted back from the last, which is always
   * labelled; phones label half as many.
   */
  labelEvery?: number
  /** A taller plot, for charts that are the page's subject. */
  tall?: boolean
}

/**
 * BarChart is a column chart with one axis: bars stacked from their segments,
 * gridlines on round numbers, labels under the bars and a tooltip on each.
 * It is a picture with a summary for its name; put the numbers in a table too.
 */
export function BarChart({ title, summary, columns, scale, tick, legend, note, labelEvery = 1, tall }: BarChartProps) {
  const id = React.useId()
  const n = columns.length
  // Many bars: a hairline apart, or they would be gaps with slivers between.
  const gap = n > 31 ? 'gap-px' : 'gap-[2px] sm:gap-1'
  const height = tall ? 'h-48' : 'h-36'
  return (
    <figure aria-labelledby={id} className="min-w-0">
      <figcaption className="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <span id={id} className="text-[13px] font-medium text-primary">
          {title}
        </span>
        {legend && (
          <ul aria-label="Legend" className="flex min-w-0 flex-wrap gap-x-3 gap-y-1 text-meta font-normal text-secondary">
            {legend.map((l) => (
              <li key={l.label} className="flex min-w-0 items-center gap-1.5">
                <span aria-hidden="true" className={cn('size-2.5 shrink-0 rounded-[3px]', l.fill)} />
                <span className="max-w-[16rem] truncate">{l.label}</span>
              </li>
            ))}
          </ul>
        )}
      </figcaption>
      <div role="img" aria-label={summary} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-2">
        {/* The axis: gridlines on round numbers, labelled on the left. */}
        <div className={cn('relative text-right text-micro font-normal text-muted tabular', height)}>
          {scale.ticks.map((t) => (
            <span key={t} className="block -translate-y-1/2 leading-none whitespace-nowrap" style={{ position: 'absolute', right: 0, top: `${(1 - t / scale.max) * 100}%` }}>
              {tick(t)}
            </span>
          ))}
          {/* Keeps the column as wide as its widest label. */}
          <span className="invisible block h-0 overflow-hidden whitespace-nowrap">{tick(scale.max)}</span>
        </div>
        <div className={cn('relative', height)}>
          {scale.ticks.map((t) => (
            <div key={t} className={cn('absolute inset-x-0 border-t', t === 0 ? 'border-default' : 'border-subtle')} style={{ top: `${(1 - t / scale.max) * 100}%` }} />
          ))}
          <div className={cn('absolute inset-0 flex items-end', gap)}>
            {columns.map((c) => (
              <Bar key={c.key} column={c} max={scale.max} />
            ))}
          </div>
        </div>
        <div />
        <div className={cn('mt-1 flex text-center text-micro font-normal text-muted tabular', gap, labelEvery > 1 && 'h-3.5')}>
          {columns.map((c, i) => {
            const back = n - 1 - i
            const hidden = back % labelEvery !== 0 ? 'invisible' : back % (labelEvery * 2) !== 0 ? 'max-sm:invisible' : undefined
            if (labelEvery === 1)
              return (
                <span key={c.key} className={cn('min-w-0 flex-1', hidden)}>
                  {c.axis}
                </span>
              )
            // Labels wider than their bar overhang it; the first and last stay inside the plot.
            return (
              <span key={c.key} aria-hidden={hidden === 'invisible' || undefined} className={cn('relative min-w-0 flex-1', hidden)}>
                <span className={cn('absolute top-0 whitespace-nowrap', i === 0 ? 'left-0' : i === n - 1 ? 'right-0' : 'left-1/2 -translate-x-1/2')}>{c.axis}</span>
              </span>
            )
          })}
        </div>
      </div>
      {note && <p className="mt-2 text-meta font-normal text-muted">{note}</p>}
    </figure>
  )
}

/** Bar is one column: its segments stacked from the baseline, 2 px apart, the top rounded. The whole column is the hover target. */
function Bar({ column, max }: { column: BarColumn; max: number }) {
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
