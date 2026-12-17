import * as React from 'react'
import { cn } from '@/lib/utils'

const box = 'flex h-full min-w-0 flex-col rounded-lg border border-subtle bg-surface px-4 py-3'

/**
 * StatTile is one figure of a row of tiles (put them in a list): a label, the
 * value large, and a line about it. `link` renders the box as a link, given
 * its class name and content.
 */
export function StatTile({
  label,
  value,
  tone,
  link,
  className,
  children,
}: {
  label: string
  value: React.ReactNode
  tone?: 'warning'
  link?: (props: { className: string; children: React.ReactNode }) => React.ReactNode
  className?: string
  children?: React.ReactNode
}) {
  const inner = (
    <>
      <span className="text-meta text-muted">{label}</span>
      <span className={cn('mt-1 truncate text-[26px] leading-8 font-semibold tracking-tight text-primary tabular', tone === 'warning' && 'text-warning-fg')}>{value}</span>
      {children && <span className="mt-0.5 truncate text-meta font-normal text-secondary">{children}</span>}
    </>
  )
  return <li className={cn('min-w-0', className)}>{link ? link({ className: cn(box, 'transition-colors hover:border-default hover:bg-surface-hover'), children: inner }) : <div className={box}>{inner}</div>}</li>
}
