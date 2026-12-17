import * as React from 'react'
import { useForm } from '@tanstack/react-form'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Wand2 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Field } from '@/components/ui/field'
import { Spinner } from '@/components/ui/feedback'
import { Input, NativeSelect } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { Segmented } from '@/components/ui/segmented'
import { SwitchRow } from '@/features/agents/AgentDialog'
import { announce } from '@/lib/announce'
import { ApiError, api, errorMessage, type Versioned } from '@/lib/api/client'
import type { Task, Trigger, TriggerCreated } from '@/lib/api/types'
import { firstError } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'
import { CONDITION_EXAMPLES, KINDS, ROOTS, atZone, hasCondition, browserZone, describeCron, kindLabel, parseMapping, sameSettings, suggestMapping, timeZones, toInput, toValues, triggerErrors, type Kind, type Values } from './triggers'

const CodeEditor = React.lazy(() => import('@/components/ui/code-editor').then((m) => ({ default: m.CodeEditor })))

interface Props {
  task: Task
  /** The trigger to change, with the version the change names; a new one when left out. */
  trigger?: Versioned<Trigger>
  onClose: () => void
  /** A new webhook: its secret, to be shown once. */
  onSecret: (c: TriggerCreated) => void
}

/** TriggerDialog adds a trigger to a task, or changes one. The kind of a trigger cannot change. */
export function TriggerDialog({ task, trigger, onClose, onSecret }: Props) {
  const t = trigger?.data
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent title={t ? `Change ${t.name}` : 'New trigger'} description={t ? `${kindLabel(t.kind)}. The kind of a trigger cannot change.` : `It starts runs of ${task.spec.name} without anyone pressing Run.`} size="lg">
        <TriggerForm task={task} trigger={trigger} onClose={onClose} onSecret={onSecret} />
      </DialogContent>
    </Dialog>
  )
}

class Conflict extends Error {}

function TriggerForm({ task, trigger, onClose, onSecret }: Props) {
  const t = trigger?.data
  const base = React.useRef(trigger)
  const save = useAppMutation({
    mutationFn: async (v: Values) => {
      const body = toInput(v)
      if (!base.current) return api.post('/tasks/{task}/triggers', { path: { task: task.id }, body })
      const id = base.current.data.id
      try {
        return { trigger: (await api.put('/triggers/{id}', { path: { id }, ifMatch: base.current.etag, body })) as Trigger }
      } catch (e) {
        if (!(e instanceof ApiError) || e.status !== 412) throw e
        // A trigger's version changes when it fires, too. Only a change of its settings is a conflict.
        const now = await api.getVersioned('/triggers/{id}', { path: { id } })
        if (!sameSettings(base.current.data, now.data)) throw new Conflict()
        base.current = now
        return { trigger: (await api.put('/triggers/{id}', { path: { id }, ifMatch: now.etag, body })) as Trigger }
      }
    },
    invalidate: [['triggers']],
    silentErrors: true,
    // A new webhook's answer holds its secret: keep it out of the cache.
    forget: true,
    onSuccess: (c: TriggerCreated) => {
      announce(`${c.trigger.name} was ${t ? 'changed' : 'added'}.`, 'success')
      if ('secret' in c && c.secret) onSecret(c)
      else onClose()
    },
  })
  const form = useTriggerForm(t, async (value) => {
    try {
      await save.mutateAsync(value)
      return undefined
    } catch (e) {
      if (e instanceof Conflict) return { form: 'Someone else changed this trigger after you opened it. Close this and open it again to see their version.', fields: {} }
      const out = triggerErrors(e instanceof ApiError ? e.fieldErrors() : {})
      if (!out.form && !Object.keys(out.fields).length) out.form = errorMessage(e)
      return out
    }
  })
  return (
    <form
      noValidate
      autoComplete="off"
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        // The dialog sits inside the task's form in React's tree: its submit must not save the task.
        e.stopPropagation()
        void form.handleSubmit()
      }}
    >
      <form.Subscribe selector={(st) => firstError(st.errors)}>{(error) => error && <Notice tone="danger">{error}</Notice>}</form.Subscribe>
      {!t && (
        <form.Field name="kind">
          {(f) => (
            <div className="flex flex-col items-start gap-1.5">
              <span aria-hidden="true" className="text-meta text-secondary">
                Kind
              </span>
              <Segmented label="Kind" value={f.state.value} onValueChange={(k: Kind) => f.handleChange(k)} options={KINDS.map((k) => ({ value: k.value, label: k.label }))} />
              <p className="text-meta font-normal text-muted">{KINDS.find((k) => k.value === f.state.value)?.hint}</p>
              {firstError(f.state.meta.errors) && <p className="text-meta font-normal text-danger-fg">{firstError(f.state.meta.errors)}</p>}
            </div>
          )}
        </form.Field>
      )}
      <form.Field name="name" validators={{ onSubmit: ({ value }) => (value.trim() ? undefined : 'Enter a name') }}>
        {(f) => (
          <Field label="Name" required hint="How people know it, such as Weekday mornings or GitHub pushes." error={firstError(f.state.meta.errors)}>
            {(p) => <Input {...p} maxLength={100} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      <form.Subscribe selector={(st) => st.values.kind}>
        {(kind) => (
          <>
            {kind === 'schedule' && <ScheduleFields form={form} />}
            {kind === 'webhook' && <WebhookFields form={form} isNew={!t} />}
            {kind === 'pulse' && <PulseFields form={form} />}
            {hasCondition(kind) && <ConditionField form={form} kind={kind} />}
            <MappingField form={form} kind={kind} schema={task.spec.input_schema} />
          </>
        )}
      </form.Subscribe>
      <form.Field name="enabled">{(f) => <SwitchRow label="Enabled" hint="A disabled trigger keeps its settings but starts nothing." checked={f.state.value} onChange={f.handleChange} />}</form.Field>
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(st) => st.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Saving…' : t ? 'Save' : 'Add trigger'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}

type Problems = { form?: string; fields: Record<string, string> }

function useTriggerForm(t: Trigger | undefined, submit: (v: Values) => Promise<Problems | undefined>) {
  return useForm({
    defaultValues: toValues(t, browserZone()),
    canSubmitWhenInvalid: true,
    validators: { onSubmitAsync: ({ value }) => submit(value) },
  })
}

type TriggerForm = ReturnType<typeof useTriggerForm>

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = React.useState(value)
  React.useEffect(() => {
    const id = setTimeout(() => setV(value), ms)
    return () => clearTimeout(id)
  }, [value, ms])
  return v
}

function ScheduleFields({ form }: { form: TriggerForm }) {
  return (
    <form.Subscribe selector={(st) => [st.values.cron, st.values.timezone] as const}>
      {([cron, timezone]) => <Schedule form={form} cron={cron} timezone={timezone} />}
    </form.Subscribe>
  )
}

function Schedule({ form, cron, timezone }: { form: TriggerForm; cron: string; timezone: string }) {
  const zones = React.useMemo(() => timeZones(timezone), [timezone])
  const zone = timezone || 'UTC'
  const asked = useDebounced({ cron: cron.trim(), timezone: zone }, 400)
  const preview = useQuery({
    queryKey: ['schedule-preview', asked.cron, asked.timezone],
    queryFn: ({ signal }) => api.post('/triggers/preview-schedule', { body: asked, signal }),
    enabled: asked.cron !== '',
    retry: false,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  })
  // The server's problems with what is typed now, next to the fields, until the form is sent.
  const problems = preview.isError && !preview.isFetching ? triggerErrors(preview.error instanceof ApiError ? preview.error.fieldErrors() : {}) : undefined
  const previewError = preview.isError && !preview.isFetching && !problems?.fields.cron && !problems?.fields.timezone ? errorMessage(preview.error) : undefined
  const words = describeCron(cron)
  const times = preview.isError ? undefined : preview.data?.times
  return (
    <div className="flex flex-col gap-4 rounded-md border border-subtle p-3 sm:p-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <form.Field name="cron" validators={{ onSubmit: ({ value }) => (value.trim() ? undefined : 'Enter when it runs') }}>
          {(f) => (
            <Field
              label="When"
              required
              hint="Cron: minute, hour, day of month, month and weekday, or @hourly, @daily, @weekly, @monthly."
              error={firstError(f.state.meta.errors) ?? problems?.fields.cron}
            >
              {(p) => (
                <Input
                  {...p}
                  className="font-mono"
                  autoCapitalize="none"
                  spellCheck={false}
                  maxLength={100}
                  placeholder="0 9 * * 1-5"
                  value={f.state.value}
                  onBlur={f.handleBlur}
                  onChange={(e) => f.handleChange(e.target.value)}
                />
              )}
            </Field>
          )}
        </form.Field>
        <form.Field name="timezone">
          {(f) => (
            <Field label="Time zone" error={firstError(f.state.meta.errors) ?? problems?.fields.timezone}>
              {(p) => (
                <NativeSelect {...p} value={f.state.value || 'UTC'} onChange={(e) => f.handleChange(e.target.value)}>
                  {zones.map((z) => (
                    <option key={z} value={z}>
                      {z.replaceAll('_', ' ')}
                    </option>
                  ))}
                </NativeSelect>
              )}
            </Field>
          )}
        </form.Field>
      </div>
      <section aria-label="When it fires" aria-live="polite" className="flex flex-col gap-1.5">
        <p className="flex items-center gap-2 text-[13px] font-medium text-primary">
          {words ?? (cron.trim() ? <span className="font-mono">{cron.trim()}</span> : 'Enter when it runs')}
          {words && <span className="font-normal text-muted">({zone.replaceAll('_', ' ')})</span>}
          {preview.isFetching && <Spinner size={12} label="Checking the schedule" />}
        </p>
        {previewError && <p className="text-meta font-normal text-danger-fg">{previewError}</p>}
        {times && times.length > 0 && (
          <ol aria-label="Next times" className="flex flex-col gap-0.5 text-meta font-normal text-secondary">
            {times.map((x) => (
              <li key={x} className="tabular">
                {atZone(x, zone)}
              </li>
            ))}
          </ol>
        )}
      </section>
      <form.Field name="missed">
        {(f) => (
          <Field label="After downtime" hint="What happens to the times that passed while Foreman was not running.">
            {(p) => (
              <NativeSelect {...p} value={f.state.value} onChange={(e) => f.handleChange(e.target.value as Values['missed'])}>
                <option value="skip">Skip the missed runs</option>
                <option value="once">Start the latest missed run once</option>
              </NativeSelect>
            )}
          </Field>
        )}
      </form.Field>
    </div>
  )
}

function WebhookFields({ form, isNew }: { form: TriggerForm; isNew: boolean }) {
  return (
    <div className="flex flex-col gap-4 rounded-md border border-subtle p-3 sm:p-4">
      {isNew && <p className="text-meta font-normal text-muted">Foreman makes an address and a secret for it. The secret is shown once, after it is added.</p>}
      <form.Field name="dedupe">
        {(f) => (
          <Field
            label="Delivery ID header"
            hint="A repeated value of this header starts nothing. Empty: Idempotency-Key, X-Request-Id or X-GitHub-Delivery, when sent."
            error={firstError(f.state.meta.errors)}
          >
            {(p) => (
              <Input
                {...p}
                className="font-mono"
                autoCapitalize="none"
                spellCheck={false}
                maxLength={64}
                placeholder="Idempotency-Key"
                value={f.state.value}
                onBlur={f.handleBlur}
                onChange={(e) => f.handleChange(e.target.value)}
              />
            )}
          </Field>
        )}
      </form.Field>
    </div>
  )
}

function PulseFields({ form }: { form: TriggerForm }) {
  return (
    <div className="flex flex-col gap-4 rounded-md border border-subtle p-3 sm:p-4">
      <form.Field name="subject" validators={{ onSubmit: ({ value }) => (value.trim() ? undefined : 'Enter the subjects to listen to') }}>
        {(f) => (
          <Field
            label="Subjects"
            required
            hint="Dot-separated, such as evt.feed.*.created: * stands for one token, a final > for the rest. Each event starts one run, once."
            error={firstError(f.state.meta.errors)}
          >
            {(p) => (
              <Input
                {...p}
                className="font-mono"
                autoCapitalize="none"
                spellCheck={false}
                maxLength={200}
                placeholder="evt.feed.*.created"
                value={f.state.value}
                onBlur={f.handleBlur}
                onChange={(e) => f.handleChange(e.target.value)}
              />
            )}
          </Field>
        )}
      </form.Field>
    </div>
  )
}

const code = (s: string) => (
  <code key={s} className="font-mono">
    {s}
  </code>
)

/** What a kind fills placeholders from, for the hint. */
function sources(kind: Kind): React.ReactNode {
  switch (kind) {
    case 'schedule':
      return <>{code('{{ schedule.time }}')} is the time it was due, such as 2026-12-21T07:00:00Z; {code('{{ trigger.name }}')} is this trigger’s name.</>
    case 'webhook':
      return (
        <>
          {code('{{ payload.feed.url }}')} reads the JSON body, {code('{{ headers.x-github-event }}')} a header (in lowercase) and {code('{{ query.ref }}')} the address’s query.
        </>
      )
    default:
      return (
        <>
          {code('{{ event.data.url }}')} reads the event’s JSON data; {code('{{ event.id }}')}, {code('{{ event.type }}')}, {code('{{ event.subject }}')}, {code('{{ event.source }}')} and{' '}
          {code('{{ event.time }}')} describe it, and {code('{{ trigger.name }}')} is this trigger’s name.
        </>
      )
  }
}

function MappingField({ form, kind, schema }: { form: TriggerForm; kind: Kind; schema: unknown }) {
  const suggested = suggestMapping(schema, kind)
  return (
    <form.Field name="input" validators={{ onSubmit: ({ value, fieldApi }) => parseMapping(value, fieldApi.form.getFieldValue('kind')).error }}>
      {(f) => {
        const parsed = parseMapping(f.state.value, kind)
        const roots = ROOTS[kind]
        return (
          <Field
            label="Input"
            hint={
              <>
                The run’s input as JSON. A text that is only a placeholder keeps the value’s type, and leaves the field out when the value is missing. {sources(kind)} The task checks the result against its input schema.
              </>
            }
            error={firstError(f.state.meta.errors)}
            aside={
              Object.keys(suggested).length > 0 && (
                <Button size="sm" variant="ghost" onClick={() => f.handleChange(JSON.stringify(suggested, null, 2))}>
                  <Wand2 aria-hidden="true" /> From the task’s input
                </Button>
              )
            }
          >
            {(p) => (
              <div className="flex flex-col gap-1.5">
                <React.Suspense fallback={<div className="flex min-h-32 items-center justify-center rounded-md border border-default">{<Spinner />}</div>}>
                  <CodeEditor
                    {...p}
                    label="Input"
                    language="json"
                    value={f.state.value}
                    onChange={f.handleChange}
                    onBlur={f.handleBlur}
                    className="min-h-32"
                    placeholder={kind === 'webhook' ? '{\n  "feed_url": "{{ payload.feed.url }}"\n}' : kind === 'schedule' ? '{\n  "since": "{{ schedule.time }}"\n}' : '{\n  "id": "…"\n}'}
                  />
                </React.Suspense>
                {roots && parsed.unknown.length > 0 && (
                  <p className="text-meta font-normal text-warning-fg">
                    {parsed.unknown.map((x) => `{{ ${x} }}`).join(', ')} {parsed.unknown.length === 1 ? 'is' : 'are'} not filled by a {kindLabel(kind).toLowerCase()}, so {parsed.unknown.length === 1 ? 'it stays' : 'they stay'} empty. It fills {joinRoots(roots)}.
                  </p>
                )}
              </div>
            )}
          </Field>
        )
      }}
    </form.Field>
  )
}

/** What a condition can read, for the hint. */
function conditionNames(kind: Kind): React.ReactNode {
  if (kind === 'webhook') return <>It reads {code('payload')}, {code('headers')} (in lowercase), {code('query')} and {code('trigger')}.</>
  return (
    <>
      It reads {code('event')}, with {code('event.data')}, {code('event.subject')} and the rest, and {code('trigger')}. A Pulse state’s changes arrive on {code('evt.pulse.state.changed.<name>')} with its
      value in {code('event.data.value')}.
    </>
  )
}

/** ConditionField is the expression a delivery must meet to start a run, checked by the server as it is typed. */
function ConditionField({ form, kind }: { form: TriggerForm; kind: Kind }) {
  return (
    <form.Field name="condition">
      {(f) => <Condition kind={kind} value={f.state.value} onChange={f.handleChange} onBlur={f.handleBlur} error={firstError(f.state.meta.errors)} />}
    </form.Field>
  )
}

function Condition({ kind, value, onChange, onBlur, error }: { kind: Kind; value: string; onChange: (v: string) => void; onBlur: () => void; error?: string }) {
  const asked = useDebounced({ kind, condition: value.trim() }, 400)
  const check = useQuery({
    queryKey: ['condition-check', asked.kind, asked.condition],
    queryFn: ({ signal }) => api.post('/triggers/check-condition', { body: { kind: asked.kind as 'webhook' | 'pulse', condition: asked.condition, data: {} }, signal }),
    enabled: asked.condition !== '',
    retry: false,
    staleTime: Infinity,
  })
  const stale = asked.condition !== value.trim()
  const problem = value.trim() && !stale && check.isError ? (check.error instanceof ApiError ? (triggerErrors(check.error.fieldErrors()).fields.condition ?? errorMessage(check.error)) : errorMessage(check.error)) : undefined
  return (
    <Field
      label="Condition"
      hint={
        <>
          Optional. An{' '}
          <a href="https://expr-lang.org/docs/language-definition" target="_blank" rel="noreferrer" className="text-accent-fg underline underline-offset-2">
            expr-lang
          </a>{' '}
          expression that must be true for a delivery to start a run; the rest are listed as filtered. {conditionNames(kind)} A field that is missing is nil: {code('(event.data?.value ?? 0) >= 30')} treats it as 0.
        </>
      }
      error={error ?? problem}
    >
      {(p) => (
        <div className="flex flex-col gap-1.5">
          <Input
            {...p}
            className="font-mono"
            autoCapitalize="none"
            spellCheck={false}
            maxLength={2000}
            placeholder={CONDITION_EXAMPLES[kind]}
            value={value}
            onBlur={onBlur}
            onChange={(e) => onChange(e.target.value)}
          />
          {value.trim() && (stale || check.isFetching) && <Spinner size={12} label="Checking the condition" />}
        </div>
      )}
    </Field>
  )
}

const joinRoots = (roots: string[]) => roots.map((r) => `${r}.…`).join(', ')
