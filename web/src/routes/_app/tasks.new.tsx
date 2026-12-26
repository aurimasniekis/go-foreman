import { createFileRoute } from '@tanstack/react-router'
import { ListChecks } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { TABS, type TabId } from '@/features/tasks/draft'
import { TaskEditor } from '@/features/tasks/TaskEditor'
import { requirePermission } from '@/lib/require'

export const tabSearch = (s: Record<string, unknown>): { tab?: TabId } => (TABS.some((t) => t.id === s.tab) ? { tab: s.tab as TabId } : {})

export const Route = createFileRoute('/_app/tasks/new')({ beforeLoad: requirePermission('tasks:write'), validateSearch: tabSearch, component: NewTask })

function NewTask() {
  const { tab = 'general' } = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <PageContainer wide>
      <PageHeader title="New task" icon={ListChecks} back={{ to: '/tasks', label: 'Tasks' }} />
      <TaskEditor tab={tab} onTab={(t) => void navigate({ search: { tab: t }, replace: true })} />
    </PageContainer>
  )
}
