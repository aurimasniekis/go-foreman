import * as React from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Ban, CirclePause, CirclePlay, CircleCheck, Ellipsis, KeyRound, Pencil, Plus, Server, Trash2 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { RelativeTime } from '@/components/ui/time'
import { AgentDialog, AgentTokenDialog, agentCommand } from '@/features/agents/AgentDialog'
import { AgentLabels, AgentStatus, hostSummary } from '@/features/agents/AgentStatus'
import { Meta, SettingsPage } from '@/features/settings/SettingsPage'
import { announce } from '@/lib/announce'
import { api, errorMessage, type Versioned } from '@/lib/api/client'
import { agentsQuery } from '@/lib/api/queries'
import type { Agent, AgentCreated } from '@/lib/api/types'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/agents')({ beforeLoad: requirePermission('agents:read'), component: Agents })

type Open = { kind: 'create' } | { kind: 'edit'; agent: Versioned<Agent> } | { kind: 'rotate' | 'delete'; agent: Agent } | { kind: 'token'; created: AgentCreated }
type Toggle = { agent: Agent; patch: Partial<Pick<Agent, 'enabled' | 'draining'>> }

function Agents() {
  const q = useQuery(agentsQuery)
  const manage = useCan('agents:manage')
  const [open, setOpen] = React.useState<Open>()
  const close = () => setOpen(undefined)

  const toggle = useAppMutation({
    mutationFn: async ({ agent, patch }: Toggle) => {
      const { data: a, etag } = await api.getVersioned('/agents/{id}', { path: { id: agent.id } })
      return api.put('/agents/{id}', { path: { id: a.id }, ifMatch: etag, body: { name: a.name, labels: a.labels, max_runs: a.max_runs, enabled: a.enabled, draining: a.draining, ...patch } })
    },
    invalidate: [['agents']],
    success: (_, { agent, patch }) =>
      patch.enabled === false
        ? `${agent.name} takes no new runs.`
        : patch.draining
          ? `${agent.name} finishes its runs and takes no new ones.`
          : `${agent.name} takes runs again.`,
  })
  const rotate = useAppMutation({
    mutationFn: (a: Agent) => api.post('/agents/{id}/rotate-token', { path: { id: a.id } }),
    invalidate: [['agents']],
    forget: true,
    onSuccess: (created) => setOpen({ kind: 'token', created }),
  })
  const remove = useAppMutation({
    mutationFn: (a: Agent) => api.delete('/agents/{id}', { path: { id: a.id } }),
    invalidate: [['agents']],
    success: (_, a) => `${a.name} was removed.`,
  })

  /** Loads the current version first: a change names the version it is based on. */
  const edit = async (a: Agent) => {
    try {
      setOpen({ kind: 'edit', agent: await api.getVersioned('/agents/{id}', { path: { id: a.id } }) })
    } catch (e) {
      announce(errorMessage(e), 'error')
    }
  }

  const columns: Column<Agent>[] = [
    {
      id: 'agent',
      fluid: true,
      header: 'Agent',
      cell: (a) => (
        <div className="flex min-w-0 flex-col gap-1 py-1.5">
          <span className="flex flex-wrap items-center gap-2">
            {manage ? (
              <button type="button" onClick={() => void edit(a)} className="truncate rounded-xs font-mono font-medium text-primary hover:underline">
                {a.name}
              </button>
            ) : (
              <span className="truncate font-mono font-medium text-primary">{a.name}</span>
            )}
            <span className="sm:hidden">
              <AgentStatus agent={a} />
            </span>
          </span>
          {(a.version || hostSummary(a.host).length > 0) && <Meta items={[a.version && (/^\d/.test(a.version) ? `v${a.version}` : a.version), ...hostSummary(a.host)]} />}
          <AgentLabels labels={a.labels} />
        </div>
      ),
    },
    { id: 'status', header: 'Status', width: '10rem', from: 'sm', cell: (a) => <AgentStatus agent={a} /> },
    {
      id: 'runs',
      header: 'Runs',
      width: '5rem',
      className: 'whitespace-nowrap tabular',
      cell: (a) => (
        <span aria-label={`${a.running} of ${a.max_runs} runs`}>
          <span className="text-primary">{a.running}</span>
          <span className="text-muted"> / {a.max_runs}</span>
        </span>
      ),
    },
    { id: 'seen', header: 'Last seen', width: '8rem', from: 'md', className: 'whitespace-nowrap', cell: (a) => (a.last_seen_at ? <RelativeTime value={a.last_seen_at} /> : 'Never') },
    ...(manage
      ? [
          {
            id: 'menu',
            header: '',
            width: '3rem',
            align: 'right',
            cell: (a) => <RowMenu agent={a} onEdit={() => void edit(a)} onOpen={(kind) => setOpen({ kind, agent: a })} onToggle={(patch) => toggle.mutate({ agent: a, patch })} />,
          } satisfies Column<Agent>,
        ]
      : []),
  ]

  const create = manage && (
    <Button variant="primary" onClick={() => setOpen({ kind: 'create' })}>
      <Plus aria-hidden="true" /> New agent
    </Button>
  )

  return (
    <SettingsPage title="Execution Agents" description="The machines that run tasks. Each runs foreman-agent next to Docker and connects to this server." actions={!!q.data?.length && create}>
      {q.isError && !q.data ? (
        <ErrorState title="The agents could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          label="Execution agents"
          columns={columns}
          rows={q.data}
          rowId={(a) => a.id}
          rowHeight={52}
          empty={
            <EmptyState
              icon={Server}
              title="No execution agents yet"
              description={
                manage
                  ? 'Runs wait until an agent takes them. Add an agent, then start foreman-agent on a host with Docker, with the token you get in FOREMAN_AGENT_TOKEN, as shown below.'
                  : 'Runs wait until an agent takes them. An administrator adds agents here.'
              }
              action={create}
            />
          }
        />
      )}
      {manage && q.data?.length === 0 && (
        <div className="-mt-4">
          <CodeBlock caption="On the host, after adding the agent" code={agentCommand('<token>')} copyLabel="Copy command" />
        </div>
      )}

      {open?.kind === 'create' && <AgentDialog onClose={close} />}
      {open?.kind === 'edit' && <AgentDialog agent={open.agent} onClose={close} />}
      {open?.kind === 'token' && <AgentTokenDialog created={open.created} onClose={close} />}
      {open?.kind === 'rotate' && (
        <ConfirmDialog
          open
          onOpenChange={(o) => !o && setOpen((cur) => (cur?.kind === 'rotate' ? undefined : cur))}
          tone="danger"
          title={`Replace the token of ${open.agent.name}?`}
          description="The old token stops working at once, so the agent goes offline until it is started with the new one. Its runs continue once it is back."
          confirmLabel="Replace token"
          onConfirm={() => rotate.mutateAsync(open.agent)}
        />
      )}
      {open?.kind === 'delete' && (
        <ConfirmDialog
          open
          onOpenChange={close}
          tone="danger"
          title={`Remove ${open.agent.name}?`}
          description={
            open.agent.running > 0
              ? `It has ${open.agent.running} ${open.agent.running === 1 ? 'run' : 'runs'} now; they are lost once their leases end. Its token stops working. This cannot be undone.`
              : 'Its token stops working. This cannot be undone.'
          }
          confirmLabel="Remove agent"
          onConfirm={() => remove.mutateAsync(open.agent)}
        />
      )}
    </SettingsPage>
  )
}

function RowMenu({ agent, onEdit, onOpen, onToggle }: { agent: Agent; onEdit: () => void; onOpen: (k: 'rotate' | 'delete') => void; onToggle: (patch: Toggle['patch']) => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${agent.name}`}>
          <Ellipsis aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={onEdit}>
          <Pencil /> Change
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => onOpen('rotate')}>
          <KeyRound /> Replace token
        </DropdownMenuItem>
        {agent.enabled &&
          (agent.draining ? (
            <DropdownMenuItem onSelect={() => onToggle({ draining: false })}>
              <CirclePlay /> Stop draining
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem onSelect={() => onToggle({ draining: true })}>
              <CirclePause /> Drain
            </DropdownMenuItem>
          ))}
        {agent.enabled ? (
          <DropdownMenuItem onSelect={() => onToggle({ enabled: false })}>
            <Ban /> Disable
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem onSelect={() => onToggle({ enabled: true })}>
            <CircleCheck /> Enable
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem destructive onSelect={() => onOpen('delete')}>
          <Trash2 /> Remove
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
