import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Row, SectionForm, SwitchField, TextField, type Parsed } from '@/features/settings/SectionForm'
import { SettingsPage, SettingsSection } from '@/features/settings/SettingsPage'
import { Checker } from '@/features/settings/units'
import { api } from '@/lib/api/client'
import { retentionSettingsVersionedQuery } from '@/lib/api/queries'
import type { RetentionSettings } from '@/lib/api/types'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/retention')({ beforeLoad: requirePermission('settings:read'), component: Retention })

type Values = {
  logs_days: string
  artifacts_days: string
  workspace_days: string
  keep_workspace: boolean
  runs_days: string
}

/**
 * An empty field keeps forever. The server stores that as -1 for files,
 * where 0 would mean "the default", and as 0 for runs.
 */
const days = (n: number | undefined) => (n && n > 0 ? String(n) : '')

function toDraft(r: RetentionSettings): Values {
  return {
    logs_days: days(r.logs_days),
    artifacts_days: days(r.artifacts_days),
    workspace_days: days(r.workspace_days),
    keep_workspace: !!r.keep_workspace,
    runs_days: days(r.runs_days),
  }
}

const DAYS = { whole: true, min: 1, message: 'A whole number of days, or empty to keep forever' }

function fromDraft(v: Values, base: RetentionSettings): Parsed<RetentionSettings> {
  const c = new Checker()
  const files = (key: keyof Values & string, text: string) => c.number(key, text, DAYS) || -1
  const value: RetentionSettings = {
    ...base,
    logs_days: files('logs_days', v.logs_days),
    artifacts_days: files('artifacts_days', v.artifacts_days),
    workspace_days: files('workspace_days', v.workspace_days),
    keep_workspace: v.keep_workspace,
    runs_days: c.number('runs_days', v.runs_days, DAYS),
  }
  return c.ok ? { value } : { errors: c.errors }
}

function Retention() {
  const query = useQuery(retentionSettingsVersionedQuery)
  const manage = useCan('settings:manage')
  return (
    <SettingsPage title="Storage & Retention" description="How long runs and their files are kept after a run ended. Tasks can keep theirs for a different time.">
      <SectionForm
        noun="The retention"
        query={query}
        queryKey={retentionSettingsVersionedQuery.queryKey}
        invalidate={[['settings', 'retention']]}
        toDraft={toDraft}
        fromDraft={fromDraft}
        put={(body, etag) => api.putVersioned('/settings/retention', { body, ifMatch: etag })}
        readOnly={!manage}
      >
        {() => (
          <>
            <SettingsSection title="Files of runs" description="Deleted after this many days. Leave a field empty to keep them forever.">
              <div className="flex flex-col gap-4">
                <Row cols={3}>
                  <TextField name="logs_days" label="Logs" unit="days" number="whole" placeholder="Forever" hint="Events, transcript and terminal recording." />
                  <TextField name="artifacts_days" label="Results" unit="days" number="whole" placeholder="Forever" hint="Files the run submitted." />
                  <TextField name="workspace_days" label="Workspace" unit="days" number="whole" placeholder="Forever" hint="The archive of /workspace." />
                </Row>
                <SwitchField name="keep_workspace" label="Keep the workspace" hint="Archive /workspace when a run ends, for every task. Tasks can also ask for it themselves." />
              </div>
            </SettingsSection>

            <SettingsSection title="Runs" description="The run itself, with everything it still has, such as its input, status and costs.">
              <Row cols={3}>
                <TextField name="runs_days" label="Delete runs after" unit="days" number="whole" placeholder="Forever" hint="Empty keeps runs forever." />
              </Row>
            </SettingsSection>
          </>
        )}
      </SectionForm>
    </SettingsPage>
  )
}
