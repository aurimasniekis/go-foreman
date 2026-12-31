import { createFileRoute } from '@tanstack/react-router'
import { Play } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { ONE_OFF_PERMISSIONS } from '@/features/runs/permissions'
import { ONE_OFF_TABS, type TabId } from '@/features/tasks/draft'
import { OneOffEditor } from '@/features/tasks/OneOffEditor'
import { requirePermission } from '@/lib/require'

export const Route = createFileRoute('/_app/runs/new')({
  beforeLoad: requirePermission(...ONE_OFF_PERMISSIONS),
  validateSearch: (s: Record<string, unknown>): { tab?: TabId } => (ONE_OFF_TABS.some((t) => t.id === s.tab) ? { tab: s.tab as TabId } : {}),
  component: NewRun,
})

function NewRun() {
  const { tab = 'prompt' } = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <PageContainer wide>
      <PageHeader title="One-off run" icon={Play} back={{ to: '/runs', label: 'Runs' }} />
      <OneOffEditor tab={tab} onTab={(t) => void navigate({ search: { tab: t }, replace: true })} />
    </PageContainer>
  )
}
