import { createFileRoute } from '@tanstack/react-router'
import { ListChecks } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { EmptyState } from '@/components/ui/feedback'
import { requirePermission } from '@/lib/require'

export const Route = createFileRoute('/_app/tasks')({ beforeLoad: requirePermission('tasks:read'), component: Tasks })

function Tasks() {
  return (
    <PageContainer wide>
      <PageHeader title="Tasks" />
      <EmptyState icon={ListChecks} title="No tasks yet" description="A task describes what an agent does, in which container, and when." />
    </PageContainer>
  )
}
