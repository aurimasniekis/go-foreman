import { createFileRoute } from '@tanstack/react-router'
import { useQuery } from '@tanstack/react-query'
import { Row, SectionForm, TextField, type Parsed } from '@/features/settings/SectionForm'
import { SettingsPage, SettingsSection } from '@/features/settings/SettingsPage'
import { BYTES_PER_MB, Checker, shown } from '@/features/settings/units'
import { api } from '@/lib/api/client'
import { runSettingsVersionedQuery } from '@/lib/api/queries'
import type { RunSettings } from '@/lib/api/types'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/runs')({ beforeLoad: requirePermission('settings:read'), component: RunDefaults })

type Values = {
  timeout: string
  max_turns: string
  cost_usd: string
  input_tokens: string
  output_tokens: string
  total_tokens: string
  mcp_calls: string
  max_attempts: string
  backoff: string
  result_mb: string
  result_files: string
}

/** A stored limit of -1 also means none; the field shows it as empty. */
const limit = (n: number | undefined) => (n && n > 0 ? String(n) : '')

function toDraft(r: RunSettings): Values {
  const l = r.limits
  return {
    timeout: shown(l.timeout_seconds, 60),
    max_turns: limit(l.max_turns),
    cost_usd: l.cost_usd && l.cost_usd !== '-1' ? l.cost_usd : '',
    input_tokens: limit(l.input_tokens),
    output_tokens: limit(l.output_tokens),
    total_tokens: limit(l.total_tokens),
    mcp_calls: limit(l.mcp_calls),
    max_attempts: shown(r.retry.max_attempts),
    backoff: shown(r.retry.backoff_seconds),
    result_mb: shown(r.result_max_bytes, BYTES_PER_MB),
    result_files: shown(r.result_max_files),
  }
}

const WHOLE = { whole: true, message: 'A whole number, or empty for no limit' }

function fromDraft(v: Values, base: RunSettings): Parsed<RunSettings> {
  const c = new Checker()
  const cost = v.cost_usd.trim().replace(/^\$/, '')
  c.check(cost === '' || /^[0-9]{1,6}(\.[0-9]{1,6})?$/.test(cost), 'cost_usd', 'An amount such as 2.50, or empty for no limit')
  const value: RunSettings = {
    ...base,
    limits: {
      ...base.limits,
      timeout_seconds: c.number('timeout', v.timeout, { scale: 60, min: 10 / 60, max: 7 * 24 * 60, required: true, message: 'Minutes, from 0.17 (10 seconds) to 10080 (a week)' }),
      max_turns: c.number('max_turns', v.max_turns, WHOLE),
      input_tokens: c.number('input_tokens', v.input_tokens, WHOLE),
      output_tokens: c.number('output_tokens', v.output_tokens, WHOLE),
      total_tokens: c.number('total_tokens', v.total_tokens, WHOLE),
      mcp_calls: c.number('mcp_calls', v.mcp_calls, WHOLE),
      cost_usd: cost,
    },
    retry: {
      max_attempts: c.number('max_attempts', v.max_attempts, { whole: true, max: 10, message: 'A whole number from 1 to 10' }),
      backoff_seconds: c.number('backoff', v.backoff, { whole: true, max: 86400, message: 'Whole seconds, up to 86400 (a day)' }),
    },
    result_max_bytes: c.number('result_mb', v.result_mb, { scale: BYTES_PER_MB, min: 0.001, required: true, message: 'A size in MB, more than 0' }),
    result_max_files: c.number('result_files', v.result_files, { whole: true, min: 1, required: true, message: 'A whole number, 1 or more' }),
  }
  return c.ok ? { value } : { errors: c.errors }
}

const FIELDS: Record<string, keyof Values> = {
  'limits.timeout_seconds': 'timeout',
  'limits.max_turns': 'max_turns',
  'limits.cost_usd': 'cost_usd',
  'limits.input_tokens': 'input_tokens',
  'limits.output_tokens': 'output_tokens',
  'limits.total_tokens': 'total_tokens',
  'limits.mcp_calls': 'mcp_calls',
  'retry.max_attempts': 'max_attempts',
  'retry.backoff_seconds': 'backoff',
  result_max_bytes: 'result_mb',
  result_max_files: 'result_files',
}

function RunDefaults() {
  const query = useQuery(runSettingsVersionedQuery)
  const manage = useCan('settings:manage')
  return (
    <SettingsPage title="Run Defaults" description="Budgets, retries and result sizes for tasks that do not set their own.">
      <SectionForm
        noun="The run defaults"
        query={query}
        queryKey={runSettingsVersionedQuery.queryKey}
        invalidate={[['settings', 'runs']]}
        toDraft={toDraft}
        fromDraft={fromDraft}
        put={(body, etag) => api.putVersioned('/settings/runs', { body, ifMatch: etag })}
        fields={FIELDS}
        readOnly={!manage}
      >
        {() => (
          <>
            <SettingsSection title="Limits" description="A run that reaches a limit stops at once and ends as budget exceeded. Leave a field empty for no limit.">
              <div className="flex flex-col gap-4">
                <Row cols={3}>
                  <TextField name="timeout" label="Time" unit="minutes" number="decimal" required hint="Every run has one." />
                  <TextField name="max_turns" label="Turns" number="whole" placeholder="No limit" />
                  <TextField name="cost_usd" label="Cost" unit="USD" placeholder="No limit" hint="Such as 2.50." />
                </Row>
                <Row cols={3}>
                  <TextField name="input_tokens" label="Input tokens" number="whole" placeholder="No limit" />
                  <TextField name="output_tokens" label="Output tokens" number="whole" placeholder="No limit" />
                  <TextField name="total_tokens" label="All tokens" number="whole" placeholder="No limit" hint="Cache reads are not counted." />
                </Row>
                <Row cols={3}>
                  <TextField name="mcp_calls" label="MCP calls" number="whole" placeholder="No limit" />
                </Row>
              </div>
            </SettingsSection>

            <SettingsSection title="Retry" description="Failures of the infrastructure, such as a lost agent, are tried again. What the model reports as failed is not.">
              <Row>
                <TextField name="max_attempts" label="Attempts" number="whole" placeholder="1" hint="In total, the first one included. Up to 10." />
                <TextField name="backoff" label="Pause before trying again" unit="seconds" number="whole" placeholder="None" hint="Doubles after each attempt." />
              </Row>
            </SettingsSection>

            <SettingsSection title="Results" description="What a run may submit. A result that does not fit fails the run.">
              <Row>
                <TextField name="result_mb" label="Largest size" unit="MB" number="decimal" required hint="Of all files together." />
                <TextField name="result_files" label="Most files" number="whole" required />
              </Row>
            </SettingsSection>
          </>
        )}
      </SectionForm>
    </SettingsPage>
  )
}
