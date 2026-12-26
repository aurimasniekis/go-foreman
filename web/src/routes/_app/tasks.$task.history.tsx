import * as React from 'react'
import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { ListChecks, RotateCcw } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DiffView } from '@/components/ui/diff-view'
import { ErrorState, Skeleton } from '@/components/ui/feedback'
import { NativeSelect } from '@/components/ui/input'
import { RelativeTime } from '@/components/ui/time'
import { api } from '@/lib/api/client'
import { taskQuery, taskRevisionQuery, taskRevisionsQuery } from '@/lib/api/queries'
import { formatDateTime } from '@/lib/format'
import { lineDiff } from '@/lib/line-diff'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'

type Search = { from?: number; to?: number }

export const Route = createFileRoute('/_app/tasks/$task/history')({
  beforeLoad: requirePermission('tasks:read'),
  validateSearch: (s: Record<string, unknown>): Search => {
    const n = (v: unknown) => (Number.isInteger(Number(v)) && Number(v) > 0 ? Number(v) : undefined)
    return { from: n(s.from), to: n(s.to) }
  },
  component: History,
})

function History() {
  const { task: key } = Route.useParams()
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const task = useQuery(taskQuery(key))
  const revs = useQuery(taskRevisionsQuery(key))
  const canWrite = useCan('tasks:write')
  const [restoring, setRestoring] = React.useState<number>()

  const latest = task.data?.data.revision ?? revs.data?.[0]?.revision ?? 0
  const to = search.to ?? latest
  const from = search.from ?? Math.max(1, to - 1)
  const restore = useAppMutation({
    mutationFn: (n: number) => api.post('/tasks/{task}/revisions/{revision}/restore', { path: { task: key, revision: n }, ifMatch: task.data!.etag }),
    invalidate: [['tasks']],
    success: (t, n) => `Revision ${n} is restored as revision ${t.revision}.`,
    onSuccess: (t) => void navigate({ search: { from: t.revision - 1, to: t.revision } }),
  })

  return (
    <PageContainer wide>
      <PageHeader icon={ListChecks} title={task.data ? `History of ${task.data.data.spec.name}` : 'History'} back={{ to: '/tasks/$task', label: task.data?.data.spec.name ?? 'Task' }} description="Every saved change is a revision. Runs keep the revision they started with." />
      {revs.isError ? (
        <ErrorState title="The history could not be loaded" error={revs.error} onRetry={() => void revs.refetch()} />
      ) : !revs.data ? (
        <Skeleton className="h-64" />
      ) : (
        <div className="grid gap-6 lg:grid-cols-[18rem_minmax(0,1fr)]">
          <ol aria-label="Revisions" className="flex flex-col divide-y divide-subtle self-start overflow-hidden rounded-lg border border-subtle bg-surface">
            {revs.data.map((r) => (
              <li key={r.revision} className={cn('flex items-start gap-3 px-3 py-2.5', r.revision === to && 'bg-accent-soft')}>
                <button type="button" className="min-w-0 flex-1 text-left" onClick={() => void navigate({ search: { from: Math.max(1, r.revision - 1), to: r.revision }, replace: true })} aria-current={r.revision === to ? 'true' : undefined}>
                  <span className="flex items-center gap-2 text-[13px] font-medium text-primary">
                    Revision {r.revision}
                    {r.revision === latest && <Badge tone="accent">Current</Badge>}
                  </span>
                  {r.note && <span className="block truncate text-[13px] text-secondary">{r.note}</span>}
                  <span className="block text-meta font-normal text-muted">
                    {r.created_by} · <RelativeTime value={r.created_at} />
                  </span>
                </button>
                {canWrite && r.revision !== latest && (
                  <Button size="sm" variant="ghost" onClick={() => setRestoring(r.revision)} aria-label={`Restore revision ${r.revision}`}>
                    <RotateCcw aria-hidden="true" /> Restore
                  </Button>
                )}
              </li>
            ))}
          </ol>
          {latest > 1 ? (
            <Compare taskKey={key} from={from} to={to} latest={latest} onChange={(f, t) => void navigate({ search: { from: f, to: t }, replace: true })} />
          ) : (
            <p className="text-[13px] text-muted">There is only one revision so far.</p>
          )}
        </div>
      )}
      {restoring && (
        <ConfirmDialog
          open
          onOpenChange={() => setRestoring(undefined)}
          title={`Restore revision ${restoring}?`}
          description={`Its configuration becomes revision ${latest + 1}. Nothing is lost: the current revision stays in the history.`}
          confirmLabel="Restore"
          onConfirm={() => restore.mutateAsync(restoring)}
        />
      )}
    </PageContainer>
  )
}

function Compare({ taskKey, from, to, latest, onChange }: { taskKey: string; from: number; to: number; latest: number; onChange: (from: number, to: number) => void }) {
  const a = useQuery(taskRevisionQuery(taskKey, from))
  const b = useQuery(taskRevisionQuery(taskKey, to))
  const hunks = React.useMemo(() => (a.data && b.data ? lineDiff(JSON.stringify(a.data.spec, null, 2), JSON.stringify(b.data.spec, null, 2)) : undefined), [a.data, b.data])
  const numbers = Array.from({ length: latest }, (_, i) => latest - i)
  return (
    <section aria-label="Changes between revisions" className="min-w-0">
      <div className="mb-3 flex flex-wrap items-center gap-2 text-[13px] text-secondary">
        <span>Changes from</span>
        <NativeSelect aria-label="Older revision" value={from} onChange={(e) => onChange(Number(e.target.value), to)} className="w-36">
          {numbers.map((n) => (
            <option key={n} value={n}>
              Revision {n}
            </option>
          ))}
        </NativeSelect>
        <span>to</span>
        <NativeSelect aria-label="Newer revision" value={to} onChange={(e) => onChange(from, Number(e.target.value))} className="w-36">
          {numbers.map((n) => (
            <option key={n} value={n}>
              Revision {n}
            </option>
          ))}
        </NativeSelect>
        {b.data && <span className="text-muted">saved {formatDateTime(b.data.created_at)}</span>}
      </div>
      <div className="overflow-hidden rounded-lg border border-subtle bg-surface">
        {a.isError || b.isError ? <ErrorState title="The revisions could not be loaded" error={a.error ?? b.error} className="py-6" /> : hunks ? <DiffView hunks={hunks} label={`Changes from revision ${from} to ${to}`} className="py-1" /> : <Skeleton className="m-3 h-48" />}
      </div>
    </section>
  )
}
