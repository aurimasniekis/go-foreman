import * as React from 'react'
import { Link, type LinkProps } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { FileQuestionMark } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/feedback'
import { ApiError, api } from '@/lib/api/client'
import type { RunDetail, TaskSpec } from '@/lib/api/types'
import { useCan } from '@/lib/session'

interface Props {
  /** The ID of the run, as the address names it. */
  id: string
  /** The page without a run, offered when this one cannot be used. */
  empty: { to: LinkProps['to']; label: string }
  children: (definition: TaskSpec, run: RunDetail) => React.ReactNode
}

/**
 * FromRun reads the one-off run a form is to be filled in from, and shows the
 * form only with its definition: otherwise it says why there is none.
 */
export function FromRun({ id, empty, children }: Props) {
  const canRead = useCan('tasks:read')
  const valid = /^[\w-]+$/.test(id)
  // Read once, apart from the run's page: a form being filled in does not
  // change under its writer, and the definition is not kept after it.
  const q = useQuery({
    queryKey: ['run-definition', id],
    queryFn: ({ signal }) => api.get('/runs/{run}', { path: { run: id }, signal }),
    enabled: canRead && valid,
    staleTime: Infinity,
    gcTime: 0,
  })
  const run = q.data
  if (run?.one_off && run.definition) return children(run.definition, run)

  const wayOn = (first?: React.ReactNode) => (
    <>
      {first}
      <Button asChild>
        <Link to={empty.to}>{empty.label}</Link>
      </Button>
      <Button asChild>
        <Link to="/runs">All runs</Link>
      </Button>
    </>
  )
  const say = (title: string, description: string, first?: React.ReactNode) => <EmptyState icon={FileQuestionMark} title={title} description={description} action={wayOn(first)} />
  const openRun = run && (
    <Button asChild variant="primary">
      <Link to="/tasks/$task/runs/$number" params={{ task: run.task_slug, number: String(run.number) }} search={{}}>
        Open the run
      </Link>
    </Button>
  )

  if (run && !run.one_off) return say('This is a run of a task', 'Only a one-off run has a definition of its own to start from. Run the task again, or change it on its page.', openRun)
  if (run || !canRead) return say('You may not read this run’s definition', 'What a one-off run was started with is shown to those who may read tasks.', openRun)
  if (!valid || (q.error instanceof ApiError && q.error.status === 404)) return say('There is no such run', 'The link may be wrong, or the run was removed when its retention ended.')
  if (q.isError) return <ErrorState title="The run could not be loaded" error={q.error} onRetry={() => void q.refetch()} />
  return <Skeleton className="h-96" />
}
