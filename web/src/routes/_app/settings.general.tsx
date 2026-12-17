import { Link, createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { THEMES } from '@/components/shell/themes'
import { Button } from '@/components/ui/button'
import { ErrorState, Skeleton } from '@/components/ui/feedback'
import { KVList } from '@/components/ui/kv-list'
import { Segmented } from '@/components/ui/segmented'
import { RelativeTime } from '@/components/ui/time'
import { HealthStatus } from '@/features/settings/HealthStatus'
import { Row, SectionForm, SelectField, TextAreaField, TextField, type Parsed } from '@/features/settings/SectionForm'
import { SettingsPage, SettingsSection } from '@/features/settings/SettingsPage'
import { Checker } from '@/features/settings/units'
import { api } from '@/lib/api/client'
import { generalSettingsVersionedQuery, healthQuery, versionQuery } from '@/lib/api/queries'
import type { GeneralSettings } from '@/lib/api/types'
import { formatDateTime } from '@/lib/format'
import { MODELS, modelLabel } from '@/lib/models'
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
      {seesHealth && <RunSettings />}
      <SettingsSection title="Appearance" description="Kept in this browser.">
        <Segmented label="Theme" value={theme} onValueChange={(t: Theme) => setTheme(t)} options={THEMES.map((t) => ({ value: t.value, label: t.label, icon: <t.icon aria-hidden="true" /> }))} />
      </SettingsSection>
    </SettingsPage>
  )
}

type Values = { default_model: string; max_runs: string; instructions: string }

const toDraft = (g: GeneralSettings): Values => ({ default_model: g.default_model, max_runs: g.max_runs ? String(g.max_runs) : '', instructions: g.instructions })

function fromDraft(v: Values, base: GeneralSettings): Parsed<GeneralSettings> {
  const c = new Checker()
  const value = { ...base, default_model: v.default_model, max_runs: c.number('max_runs', v.max_runs, { whole: true, message: 'A whole number, or empty for no limit' }), instructions: v.instructions.trim() }
  return c.ok ? { value } : { errors: c.errors }
}

/** RunSettings are the settings of every run that fit nowhere else. */
function RunSettings() {
  const query = useQuery(generalSettingsVersionedQuery)
  const manage = useCan('settings:manage')
  return (
    <SectionForm
      noun="The run settings"
      query={query}
      queryKey={generalSettingsVersionedQuery.queryKey}
      invalidate={[['settings', 'general']]}
      toDraft={toDraft}
      fromDraft={fromDraft}
      put={(body, etag) => api.putVersioned('/settings/general', { body, ifMatch: etag })}
      readOnly={!manage}
    >
      {(v) => (
        <SettingsSection title="Runs" description="For every run, on all agents together.">
          <div className="flex flex-col gap-4">
            <Row>
              <SelectField
                name="default_model"
                label="Default model"
                hint="For tasks that choose none."
                options={[
                  { value: '', label: "Claude Code's own default" },
                  ...MODELS.map((m) => ({ value: m.id, label: m.label })),
                  // A model this version does not know yet stays choosable.
                  ...(v.default_model && !MODELS.some((m) => m.id === v.default_model) ? [{ value: v.default_model, label: modelLabel(v.default_model) }] : []),
                ]}
              />
              <TextField name="max_runs" label="Runs at once" number="whole" placeholder="No limit" hint="On all agents together. Empty for no limit." />
            </Row>
            <TextAreaField name="instructions" label="Extra instructions" placeholder="Answer in British English." hint="Added to the system instructions of every run, before those of the task." />
          </div>
        </SettingsSection>
      )}
    </SectionForm>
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
