import { createFileRoute, Link } from '@tanstack/react-router'
import { queryOptions, useQuery } from '@tanstack/react-query'
import { Badge } from '@/components/ui/badge'
import { Row, SectionForm, SwitchField, TextAreaField, TextField, type Parsed } from '@/features/settings/SectionForm'
import { SettingsPage, SettingsSection } from '@/features/settings/SettingsPage'
import { api } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { relativeTime } from '@/lib/format'
import { requirePermission } from '@/lib/require'
import { useCan } from '@/lib/session'

export const Route = createFileRoute('/_app/settings/pulse')({ beforeLoad: requirePermission('settings:read'), component: Pulse })

type PulseSettings = components['schemas']['SettingsPulse']
type Status = components['schemas']['PulsebusStatus']

const versioned = queryOptions({ queryKey: ['settings', 'pulse', 'versioned'], queryFn: ({ signal }) => api.getVersioned('/settings/pulse', { signal }) })
const status = queryOptions({ queryKey: ['settings', 'pulse', 'status'], queryFn: ({ signal }) => api.get('/settings/pulse/status', { signal }), refetchInterval: 5000 })

type Values = {
  enabled: boolean
  url: string
  subject: string
  publish: boolean
  ca: string
  credentials: string
  clear_credentials: boolean
}

function toDraft(p: PulseSettings): Values {
  return { enabled: p.enabled, url: p.url, subject: p.subject, publish: p.publish, ca: p.ca ?? '', credentials: '', clear_credentials: false }
}

function fromDraft(v: Values, base: PulseSettings): Parsed<PulseSettings> {
  const errors: Record<string, string> = {}
  const url = v.url.trim()
  if (v.enabled && !/^(nats|tls|ws|wss):\/\/[^/@\s]+/.test(url)) errors.url = 'An address such as tls://pulse.example.com:4222, without a password'
  const subject = v.subject.trim()
  if (!subject || /[\s*>]/.test(subject)) errors.subject = 'A subject without spaces or wildcards, such as evt.foreman'
  const creds = v.credentials.trim()
  if (creds && !creds.includes('-----BEGIN NATS USER JWT-----')) errors.credentials = 'Paste the whole .creds file, with the user JWT and the NKEY seed'
  if (Object.keys(errors).length) return { errors }
  // has_credentials is the server's to say.
  const { has_credentials: _stored, ...rest } = base
  const value: PulseSettings = { ...rest, enabled: v.enabled, url, subject, publish: v.publish, ca: v.ca.trim() || undefined }
  if (creds) value.credentials = creds + '\n'
  else if (v.clear_credentials) value.clear_credentials = true
  return { value }
}

const STATES: Record<string, { tone: 'success' | 'warning' | 'danger' | 'neutral'; label: string }> = {
  connected: { tone: 'success', label: 'Connected' },
  connecting: { tone: 'warning', label: 'Connecting' },
  error: { tone: 'danger', label: 'Not connected' },
  off: { tone: 'neutral', label: 'Off' },
}

function Connection({ s }: { s: Status | undefined }) {
  if (!s) return null
  const st = STATES[s.state] ?? { tone: 'neutral' as const, label: s.state }
  return (
    <div className="flex flex-col gap-1.5" role="status" aria-label="The connection">
      <div className="flex flex-wrap items-center gap-2 text-[13px]">
        <Badge tone={st.tone}>{st.label}</Badge>
        {s.state === 'connected' && (
          <span className="text-secondary">
            Listening for {s.listening} trigger{s.listening === 1 ? '' : 's'}
          </span>
        )}
        <span className="text-meta text-muted">since {relativeTime(s.since)}</span>
      </div>
      {s.error && <p className="text-meta break-words text-danger-fg">{s.error}</p>}
    </div>
  )
}

function Pulse() {
  const query = useQuery(versioned)
  const live = useQuery(status)
  const manage = useCan('settings:manage')
  const stored = !!query.data?.data.has_credentials
  return (
    <SettingsPage
      title="Pulse"
      description={
        <>
          Foreman listens on Pulse for the events of <Link to="/tasks" className="underline underline-offset-2">tasks' triggers</Link> and can publish when runs start and end.
        </>
      }
    >
      <SectionForm
        noun="The Pulse connection"
        query={query}
        queryKey={versioned.queryKey}
        invalidate={[['settings', 'pulse']]}
        toDraft={toDraft}
        fromDraft={fromDraft}
        put={(body, etag) => api.putVersioned('/settings/pulse', { body, ifMatch: etag })}
        readOnly={!manage}
      >
        {(d) => (
          <>
            <SettingsSection title="Connection" description="Foreman keeps one connection while this is on. Each Pulse trigger has a durable subscription, so events that arrive while Foreman is down still start their runs.">
              <div className="flex flex-col gap-4">
                <Connection s={live.data} />
                <SwitchField name="enabled" label="Connect to Pulse" />
                <Row>
                  <TextField name="url" label="Address" placeholder="tls://pulse.example.com:4222" hint="nats://, tls://, ws:// or wss://" />
                </Row>
                <TextAreaField
                  name="credentials"
                  label="Credentials"
                  minRows={4}
                  placeholder={stored ? 'Stored. Paste a new .creds file to replace them.' : '-----BEGIN NATS USER JWT-----'}
                  hint={
                    stored
                      ? 'The stored file is never shown. Leave this empty to keep it.'
                      : "The .creds file Pulse issued for Foreman. Durable subscriptions need it; without it, Foreman connects to a NATS server that asks for none."
                  }
                />
                {stored && !d.credentials && <SwitchField name="clear_credentials" label="Remove the stored credentials" />}
                <TextAreaField name="ca" label="Certificate authority" minRows={2} placeholder="-----BEGIN CERTIFICATE-----" hint="Only when Pulse's certificate is not publicly trusted." />
              </div>
            </SettingsSection>
            <SettingsSection title="Run events" description="Other systems can follow Foreman's runs on Pulse.">
              <div className="flex flex-col gap-4">
                <SwitchField name="publish" label="Publish when runs start and end" hint="As foreman.run.started.v1 and foreman.run.finished.v1, in order, from when this is turned on." />
                <Row>
                  <TextField name="subject" label="Subject prefix" placeholder="evt.foreman" hint={`Events go to ${String(d.subject || 'evt.foreman')}.run.started and .run.finished.`} />
                </Row>
              </div>
            </SettingsSection>
          </>
        )}
      </SectionForm>
    </SettingsPage>
  )
}
