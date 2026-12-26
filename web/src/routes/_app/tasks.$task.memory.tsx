import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Archive, Download, ListChecks, RotateCcw, Trash2 } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { CodeBlock } from '@/components/ui/code-block'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { KVList } from '@/components/ui/kv-list'
import { Notice } from '@/components/ui/notice'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { RelativeTime } from '@/components/ui/time'
import { KINDS, defaultFile, firstSave, kindLabel, orderFiles, origin, pickVersion, shownKinds, stateDownloadURL, stateFilePath, type Kind } from '@/features/tasks/state'
import { ApiError, api, errorMessage, requestRaw } from '@/lib/api/client'
import { taskQuery, taskStateFilesQuery, taskStateQuery } from '@/lib/api/queries'
import type { StateFile, StateKind, StateVersion, Task } from '@/lib/api/types'
import { formatBytes, formatCount, formatDateTime } from '@/lib/format'
import { useAppMutation } from '@/lib/mutation'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'

type Search = { kind?: Kind; version?: number; file?: string }

export const Route = createFileRoute('/_app/tasks/$task/memory')({
  beforeLoad: requirePermission('runs:read'),
  validateSearch: (s: Record<string, unknown>): Search => {
    const version = Number(s.version)
    return {
      kind: s.kind === 'memory' || s.kind === 'storage' ? s.kind : undefined,
      version: Number.isInteger(version) && version > 0 ? version : undefined,
      file: typeof s.file === 'string' && s.file ? s.file : undefined,
    }
  },
  component: MemoryPage,
})

function MemoryPage() {
  const { task: key } = Route.useParams()
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const task = useQuery(taskQuery(key))
  const state = useQuery(taskStateQuery(key))
  const name = task.data?.data.spec.name
  const kinds = state.data ? shownKinds(state.data) : []
  const kind = kinds.find((k) => k.kind === search.kind) ?? kinds[0]
  const error = state.error ?? task.error

  return (
    <PageContainer wide>
      <PageHeader
        icon={ListChecks}
        title={name ? `Memory and storage of ${name}` : 'Memory and storage'}
        back={{ to: '/tasks/$task', label: name ?? 'Task' }}
        description="What runs of this task keep for the next run. The next run starts from the newest version; the newest 10 are kept."
      />
      {error ? (
        error instanceof ApiError && error.status === 404 ? (
          <ErrorState title={`There is no task “${key}”`} />
        ) : (
          <ErrorState title="What the task keeps could not be loaded" error={error} onRetry={() => void Promise.all([state.refetch(), task.refetch()])} />
        )
      ) : !state.data || !task.data ? (
        <Skeleton className="h-64" />
      ) : !kind ? (
        <Nothing task={task.data.data} />
      ) : (
        <Tabs value={kind.kind} onValueChange={(k) => void navigate({ search: { kind: k as Kind }, replace: true })}>
          {kinds.length > 1 && (
            <TabsList aria-label="What the task keeps" className="mb-4">
              {kinds.map((k) => (
                <TabsTrigger key={k.kind} value={k.kind}>
                  {kindLabel(k.kind)}
                  {!k.enabled && <span className="text-meta font-normal text-muted">(not used)</span>}
                </TabsTrigger>
              ))}
            </TabsList>
          )}
          {kinds.map((k) => (
            <TabsContent key={k.kind} value={k.kind}>
              <KindView task={task.data.data} kind={k} version={search.version} file={search.file} single={kinds.length === 1} />
            </TabsContent>
          ))}
        </Tabs>
      )}
    </PageContainer>
  )
}

/** Nothing is the page of a task that keeps nothing and has no versions left. */
function Nothing({ task }: { task: Task }) {
  const canWrite = useCan('tasks:write')
  return (
    <EmptyState
      icon={Archive}
      title="This task keeps nothing between runs."
      description="Each run starts with empty memory and storage. Turn on memory or storage under Advanced in the task’s settings to keep them."
      action={
        canWrite && (
          <Button asChild>
            <Link to="/tasks/$task" params={{ task: task.slug }} search={{ tab: 'advanced' }}>
              Open the settings
            </Link>
          </Button>
        )
      }
    />
  )
}

function KindView({ task, kind, version, file, single }: { task: Task; kind: StateKind; version?: number; file?: string; single: boolean }) {
  const navigate = Route.useNavigate()
  const canWrite = useCan('tasks:write')
  const [restoring, setRestoring] = React.useState<number>()
  const [clearing, setClearing] = React.useState(false)
  const about = KINDS.find((k) => k.kind === kind.kind)!
  const label = about.label.toLowerCase()
  const versions = kind.versions ?? []
  const shown = pickVersion(kind, version)
  const headingId = React.useId()

  const restore = useAppMutation({
    mutationFn: (n: number) => api.post('/tasks/{task}/state/{kind}/versions/{version}/restore', { path: { task: task.slug, kind: kind.kind, version: n } }),
    invalidate: [['tasks', 'state', task.slug]],
    success: (v, n) => `Version ${n} of the ${label} is restored as version ${v.version}.`,
    onSuccess: (v) => void navigate({ search: { kind: kind.kind, version: v.version }, replace: true }),
  })
  const clear = useAppMutation({
    mutationFn: () => api.delete('/tasks/{task}/state/{kind}', { path: { task: task.slug, kind: kind.kind } }),
    invalidate: [['tasks', 'state', task.slug]],
    success: () => `The ${label} of ${task.spec.name} was cleared.`,
    onSuccess: () => void navigate({ search: { kind: kind.kind }, replace: true }),
  })

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id={headingId} className={cn('flex items-center gap-2 text-[15px] font-semibold text-primary', !single && 'sr-only')}>
            {about.label}
          </h2>
          <p className="max-w-prose text-[13px] leading-5 text-secondary">
            <code className="font-mono text-[12.5px]">{about.dir}</code> · {about.about}
          </p>
        </div>
        {canWrite && versions.length > 0 && (
          <Button variant="danger" size="sm" onClick={() => setClearing(true)}>
            <Trash2 aria-hidden="true" /> Clear {label}
          </Button>
        )}
      </div>
      {!kind.enabled && (
        <Notice tone="warning">
          The task does not keep its {label} any more, so these versions are not used: runs start without it. Turn {label} on again under Advanced in the task’s settings and the next run starts
          from the newest.
        </Notice>
      )}
      {!shown ? (
        <Card>
          <EmptyState icon={Archive} title={`No ${label} is saved yet.`} description={firstSave(task.spec.persistence?.save)} className="py-12" />
        </Card>
      ) : (
        <div className="grid gap-6 lg:grid-cols-[18rem_minmax(0,1fr)]">
          <ol aria-label={`Versions of the ${label}`} className="flex flex-col divide-y divide-subtle self-start overflow-hidden rounded-lg border border-subtle bg-surface">
            {versions.map((v) => (
              <li key={v.version} className={cn('flex items-start gap-3 px-3 py-2.5', v.version === shown.version && 'bg-accent-soft')}>
                <button
                  type="button"
                  className="min-w-0 flex-1 text-left"
                  aria-current={v.version === shown.version ? 'true' : undefined}
                  onClick={() => void navigate({ search: { kind: kind.kind, version: v.version }, replace: true })}
                >
                  <span className="flex items-center gap-2 text-[13px] font-medium text-primary">
                    Version {v.version}
                    {v.version === kind.newest && <Badge tone="accent">Newest</Badge>}
                  </span>
                  <span className="block text-meta font-normal text-secondary tabular">
                    {formatCount(v.files)} {v.files === 1 ? 'file' : 'files'} · {formatBytes(v.bytes)}
                  </span>
                  <span className="block truncate text-meta font-normal text-muted">
                    {origin(v).text} · <RelativeTime value={v.created_at} />
                  </span>
                </button>
                {canWrite && v.version !== kind.newest && (
                  <Button size="sm" variant="ghost" onClick={() => setRestoring(v.version)} aria-label={`Restore version ${v.version}`}>
                    <RotateCcw aria-hidden="true" /> Restore
                  </Button>
                )}
              </li>
            ))}
          </ol>
          <VersionView key={shown.version} task={task} kind={kind.kind} v={shown} newest={shown.version === kind.newest} file={file} onRestore={() => setRestoring(shown.version)} />
        </div>
      )}
      {restoring && (
        <ConfirmDialog
          open
          onOpenChange={() => setRestoring(undefined)}
          title={`Restore version ${restoring} of the ${label}?`}
          description={`A copy of it becomes version ${kind.newest + 1}, the newest, and the next run starts from it. A run that is going now keeps nothing. The other versions stay.`}
          confirmLabel="Restore"
          onConfirm={() => restore.mutateAsync(restoring)}
        />
      )}
      {clearing && (
        <ConfirmDialog
          open
          onOpenChange={setClearing}
          tone="danger"
          title={`Clear the ${label} of ${task.spec.name}?`}
          description={`${versions.length === 1 ? 'Its saved version is' : `All ${versions.length} saved versions are`} removed for good, and the next run starts with empty ${label}. A run that is going now keeps nothing.`}
          confirmLabel={`Clear ${label}`}
          onConfirm={() => clear.mutateAsync()}
        />
      )}
    </section>
  )
}

function VersionView({ task, kind, v, newest, file, onRestore }: { task: Task; kind: Kind; v: StateVersion; newest: boolean; file?: string; onRestore: () => void }) {
  const canSee = useCan('runs:sensitive')
  const canWrite = useCan('tasks:write')
  const from = origin(v)
  const headingId = React.useId()
  return (
    <section aria-labelledby={headingId} className="flex min-w-0 flex-col gap-4">
      <Card className="p-4">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <h3 id={headingId} className="text-[13px] font-semibold text-primary">
            Version {v.version}
          </h3>
          <div className="flex flex-wrap gap-2">
            {canWrite && !newest && (
              <Button size="sm" onClick={onRestore}>
                <RotateCcw aria-hidden="true" /> Restore this version
              </Button>
            )}
            {canSee && (
              <Button asChild size="sm">
                <a href={stateDownloadURL(task.slug, kind, v.version)} download>
                  <Download aria-hidden="true" /> Download
                </a>
              </Button>
            )}
          </div>
        </div>
        <KVList
          labelWidth="6rem"
          items={[
            {
              label: 'Saved',
              value: (
                <>
                  {formatDateTime(v.created_at)} · <RelativeTime value={v.created_at} />
                </>
              ),
            },
            {
              label: 'From',
              value: from.run ? (
                <Link to="/tasks/$task/runs/$number" params={{ task: task.slug, number: String(from.run) }} search={{}} className="text-accent-fg hover:underline">
                  {from.text}
                </Link>
              ) : (
                from.text
              ),
            },
            { label: 'Files', value: `${formatCount(v.files)} · ${formatBytes(v.bytes)} unpacked` },
            { label: 'Archive', value: `${formatBytes(v.size)} · ${v.format}` },
            { label: 'SHA-256', value: v.sha256, mono: true },
          ]}
        />
      </Card>
      {canSee ? (
        <Files task={task} kind={kind} version={v.version} file={file} />
      ) : (
        <Notice>The contents were written by runs and can hold anything they read; your role cannot open them. You can see the versions, but not their files.</Notice>
      )}
    </section>
  )
}

function Files({ task, kind, version, file }: { task: Task; kind: Kind; version: number; file?: string }) {
  const navigate = Route.useNavigate()
  const q = useQuery(taskStateFilesQuery(task.slug, kind, version))
  const files = React.useMemo(() => (q.data ? orderFiles(kind, q.data) : undefined), [kind, q.data])
  const open = file && files?.some((f) => f.path === file) ? file : files && defaultFile(kind, files)
  const columns = React.useMemo<Column<StateFile>[]>(
    () => [
      {
        id: 'path',
        fluid: true,
        header: 'File',
        cell: (f) => (
          <button
            type="button"
            className="max-w-full truncate rounded-xs text-left font-mono text-[12.5px] text-primary hover:underline"
            aria-current={f.path === open ? 'true' : undefined}
            onClick={() => void navigate({ search: { kind, version, file: f.path }, replace: true })}
          >
            {f.path}
          </button>
        ),
      },
      { id: 'size', header: 'Size', width: '7rem', align: 'right', className: 'tabular text-secondary', cell: (f) => formatBytes(f.size) },
    ],
    [kind, version, open, navigate],
  )
  if (q.isError) return <ErrorState title="The files could not be listed" error={q.error} onRetry={() => void q.refetch()} className="py-8" />
  return (
    <>
      <DataTable
        label={`Files of version ${version}`}
        columns={columns}
        rows={files}
        rowId={(f) => f.path}
        selectedId={open}
        virtualHeight={files && files.length > 50 ? '24rem' : undefined}
        empty={<p className="px-3 py-4 text-[13px] text-muted">This version holds no files.</p>}
      />
      {open && <FileView key={open} task={task} kind={kind} version={version} path={open} />}
    </>
  )
}

/**
 * FileView shows one file as plain text: the contents were written by a run,
 * so they are never rendered as Markdown or HTML.
 */
function FileView({ task, kind, version, path }: { task: Task; kind: Kind; version: number; path: string }) {
  const q = useQuery({
    queryKey: ['task-state-file', task.slug, kind, version, path],
    queryFn: async ({ signal }) => (await requestRaw(stateFilePath(task.slug, kind, version, path), { signal })).text(),
    staleTime: Infinity,
  })
  if (q.isPending) return <Skeleton className="h-32" />
  if (q.isError)
    return (
      <Notice tone="warning" className="flex flex-wrap items-center justify-between gap-3">
        <span>{errorMessage(q.error)}</span>
        <Button asChild size="sm">
          <a href={stateDownloadURL(task.slug, kind, version)} download>
            <Download aria-hidden="true" /> Download version {version}
          </a>
        </Button>
      </Notice>
    )
  return q.data ? <CodeBlock caption={path} code={q.data} /> : <p className="text-[13px] text-muted">{path} is empty.</p>
}
