import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Ban, Download, Ellipsis, FileDiff, Play, Save, RotateCcw, SquarePen } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { CodeBlock } from '@/components/ui/code-block'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type Column } from '@/components/ui/data-table'
import { DiffView } from '@/components/ui/diff-view'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { KVList } from '@/components/ui/kv-list'
import { Markdown } from '@/components/ui/markdown'
import { Notice } from '@/components/ui/notice'
import { RunStatus, isActive } from '@/components/ui/run-status'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Duration, RelativeTime } from '@/components/ui/time'
import { ExecutionFeed } from '@/features/runs/ExecutionFeed'
import { buildFeed, type Feed } from '@/features/runs/feed'
import { RunResult, contentURL } from '@/features/runs/RunResult'
import { triggerLabel, runLabel } from '@/features/runs/labels'
import { useRunEvents } from '@/features/runs/useRunEvents'
import { ApiError, api, errorMessage } from '@/lib/api/client'
import { runQuery } from '@/lib/api/queries'
import type { RunArtifact, RunAttempt, RunDetail } from '@/lib/api/types'
import { formatBytes, formatDateTime, formatMoney, formatTokens } from '@/lib/format'
import { modelLabel } from '@/lib/models'
import { useAppMutation } from '@/lib/mutation'
import { useIsMobile } from '@/lib/platform'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'
import { Segmented } from '@/components/ui/segmented'
import { TerminalView } from '@/features/terminal/TerminalView'

const TABS = [
  { id: 'execution', label: 'Execution' },
  { id: 'activity', label: 'Activity' },
  { id: 'files', label: 'File Changes' },
  { id: 'container', label: 'Container' },
  { id: 'logs', label: 'Raw Logs' },
  { id: 'configuration', label: 'Configuration' },
] as const
type Tab = (typeof TABS)[number]['id']

export const Route = createFileRoute('/_app/tasks/$task/runs/$number')({
  beforeLoad: requirePermission('runs:read'),
  validateSearch: (s: Record<string, unknown>): { tab?: Tab } => (TABS.some((t) => t.id === s.tab) && s.tab !== 'execution' ? { tab: s.tab as Tab } : {}),
  component: RunPage,
})

function RunPage() {
  const { task, number } = Route.useParams()
  const n = Number(number)
  const q = useQuery({ ...runQuery(task, n), enabled: Number.isInteger(n) && n > 0 })
  if (q.isError || !Number.isInteger(n) || n < 1) {
    const missing = !q.isError || (q.error instanceof ApiError && q.error.status === 404)
    return (
      <PageContainer>
        <PageHeader icon={Play} title={missing ? 'No such run' : 'Run'} back={{ to: '/runs', label: 'Runs' }} />
        <ErrorState title={missing ? `There is no run ${task}/${number}` : 'The run could not be loaded'} error={missing ? undefined : q.error} onRetry={missing ? undefined : () => void q.refetch()} />
      </PageContainer>
    )
  }
  if (q.isPending)
    return (
      <PageContainer wide>
        <Skeleton className="mt-6 h-8 w-64 md:mt-9" />
        <Skeleton className="mt-6 h-24" />
        <Skeleton className="mt-6 h-96" />
      </PageContainer>
    )
  return <Run run={q.data} />
}

function Run({ run }: { run: RunDetail }) {
  const { tab = 'execution' } = Route.useSearch()
  const navigate = Route.useNavigate()
  const { events, state } = useRunEvents(run.id)
  const feed = React.useMemo(() => buildFeed(events), [events])
  const active = isActive(run.state)
  const results = (run.artifacts ?? []).filter((a) => a.category === 'result')

  return (
    <PageContainer wide>
      <RunHeader run={run} />
      <Summary run={run} />
      <Outcome run={run} />
      {results.length > 0 && (
        <div className="mt-6">
          <RunResult runId={run.id} files={results} />
        </div>
      )}
      <Tabs value={tab} onValueChange={(v) => void navigate({ search: v === 'execution' ? {} : { tab: v as Tab }, replace: true })} className="mt-6">
        <TabsList aria-label="Run details" className="max-w-full overflow-x-auto">
          {TABS.map((t) => (
            <TabsTrigger key={t.id} value={t.id}>
              {t.label}
              {t.id === 'files' && feed.files.length > 0 && <span className="ml-1 text-meta text-muted tabular">{feed.files.length}</span>}
            </TabsTrigger>
          ))}
        </TabsList>
        <TabsContent value="execution" className="pt-4">
          {run.logs_removed && <Notice className="mb-3">This run's events were removed when their retention ended. Its outcome, costs and results stay as long as they are kept.</Notice>}
          <ExecutionFeed items={feed.items} live={active && state !== 'done'} />
          {state === 'retrying' && <Notice className="mt-3">The live connection was interrupted; reconnecting…</Notice>}
        </TabsContent>
        <TabsContent value="activity" className="pt-4">
          <Activity run={run} />
        </TabsContent>
        <TabsContent value="files" className="pt-4">
          <FileChanges feed={feed} />
        </TabsContent>
        <TabsContent value="container" className="pt-4">
          <Container run={run} />
        </TabsContent>
        <TabsContent value="logs" className="pt-4">
          <RawLogs run={run} />
        </TabsContent>
        <TabsContent value="configuration" className="pt-4">
          <Configuration run={run} />
        </TabsContent>
      </Tabs>
    </PageContainer>
  )
}

function RunHeader({ run }: { run: RunDetail }) {
  const navigate = Route.useNavigate()
  const canCancel = useCan('runs:cancel')
  const canRun = useCan('tasks:run')
  const canWrite = useCan('tasks:write')
  // A one-off run chooses its own prompt, image and tools, so starting it again takes what writing a task takes.
  const canRunAgain = canRun && (!run.one_off || canWrite)
  const canRead = useCan('tasks:read')
  const [cancelling, setCancelling] = React.useState(false)
  const cancel = useAppMutation({
    mutationFn: () => api.post('/runs/{run}/cancel', { path: { run: run.id } }),
    invalidate: [['runs']],
    success: (r) => (r.state === 'cancelled' ? `${runLabel(r)} was cancelled.` : `${runLabel(r)} is being stopped.`),
  })
  const rerun = useAppMutation({
    mutationFn: (id: string) => api.post('/runs/{run}/rerun', { path: { run: id } }),
    // Today's policy may refuse a definition that a run keeps: the page says why, and keeps saying it.
    silentErrors: run.one_off,
    invalidate: [['runs']],
    success: (r) => `${runLabel(r)} was queued.`,
    onSuccess: (r) => void navigate({ to: '/tasks/$task/runs/$number', params: { task: r.task_slug, number: String(r.number) }, search: {} }),
  })
  const active = isActive(run.state)
  const mobile = useIsMobile()
  // What a finished one-off run was started with can be used again, by who may
  // read it and write tasks.
  const reuse = run.one_off && !active && canWrite && canRead
  const others = reuse
    ? [
        canRun && { label: 'Edit and run again', icon: SquarePen, link: { to: '/runs/new', search: { from: run.id } } as const },
        { label: 'Save as a task', icon: Save, link: { to: '/tasks/new', search: { from_run: run.id } } as const },
      ].filter((o) => !!o)
    : []
  return (
    <>
      <PageHeader
        icon={Play}
        title={`${run.task_name} #${run.number}`}
        back={{ to: '/runs', label: 'Runs' }}
        eyebrow={
          <span className="flex flex-wrap items-center gap-2 font-normal">
            <RunStatus state={run.state} />
            {run.one_off ? (
              <span className="text-secondary">One-off run</span>
            ) : (
              <Link to="/tasks/$task" params={{ task: run.task_slug }} search={{}} className="font-mono text-secondary hover:underline">
                {run.task_slug}
              </Link>
            )}
            <span className="text-muted">·</span>
            <span className="text-secondary">{triggerLabel(run.trigger.kind)}</span>
            <span className="text-muted">·</span>
            <span className="text-secondary">
              queued <RelativeTime value={run.created_at} />
            </span>
          </span>
        }
        actions={
          <>
            {active && canCancel && !run.stopping && (
              <Button onClick={() => setCancelling(true)}>
                <Ban aria-hidden="true" /> Cancel
              </Button>
            )}
            {!active && canRunAgain && (
              <Button onClick={() => rerun.mutate(run.id)} disabled={rerun.isPending}>
                <RotateCcw aria-hidden="true" /> Run again
              </Button>
            )}
            {/* Phones have no room for them beside the title: they go in a menu. */}
            {!mobile &&
              others.map(({ label, icon: Icon, link }) => (
                <Button key={label} asChild>
                  <Link {...link}>
                    <Icon aria-hidden="true" /> {label}
                  </Link>
                </Button>
              ))}
            {mobile && others.length > 0 && (
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button size="icon" aria-label="More actions">
                    <Ellipsis aria-hidden="true" />
                  </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  {others.map(({ label, icon: Icon, link }) => (
                    <DropdownMenuItem key={label} onSelect={() => void navigate(link)}>
                      <Icon aria-hidden="true" /> {label}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
            )}
          </>
        }
      />
      {/* The page stays when another run is opened: only say it on the run that was refused. */}
      {run.one_off && rerun.isError && rerun.variables === run.id && <Refusal error={rerun.error} />}
      {cancelling && (
        <ConfirmDialog
          open
          onOpenChange={() => setCancelling(false)}
          tone="danger"
          title={`Cancel ${runLabel(run)}?`}
          description={run.state === 'queued' ? 'It has not started; it ends at once.' : 'The agent stops its container. Files the run has produced so far are kept.'}
          confirmLabel="Cancel run"
          cancelLabel="Keep running"
          onConfirm={() => cancel.mutateAsync()}
        />
      )}
    </>
  )
}

/** Refusal says why a one-off run could not be started again. */
function Refusal({ error }: { error: Error }) {
  const fields = error instanceof ApiError ? error.fields : []
  return (
    <Notice tone="danger" className="mb-4">
      {fields.length === 0 ? (
        errorMessage(error)
      ) : (
        <>
          <p>This run cannot be started again, because what it was started with is no longer allowed:</p>
          <ul className="mt-1 list-disc pl-5">
            {fields.map((f) => (
              <li key={`${f.field} ${f.message}`}>
                {f.message}{' '}
                {f.field && <span className="block text-meta [overflow-wrap:anywhere] opacity-80">Field <span className="font-mono">{f.field}</span></span>}
              </li>
            ))}
          </ul>
        </>
      )}
    </Notice>
  )
}

function Stat({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-meta text-muted">{label}</dt>
      <dd className="truncate text-[15px] font-medium text-primary tabular">{children}</dd>
    </div>
  )
}

function Summary({ run }: { run: RunDetail }) {
  const tokens = run.usage.input + run.usage.output + run.usage.cache_write
  return (
    <Card className="mt-4 px-4 py-3">
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-3 lg:grid-cols-6">
        <Stat label="Duration">{run.started_at ? <Duration start={run.started_at} end={run.finished_at} /> : '—'}</Stat>
        <Stat label="Tokens">
          <span title={`${run.usage.input} in, ${run.usage.output} out, ${run.usage.cache_read} read from cache, ${run.usage.cache_write} written to cache`}>{formatTokens(tokens)}</span>
        </Stat>
        <Stat label="Cost">
          {formatMoney(run.cost)}
          {!run.cost_complete && (
            <span className="ml-1 text-meta font-normal text-muted" title="A model of this run has no price.">
              + ?
            </span>
          )}
        </Stat>
        <Stat label="Turns">{run.turns || '—'}</Stat>
        <Stat label="Model">{modelLabel(run.model ?? run.spec.runtime.model) || 'Default'}</Stat>
        <Stat label="Agent">{run.agent_name || '—'}</Stat>
      </dl>
    </Card>
  )
}

const reasonText: Record<string, string> = {
  skipped: 'Another run of the task was active, and the task skips overlapping runs.',
  replaced: 'A newer run of the task replaced it.',
  cancelled_by_user: 'Someone cancelled it.',
  agent_lost: 'The agent running it stopped answering.',
  retry: 'It failed for a reason outside the task and waits to be tried again.',
  no_agent: 'No agent can take it: none is online, enabled and matches the run’s placement.',
}

/** Outcome says why a run is waiting, stopping or how it ended. */
function Outcome({ run }: { run: RunDetail }) {
  if (run.stopping) return <Notice className="mt-4">Stopping: the run will end as {run.stopping.replace('_', ' ')}.</Notice>
  const text = run.message || (run.reason ? reasonText[run.reason] : undefined)
  if (!text) return null
  const tone = run.state === 'failed' || run.state === 'lost' ? 'danger' : run.state === 'timed_out' || run.state === 'budget_exceeded' || run.state === 'queued' ? 'warning' : 'neutral'
  return (
    <Notice tone={tone} className="mt-4">
      {text}
      {run.reason && !reasonText[run.reason] && <span className="ml-2 font-mono text-meta opacity-80">{run.reason}</span>}
    </Notice>
  )
}

function Activity({ run }: { run: RunDetail }) {
  const columns: Column<RunAttempt>[] = [
    { id: 'n', header: 'Attempt', width: '5rem', className: 'tabular', cell: (a) => `#${a.number}` },
    { id: 'agent', header: 'Agent', fluid: true, cell: (a) => a.agent_name },
    { id: 'state', header: 'State', width: '10rem', cell: (a) => <RunStatus state={a.outcome || a.state} /> },
    { id: 'assigned', header: 'Assigned', width: '11rem', from: 'md', className: 'whitespace-nowrap text-secondary', cell: (a) => formatDateTime(a.assigned_at) },
    { id: 'time', header: 'Ran for', width: '7rem', from: 'sm', className: 'text-secondary', cell: (a) => (a.started_at ? <Duration start={a.started_at} end={a.finished_at} /> : '—') },
    { id: 'message', header: 'Note', fluid: true, from: 'lg', className: 'text-secondary', cell: (a) => a.message || a.reason || '' },
  ]
  return (
    <div className="flex flex-col gap-4">
      <KVList
        items={[
          { label: 'Queued', value: formatDateTime(run.created_at) },
          run.started_at && { label: 'Started', value: formatDateTime(run.started_at) },
          run.finished_at && { label: 'Finished', value: formatDateTime(run.finished_at) },
          { label: 'Started by', value: run.created_by ? `${triggerLabel(run.trigger.kind)} · ${run.created_by}` : triggerLabel(run.trigger.kind) },
          !run.one_off && { label: 'Revision', value: `Revision ${run.revision}` },
          run.rerun_of && { label: 'Run again from', value: <span className="font-mono">{run.rerun_of}</span> },
          { label: 'Tool calls to MCP servers', value: String(run.mcp_calls) },
        ]}
      />
      {(run.attempts ?? []).length === 0 ? (
        <p className="text-[13px] text-muted">No agent has taken the run yet.</p>
      ) : (
        <DataTable label="Attempts" columns={columns} rows={run.attempts ?? []} rowId={(a) => a.id} rowHeight={44} />
      )}
    </div>
  )
}

function FileChanges({ feed }: { feed: Feed }) {
  if (feed.files.length === 0) return <EmptyState icon={FileDiff} title="No file changes" description="Files the agent creates or edits with its tools are shown here." />
  return (
    <div className="flex flex-col gap-4">
      {feed.files.map((f) => (
        <section key={f.path} aria-label={f.path} className="overflow-hidden rounded-md border border-default">
          <h3 className="flex items-center gap-2 border-b border-subtle bg-surface px-3 py-1.5 text-[13px]">
            <span className="min-w-0 flex-1 truncate font-mono text-primary">{f.path}</span>
            {f.created && <span className="text-meta text-muted">new</span>}
            <span className="text-meta text-success-fg tabular">+{f.added}</span>
            <span className="text-meta text-danger-fg tabular">−{f.removed}</span>
          </h3>
          {f.changes.map((c) =>
            c.change.hunks?.length ? <DiffView key={c.seq} hunks={c.change.hunks} label={`Change to ${f.path}`} className="rounded-none border-0" /> : null,
          )}
          {f.changes.some((c) => c.change.cut) && <p className="px-3 py-2 text-meta text-muted">Some changes were too large to show.</p>}
        </section>
      ))}
    </div>
  )
}

/** environment is what the agent reported about where an attempt ran. */
interface Environment {
  image?: { ref?: string; id?: string; digest?: string; size?: number }
  container?: string
  host?: { docker_engine?: string; os?: string; arch?: string; cpu_millis?: number; memory_mb?: number }
  agent_version?: string
  /** The Claude Code the agent lent the attempt; absent when it ran the image's. */
  claude_code?: { version?: string; requested?: string; note?: string }
}

/** The screen of the run's container: live while an attempt runs, a replay afterwards. */
function RunScreen({ run }: { run: RunDetail }) {
  const attempts = run.attempts ?? []
  const latest = attempts.at(-1)?.number ?? 0
  const [picked, setPicked] = React.useState(0)
  const attempt = picked || latest
  const canSee = useCan('runs:sensitive')
  const live = attempt === latest && isActive(run.state)
  return (
    <section className="mb-4" aria-labelledby="run-screen">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 id="run-screen" className="text-[13px] font-semibold text-primary">
          Screen
        </h3>
        {attempts.length > 1 && (
          <Segmented
            size="sm"
            label="Attempt"
            value={String(attempt)}
            onValueChange={(v) => setPicked(Number(v))}
            options={attempts.map((a) => ({ value: String(a.number), label: `Attempt #${a.number}` }))}
          />
        )}
      </div>
      {run.logs_removed ? (
        <p className="text-[13px] text-muted">The screen recording was removed when the run's log retention ended.</p>
      ) : !canSee ? (
        <Notice>The container's screen can show inputs and secrets the agent read; it needs the permission to see full run logs.</Notice>
      ) : attempt === 0 ? (
        <p className="text-[13px] text-muted">The screen appears once an agent starts the run.</p>
      ) : (
        <TerminalView runId={run.id} attempt={attempt} live={live} />
      )}
    </section>
  )
}

function Container({ run }: { run: RunDetail }) {
  const c = run.spec.container
  const last = (run.attempts ?? []).at(-1)
  const env = (last?.environment ?? {}) as Environment
  return (
    <>
    <RunScreen run={run} />
    <div className="grid gap-4 lg:grid-cols-2">
      <Card className="p-4">
        <h3 className="mb-3 text-[13px] font-semibold text-primary">Requested</h3>
        <KVList
          items={[
            { label: 'Image', value: <span className="font-mono break-all">{c.image}</span> },
            { label: 'CPU', value: c.cpu_millis ? `${c.cpu_millis / 1000} cores` : 'Default' },
            { label: 'Memory', value: c.memory_mb ? formatBytes(c.memory_mb * 1024 * 1024) : 'Default' },
            { label: 'Disk', value: c.disk_mb ? formatBytes(c.disk_mb * 1024 * 1024) : 'Default' },
            { label: 'Processes', value: c.pids ? String(c.pids) : 'Default' },
            { label: 'Network', value: networkText(c.network?.policy, c.network?.hosts) },
          ]}
        />
      </Card>
      <Card className="p-4">
        <h3 className="mb-3 text-[13px] font-semibold text-primary">{last ? `Attempt #${last.number}` : 'Not started'}</h3>
        {last ? (
          <KVList
            items={[
              { label: 'Agent', value: `${last.agent_name}${env.agent_version ? ` · ${env.agent_version}` : ''}` },
              env.host?.os && {
                label: 'Host',
                value: [`${env.host.os}/${env.host.arch}`, env.host.cpu_millis && `${env.host.cpu_millis / 1000} CPUs`, env.host.memory_mb && formatBytes(env.host.memory_mb * 1024 * 1024)].filter(Boolean).join(' · '),
              },
              env.host?.docker_engine && { label: 'Docker', value: env.host.docker_engine },
              env.image?.id && { label: 'Image ID', value: <span className="font-mono break-all">{env.image.digest || env.image.id}</span> },
              env.container && { label: 'Container', value: <span className="font-mono">{env.container.slice(0, 12)}</span> },
              (env.claude_code?.version || env.container) && {
                label: 'Claude Code',
                value: env.claude_code?.version ? (
                  <span>
                    {env.claude_code.version}
                    <span className="text-muted"> · from the agent ({env.claude_code.requested})</span>
                    {env.claude_code.note && <span className="block text-meta text-muted">{env.claude_code.note}</span>}
                  </span>
                ) : (
                  'The image’s'
                ),
              },
            ]}
          />
        ) : (
          <p className="text-[13px] text-muted">No agent has taken the run yet.</p>
        )}
      </Card>
    </div>
    </>
  )
}

function networkText(policy?: string, hosts?: string[] | null): string {
  if (policy === 'full') return 'Full internet access'
  if (policy === 'allowlist') return hosts?.length ? `Only ${hosts.join(', ')}` : 'Only the model provider'
  return 'Only Foreman’s gateways'
}

function RawLogs({ run }: { run: RunDetail }) {
  const canSee = useCan('runs:sensitive')
  const logs = (run.artifacts ?? []).filter((a) => a.category === 'log')
  const columns: Column<RunArtifact>[] = [
    {
      id: 'name',
      fluid: true,
      header: 'File',
      cell: (a) =>
        a.expired ? (
          <span className="font-mono text-muted">{a.name}</span>
        ) : (
          <a href={contentURL(run.id, a)} target="_blank" rel="noreferrer" className="font-mono text-primary hover:underline">
            {a.name}
          </a>
        ),
    },
    { id: 'size', header: 'Size', width: '7rem', align: 'right', className: 'tabular text-secondary', cell: (a) => formatBytes(a.size) },
    {
      id: 'get',
      header: 'Download',
      width: '3rem',
      cell: (a) =>
        !a.expired && (
          <Button asChild size="icon-sm" variant="ghost">
            <a href={contentURL(run.id, a, true)} aria-label={`Download ${a.name}`}>
              <Download aria-hidden="true" />
            </a>
          </Button>
        ),
    },
  ]
  return (
    <div className="flex flex-col gap-3">
      <p className="text-[13px] text-secondary">
        The complete transcript and terminal recording of each attempt, as the runtime wrote them. They are uploaded when an attempt ends.
      </p>
      {run.logs_removed ? (
        <p className="text-[13px] text-muted">The screen recording was removed when the run's log retention ended.</p>
      ) : !canSee ? (
        <Notice>Raw logs may contain what tools read; your role cannot open them.</Notice>
      ) : logs.length === 0 ? (
        <p className="text-[13px] text-muted">{isActive(run.state) ? 'Logs arrive when the attempt ends.' : 'This run has no logs.'}</p>
      ) : (
        <DataTable label="Logs" columns={columns} rows={logs} rowId={(a) => a.id} rowHeight={40} />
      )}
    </div>
  )
}

function Configuration({ run }: { run: RunDetail }) {
  const s = run.spec
  return (
    <div className="flex flex-col gap-6">
      <p className="text-[13px] text-secondary">
        {run.one_off ? (
          'What the run was given. It was started without a task.'
        ) : (
          <>
            What the run was given, from{' '}
            <Link to="/tasks/$task/history" params={{ task: run.task_slug }} search={{}} className="text-primary underline underline-offset-2">
              revision {run.revision}
            </Link>{' '}
            of the task.
          </>
        )}{' '}
        Secrets are never part of it.
      </p>
      <section aria-labelledby="cfg-prompt">
        <h3 id="cfg-prompt" className="mb-2 text-[13px] font-semibold text-primary">
          Prompt
        </h3>
        <Card className="px-4 py-3">
          <Markdown source={s.prompt} />
        </Card>
      </section>
      <CodeBlock caption="Input" code={JSON.stringify(s.input ?? {}, null, 2)} />
      <details>
        <summary className="cursor-pointer text-[13px] font-semibold text-primary">System instructions</summary>
        <Card className="mt-2 px-4 py-3">
          <Markdown source={s.harness} />
        </Card>
      </details>
      <CodeBlock caption="Run settings" code={JSON.stringify({ runtime: s.runtime, tools: s.tools, result: s.result, limits: s.limits, container: s.container, persistence: s.persistence }, null, 2)} />
      <CodeBlock caption="Scheduling" code={JSON.stringify(run.policy, null, 2)} />
    </div>
  )
}
