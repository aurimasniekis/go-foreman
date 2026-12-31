import { createFileRoute } from '@tanstack/react-router'
import { ListChecks } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { FromRun } from '@/features/runs/FromRun'
import { runLabel } from '@/features/runs/labels'
import { TABS, type TabId } from '@/features/tasks/draft'
import { TaskEditor } from '@/features/tasks/TaskEditor'
import { requirePermission } from '@/lib/require'

export const tabSearch = (s: Record<string, unknown>): { tab?: TabId } => (TABS.some((t) => t.id === s.tab) ? { tab: s.tab as TabId } : {})

interface Search {
  tab?: TabId
  /** The one-off run to save as a task. */
  from_run?: string
}

export const Route = createFileRoute('/_app/tasks/new')({
  beforeLoad: requirePermission('tasks:write'),
  validateSearch: (s: Record<string, unknown>): Search => ({
    ...tabSearch(s),
    ...(s.from_run === undefined || s.from_run === '' ? {} : { from_run: String(s.from_run) }),
  }),
  component: NewTask,
})

function NewTask() {
  const { tab = 'general', from_run } = Route.useSearch()
  const navigate = Route.useNavigate()
  const onTab = (t: TabId) => void navigate({ search: (s) => ({ ...s, tab: t }), replace: true })
  return (
    <PageContainer wide>
      <PageHeader title="New task" icon={ListChecks} back={{ to: '/tasks', label: 'Tasks' }} />
      {from_run === undefined ? (
        <TaskEditor key="" tab={tab} onTab={onTab} />
      ) : (
        <FromRun key={from_run} id={from_run} empty={{ to: '/tasks/new', label: 'Start an empty task' }}>
          {(definition, run) => (
            <>
              <p className="mb-4 text-[13px] text-secondary [overflow-wrap:anywhere]">Filled in from {runLabel(run)}. Nothing is saved until you choose Create task.</p>
              <TaskEditor tab={tab} onTab={onTab} from={definition} />
            </>
          )}
        </FromRun>
      )}
    </PageContainer>
  )
}
