import * as React from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { CircleDollarSign, Ellipsis, Pencil, Plus, RotateCcw, Trash2 } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { RelativeTime } from '@/components/ui/time'
import { PriceDialog } from '@/features/prices/PriceDialog'
import { formatRate, removal } from '@/features/prices/prices'
import { Meta, SettingsPage } from '@/features/settings/SettingsPage'
import { api } from '@/lib/api/client'
import { pricesQuery } from '@/lib/api/queries'
import type { ModelPrice } from '@/lib/api/types'
import { MODELS } from '@/lib/models'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/prices')({ beforeLoad: requirePermission('settings:read'), component: Prices })

type Open = { kind: 'add' } | { kind: 'edit'; price: ModelPrice } | { kind: 'remove'; price: ModelPrice }

/** Rate is one price; an empty cache price is charged as input. */
function Rate({ value }: { value: string }) {
  return value ? <span className="tabular">{formatRate(value)}</span> : <span className="text-muted">As input</span>
}

function Prices() {
  const q = useQuery(pricesQuery)
  const manage = useCan('settings:manage')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)

  const remove = useAppMutation({
    mutationFn: (p: ModelPrice) => api.delete('/prices/{model}', { path: { model: p.model } }),
    invalidate: [['prices']],
    success: (_, p) => removal(p).done,
  })

  const columns: Column<ModelPrice>[] = [
    {
      id: 'model',
      header: 'Model',
      cell: (p) => (
        <div className="flex min-w-0 flex-col py-1">
          <span className="flex flex-wrap items-center gap-2">
            {manage ? (
              <button type="button" onClick={() => setOpen({ kind: 'edit', price: p })} className="min-w-0 rounded-xs text-left font-mono text-[13px] font-medium break-all text-primary hover:underline">
                {p.model}
              </button>
            ) : (
              <span className="min-w-0 font-mono text-[13px] font-medium break-all text-primary">{p.model}</span>
            )}
            {/* The source has its own column from small screens on. */}
            <span className="sm:hidden">{p.custom ? <Badge tone="accent">Custom</Badge> : <Badge>List price</Badge>}</span>
          </span>
          <Meta
            items={[
              MODELS.find((m) => m.id === p.model)?.label,
              p.custom && p.updated_at && (
                <span>
                  Set <RelativeTime value={p.updated_at} />
                </span>
              ),
            ]}
          />
          {/* On phones the prices are said here; the input and output have their own columns from small screens on, the cache prices on wide ones. */}
          <p className="text-meta font-normal text-muted tabular sm:hidden">
            Input {formatRate(p.input)}, output {formatRate(p.output)}
          </p>
          <p className="text-meta font-normal text-muted tabular xl:hidden">
            Cache read {p.cache_read ? formatRate(p.cache_read) : 'as input'}, write {p.cache_write ? formatRate(p.cache_write) : 'as input'} (5 m), {p.cache_write_1h ? formatRate(p.cache_write_1h) : 'as input'} (1 h)
          </p>
        </div>
      ),
    },
    { id: 'input', header: 'Input', width: '5.5rem', align: 'right', from: 'sm', cell: (p) => <Rate value={p.input} /> },
    { id: 'output', header: 'Output', width: '5.5rem', align: 'right', from: 'sm', cell: (p) => <Rate value={p.output} /> },
    { id: 'cache_read', header: 'Cache read', width: '6rem', align: 'right', from: 'xl', cell: (p) => <Rate value={p.cache_read} /> },
    { id: 'cache_write', header: 'Cache write (5 m)', width: '7.5rem', align: 'right', from: 'xl', cell: (p) => <Rate value={p.cache_write} /> },
    { id: 'cache_write_1h', header: 'Cache write (1 h)', width: '7.5rem', align: 'right', from: 'xl', cell: (p) => <Rate value={p.cache_write_1h} /> },
    { id: 'source', header: 'Source', width: '6.5rem', from: 'sm', cell: (p) => (p.custom ? <Badge tone="accent">Custom</Badge> : <Badge>List price</Badge>) },
    ...(manage
      ? [
          {
            id: 'menu',
            header: '',
            width: '3rem',
            align: 'right',
            cell: (p) => <RowMenu price={p} onEdit={() => setOpen({ kind: 'edit', price: p })} onRemove={() => setOpen({ kind: 'remove', price: p })} />,
          } satisfies Column<ModelPrice>,
        ]
      : []),
  ]

  const add = manage && (
    <Button variant="primary" onClick={() => setOpen({ kind: 'add' })}>
      <Plus aria-hidden="true" /> Add a model
    </Button>
  )
  const r = open?.kind === 'remove' ? removal(open.price) : undefined

  return (
    <SettingsPage
      title="Model Prices"
      description="What usage costs, in US dollars per million tokens. Anthropic's list prices ship with Foreman; a price stored here takes their place. A change applies to usage counted after it: costs counted before stay as they were."
      actions={add}
    >
      {q.isError && !q.data ? (
        <ErrorState title="The prices could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          label="Model prices"
          columns={columns}
          rows={q.data}
          rowId={(p) => p.model}
          rowHeight={60}
          empty={<EmptyState icon={CircleDollarSign} title="No prices" description="Usage of models with no price is counted in tokens only." action={add} />}
        />
      )}
      <p className="text-meta font-normal text-muted">Models that are not listed have no price: their usage is counted in tokens only.</p>

      {open?.kind === 'add' && <PriceDialog onClose={close} />}
      {open?.kind === 'edit' && <PriceDialog price={open.price} onClose={close} />}
      {open?.kind === 'remove' && r && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone={open.price.list_price ? 'default' : 'danger'}
          title={r.title}
          description={r.description}
          confirmLabel={r.action}
          onConfirm={() => remove.mutateAsync(open.price)}
        />
      )}
    </SettingsPage>
  )
}

function RowMenu({ price, onEdit, onRemove }: { price: ModelPrice; onEdit: () => void; onRemove: () => void }) {
  const r = removal(price)
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${price.model}`}>
          <Ellipsis aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onEdit}>
          <Pencil /> Change
        </DropdownMenuItem>
        {price.custom && (
          <>
            <DropdownMenuSeparator />
            {price.list_price ? (
              <DropdownMenuItem onSelect={onRemove}>
                <RotateCcw /> {r.action}
              </DropdownMenuItem>
            ) : (
              <DropdownMenuItem destructive onSelect={onRemove}>
                <Trash2 /> {r.action}
              </DropdownMenuItem>
            )}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
