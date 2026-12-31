import { Link } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { CircleCheck } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { agentsQuery, credentialsQuery, imagesQuery } from '@/lib/api/queries'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'

interface Step {
  id: string
  title: string
  description: string
  /** undefined while it is not known. */
  done?: boolean
  doneText?: string
  to: '/settings/images' | '/settings/credentials' | '/settings/agents' | '/tasks/new'
  action: string
  /** The link once it is done. */
  place: string
  /** Whether this user can do it; others are told who does. */
  allowed: boolean
}

/**
 * SetupGuide is Home before any task or run exists: the few things Foreman needs
 * before a run can start, in order, each with a link to where it is done.
 * Steps the user may not see are left out.
 */
export function SetupGuide() {
  const canImages = useCan('settings:read')
  const canCredentials = useCan('credentials:read')
  const canAgents = useCan('agents:read')
  const manageSettings = useCan('settings:manage')
  const manageCredentials = useCan('credentials:manage')
  const manageAgents = useCan('agents:manage')
  const writeTasks = useCan('tasks:write')
  const images = useQuery({ ...imagesQuery, enabled: canImages })
  const credentials = useQuery({ ...credentialsQuery, enabled: canCredentials })
  const agents = useQuery({ ...agentsQuery, enabled: canAgents })

  const online = agents.data?.filter((a) => a.online).length ?? 0
  const steps = ([
    canImages && {
      id: 'image',
      title: 'Approve a Docker image',
      description: 'Runs start in a container made from an approved image; the first one becomes the default.',
      done: images.data && images.data.length > 0,
      doneText: images.data?.length ? `${images.data.length === 1 ? 'One image is' : `${images.data.length} images are`} approved.` : undefined,
      to: '/settings/images' as const,
      action: 'Add an image',
      place: 'Docker images',
      allowed: manageSettings,
    },
    canCredentials && {
      id: 'credential',
      title: 'Add a credential',
      description: 'An Anthropic API key or a Claude subscription token that runs sign in to the model with.',
      done: credentials.data && credentials.data.some((c) => c.enabled),
      doneText: 'A credential is ready.',
      to: '/settings/credentials' as const,
      action: 'Add a credential',
      place: 'Credentials',
      allowed: manageCredentials,
    },
    canAgents && {
      id: 'agent',
      title: 'Add an execution agent',
      description: 'A machine with Docker that runs foreman-agent and takes runs from this server.',
      done: agents.data && agents.data.length > 0,
      doneText: agents.data?.length ? (online > 0 ? `${online} of ${agents.data.length} online.` : 'Added, but not online yet: start foreman-agent with its token.') : undefined,
      to: '/settings/agents' as const,
      action: 'Add an agent',
      place: 'Execution agents',
      allowed: manageAgents,
    },
    {
      id: 'task',
      title: 'Create a task',
      description: 'What the agent does: its prompt, its input, the container it runs in, and when it runs.',
      done: false,
      to: '/tasks/new' as const,
      action: 'New task',
      place: 'Tasks',
      allowed: writeTasks,
    },
  ] as (Step | false)[]).filter((s): s is Step => !!s)
  const next = steps.find((s) => s.done === false && s.allowed)

  return (
    <section aria-labelledby="setup-title" className="mx-auto max-w-2xl py-4 md:py-8">
      <h2 id="setup-title" className="text-[17px] font-semibold text-primary">
        Set up Foreman
      </h2>
      <p className="mt-1 text-[13px] leading-5 text-muted">Nothing runs yet. These steps get the first task running; Home then shows what runs, what failed and what comes next.</p>
      <Card className="mt-4">
        <ol aria-label="Setup steps" className="divide-y divide-subtle">
          {steps.map((s, i) => (
            <li key={s.id} className="flex flex-col gap-3 px-4 py-4 sm:flex-row sm:items-start sm:gap-4">
              <span className="flex min-w-0 flex-1 gap-3">
                {s.done ? (
                  <CircleCheck aria-hidden="true" strokeWidth={2} className="mt-0.5 size-5 shrink-0 text-success-fg" />
                ) : (
                  <span aria-hidden="true" className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full border border-default text-micro text-secondary tabular">
                    {i + 1}
                  </span>
                )}
                <span className="flex min-w-0 flex-col gap-0.5">
                  <span className={cn('text-item', s.done ? 'text-secondary' : 'text-primary')}>
                    {s.title}
                    {s.done && <span className="sr-only"> (done)</span>}
                  </span>
                  <span className="text-[13px] leading-5 text-muted">{s.done && s.doneText ? s.doneText : s.description}</span>
                  {!s.allowed && !s.done && <span className="text-meta font-normal text-muted">An administrator does this.</span>}
                </span>
              </span>
              {s.allowed && (
                <Button asChild size="sm" variant={s === next ? 'primary' : 'secondary'} className="self-start sm:mt-0.5">
                  <Link to={s.to}>{s.done ? s.place : s.action}</Link>
                </Button>
              )}
            </li>
          ))}
        </ol>
      </Card>
    </section>
  )
}
