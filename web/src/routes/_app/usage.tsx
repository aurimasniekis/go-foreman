import { createFileRoute } from '@tanstack/react-router'
import { ChartColumnStacked } from 'lucide-react'
import { PageContainer, PageHeader } from '@/components/shell/PageHeader'
import { parseUsageSearch } from '@/features/usage/usage'
import { UsageView } from '@/features/usage/UsageView'
import { requirePermission } from '@/lib/require'

/**
 * Model usage over the last 24 hours or 7, 30 or 90 days. The range, the
 * grouping and the filters are search parameters, so a view can be linked to
 * and survives a reload.
 */
export const Route = createFileRoute('/_app/usage')({
  beforeLoad: requirePermission('runs:read'),
  validateSearch: parseUsageSearch,
  component: Usage,
})

function Usage() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <PageContainer wide>
      <PageHeader title="Usage" icon={ChartColumnStacked} description="Tokens the runs used, what they were used for and what they cost. Costs are estimates at the prices of the time." />
      <UsageView search={search} onSearch={(next) => void navigate({ search: next, replace: true })} />
    </PageContainer>
  )
}
