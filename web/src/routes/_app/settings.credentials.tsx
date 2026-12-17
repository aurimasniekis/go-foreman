import * as React from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Ban, CircleCheck, Ellipsis, LockKeyhole, Pencil, Plus, Trash2 } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { Notice } from '@/components/ui/notice'
import { RelativeTime } from '@/components/ui/time'
import { Tooltip } from '@/components/ui/tooltip'
import { CredentialDialog, KINDS } from '@/features/credentials/CredentialDialog'
import { Meta, SettingsPage } from '@/features/settings/SettingsPage'
import { announce } from '@/lib/announce'
import { api, errorMessage, type Versioned } from '@/lib/api/client'
import { credentialsQuery } from '@/lib/api/queries'
import type { Credential } from '@/lib/api/types'
import { formatDateTime } from '@/lib/format'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/credentials')({ beforeLoad: requirePermission('credentials:read'), component: Credentials })

type Open = { kind: 'create' } | { kind: 'edit'; credential: Versioned<Credential> } | { kind: 'delete'; credential: Credential }

/** Health is what the provider last said about the credential, with its reason. */
function Health({ c }: { c: Credential }) {
  const [tone, label] =
    c.health === 'ok'
      ? (['success', 'Healthy'] as const)
      : c.health === 'rejected'
        ? (['danger', 'Rejected'] as const)
        : c.health === 'cooldown'
          ? (['warning', 'Cooling down'] as const)
          : (['neutral', 'Not used yet'] as const)
  const detail = [c.health_reason, c.health === 'cooldown' && c.cooldown_until && `Until ${formatDateTime(c.cooldown_until)}`].filter(Boolean).join('. ')
  const badge = <Badge tone={tone}>{label}</Badge>
  return (
    <span className="flex min-w-0 flex-col items-start gap-0.5">
      {detail ? (
        <Tooltip content={detail}>
          <button type="button" className="cursor-default rounded-xs" aria-label={`${label}: ${detail}`}>
            {badge}
          </button>
        </Tooltip>
      ) : (
        badge
      )}
      {c.health === 'cooldown' && c.cooldown_until && (
        <span className="text-meta font-normal text-muted">
          until <RelativeTime value={c.cooldown_until} />
        </span>
      )}
      {c.health === 'rejected' && c.health_reason && <span className="max-w-full truncate text-meta font-normal text-muted">{c.health_reason}</span>}
    </span>
  )
}

function Credentials() {
  const q = useQuery(credentialsQuery)
  const manage = useCan('credentials:manage')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)

  const setEnabled = useAppMutation({
    mutationFn: async ({ credential, enabled }: { credential: Credential; enabled: boolean }) => {
      const { data: c, etag } = await api.getVersioned('/credentials/{id}', { path: { id: credential.id } })
      // No secret: the stored one stays.
      return api.put('/credentials/{id}', { path: { id: c.id }, ifMatch: etag, body: { name: c.name, kind: c.kind, base_url: c.base_url, enabled, models: c.models, max_runs: c.max_runs } })
    },
    invalidate: [['credentials']],
    success: (_, v) => (v.enabled ? `Runs may use ${v.credential.name} again.` : `Runs no longer use ${v.credential.name}.`),
  })
  const remove = useAppMutation({
    mutationFn: (c: Credential) => api.delete('/credentials/{id}', { path: { id: c.id } }),
    invalidate: [['credentials']],
    success: (_, c) => `${c.name} was removed.`,
  })

  /** Loads the current version first: a change names the version it is based on. */
  const edit = async (c: Credential) => {
    try {
      setOpen({ kind: 'edit', credential: await api.getVersioned('/credentials/{id}', { path: { id: c.id } }) })
    } catch (e) {
      announce(errorMessage(e), 'error')
    }
  }

  const columns: Column<Credential>[] = [
    {
      id: 'name',
      header: 'Name',
      cell: (c) => (
        <div className="flex min-w-0 flex-col py-1">
          <span className="flex flex-wrap items-center gap-2">
            {manage ? (
              <button type="button" onClick={() => void edit(c)} className="truncate rounded-xs font-medium text-primary hover:underline">
                {c.name}
              </button>
            ) : (
              <span className="truncate font-medium text-primary">{c.name}</span>
            )}
            {!c.enabled && <Badge>Disabled</Badge>}
          </span>
          <Meta
            items={[
              // The kind has its own column from small screens on.
              <span>
                <span className="font-mono">{c.hint}</span>
                <span className="sm:hidden"> · {KINDS[c.kind].label}</span>
              </span>,
              c.base_url && <span className="break-all">{c.base_url}</span>,
              c.models?.length ? c.models.join(', ') : undefined,
              c.max_runs > 0 && `${c.max_runs} at once`,
            ]}
          />
        </div>
      ),
    },
    { id: 'kind', header: 'Kind', width: '7rem', from: 'sm', className: 'whitespace-nowrap', cell: (c) => KINDS[c.kind].label },
    { id: 'health', header: 'Health', width: '9rem', cell: (c) => <Health c={c} /> },
    { id: 'used', header: 'Last used', width: '8rem', from: 'md', className: 'whitespace-nowrap', cell: (c) => (c.last_used_at ? <RelativeTime value={c.last_used_at} /> : 'Never') },
    ...(manage
      ? [
          {
            id: 'menu',
            header: '',
            width: '3rem',
            align: 'right',
            cell: (c) => (
              <RowMenu
                credential={c}
                onEdit={() => void edit(c)}
                onDelete={() => setOpen({ kind: 'delete', credential: c })}
                onToggle={() => setEnabled.mutate({ credential: c, enabled: !c.enabled })}
              />
            ),
          } satisfies Column<Credential>,
        ]
      : []),
  ]

  const create = manage && (
    <Button variant="primary" onClick={() => setOpen({ kind: 'create' })}>
      <Plus aria-hidden="true" /> New credential
    </Button>
  )
  const usable = q.data?.filter((c) => c.enabled && c.health !== 'rejected') ?? []

  return (
    <SettingsPage title="Credentials" description="AI provider keys and tokens that runs sign in with. Their values never leave the server once saved." actions={!!q.data?.length && create}>
      {!!q.data?.length && usable.length === 0 && (
        <Notice tone="warning">No credential is enabled and accepted by the provider, so runs cannot start. Enable one, or add a new key or token.</Notice>
      )}
      {q.isError && !q.data ? (
        <ErrorState title="The credentials could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          label="Credentials"
          columns={columns}
          rows={q.data}
          rowId={(c) => c.id}
          rowHeight={52}
          empty={
            <EmptyState
              icon={LockKeyhole}
              title="No credentials yet"
              description={
                manage
                  ? 'Runs cannot start until there is one. Add an Anthropic API key, or a Claude subscription token from claude setup-token.'
                  : 'Runs cannot start until there is one. An administrator adds them here.'
              }
              action={create}
            />
          }
        />
      )}

      {open?.kind === 'create' && <CredentialDialog onClose={close} />}
      {open?.kind === 'edit' && <CredentialDialog credential={open.credential} onClose={close} />}
      {open?.kind === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone="danger"
          title={`Remove ${open.credential.name}?`}
          description="The stored secret is deleted and runs can no longer use it. This cannot be undone."
          confirmLabel="Remove credential"
          onConfirm={() => remove.mutateAsync(open.credential)}
        />
      )}
    </SettingsPage>
  )
}

function RowMenu({ credential, onEdit, onDelete, onToggle }: { credential: Credential; onEdit: () => void; onDelete: () => void; onToggle: () => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${credential.name}`}>
          <Ellipsis aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onEdit}>
          <Pencil /> Change
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={onToggle}>
          {credential.enabled ? (
            <>
              <Ban /> Disable
            </>
          ) : (
            <>
              <CircleCheck /> Enable
            </>
          )}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem destructive onSelect={onDelete}>
          <Trash2 /> Remove
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
