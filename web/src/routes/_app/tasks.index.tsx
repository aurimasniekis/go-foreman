import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { ListChecks, Play, Plus, Search } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Chip, tintFor } from '@/components/ui/chip'
import { DataTable, type Column } from '@/components/ui/data-table'
import { EmptyState, ErrorState } from '@/components/ui/feedback'
import { Input } from '@/components/ui/input'
import { RelativeTime } from '@/components/ui/time'
import { useCanStartOneOff } from '@/features/runs/permissions'
import { tasksQuery } from '@/lib/api/queries'
import type { Task } from '@/lib/api/types'
import { modelLabel } from '@/lib/models'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/tasks/')({
  beforeLoad: requirePermission('tasks:read'),
  validateSearch: (s: Record<string, unknown>): { q?: string } => (typeof s.q === 'string' && s.q ? { q: s.q } : {}),
  component: Tasks,
})

/** matches finds a task by name, slug, description or label. */
function matches(t: Task, q: string): boolean {
  const needle = q.toLowerCase()
  const labels = Object.entries(t.spec.labels ?? {}).map(([k, v]) => `${k}=${v}`)
  return [t.spec.name, t.slug, t.spec.description ?? '', ...labels].some((s) => s.toLowerCase().includes(needle))
}

function Tasks() {
  const q = useQuery(tasksQuery)
  const { q: filter = '' } = Route.useSearch()
  const navigate = Route.useNavigate()
  const canWrite = useCan('tasks:write')
  const canStart = useCanStartOneOff()
  const rows = React.useMemo(() => q.data?.filter((t) => matches(t, filter)).sort((a, b) => a.spec.name.localeCompare(b.spec.name)), [q.data, filter])

  const columns: Column<Task>[] = [
    {
      id: 'task',
      fluid: true,
      header: 'Task',
      cell: (t) => (
        <div className="flex min-w-0 flex-col py-0.5">
          <span className="flex flex-wrap items-center gap-2">
            <Link to="/tasks/$task" params={{ task: t.slug }} search={{}} className="truncate rounded-xs font-medium text-primary hover:underline">
              {t.spec.name}
            </Link>
            {!t.enabled && <Badge>Disabled</Badge>}
          </span>
          <span className="truncate font-mono text-meta font-normal text-muted">{t.slug}</span>
        </div>
      ),
    },
    {
      id: 'labels',
      fluid: true,
      header: 'Labels',
      from: 'md',
      cell: (t) => (
        <span className="flex flex-wrap gap-1">
          {Object.entries(t.spec.labels ?? {}).map(([k, v]) => (
            <Chip key={k} tone={tintFor(k)}>
              {k}={v}
            </Chip>
          ))}
        </span>
      ),
    },
    { id: 'model', header: 'Model', width: '10rem', from: 'lg', className: 'whitespace-nowrap text-secondary', cell: (t) => modelLabel(t.spec.runtime?.model) || 'Default' },
    { id: 'revision', header: 'Revision', width: '6rem', align: 'right', from: 'sm', className: 'tabular', cell: (t) => t.revision },
    { id: 'updated', header: 'Changed', width: '9rem', from: 'sm', className: 'whitespace-nowrap text-secondary', cell: (t) => <RelativeTime value={t.updated_at} /> },
  ]

  return (
    <PageContainer wide>
      <PageHeader
        icon={ListChecks}
        title="Tasks"
        description="What agents do, in which container, and when."
        actions={
          <>
            {canStart && (
              <Button asChild>
                <Link to="/runs/new">
                  <Play aria-hidden="true" /> One-off run
                </Link>
              </Button>
            )}
            {canWrite && (
              <Button asChild variant="primary">
                <Link to="/tasks/new">
                  <Plus aria-hidden="true" /> New task
                </Link>
              </Button>
            )}
          </>
        }
      />
      {q.isError && !q.data ? (
        <ErrorState title="The tasks could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data?.length === 0 ? (
        <EmptyState
          icon={ListChecks}
          title="No tasks yet"
          description="A task describes what an agent does, in which container, and when."
          action={
            canWrite && (
              <Button asChild variant="primary">
                <Link to="/tasks/new">
                  <Plus aria-hidden="true" /> New task
                </Link>
              </Button>
            )
          }
        />
      ) : (
        <div className="flex flex-col gap-3">
          <div className="relative max-w-sm">
            <Search aria-hidden="true" className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted" strokeWidth={1.75} />
            <Input
              type="search"
              aria-label="Find tasks"
              placeholder="Find by name, slug or label"
              className="pl-8"
              value={filter}
              onChange={(e) => void navigate({ search: e.target.value ? { q: e.target.value } : {}, replace: true })}
            />
          </div>
          <DataTable
            label="Tasks"
            columns={columns}
            rows={rows}
            rowId={(t) => t.id}
            rowHeight={48}
            onRowClick={(t) => void navigate({ to: '/tasks/$task', params: { task: t.slug }, search: {} })}
            empty={<p className="px-3 py-6 text-center text-[13px] text-muted">No task matches “{filter}”.</p>}
          />
        </div>
      )}
    </PageContainer>
  )
}
