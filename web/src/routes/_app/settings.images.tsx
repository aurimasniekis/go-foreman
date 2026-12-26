import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Container, Ellipsis, Pencil, Plus, Star, Trash2 } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { Notice } from '@/components/ui/notice'
import { ImageDialog } from '@/features/images/ImageDialog'
import { Meta, SettingsPage } from '@/features/settings/SettingsPage'
import { announce } from '@/lib/announce'
import { api, errorMessage, type Versioned } from '@/lib/api/client'
import { containerSettingsQuery, imagesQuery } from '@/lib/api/queries'
import type { Image } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/images')({ beforeLoad: requirePermission('settings:read'), component: Images })

type Open = { kind: 'create' } | { kind: 'edit'; image: Versioned<Image> } | { kind: 'delete'; image: Image }

function Images() {
  const q = useQuery(imagesQuery)
  const policy = useQuery({ ...containerSettingsQuery, retry: false }).data?.image_policy
  const manage = useCan('settings:manage')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)
  const count = q.data?.length ?? 0

  const makeDefault = useAppMutation({
    // The stored image, not the listed one, keeps a change made meanwhile.
    mutationFn: async (i: Image) => {
      const { data: cur, etag } = await api.getVersioned('/images/{id}', { path: { id: i.id } })
      return api.put('/images/{id}', { path: { id: i.id }, ifMatch: etag, body: { name: cur.name, ref: cur.ref, description: cur.description, default: true } })
    },
    invalidate: [['images']],
    success: (_, i) => `${i.name} is now the default image.`,
  })
  const remove = useAppMutation({
    mutationFn: (i: Image) => api.delete('/images/{id}', { path: { id: i.id } }),
    invalidate: [['images']],
    success: (_, i) => `${i.name} was removed.`,
  })

  /** Loads the current version first: a change names the version it is based on. */
  const edit = async (i: Image) => {
    try {
      setOpen({ kind: 'edit', image: await api.getVersioned('/images/{id}', { path: { id: i.id } }) })
    } catch (e) {
      announce(errorMessage(e), 'error')
    }
  }

  const columns: Column<Image>[] = [
    {
      id: 'name',
      fluid: true,
      header: 'Image',
      cell: (i) => (
        <div className="flex min-w-0 flex-col py-1.5">
          <span className="flex flex-wrap items-center gap-2">
            {manage ? (
              <button type="button" onClick={() => void edit(i)} className="truncate rounded-xs font-medium text-primary hover:underline">
                {i.name}
              </button>
            ) : (
              <span className="truncate font-medium text-primary">{i.name}</span>
            )}
            {i.default && <Badge tone="accent">Default</Badge>}
          </span>
          <Meta
            items={[
              <span className="font-mono break-all">{i.ref}</span>,
              // The description has its own column from medium screens on.
              i.description && <span className="md:hidden">{i.description}</span>,
            ]}
          />
        </div>
      ),
    },
    { id: 'description', header: 'Description', fluid: true, from: 'md', cell: (i) => <span className="line-clamp-2 text-secondary">{i.description || '–'}</span> },
    ...(manage
      ? [
          {
            id: 'menu',
            header: '',
            width: '3rem',
            align: 'right',
            cell: (i) => (
              <RowMenu
                image={i}
                canRemove={!i.default || count === 1}
                onEdit={() => void edit(i)}
                onDefault={() => makeDefault.mutate(i)}
                onDelete={() => setOpen({ kind: 'delete', image: i })}
              />
            ),
          } satisfies Column<Image>,
        ]
      : []),
  ]

  const create = manage && (
    <Button variant="primary" onClick={() => setOpen({ kind: 'create' })}>
      <Plus aria-hidden="true" /> New image
    </Button>
  )

  return (
    <SettingsPage title="Docker Images" description="The images that tasks may run in. Tasks that name no image use the default one." actions={count > 0 && create}>
      {policy && policy !== 'approved' && (
        <Notice>
          {policy === 'any' ? 'Tasks may also use any other image' : 'Tasks may also use images of the allowed registries'}, as set in{' '}
          <Link to="/settings/containers" className="text-accent-fg underline underline-offset-2">
            Container Policies
          </Link>
          .
        </Notice>
      )}
      {q.isError && !q.data ? (
        <ErrorState title="The images could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          label="Images"
          columns={columns}
          rows={q.data}
          rowId={(i) => i.id}
          rowHeight={52}
          empty={
            <EmptyState
              icon={Container}
              title="No images yet"
              description={
                manage
                  ? 'Runs need an image to start in. Add the Docker image your tasks run in; the first one becomes the default.'
                  : 'Runs need an image to start in. An administrator adds them here.'
              }
              action={create}
            />
          }
        />
      )}

      {open?.kind === 'create' && <ImageDialog first={count === 0} onClose={close} />}
      {open?.kind === 'edit' && <ImageDialog image={open.image} onClose={close} />}
      {open?.kind === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone="danger"
          title={`Remove ${open.image.name}?`}
          description={`Tasks can no longer choose ${open.image.ref}${policy === 'approved' ? ', and runs of tasks that name it are refused' : ''}.`}
          confirmLabel="Remove image"
          onConfirm={() => remove.mutateAsync(open.image)}
        />
      )}
    </SettingsPage>
  )
}

function RowMenu({ image, canRemove, onEdit, onDefault, onDelete }: { image: Image; canRemove: boolean; onEdit: () => void; onDefault: () => void; onDelete: () => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${image.name}`}>
          <Ellipsis aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onEdit}>
          <Pencil /> Change
        </DropdownMenuItem>
        {!image.default && (
          <DropdownMenuItem onSelect={onDefault}>
            <Star /> Make default
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        {canRemove ? (
          <DropdownMenuItem destructive onSelect={onDelete}>
            <Trash2 /> Remove
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem disabled>
            <Trash2 /> Make another the default to remove
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
