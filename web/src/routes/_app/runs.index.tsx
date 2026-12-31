import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Play, Plus } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Button } from '@/components/ui/button'
import { DataTable, type Column } from '@/components/ui/data-table'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { NativeSelect } from '@/components/ui/input'
import { RunStatus } from '@/components/ui/run-status'
import { Segmented } from '@/components/ui/segmented'
import { Duration, RelativeTime } from '@/components/ui/time'
import { triggerLabel } from '@/features/runs/labels'
import { useCanStartOneOff } from '@/features/runs/permissions'
import { runsQuery, tasksQuery } from '@/lib/api/queries'
import type { Run } from '@/lib/api/types'
import { formatMoney, formatTokens } from '@/lib/format'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

/** Groups of states the list can show. */
const GROUPS = {
  all: { label: 'All', states: undefined },
  active: { label: 'Active', states: ['active'] },
  succeeded: { label: 'Succeeded', states: ['succeeded'] },
  failed: { label: 'Failed', states: ['failed', 'timed_out', 'budget_exceeded', 'lost'] },
  cancelled: { label: 'Cancelled', states: ['cancelled'] },
} as const
type Group = keyof typeof GROUPS

interface Search {
  task?: string
  show?: Exclude<Group, 'all'>
}

export const Route = createFileRoute('/_app/runs/')({
  beforeLoad: requirePermission('runs:read'),
  validateSearch: (s: Record<string, unknown>): Search => ({
    ...(typeof s.task === 'string' && s.task ? { task: s.task } : {}),
    ...(typeof s.show === 'string' && s.show in GROUPS && s.show !== 'all' ? { show: s.show as Search['show'] } : {}),
  }),
  component: Runs,
})

function Runs() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const canStart = useCanStartOneOff()
  const canRun = useCan('tasks:run')
  const group: Group = search.show ?? 'all'
  const states = GROUPS[group].states
  const q = useInfiniteQuery(runsQuery({ task: search.task, state: states ? [...states] : undefined }))
  const tasks = useQuery(tasksQuery)
  const rows = React.useMemo(() => q.data?.pages.flatMap((p) => p.items ?? []), [q.data])
  const filtered = !!search.task || group !== 'all'

  const columns: Column<Run>[] = [
    { id: 'state', header: 'State', width: '2.75rem', cell: (r) => <RunStatus state={r.state} iconOnly /> },
    {
      id: 'run',
      fluid: true,
      header: 'Run',
      cell: (r) => {
        const message = r.message && !['succeeded', 'running'].includes(r.state) ? r.message : undefined
        return (
          <div className="flex min-w-0 flex-col py-0.5">
            <Link to="/tasks/$task/runs/$number" params={{ task: r.task_slug, number: String(r.number) }} search={{}} className="truncate rounded-xs font-medium text-primary hover:underline">
              {r.task_name} <span className="text-secondary tabular">#{r.number}</span>
            </Link>
            <span className="truncate text-meta text-muted" title={message}>
              {r.one_off && 'One-off · '}
              {triggerLabel(r.trigger.kind)}
              {message ? ` · ${message}` : ''}
            </span>
          </div>
        )
      },
    },
    { id: 'started', header: 'Queued', width: '8rem', from: 'sm', className: 'whitespace-nowrap text-secondary', cell: (r) => <RelativeTime value={r.created_at} /> },
    { id: 'duration', header: 'Duration', width: '6.5rem', from: 'md', className: 'text-secondary', cell: (r) => (r.started_at ? <Duration start={r.started_at} end={r.finished_at} /> : '—') },
    { id: 'tokens', header: 'Tokens', width: '6rem', align: 'right', from: 'lg', className: 'tabular text-secondary', cell: (r) => (r.tokens ? formatTokens(r.tokens) : '—') },
    { id: 'cost', header: 'Cost', width: '6rem', align: 'right', from: 'md', className: 'tabular text-secondary', cell: (r) => (r.tokens ? formatMoney(r.cost) : '—') },
  ]

  return (
    <PageContainer wide>
      <PageHeader
        title="Runs"
        icon={Play}
        description="Every run of a task and every one-off run: finished, running or waiting."
        actions={
          canStart && (
            <Button asChild variant="primary">
              <Link to="/runs/new">
                <Plus aria-hidden="true" /> One-off run
              </Link>
            </Button>
          )
        }
      />
      <div className="mb-3 flex flex-wrap items-center gap-3">
        <Segmented
          label="Show"
          value={group}
          onValueChange={(v) => void navigate({ search: (s) => ({ ...s, show: v === 'all' ? undefined : v }), replace: true })}
          options={Object.entries(GROUPS).map(([value, g]) => ({ value: value as Group, label: g.label }))}
        />
        <NativeSelect
          aria-label="Task"
          className="w-56 max-w-full"
          value={search.task ?? ''}
          onChange={(e) => void navigate({ search: (s) => ({ ...s, task: e.target.value || undefined }), replace: true })}
        >
          <option value="">All tasks</option>
          {/* They belong to no task of the list; the server knows them by this name. */}
          <option value="one_off">One-off runs</option>
          {tasks.data
            ?.slice()
            .sort((a, b) => a.spec.name.localeCompare(b.spec.name))
            .map((t) => (
              <option key={t.id} value={t.slug}>
                {t.spec.name}
              </option>
            ))}
        </NativeSelect>
      </div>
      {q.isError && !q.data ? (
        <ErrorState title="The runs could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : rows?.length === 0 && !filtered ? (
        <EmptyState icon={Play} title="No runs yet" description={
            canStart
              ? 'Open a task and choose Run, or start a one-off run, and it is listed here.'
              : canRun
                ? 'Runs of tasks and one-off runs are listed here; to start one of a task, open it and choose Run.'
                : 'Runs of tasks and one-off runs are listed here.'
          }
        />
      ) : (
        <div className="flex flex-col gap-3">
          <DataTable
            label="Runs"
            columns={columns}
            rows={rows}
            rowId={(r) => r.id}
            rowHeight={48}
            onRowClick={(r) => void navigate({ to: '/tasks/$task/runs/$number', params: { task: r.task_slug, number: String(r.number) }, search: {} })}
            empty={<p className="px-3 py-6 text-center text-[13px] text-muted">No run matches.</p>}
          />
          {q.hasNextPage && (
            <Button className="self-center" onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
              Show older runs
            </Button>
          )}
        </div>
      )}
    </PageContainer>
  )
}
