import * as React from 'react'
import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { CalendarClock, CircleCheck, House, KeyRound, Play, Server } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { Badge } from '@/components/ui/badge'
import { Card } from '@/components/ui/card'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { RunStatus } from '@/components/ui/run-status'
import { Duration, RelativeTime } from '@/components/ui/time'
import { DayCharts } from '@/features/home/DayCharts'
import { SetupGuide } from '@/features/home/SetupGuide'
import {
  FAILED_STATES,
  activeCounts,
  buildAttention,
  groupOutcomes,
  plural,
  summarizeAgents,
  summarizeCredentials,
  upcomingStarts,
  type AttentionItem,
} from '@/features/home/home'
import { triggerLabel } from '@/features/runs/labels'
import { atZone, browserZone } from '@/features/triggers/triggers'
import { agentsQuery, allTriggersQuery, credentialsQuery, overviewQuery, recentRunsQuery, tasksQuery } from '@/lib/api/queries'
import type { components } from '@/lib/api/schema.gen'
import type { Agent, Credential, Run } from '@/lib/api/types'
import { formatMoney, formatTokens } from '@/lib/format'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'

export const Route = createFileRoute('/_app/')({ component: Home })

/** How many rows a list on Home shows before it links to the full list. */
const ACTIVE_ROWS = 8
const FAILED_ROWS = 5
const UPCOMING_ROWS = 5

/** useNow is the current time, moved on every minute, for what drops out of a time window. */
function useNow(): number {
  const [now, setNow] = React.useState(() => Date.now())
  React.useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 60_000)
    return () => clearInterval(t)
  }, [])
  return now
}

function Home() {
  const canRuns = useCan('runs:read')
  const canTasks = useCan('tasks:read')
  const canAgents = useCan('agents:read')
  const canCredentials = useCan('credentials:read')
  const tasks = useQuery({ ...tasksQuery, enabled: canTasks })

  let body: React.ReactNode
  if (!canRuns && !canTasks) body = <EmptyState icon={House} title="Nothing to show for your role" description="Runs and tasks appear here for those who may see them. Ask an administrator for access." />
  else if (canTasks && tasks.isPending) body = <Loading />
  else if (canTasks && tasks.data?.length === 0) body = <SetupGuide />
  else body = <Dashboard canRuns={canRuns} canTasks={canTasks} canAgents={canAgents} canCredentials={canCredentials} hasTasks={!canTasks || !!tasks.data?.length} />

  return (
    <PageContainer wide>
      <PageHeader title="Home" description="What runs now, what needs you, and what comes next." />
      {body}
    </PageContainer>
  )
}

function Loading() {
  return (
    <div className="flex flex-col gap-6">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <Skeleton key={i} className="h-[92px] rounded-lg" />
        ))}
      </div>
      <Skeleton className="h-48 rounded-lg" />
    </div>
  )
}

function Dashboard({ canRuns, canTasks, canAgents, canCredentials, hasTasks }: { canRuns: boolean; canTasks: boolean; canAgents: boolean; canCredentials: boolean; hasTasks: boolean }) {
  const now = useNow()
  const zone = React.useMemo(browserZone, [])
  const overview = useQuery({ ...overviewQuery(zone), enabled: canRuns })
  const active = useQuery({ ...recentRunsQuery(['active'], 50), enabled: canRuns })
  const failed = useQuery({ ...recentRunsQuery([...FAILED_STATES], 20), enabled: canRuns })
  const agents = useQuery({ ...agentsQuery, enabled: canAgents })
  const credentials = useQuery({ ...credentialsQuery, enabled: canCredentials })

  const counts = activeCounts(overview.data?.active)
  const attention = buildAttention({
    now,
    failures: failed.data,
    credentials: canCredentials ? credentials.data : undefined,
    agents: canAgents ? agents.data : undefined,
    queued: counts.queued,
    hasTasks,
  })
  const attentionReady = (!canRuns || !!failed.data) && (!canAgents || !!agents.data) && (!canCredentials || !!credentials.data)
  const day = groupOutcomes(overview.data?.day.outcomes)

  return (
    <div className="flex flex-col gap-8 pb-8">
      {canRuns &&
        (overview.isError && !overview.data ? (
          <ErrorState title="The overview could not be loaded" error={overview.error} onRetry={() => void overview.refetch()} className="py-8" />
        ) : (
          <Tiles overview={overview.data} updatedAt={overview.dataUpdatedAt} />
        ))}

      <div className="grid gap-8 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <div className="flex min-w-0 flex-col gap-8">
          <Section title="Needs attention" count={attentionReady && attention.length > 0 ? attention.length : undefined}>
            {attentionReady ? <Attention items={attention} failedToday={day.failed} /> : <Skeleton className="h-16 rounded-lg" />}
          </Section>
          {canRuns && (
            <Section
              title="Active runs"
              count={active.data?.length || undefined}
              action={
                <Link to="/runs" search={{ show: 'active' }} className="rounded-xs text-meta text-accent-fg hover:underline">
                  All active runs
                </Link>
              }
            >
              {active.isError && !active.data ? (
                <ErrorState title="The active runs could not be loaded" error={active.error} onRetry={() => void active.refetch()} className="py-6" />
              ) : (
                <ActiveRuns runs={active.data} />
              )}
            </Section>
          )}
        </div>
        <div className="flex min-w-0 flex-col gap-8">
          {(canAgents || canCredentials) && (
            <Section title="Execution">
              <ExecutionHealth agents={canAgents ? agents.data : undefined} credentials={canCredentials ? credentials.data : undefined} showAgents={canAgents} showCredentials={canCredentials} />
            </Section>
          )}
          {canTasks && (
            <Section title="Next scheduled starts">
              <Upcoming now={now} zone={zone} />
            </Section>
          )}
        </div>
      </div>

      {canRuns && (
        <Section title="Last 14 days" description={`By the day runs ended, in ${zone.replaceAll('_', ' ')} time.`}>
          <Card className="p-4 md:p-5">{overview.data ? <DayCharts days={overview.data.days ?? []} /> : <Skeleton className="h-44" />}</Card>
        </Section>
      )}
    </div>
  )
}

function Section({ title, description, count, action, children }: { title: string; description?: string; count?: number; action?: React.ReactNode; children: React.ReactNode }) {
  const id = React.useId()
  return (
    <section aria-labelledby={id} className="min-w-0">
      <div className="mb-2.5 flex items-end justify-between gap-3">
        <div className="min-w-0">
          <h2 id={id} className="flex items-center gap-2 text-section text-primary">
            {title}
            {count !== undefined && (
              <Badge shape="count" aria-hidden="true">
                {count}
              </Badge>
            )}
          </h2>
          {description && <p className="mt-0.5 text-meta font-normal text-muted">{description}</p>}
        </div>
        {action}
      </div>
      {children}
    </section>
  )
}

// ---- Tiles -----------------------------------------------------------------------

type Overview = components['schemas']['RunsOverview']

function Tiles({ overview, updatedAt }: { overview: Overview | undefined; updatedAt: number }) {
  if (!overview)
    return (
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {[0, 1, 2, 3].map((i) => (
          <Skeleton key={i} className="h-[92px] rounded-lg" />
        ))}
      </div>
    )
  const { queued, busy } = activeCounts(overview.active)
  const day = groupOutcomes(overview.day.outcomes)
  const starting = busy - (overview.active.running ?? 0)
  // The server measured the wait when it answered; it goes on from there.
  const waitingSince = overview.waiting_seconds > 0 ? new Date(updatedAt - overview.waiting_seconds * 1000).toISOString() : undefined
  return (
    <ul aria-label="At a glance" className="grid grid-cols-2 gap-3 lg:grid-cols-4">
      <Tile label="Running" value={busy} to="active">
        {busy === 0 ? 'Nothing is running' : starting > 0 ? `${overview.active.running ?? 0} running, ${starting} starting` : 'On the agents now'}
      </Tile>
      <Tile label="Queued" value={queued} to="active" tone={waitingSince && overview.waiting_seconds >= 300 ? 'warning' : undefined}>
        {waitingSince ? (
          <>
            oldest waiting <Duration start={waitingSince} />
          </>
        ) : queued > 0 ? (
          'Waiting to be tried again'
        ) : (
          'Nothing waits'
        )}
      </Tile>
      <Tile label="Finished · 24 h" value={day.total} to={day.failed > 0 ? 'failed' : 'all'}>
        <span>{day.succeeded} succeeded</span>
        {' · '}
        <span className={cn(day.failed > 0 && 'font-medium text-danger-fg')}>{day.failed} failed</span>
      </Tile>
      <Tile label="Cost · 24 h" value={formatMoney(overview.day.cost)}>
        {formatTokens(overview.day.tokens)} tokens
        {!overview.day.cost_complete && (
          <span title="Some usage was of a model without a price; add it under Model Prices." className="text-warning-fg">
            {' '}
            · partly unpriced
          </span>
        )}
      </Tile>
    </ul>
  )
}

function Tile({ label, value, to, tone, children }: { label: string; value: React.ReactNode; to?: 'active' | 'failed' | 'all'; tone?: 'warning'; children: React.ReactNode }) {
  const inner = (
    <>
      <span className="text-meta text-muted">{label}</span>
      <span className={cn('mt-1 text-[26px] leading-8 font-semibold tracking-tight text-primary tabular', tone === 'warning' && 'text-warning-fg')}>{value}</span>
      <span className="mt-0.5 truncate text-meta font-normal text-secondary">{children}</span>
    </>
  )
  const box = 'flex h-full min-w-0 flex-col rounded-lg border border-subtle bg-surface px-4 py-3'
  return (
    <li className="min-w-0">
      {to ? (
        <Link to="/runs" search={to === 'all' ? {} : { show: to }} className={cn(box, 'transition-colors hover:border-default hover:bg-surface-hover')}>
          {inner}
        </Link>
      ) : (
        <div className={box}>{inner}</div>
      )}
    </li>
  )
}

// ---- Needs attention -------------------------------------------------------------

function Attention({ items, failedToday }: { items: AttentionItem[]; failedToday: number }) {
  if (items.length === 0)
    return (
      <Card className="flex items-center gap-3 px-4 py-3.5">
        <CircleCheck aria-hidden="true" strokeWidth={2} className="size-5 shrink-0 text-success-fg" />
        <p className="text-[13px] leading-5 text-secondary">Nothing needs attention: no run failed in the last 24 hours, and what runs them is working.</p>
      </Card>
    )
  const runs = items.filter((i) => i.kind === 'run')
  const shown = [...items.filter((i) => i.kind !== 'run'), ...runs.slice(0, FAILED_ROWS)]
  const more = Math.max(failedToday, runs.length) - Math.min(runs.length, FAILED_ROWS)
  return (
    <Card>
      <ul aria-label="Needs attention" className="divide-y divide-subtle">
        {shown.map((i) => (
          <li key={i.id} className="flex min-w-0 items-start gap-3 px-4 py-3">
            <AttentionRow item={i} />
          </li>
        ))}
      </ul>
      {more > 0 && (
        <div className="border-t border-subtle px-4 py-2.5">
          <Link to="/runs" search={{ show: 'failed' }} className="rounded-xs text-meta text-accent-fg hover:underline">
            {plural(more, 'more failed run')} in the last 24 hours
          </Link>
        </div>
      )}
    </Card>
  )
}

function AttentionRow({ item }: { item: AttentionItem }) {
  const icon = 'mt-0.5 size-4 shrink-0'
  switch (item.kind) {
    case 'no-agent':
      return (
        <>
          <Server aria-hidden="true" strokeWidth={2} className={cn(icon, 'text-danger-fg')} />
          <Row
            title={item.agents === 0 ? 'No execution agent yet' : 'No execution agent is online'}
            detail={`${item.queued > 0 ? `${plural(item.queued, 'run')} ${item.queued === 1 ? 'waits' : 'wait'}` : 'Runs wait'} until an online, enabled agent takes them.`}
            to="/settings/agents"
            action="Execution agents"
          />
        </>
      )
    case 'no-credential':
      return (
        <>
          <KeyRound aria-hidden="true" strokeWidth={2} className={cn(icon, 'text-danger-fg')} />
          <Row title="No credential is enabled" detail="Runs cannot sign in to the model without one." to="/settings/credentials" action="Credentials" />
        </>
      )
    case 'credential': {
      const c = item.credential
      const rejected = c.health === 'rejected'
      return (
        <>
          <KeyRound aria-hidden="true" strokeWidth={2} className={cn(icon, rejected ? 'text-danger-fg' : 'text-warning-fg')} />
          <Row
            title={rejected ? `${c.name} was rejected` : `${c.name} is cooling down`}
            detail={
              <>
                {c.health_reason || (rejected ? 'The provider refused it; runs use other credentials.' : 'The provider asked to slow down.')}
                {!rejected && c.cooldown_until && (
                  <>
                    {' '}
                    · until <RelativeTime value={c.cooldown_until} />
                  </>
                )}
              </>
            }
            to="/settings/credentials"
            action="Credentials"
          />
        </>
      )
    }
    case 'run': {
      const r = item.run
      return (
        <>
          <RunStatus state={r.state} iconOnly className="mt-0.5" />
          <div className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              <Link to="/tasks/$task/runs/$number" params={{ task: r.task_slug, number: String(r.number) }} search={{}} className="truncate rounded-xs text-[13px] font-medium text-primary hover:underline">
                {r.task_name} <span className="text-secondary tabular">#{r.number}</span>
              </Link>
              <span className="text-meta font-normal text-muted">
                <RelativeTime value={r.finished_at} />
              </span>
            </span>
            <span className="line-clamp-2 text-meta font-normal break-words text-secondary">{r.message || r.reason || 'It ended without a message.'}</span>
          </div>
        </>
      )
    }
  }
}

function Row({ title, detail, to, action }: { title: string; detail: React.ReactNode; to: '/settings/agents' | '/settings/credentials'; action: string }) {
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-x-4 gap-y-1 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 flex-col gap-0.5">
        <span className="text-[13px] font-medium text-primary">{title}</span>
        <span className="text-meta font-normal break-words text-secondary">{detail}</span>
      </div>
      <Link to={to} className="shrink-0 rounded-xs text-meta text-accent-fg hover:underline">
        {action}
      </Link>
    </div>
  )
}

// ---- Active runs -----------------------------------------------------------------

function ActiveRuns({ runs }: { runs: Run[] | undefined }) {
  if (!runs) return <Skeleton className="h-28 rounded-lg" />
  if (runs.length === 0)
    return (
      <Card className="flex items-center gap-3 px-4 py-3.5">
        <Play aria-hidden="true" strokeWidth={1.75} className="size-4 shrink-0 text-muted" />
        <p className="text-[13px] text-secondary">Nothing is running or waiting.</p>
      </Card>
    )
  return (
    <Card>
      <ul aria-label="Active runs" className="divide-y divide-subtle">
        {runs.slice(0, ACTIVE_ROWS).map((r) => (
          <li key={r.id} className="flex min-w-0 items-center gap-3 px-4 py-2.5">
            <div className="flex min-w-0 flex-1 flex-col">
              <Link to="/tasks/$task/runs/$number" params={{ task: r.task_slug, number: String(r.number) }} search={{}} className="truncate rounded-xs text-[13px] font-medium text-primary hover:underline">
                {r.task_name} <span className="text-secondary tabular">#{r.number}</span>
              </Link>
              <span className="truncate text-meta font-normal text-muted">
                {triggerLabel(r.trigger.kind)}
                {r.agent_name && ` · ${r.agent_name}`}
                {r.state === 'queued' && r.message ? ` · ${r.message}` : ''}
              </span>
            </div>
            <div className="flex shrink-0 flex-col items-end gap-0.5">
              <RunStatus state={r.state} />
              <span className="text-meta font-normal text-muted">{r.started_at ? <Duration start={r.started_at} /> : <RelativeTime value={r.created_at} />}</span>
            </div>
          </li>
        ))}
      </ul>
      {runs.length > ACTIVE_ROWS && (
        <div className="border-t border-subtle px-4 py-2.5">
          <Link to="/runs" search={{ show: 'active' }} className="rounded-xs text-meta text-accent-fg hover:underline">
            {plural(runs.length - ACTIVE_ROWS, 'more active run')}
          </Link>
        </div>
      )}
    </Card>
  )
}

// ---- Execution -------------------------------------------------------------------

function ExecutionHealth({
  agents,
  credentials,
  showAgents,
  showCredentials,
}: {
  agents: Agent[] | undefined
  credentials: Credential[] | undefined
  showAgents: boolean
  showCredentials: boolean
}) {
  const a = agents && summarizeAgents(agents)
  const c = credentials && summarizeCredentials(credentials)
  return (
    <Card>
      <ul aria-label="Execution" className="divide-y divide-subtle">
        {showAgents && (
          <HealthRow icon={Server} label="Execution agents" to="/settings/agents" ready={!!a}>
            {a &&
              (agents.length === 0 ? (
                <span className="text-meta text-muted">None yet</span>
              ) : (
                <>
                  {a.online > 0 && <Badge tone="success">{a.online} online</Badge>}
                  {a.draining > 0 && <Badge tone="warning">{a.draining} draining</Badge>}
                  {a.offline > 0 && <Badge tone="danger">{a.offline} offline</Badge>}
                  {a.disabled > 0 && <Badge>{a.disabled} disabled</Badge>}
                  <span className="text-meta font-normal text-muted tabular" title="Runs on online agents, of how many they take at once">
                    {a.running} / {a.capacity} runs
                  </span>
                </>
              ))}
          </HealthRow>
        )}
        {showCredentials && (
          <HealthRow icon={KeyRound} label="Credentials" to="/settings/credentials" ready={!!c}>
            {c &&
              (credentials.length === 0 ? (
                <span className="text-meta text-muted">None yet</span>
              ) : (
                <>
                  {c.healthy > 0 && <Badge tone="success">{c.healthy} healthy</Badge>}
                  {c.unused > 0 && <Badge>{c.unused} not used yet</Badge>}
                  {c.cooldown > 0 && <Badge tone="warning">{c.cooldown} cooling down</Badge>}
                  {c.rejected > 0 && <Badge tone="danger">{c.rejected} rejected</Badge>}
                  {c.disabled > 0 && <Badge>{c.disabled} disabled</Badge>}
                </>
              ))}
          </HealthRow>
        )}
      </ul>
    </Card>
  )
}

function HealthRow({ icon: Icon, label, to, ready, children }: { icon: typeof Server; label: string; to: '/settings/agents' | '/settings/credentials'; ready: boolean; children: React.ReactNode }) {
  return (
    <li className="flex min-w-0 flex-col gap-2 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
      <Link to={to} className="flex shrink-0 items-center gap-2 rounded-xs text-[13px] font-medium text-primary hover:underline">
        <Icon aria-hidden="true" strokeWidth={1.75} className="size-4 text-muted" />
        {label}
      </Link>
      <span className="flex min-w-0 flex-wrap items-center gap-1.5 sm:justify-end">{ready ? children : <Skeleton className="h-5 w-32" />}</span>
    </li>
  )
}

// ---- Upcoming --------------------------------------------------------------------

function Upcoming({ now, zone }: { now: number; zone: string }) {
  const triggers = useQuery(allTriggersQuery)
  const tasks = useQuery(tasksQuery)
  if (triggers.isError && !triggers.data) return <ErrorState title="The schedules could not be loaded" error={triggers.error} onRetry={() => void triggers.refetch()} className="py-6" />
  if (!triggers.data) return <Skeleton className="h-28 rounded-lg" />
  const starts = upcomingStarts(triggers.data, tasks.data, now, UPCOMING_ROWS)
  if (starts.length === 0)
    return (
      <Card className="flex items-center gap-3 px-4 py-3.5">
        <CalendarClock aria-hidden="true" strokeWidth={1.75} className="size-4 shrink-0 text-muted" />
        <p className="text-[13px] text-secondary">No schedule starts a run soon. A task's schedules are on its Triggers tab.</p>
      </Card>
    )
  return (
    <Card>
      <ul aria-label="Next scheduled starts" className="divide-y divide-subtle">
        {starts.map((s) => (
          <li key={s.key} className="flex min-w-0 items-center gap-3 px-4 py-2.5">
            <div className="flex min-w-0 flex-1 flex-col">
              <Link to="/tasks/$task" params={{ task: s.trigger.task_slug }} search={{ tab: 'triggers' }} className="truncate rounded-xs text-[13px] font-medium text-primary hover:underline">
                {s.taskName}
              </Link>
              <span className="truncate text-meta font-normal text-muted">
                {s.trigger.name}
                {s.then && ` · then ${atZone(s.then, zone)}`}
              </span>
            </div>
            <div className="flex shrink-0 flex-col items-end">
              <RelativeTime value={s.at} className="text-[13px] text-primary" />
              <span className="text-meta font-normal text-muted tabular">{atZone(s.at, zone)}</span>
            </div>
          </li>
        ))}
      </ul>
    </Card>
  )
}
