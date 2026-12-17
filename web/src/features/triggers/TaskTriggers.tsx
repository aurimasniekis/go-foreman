import * as React from 'react'
import { useQuery } from '@tanstack/react-query'
import { CalendarClock, Ellipsis, History, KeyRound, Pencil, Plus, RadioTower, Trash2, Webhook, Zap } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { CopyButton } from '@/components/ui/code-block'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { Switch } from '@/components/ui/switch'
import { RelativeTime } from '@/components/ui/time'
import { announce } from '@/lib/announce'
import { api, errorMessage, type Versioned } from '@/lib/api/client'
import { triggersQuery } from '@/lib/api/queries'
import type { Task, Trigger, TriggerCreated } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import { DeliveriesSheet } from './Deliveries'
import { SecretDialog } from './SecretDialog'
import { TriggerDialog } from './TriggerDialog'
import { DEFAULT_DEDUPE, atZone, conditionFailed, describeCron, hookURL, inputOf, joinWords, kindLabel, type Kind } from './triggers'

type Open =
  | { kind: 'create' }
  | { kind: 'edit'; trigger: Versioned<Trigger> }
  | { kind: 'remove'; trigger: Trigger }
  | { kind: 'rotate'; trigger: Trigger }
  | { kind: 'secret'; created: TriggerCreated; rotated: boolean }
  | { kind: 'deliveries'; trigger: Trigger }

const ICONS: Record<Kind, typeof Webhook> = { schedule: CalendarClock, webhook: Webhook, pulse: RadioTower }

/**
 * TaskTriggers lists what starts a task's runs on its own: schedules,
 * webhooks and Pulse events. Pressing Run is always possible and is not
 * listed. Changes here are saved at once, apart from the task's form.
 */
export function TaskTriggers({ task }: { task: Task }) {
  const q = useQuery(triggersQuery(task.id))
  const canWrite = useCan('tasks:write')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)

  const toggle = useAppMutation({
    mutationFn: async ({ t, enabled }: { t: Trigger; enabled: boolean }) => {
      const cur = await api.getVersioned('/triggers/{id}', { path: { id: t.id } })
      return api.put('/triggers/{id}', { path: { id: t.id }, ifMatch: cur.etag, body: { ...inputOf(cur.data), enabled } })
    },
    invalidate: [['triggers']],
    success: (t) => `${t.name} is ${t.enabled ? 'enabled' : 'disabled'}.`,
  })
  const rotate = useAppMutation({
    mutationFn: (t: Trigger) => api.post('/triggers/{id}/rotate-secret', { path: { id: t.id } }),
    invalidate: [['triggers']],
    // The answer holds the new secret: keep it out of the cache.
    forget: true,
    onSuccess: (created) => setOpen({ kind: 'secret', created, rotated: true }),
  })
  const remove = useAppMutation({
    mutationFn: (t: Trigger) => api.delete('/triggers/{id}', { path: { id: t.id } }),
    invalidate: [['triggers']],
    success: (_, t) => `${t.name} was removed.`,
  })

  /** Loads the current version first: a change names the version it is based on. */
  const edit = async (t: Trigger) => {
    try {
      setOpen({ kind: 'edit', trigger: await api.getVersioned('/triggers/{id}', { path: { id: t.id } }) })
    } catch (e) {
      announce(errorMessage(e), 'error')
    }
  }

  const create = canWrite && (
    <Button onClick={() => setOpen({ kind: 'create' })}>
      <Plus aria-hidden="true" /> New trigger
    </Button>
  )
  const items = q.data

  return (
    <section aria-labelledby="triggers-title" className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="triggers-title" className="text-[13px] font-semibold text-primary">
            Triggers
          </h2>
          <p className="mt-0.5 max-w-prose text-meta font-normal text-muted">Schedules, webhooks and Pulse events start runs without anyone pressing Run. Changes here are saved at once.</p>
        </div>
        {!!items?.length && create}
      </div>
      {q.isError && !items ? (
        <ErrorState title="The triggers could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : !items ? (
        <Skeleton className="h-32" />
      ) : items.length === 0 ? (
        <div className="rounded-lg border border-subtle bg-surface">
          <EmptyState
            icon={Zap}
            title="Only by hand so far"
            description={canWrite ? 'Add a schedule to run it at set times, or a webhook for another system to start it.' : 'Someone who may change the task can add a schedule or a webhook.'}
            action={create}
          />
        </div>
      ) : (
        <ul aria-label="Triggers" className="flex flex-col gap-3">
          {items.map((t) => (
            <TriggerItem
              key={t.id}
              t={t}
              canWrite={canWrite}
              busy={toggle.isPending && toggle.variables?.t.id === t.id}
              onToggle={(enabled) => toggle.mutate({ t, enabled })}
              onEdit={() => void edit(t)}
              onRotate={() => setOpen({ kind: 'rotate', trigger: t })}
              onRemove={() => setOpen({ kind: 'remove', trigger: t })}
              onDeliveries={() => setOpen({ kind: 'deliveries', trigger: t })}
            />
          ))}
        </ul>
      )}

      {open?.kind === 'create' && <TriggerDialog task={task} onClose={close} onSecret={(created) => setOpen({ kind: 'secret', created, rotated: false })} />}
      {open?.kind === 'edit' && <TriggerDialog task={task} trigger={open.trigger} onClose={close} onSecret={close} />}
      {open?.kind === 'secret' && open.created.secret && <SecretDialog trigger={open.created.trigger} secret={open.created.secret} rotated={open.rotated} onClose={close} />}
      {open?.kind === 'deliveries' && <DeliveriesSheet trigger={items?.find((t) => t.id === open.trigger.id) ?? open.trigger} onClose={close} />}
      {open?.kind === 'rotate' && (
        <ConfirmDialog
          open
          // Once rotated, the new secret is on screen: closing this must not close that.
          onOpenChange={() => setOpen((o) => (o?.kind === 'rotate' ? undefined : o))}
          tone="danger"
          title={`Give ${open.trigger.name} a new secret?`}
          description="The new secret is shown once. The old one stops working at once: callers that still send it are refused until they have the new one."
          confirmLabel="Rotate secret"
          onConfirm={() => rotate.mutateAsync(open.trigger)}
        />
      )}
      {open?.kind === 'remove' && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone="danger"
          title={`Remove ${open.trigger.name}?`}
          description={`It stops starting runs${open.trigger.kind === 'webhook' ? ' and its address stops answering' : ''}. Its deliveries are deleted; the runs it started stay.`}
          confirmLabel="Remove trigger"
          onConfirm={() => remove.mutateAsync(open.trigger)}
        />
      )}
    </section>
  )
}

interface ItemProps {
  t: Trigger
  canWrite: boolean
  busy: boolean
  onToggle: (enabled: boolean) => void
  onEdit: () => void
  onRotate: () => void
  onRemove: () => void
  onDeliveries: () => void
}

function TriggerItem({ t, canWrite, busy, onToggle, onEdit, onRotate, onRemove, onDeliveries }: ItemProps) {
  const Icon = ICONS[t.kind] ?? Zap
  return (
    <li className={cn('flex min-w-0 flex-col gap-3 rounded-lg border border-subtle bg-surface p-4', !t.enabled && 'bg-canvas')}>
      <div className="flex min-w-0 items-start gap-3">
        <span className={cn('mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-md bg-surface-hover text-secondary [&_svg]:size-4', t.enabled && 'bg-accent-soft text-accent-fg')}>
          <Icon aria-hidden="true" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h3 className="min-w-0 text-[13px] font-medium break-words text-primary">
              {canWrite ? (
                <button type="button" onClick={onEdit} className="rounded-xs text-left hover:underline">
                  {t.name}
                </button>
              ) : (
                t.name
              )}
            </h3>
            <Badge>{kindLabel(t.kind)}</Badge>
            {!t.enabled && <Badge tone="warning">Disabled</Badge>}
          </div>
          {/* Beside the icon from small screens on; below it, at full width, on phones. */}
          <div className="max-sm:hidden">
            <Details t={t} />
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {canWrite && <Switch checked={t.enabled} disabled={busy} onCheckedChange={onToggle} aria-label={`${t.name} enabled`} className="mr-1" />}
          {canWrite && <RowMenu t={t} onEdit={onEdit} onRotate={onRotate} onRemove={onRemove} />}
        </div>
      </div>
      <div className="-mt-2 sm:hidden">
        <Details t={t} />
      </div>
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 border-t border-subtle pt-3">
        <LastDelivery t={t} />
        <Button size="sm" variant="ghost" onClick={onDeliveries} aria-label={`Deliveries of ${t.name}`}>
          <History aria-hidden="true" /> Deliveries
        </Button>
      </div>
    </li>
  )
}

function Details({ t }: { t: Trigger }) {
  if (t.kind === 'schedule' && t.schedule) {
    const zone = t.schedule.timezone || 'UTC'
    const words = describeCron(t.schedule.cron)
    return (
      <div className="mt-1 flex flex-col gap-1 text-meta font-normal text-muted">
        <p>
          <span className="text-secondary">{words ?? 'On the schedule'}</span> · <span className="font-mono">{t.schedule.cron}</span> · {zone.replaceAll('_', ' ')}
          {t.schedule.missed === 'once' && ' · after downtime, the latest missed run starts once'}
        </p>
        {t.enabled && t.upcoming?.length ? (
          <p>
            Next: <span className="tabular text-secondary">{joinWords(t.upcoming.slice(0, 3).map((x) => atZone(x, zone)))}</span>
          </p>
        ) : (
          !t.enabled && <p>It does not fire while it is disabled.</p>
        )}
      </div>
    )
  }
  if (t.kind === 'webhook') {
    const url = t.url || hookURL(window.location.origin, t.path ?? `/hooks/${t.id}`)
    return (
      <div className="mt-1 flex flex-col gap-1 text-meta font-normal text-muted">
        <div className="flex min-w-0 items-center gap-1">
          <span className="min-w-0 font-mono break-all text-secondary">POST {url}</span>
          <CopyButton text={url} label={`Copy the address of ${t.name}`} done="The address was copied." iconOnly className="shrink-0" />
        </div>
        <ConditionLine t={t} />
        <p>
          {t.secret_hint ? `Secret ending ${t.secret_hint.replace(/^…/, '')}` : 'No secret'} · repeats are recognised by {t.webhook?.dedupe_header ? <span className="font-mono">{t.webhook.dedupe_header}</span> : joinWords(DEFAULT_DEDUPE, 'or')}
        </p>
      </div>
    )
  }
  if (t.kind === 'pulse' && t.pulse)
    return (
      <div className="mt-1 flex flex-col gap-1 text-meta font-normal text-muted">
        <p>
          Events on <span className="font-mono break-all text-secondary">{t.pulse.subject}</span>
        </p>
        <ConditionLine t={t} />
      </div>
    )
  return null
}

function ConditionLine({ t }: { t: Trigger }) {
  if (!t.condition) return null
  return (
    <p className="min-w-0">
      Only when <span className="font-mono break-all text-secondary">{t.condition}</span>
    </p>
  )
}

function LastDelivery({ t }: { t: Trigger }) {
  if (!t.last_at) return <p className="text-meta font-normal text-muted">Nothing has arrived yet.</p>
  return (
    <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-meta font-normal text-muted">
      {!t.last_error ? <Badge tone="success">Accepted</Badge> : conditionFailed(t.last_error) ? <Badge tone="warning">Filtered</Badge> : <Badge tone="danger">Rejected</Badge>}
      <span>
        Last delivery <RelativeTime value={t.last_at} />
      </span>
      {t.last_error && <span className={cn('min-w-0 break-words', conditionFailed(t.last_error) ? 'text-warning-fg' : 'text-danger-fg')}>{t.last_error}</span>}
    </p>
  )
}

function RowMenu({ t, onEdit, onRotate, onRemove }: { t: Trigger; onEdit: () => void; onRotate: () => void; onRemove: () => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${t.name}`}>
          <Ellipsis aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onEdit}>
          <Pencil /> Change
        </DropdownMenuItem>
        {t.kind === 'webhook' && (
          <DropdownMenuItem onSelect={onRotate}>
            <KeyRound /> Rotate secret
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem destructive onSelect={onRemove}>
          <Trash2 /> Remove
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
