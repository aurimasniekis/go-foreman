import * as React from 'react'
import { Link } from '@tanstack/react-router'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Inbox } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { Sheet, SheetContent } from '@/components/ui/sheet'
import { RelativeTime } from '@/components/ui/time'
import { deliveriesQuery } from '@/lib/api/queries'
import type { Delivery, Trigger } from '@/lib/api/types'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { atZone, conditionFailed, externalID, outcome, prettyPayload, runRef } from './triggers'

function reasonTone(d: Delivery) {
  if (d.status !== 'filtered') return 'text-danger-fg'
  return conditionFailed(d.reason) ? 'text-warning-fg' : 'text-secondary'
}

/** The server returns at most this many. */
const MAX = 200
const PAGE = 50

/** DeliveriesSheet lists what arrived for a trigger, newest first, and what each arrival did. */
export function DeliveriesSheet({ trigger, onClose }: { trigger: Trigger; onClose: () => void }) {
  const [limit, setLimit] = React.useState(PAGE)
  const q = useQuery({ ...deliveriesQuery(trigger.id, limit), placeholderData: keepPreviousData })
  const sensitive = useCan('runs:sensitive')
  const items = q.data
  const more = !!items && items.length >= limit && limit < MAX
  return (
    <Sheet open onOpenChange={(o) => !o && onClose()}>
      <SheetContent title={`Deliveries of ${trigger.name}`} description={`Newest first. A delivery that was seen before starts nothing and is not listed again.${trigger.condition ? ' Of the deliveries its condition filtered out, the latest 100 are kept.' : ''}`} width={520}>
        {q.isError && !items ? (
          <ErrorState title="The deliveries could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
        ) : !items ? (
          <Skeleton className="h-40" />
        ) : items.length === 0 ? (
          <EmptyState icon={Inbox} title="Nothing has arrived yet" description={emptyText(trigger)} className="py-8" />
        ) : (
          <div className="flex flex-col gap-3">
            {!sensitive && <p className="text-meta font-normal text-muted">What arrived is shown only to people who may see the sensitive data of runs.</p>}
            <ol aria-label="Deliveries" className="flex flex-col divide-y divide-subtle rounded-md border border-subtle">
              {items.map((d) => (
                <DeliveryItem key={d.id} d={d} />
              ))}
            </ol>
            {more ? (
              <Button className="self-start" disabled={q.isFetching} onClick={() => setLimit((l) => Math.min(MAX, l + PAGE))}>
                {q.isFetching ? 'Loading…' : 'Show older deliveries'}
              </Button>
            ) : (
              items.length >= MAX && <p className="text-meta font-normal text-muted">Only the latest {MAX} deliveries are shown.</p>
            )}
          </div>
        )}
      </SheetContent>
    </Sheet>
  )
}

function emptyText(t: Trigger) {
  if (!t.enabled) return 'It is disabled, so nothing starts it.'
  if (t.kind === 'schedule') return t.upcoming?.[0] ? `It first fires ${atZone(t.upcoming[0], t.schedule?.timezone ?? '')} (${t.schedule?.timezone || 'UTC'}).` : 'It has no time to fire.'
  if (t.kind === 'webhook') return 'Call its address with the secret to send one.'
  return 'The first matching event from Pulse will be listed here.'
}

function DeliveryItem({ d }: { d: Delivery }) {
  const o = outcome(d)
  const run = runRef(d.run_name)
  const ext = externalID(d)
  return (
    <li className="flex min-w-0 flex-col gap-1 px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <Badge tone={o.tone}>{o.label}</Badge>
        <RelativeTime value={d.received_at} className="text-[13px] text-secondary" />
        {run && (
          <Link to="/tasks/$task/runs/$number" params={{ task: run.task, number: run.number }} search={{}} className="ml-auto font-mono text-[13px] text-accent-fg hover:underline">
            {d.run_name}
          </Link>
        )}
      </div>
      {d.reason && <p className={cn('text-meta font-normal break-words', reasonTone(d))}>{d.reason}</p>}
      {ext && (
        <p className="text-meta font-normal text-muted">
          Identified by <span className="font-mono break-all text-secondary">{ext}</span>
        </p>
      )}
      {d.payload && (
        <details className="group mt-0.5">
          <summary className="w-fit cursor-pointer rounded-xs text-meta text-secondary hover:text-primary">What arrived</summary>
          {/* tabIndex: a scrollable region must be reachable by keyboard. */}
          {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
          <pre tabIndex={0} className="mt-1.5 max-h-64 overflow-auto rounded-md border border-subtle bg-canvas p-2.5 font-mono text-[12px] leading-5 text-primary outline-none focus-visible:ring-[3px] focus-visible:ring-accent/25">
            <code>{prettyPayload(d.payload)}</code>
          </pre>
        </details>
      )}
    </li>
  )
}
