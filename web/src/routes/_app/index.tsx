import { createFileRoute } from '@tanstack/react-router'
import { House } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { EmptyState } from '@/components/ui/feedback'

export const Route = createFileRoute('/_app/')({ component: Home })

function Home() {
  return (
    <PageContainer wide>
      <PageHeader title="Home" />
      <EmptyState icon={House} title="Nothing to show yet" description="Active runs, failures and upcoming schedules appear here once tasks exist." />
    </PageContainer>
  )
}
