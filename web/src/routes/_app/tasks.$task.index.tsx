import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Archive, Ellipsis, History, ListChecks, ListVideo, Play, Trash2 } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { ErrorState, Skeleton } from '@/components/ui/feedback'
import { RunTaskDialog } from '@/features/runs/RunTaskDialog'
import { keepsState } from '@/features/tasks/draft'
import { TaskEditor } from '@/features/tasks/TaskEditor'
import { ApiError, api } from '@/lib/api/client'
import { taskQuery } from '@/lib/api/queries'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'
import { tabSearch } from './tasks.new'

export const Route = createFileRoute('/_app/tasks/$task/')({ beforeLoad: requirePermission('tasks:read'), validateSearch: tabSearch, component: TaskPage })

function TaskPage() {
  const { task: key } = Route.useParams()
  const { tab = 'general' } = Route.useSearch()
  const navigate = Route.useNavigate()
  const q = useQuery(taskQuery(key))
  const canWrite = useCan('tasks:write')
  const canRun = useCan('tasks:run')
  const canSeeRuns = useCan('runs:read')
  const [deleting, setDeleting] = React.useState(false)
  const [running, setRunning] = React.useState(false)
  const remove = useAppMutation({
    mutationFn: (id: string) => api.delete('/tasks/{task}', { path: { task: id } }),
    invalidate: [['tasks']],
    success: () => `${q.data?.data.spec.name ?? 'The task'} was deleted.`,
    onSuccess: () => void navigate({ to: '/tasks', search: {} }),
  })

  if (q.isPending) {
    return (
      <PageContainer wide>
        <Skeleton className="mt-6 h-8 w-64 md:mt-9" />
        <Skeleton className="mt-6 h-96" />
      </PageContainer>
    )
  }
  if (q.isError) {
    const missing = q.error instanceof ApiError && q.error.status === 404
    return (
      <PageContainer wide>
        <PageHeader icon={ListChecks} title={missing ? 'No such task' : 'Task'} back={{ to: '/tasks', label: 'Tasks' }} />
        <ErrorState title={missing ? `There is no task “${key}”` : 'The task could not be loaded'} error={missing ? undefined : q.error} onRetry={missing ? undefined : () => void q.refetch()} />
      </PageContainer>
    )
  }
  const t = q.data.data
  const memory = canSeeRuns && keepsState(t.spec)
  return (
    <PageContainer wide>
      <PageHeader
        icon={ListChecks}
        title={t.spec.name}
        back={{ to: '/tasks', label: 'Tasks' }}
        eyebrow={
          <span className="flex flex-wrap items-center gap-2 font-normal">
            <span className="font-mono text-secondary">{t.slug}</span>
            <span className="text-muted">·</span>
            <Link to="/tasks/$task/history" params={{ task: t.slug }} className="text-secondary hover:underline">
              Revision {t.revision}
            </Link>
            {!t.enabled && <Badge>Disabled</Badge>}
          </span>
        }
        description={t.spec.description}
        actions={
          <>
            {canSeeRuns && (
              <Button asChild>
                <Link to="/runs" search={{ task: t.slug }}>
                  <ListVideo aria-hidden="true" /> Runs
                </Link>
              </Button>
            )}
            {/* With both, phones show their icons only, so the header fits. */}
            {memory && (
              <Button asChild>
                <Link to="/tasks/$task/memory" params={{ task: t.slug }} search={{}}>
                  <Archive aria-hidden="true" /> <span className="max-sm:sr-only">Memory</span>
                </Link>
              </Button>
            )}
            <Button asChild>
              <Link to="/tasks/$task/history" params={{ task: t.slug }}>
                <History aria-hidden="true" /> <span className={memory ? 'max-sm:sr-only' : undefined}>History</span>
              </Link>
            </Button>
            {canRun && (
              <Button variant="primary" onClick={() => setRunning(true)} disabled={!t.enabled} title={t.enabled ? undefined : 'The task is disabled'}>
                <Play aria-hidden="true" /> Run
              </Button>
            )}
            {canWrite && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button size="icon" aria-label="More actions">
                    <Ellipsis aria-hidden="true" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuItem destructive onSelect={() => setDeleting(true)}>
                    <Trash2 aria-hidden="true" /> Delete task
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </>
        }
      />
      <TaskEditor key={t.id} task={q.data} tab={tab} readOnly={!canWrite} onTab={(next) => void navigate({ search: { tab: next }, replace: true })} />
      {running && <RunTaskDialog task={t} open onOpenChange={setRunning} />}
      {deleting && (
        <ConfirmDialog
          open
          onOpenChange={() => setDeleting(false)}
          tone="danger"
          title={`Delete ${t.spec.name}?`}
          description="Nothing starts it any more. Its runs and their results stay readable, and the slug can be used again."
          confirmLabel="Delete task"
          onConfirm={() => remove.mutateAsync(t.id)}
        />
      )}
    </PageContainer>
  )
}
