import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { THEMES } from '@/components/shell/themes'
import { Button } from '@/components/ui/button'
import { ErrorState, Skeleton } from '@/components/ui/feedback'
import { KVList } from '@/components/ui/kv-list'
import { Segmented } from '@/components/ui/segmented'
import { RelativeTime } from '@/components/ui/time'
import { HealthStatus } from '@/features/settings/HealthStatus'
import { SettingsPage, SettingsSection } from '@/features/settings/SettingsPage'
import { healthQuery, versionQuery } from '@/lib/api/queries'
import { formatDateTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { setTheme, useUI, type Theme } from '@/lib/ui-store'

export const Route = createFileRoute('/_app/settings/general')({ component: General })

function General() {
  const version = useQuery(versionQuery)
  const seesHealth = useCan('settings:read')
  const theme = useUI((s) => s.theme)
  const v = version.data
  return (
    <SettingsPage title="General" description="This installation, and how it looks in your browser.">
      <SettingsSection title="About">
        {version.isPending && <Skeleton className="h-24" />}
        {version.isError && <ErrorState title="The version could not be loaded" error={version.error} onRetry={() => void version.refetch()} className="py-4" />}
        {v && (
          <KVList
            items={[
              { label: 'Version', value: v.version, mono: true },
              v.commit && v.commit !== v.version && { label: 'Commit', value: v.commit + (v.modified ? ' (with local changes)' : ''), mono: true },
              v.date && { label: 'Built from', value: formatDateTime(v.date) },
              { label: 'Platform', value: v.platform, mono: true },
              { label: 'Go', value: v.go_version, mono: true },
            ]}
          />
        )}
      </SettingsSection>
      {seesHealth && <Status />}
      <SettingsSection title="Appearance" description="Kept in this browser.">
        <Segmented label="Theme" value={theme} onValueChange={(t: Theme) => setTheme(t)} options={THEMES.map((t) => ({ value: t.value, label: t.label, icon: <t.icon aria-hidden="true" /> }))} />
      </SettingsSection>
    </SettingsPage>
  )
}

function Status() {
  const health = useQuery(healthQuery)
  const h = health.data
  const bad = h?.checks?.filter((c) => c.status !== 'ok') ?? []
  return (
    <SettingsSection
      title="Status"
      actions={
        <Button asChild size="sm">
          <Link to="/settings/health">All checks</Link>
        </Button>
      }
    >
      {health.isPending && <Skeleton className="h-5 w-40" />}
      {health.isError && <ErrorState title="The status could not be loaded" error={health.error} onRetry={() => void health.refetch()} className="py-4" />}
      {h && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-[13px] text-secondary">
          <HealthStatus status={h.status} />
          <span>{bad.length === 0 ? `All ${h.checks?.length ?? 0} checks pass` : `Needs attention: ${bad.map((c) => c.name).join(', ')}`}</span>
          <span className="text-muted">
            checked <RelativeTime value={h.checked_at} />
          </span>
        </div>
      )}
    </SettingsSection>
  )
}
