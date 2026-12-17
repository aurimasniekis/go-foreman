import { createFileRoute } from '@tanstack/react-router'
import { Play } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { EmptyState } from '@/components/ui/feedback'
import { requirePermission } from '@/lib/require'

export const Route = createFileRoute('/_app/runs')({ beforeLoad: requirePermission('runs:read'), component: Runs })

function Runs() {
  return (
    <PageContainer wide>
      <PageHeader title="Runs" />
      <EmptyState icon={Play} title="No runs yet" description="Every time a task is started, its run is listed here." />
    </PageContainer>
  )
}
