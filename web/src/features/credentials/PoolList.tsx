import * as React from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Ellipsis, Layers, Pencil, Plus, Star, Trash2 } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { Meta, SettingsList, SettingsSection } from '@/features/settings/SettingsPage'
import { announce } from '@/lib/announce'
import { api, errorMessage, type Versioned } from '@/lib/api/client'
import { credentialsQuery, poolsQuery } from '@/lib/api/queries'
import type { Credential, Pool } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { useCan } from '@/lib/session'
import { Health } from './Health'
import { PoolDialog } from './PoolDialog'
import { strategyLabel, toPoolInput, toPoolValues, usedBy } from './pools'

type Open = { kind: 'create' } | { kind: 'edit'; pool: Versioned<Pool> } | { kind: 'delete'; pool: Pool }

/** Pools is the credentials page's list of credential pools. */
export function Pools() {
  const q = useQuery(poolsQuery)
  const credentials = useQuery(credentialsQuery)
  const manage = useCan('credentials:manage')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)
  const byId = new Map((credentials.data ?? []).map((c) => [c.id, c]))

  const makeDefault = useAppMutation({
    mutationFn: async (p: Pool) => {
      const { data, etag } = await api.getVersioned('/pools/{id}', { path: { id: p.id } })
      return api.put('/pools/{id}', { path: { id: p.id }, ifMatch: etag, body: toPoolInput({ ...toPoolValues(data), default: true }) })
    },
    invalidate: [['pools']],
    success: (_, p) => `${p.name} is the default pool now.`,
  })
  const remove = useAppMutation({
    mutationFn: (p: Pool) => api.delete('/pools/{id}', { path: { id: p.id } }),
    invalidate: [['pools']],
    success: (_, p) => `${p.name} was removed.`,
  })

  /** Loads the current version first: a change names the version it is based on. */
  const edit = async (p: Pool) => {
    try {
      setOpen({ kind: 'edit', pool: await api.getVersioned('/pools/{id}', { path: { id: p.id } }) })
    } catch (e) {
      announce(errorMessage(e), 'error')
    }
  }

  const create = manage && (
    <Button onClick={() => setOpen({ kind: 'create' })}>
      <Plus aria-hidden="true" /> New pool
    </Button>
  )
  const hasDefault = q.data?.some((p) => p.default)

  return (
    <SettingsSection
      title="Pools"
      bare
      description="A run takes one member of its task's pool, or of the default pool when the task chooses none. Members that are disabled, cooling down, rejected or busy are skipped."
      actions={!!q.data?.length && create}
    >
      {q.isError && !q.data ? (
        <ErrorState title="The pools could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : !q.data ? (
        <Skeleton className="h-28" />
      ) : q.data.length === 0 ? (
        <div className="rounded-lg border border-subtle bg-surface">
          <EmptyState
            icon={Layers}
            title="No pools yet"
            description={
              manage
                ? 'Without a pool, a run uses any usable credential. Put credentials in a pool to share runs between accounts, or to keep some for fallback.'
                : 'Without a pool, a run uses any usable credential. An administrator adds pools here.'
            }
            action={create}
          />
        </div>
      ) : (
        <>
          {!hasDefault && <p className="mb-3 text-[13px] text-muted">There is no default pool: tasks that choose none use any usable credential.</p>}
          <SettingsList label="Pools">
            {q.data.map((p) => (
              <PoolRow
                key={p.id}
                pool={p}
                credentials={byId}
                manage={manage}
                onEdit={() => void edit(p)}
                onDefault={() => makeDefault.mutate(p)}
                onDelete={() => setOpen({ kind: 'delete', pool: p })}
              />
            ))}
          </SettingsList>
        </>
      )}

      {open?.kind === 'create' && <PoolDialog firstPool={!hasDefault} onClose={close} />}
      {open?.kind === 'edit' && <PoolDialog pool={open.pool} onClose={close} />}
      {open?.kind === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone="danger"
          title={`Remove ${open.pool.name}?`}
          description={
            open.pool.default
              ? 'Its credentials stay. Tasks that choose no pool then use any usable credential, until another pool is the default.'
              : 'Its credentials stay. A pool that a task chooses cannot be removed.'
          }
          confirmLabel="Remove pool"
          onConfirm={() => remove.mutateAsync(open.pool)}
        />
      )}
    </SettingsSection>
  )
}

function PoolRow({
  pool: p,
  credentials,
  manage,
  onEdit,
  onDefault,
  onDelete,
}: {
  pool: Pool
  credentials: Map<string, Credential>
  manage: boolean
  onEdit: () => void
  onDefault: () => void
  onDelete: () => void
}) {
  const members = p.members ?? []
  const tasks = p.tasks ?? []
  const headingId = React.useId()
  return (
    <li aria-labelledby={headingId} className="flex flex-col gap-3 px-4 py-3.5">
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <h3 id={headingId} className="flex flex-wrap items-center gap-2 text-[13.5px]">
            {manage ? (
              <button type="button" onClick={onEdit} className="truncate rounded-xs font-medium text-primary hover:underline">
                {p.name}
              </button>
            ) : (
              <span className="truncate font-medium text-primary">{p.name}</span>
            )}
            {p.default && <Badge tone="accent">Default</Badge>}
          </h3>
          <Meta items={[strategyLabel(p.strategy), members.length === 1 ? '1 credential' : `${members.length} credentials`]} />
        </div>
        {manage && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${p.name}`}>
                <Ellipsis aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={onEdit}>
                <Pencil /> Change
              </DropdownMenuItem>
              {!p.default && (
                <DropdownMenuItem onSelect={onDefault}>
                  <Star /> Make default
                </DropdownMenuItem>
              )}
              <DropdownMenuSeparator />
              <DropdownMenuItem destructive onSelect={onDelete}>
                <Trash2 /> Remove
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </div>
      {members.length === 0 ? (
        <p className="text-[13px] text-warning-fg">No credentials: runs that use this pool cannot start.</p>
      ) : (
        <ul aria-label={`Members of ${p.name}`} className="flex flex-col divide-y divide-subtle rounded-md border border-subtle bg-canvas">
          {members.map((m) => {
            const c = credentials.get(m.credential)
            return (
              <li key={m.credential} className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
                <span className="flex min-w-0 flex-1 flex-wrap items-center gap-2 text-[13px] text-primary">
                  <span className="truncate">{m.name ?? c?.name ?? m.credential}</span>
                  {c && !c.enabled && <Badge>Disabled</Badge>}
                </span>
                {p.strategy === 'priority' && <span className="text-meta font-normal text-muted tabular">Priority {m.priority ?? 0}</span>}
                <Health c={c ?? { health: (m.health ?? 'unknown') as Credential['health'] }} />
              </li>
            )
          })}
        </ul>
      )}
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-meta font-normal text-muted">
        <span>{usedBy(p)}</span>
        {tasks.length > 0 && (
          <ul aria-label={`Tasks that use ${p.name}`} className="flex flex-wrap gap-x-2 gap-y-1">
            {tasks.map((slug) => (
              <li key={slug}>
                <Link to="/tasks/$task" params={{ task: slug }} className="rounded-xs font-mono text-secondary underline-offset-2 hover:text-primary hover:underline">
                  {slug}
                </Link>
              </li>
            ))}
          </ul>
        )}
      </div>
    </li>
  )
}
