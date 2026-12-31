import { createFileRoute } from '@tanstack/react-router'
import { Play } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { FromRun } from '@/features/runs/FromRun'
import { runLabel } from '@/features/runs/labels'
import { ONE_OFF_PERMISSIONS } from '@/features/runs/permissions'
import { ONE_OFF_TABS, type TabId } from '@/features/tasks/draft'
import { OneOffEditor } from '@/features/tasks/OneOffEditor'
import { requirePermission } from '@/lib/require'

interface Search {
  tab?: TabId
  /** The one-off run to edit and run again. */
  from?: string
}

export const Route = createFileRoute('/_app/runs/new')({
  beforeLoad: requirePermission(...ONE_OFF_PERMISSIONS),
  validateSearch: (s: Record<string, unknown>): Search => ({
    ...(ONE_OFF_TABS.some((t) => t.id === s.tab) ? { tab: s.tab as TabId } : {}),
    // Whatever the link names is looked up, so that a wrong one is told.
    ...(s.from === undefined || s.from === '' ? {} : { from: String(s.from) }),
  }),
  component: NewRun,
})

function NewRun() {
  const { tab = 'prompt', from } = Route.useSearch()
  const navigate = Route.useNavigate()
  const onTab = (t: TabId) => void navigate({ search: (s) => ({ ...s, tab: t }), replace: true })
  return (
    <PageContainer wide>
      <PageHeader title="One-off run" icon={Play} back={{ to: '/runs', label: 'Runs' }} />
      {/* Keyed, so that the form of one run is never taken for another's. */}
      {from === undefined ? (
        <OneOffEditor key="" tab={tab} onTab={onTab} />
      ) : (
        <FromRun key={from} id={from} empty={{ to: '/runs/new', label: 'Start an empty one' }}>
          {(definition, run) => (
            <>
              <p className="mb-4 text-[13px] text-secondary [overflow-wrap:anywhere]">Filled in from {runLabel(run)}. That run stays as it is.</p>
              <OneOffEditor tab={tab} onTab={onTab} from={definition} />
            </>
          )}
        </FromRun>
      )}
    </PageContainer>
  )
}
