import * as React from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Ellipsis, Pencil, Plug, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { RelativeTime } from '@/components/ui/time'
import { McpServerDialog, ToolList } from '@/features/mcp/McpServerDialog'
import { status, toolCount } from '@/features/mcp/mcp'
import { Meta, SettingsPage } from '@/features/settings/SettingsPage'
import { announce } from '@/lib/announce'
import { api, errorMessage, type Versioned } from '@/lib/api/client'
import { mcpServersQuery } from '@/lib/api/queries'
import type { McpServer } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'

export const Route = createFileRoute('/_app/settings/mcp')({ beforeLoad: requirePermission('mcp:read'), component: McpServers })

type Open = { kind: 'create' } | { kind: 'edit'; server: Versioned<McpServer> } | { kind: 'delete'; server: McpServer }

/** Status is whether runs can use the server, with the reason when they cannot. */
function Status({ s, errorOnly }: { s: McpServer; errorOnly?: boolean }) {
  const st = status(s)
  // Next to the list of tools, their count is said already.
  if (errorOnly && !s.last_error) st.detail = undefined
  return (
    <span className="flex min-w-0 flex-col items-start gap-0.5">
      <Badge tone={st.tone}>{st.label}</Badge>
      {st.detail && <span className={cn('line-clamp-3 max-w-full text-meta font-normal break-words', s.last_error ? 'text-danger-fg' : 'text-muted')}>{st.detail}</span>}
    </span>
  )
}

function McpServers() {
  const q = useQuery(mcpServersQuery)
  const manage = useCan('mcp:manage')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)

  const refresh = useAppMutation({
    mutationFn: (s: McpServer) => api.post('/mcp-servers/{id}/refresh', { path: { id: s.id } }),
    invalidate: [['mcp-servers']],
    onSuccess: (s) =>
      s.last_error ? announce(`Foreman could not reach ${s.name}: ${s.last_error}`, 'error') : announce(`${s.name} is reachable and offers ${toolCount(s.tools?.length ?? 0)}.`, 'success'),
  })
  const remove = useAppMutation({
    mutationFn: (s: McpServer) => api.delete('/mcp-servers/{id}', { path: { id: s.id } }),
    invalidate: [['mcp-servers']],
    success: (_, s) => `${s.name} was removed.`,
  })

  /** Loads the current version first: a change names the version it is based on. */
  const edit = async (s: McpServer) => {
    try {
      setOpen({ kind: 'edit', server: await api.getVersioned('/mcp-servers/{id}', { path: { id: s.id } }) })
    } catch (e) {
      announce(errorMessage(e), 'error')
    }
  }

  const columns: Column<McpServer>[] = [
    {
      id: 'name',
      fluid: true,
      header: 'Server',
      cell: (s) => (
        <div className="flex min-w-0 flex-col py-1.5">
          <span className="flex flex-wrap items-center gap-2">
            {manage ? (
              <button type="button" onClick={() => void edit(s)} className="truncate rounded-xs font-medium text-primary hover:underline">
                {s.name}
              </button>
            ) : (
              <span className="truncate font-medium text-primary">{s.name}</span>
            )}
          </span>
          <Meta items={[<span className="font-mono">{s.slug}</span>, <span className="break-all">{s.url}</span>, s.header_names?.length ? `Headers: ${s.header_names.join(', ')}` : undefined]} />
          {/* The status has its own column from small screens on. */}
          <div className="mt-1.5 sm:hidden">
            <Status s={s} errorOnly />
          </div>
          {!!s.tools?.length && (
            <details className="group mt-1">
              <summary className="w-fit cursor-pointer rounded-xs text-meta text-secondary hover:text-primary">{toolCount(s.tools.length)}</summary>
              <ToolList tools={s.tools} className="mt-1.5 flex flex-col divide-y divide-subtle rounded-md border border-subtle bg-canvas" />
            </details>
          )}
        </div>
      ),
    },
    { id: 'status', header: 'Status', width: '11rem', from: 'sm', cell: (s) => <Status s={s} /> },
    { id: 'checked', header: 'Last checked', width: '8rem', from: 'md', className: 'whitespace-nowrap', cell: (s) => (s.checked_at ? <RelativeTime value={s.checked_at} /> : 'Never') },
    ...(manage
      ? [
          {
            id: 'menu',
            header: '',
            width: '3rem',
            align: 'right',
            cell: (s) => <RowMenu server={s} onEdit={() => void edit(s)} onRefresh={() => refresh.mutate(s)} onDelete={() => setOpen({ kind: 'delete', server: s })} />,
          } satisfies Column<McpServer>,
        ]
      : []),
  ]

  const create = manage && (
    <Button variant="primary" onClick={() => setOpen({ kind: 'create' })}>
      <Plus aria-hidden="true" /> New server
    </Button>
  )

  return (
    <SettingsPage
      title="MCP Servers"
      description="Servers whose tools tasks may allow. Foreman makes the calls for the run, with the headers stored here."
      actions={!!q.data?.length && create}
    >
      {q.isError && !q.data ? (
        <ErrorState title="The MCP servers could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          label="MCP servers"
          columns={columns}
          rows={q.data}
          rowId={(s) => s.id}
          rowHeight={60}
          empty={
            <EmptyState
              icon={Plug}
              title="No MCP servers yet"
              description={
                manage
                  ? 'Tools for runs, reached through Foreman so their credentials never enter a container. Add a server, then allow its tools in a task.'
                  : 'Tools for runs, reached through Foreman so their credentials never enter a container. An administrator adds them here.'
              }
              action={create}
            />
          }
        />
      )}

      {open?.kind === 'create' && <McpServerDialog onClose={close} />}
      {open?.kind === 'edit' && <McpServerDialog server={open.server} onClose={close} />}
      {open?.kind === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone="danger"
          title={`Remove ${open.server.name}?`}
          description="Its stored headers are deleted. Tasks that allow its tools cannot be saved until those grants are removed, and their runs get an error from its tools."
          confirmLabel="Remove server"
          onConfirm={() => remove.mutateAsync(open.server)}
        />
      )}
    </SettingsPage>
  )
}

function RowMenu({ server, onEdit, onRefresh, onDelete }: { server: McpServer; onEdit: () => void; onRefresh: () => void; onDelete: () => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${server.name}`}>
          <Ellipsis aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onEdit}>
          <Pencil /> Change
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={onRefresh}>
          <RefreshCw /> Check again
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem destructive onSelect={onDelete}>
          <Trash2 /> Remove
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
