import { useForm } from '@tanstack/react-form'
import { useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/feedback'
import { Field } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { Segmented } from '@/components/ui/segmented'
import { SwitchRow } from '@/features/agents/AgentDialog'
import { ApiError, api, errorMessage, type Versioned } from '@/lib/api/client'
import { credentialsQuery } from '@/lib/api/queries'
import type { Credential, Pool } from '@/lib/api/types'
import { firstError } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'
import { KINDS } from './CredentialDialog'
import { Health } from './Health'
import { PRIORITY_MAX, PRIORITY_MIN, STRATEGIES, poolErrors, priorityError, toPoolInput, toPoolValues, toggleMember, type MemberValue, type PoolValues, type Strategy } from './pools'

interface Props {
  /** The pool to change, with the version the change names; a new one when left out. */
  pool?: Versioned<Pool>
  /** A new pool starts as the default when there is none yet. */
  firstPool?: boolean
  onClose: () => void
}

/** PoolDialog adds a credential pool, or changes one. */
export function PoolDialog({ pool, firstPool, onClose }: Props) {
  const p = pool?.data
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        title={p ? `Change ${p.name}` : 'New pool'}
        description={p ? undefined : 'Credentials that runs take turns with. A run takes one usable member; disabled, cooling-down, rejected or busy members are skipped.'}
        size="lg"
      >
        <PoolForm pool={pool} firstPool={firstPool} onClose={onClose} />
      </DialogContent>
    </Dialog>
  )
}

function PoolForm({ pool, firstPool, onClose }: Props) {
  const p = pool?.data
  const credentials = useQuery(credentialsQuery)
  const save = useAppMutation({
    mutationFn: (v: PoolValues) => {
      const body = toPoolInput(v)
      return p ? api.put('/pools/{id}', { path: { id: p.id }, ifMatch: pool!.etag, body }) : api.post('/pools', { body })
    },
    invalidate: [['pools']],
    success: (_, v) => (p ? `${v.name.trim()} was changed.` : `${v.name.trim()} was added.`),
    silentErrors: true,
  })
  const form = useForm({
    defaultValues: toPoolValues(p, firstPool),
    canSubmitWhenInvalid: true,
    validators: {
      onSubmitAsync: async ({ value }) => {
        try {
          await save.mutateAsync(value)
          return undefined
        } catch (e) {
          if (e instanceof ApiError && e.status === 412) return { form: 'Someone else changed this pool after you opened it. Close this and open it again to see their version.', fields: {} }
          const out = poolErrors(e instanceof ApiError ? e.fieldErrors() : {})
          if (!out.form && !Object.keys(out.fields).length) out.form = errorMessage(e)
          return out
        }
      },
    },
    onSubmit: onClose,
  })
  return (
    <form
      noValidate
      autoComplete="off"
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        void form.handleSubmit()
      }}
    >
      <form.Subscribe selector={(s) => firstError(s.errors)}>{(error) => error && <Notice tone="danger">{error}</Notice>}</form.Subscribe>
      <form.Field name="name" validators={{ onSubmit: ({ value }) => (value.trim() ? undefined : 'Enter a name') }}>
        {(f) => (
          <Field label="Name" required hint="Such as team-subscriptions or production." error={firstError(f.state.meta.errors)}>
            {(props) => <Input {...props} maxLength={100} autoComplete="off" spellCheck={false} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      <form.Field name="strategy">
        {(f) => (
          <div className="flex flex-col items-start gap-1.5">
            <span aria-hidden="true" className="text-meta text-secondary">
              Order
            </span>
            <Segmented label="Order" value={f.state.value} onValueChange={(s: Strategy) => f.handleChange(s)} options={STRATEGIES.map((s) => ({ value: s.value, label: s.label }))} />
            <p className="text-meta font-normal text-muted">{STRATEGIES.find((s) => s.value === f.state.value)?.hint}</p>
            {firstError(f.state.meta.errors) && <p className="text-meta font-normal text-danger-fg">{firstError(f.state.meta.errors)}</p>}
          </div>
        )}
      </form.Field>
      <form.Subscribe selector={(s) => s.values.strategy}>
        {(strategy) => (
          <form.Field
            name="members"
            validators={{
              onSubmit: ({ value }) => (strategy === 'priority' ? value.map((m) => priorityError(m.priority)).find(Boolean) : undefined),
            }}
          >
            {(f) => (
              <Members
                credentials={credentials.data}
                failed={credentials.isError}
                value={f.state.value}
                onChange={f.handleChange}
                priority={strategy === 'priority'}
                error={firstError(f.state.meta.errors)}
              />
            )}
          </form.Field>
        )}
      </form.Subscribe>
      <form.Field name="default">
        {(f) => <SwitchRow label="Default pool" hint="Tasks that choose no pool or credential use it. Only one pool is the default: this replaces the current one." checked={f.state.value} onChange={f.handleChange} />}
      </form.Field>
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(s) => s.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Saving…' : p ? 'Save' : 'Add pool'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}

/** Members is the list of credentials to tick, with a priority for each one ticked when the pool goes by priority. */
function Members({
  credentials,
  failed,
  value,
  onChange,
  priority,
  error,
}: {
  credentials: Credential[] | undefined
  failed: boolean
  value: MemberValue[]
  onChange: (v: MemberValue[]) => void
  priority: boolean
  error?: string
}) {
  const order = credentials?.map((c) => c.id) ?? []
  const errId = 'pool-members-error'
  return (
    <fieldset aria-describedby={error ? errId : undefined} className="flex min-w-0 flex-col gap-1.5">
      <legend className="mb-1.5 text-meta text-secondary">Members</legend>
      {failed ? (
        <Notice tone="danger">The credentials could not be loaded.</Notice>
      ) : !credentials ? (
        <Skeleton className="h-24" />
      ) : credentials.length === 0 ? (
        <p className="text-[13px] text-muted">There are no credentials yet. Add one first, then put it in a pool.</p>
      ) : (
        <ul aria-label="Credentials" className="flex flex-col divide-y divide-subtle overflow-hidden rounded-md border border-subtle">
          {credentials.map((c) => {
            const m = value.find((x) => x.credential === c.id)
            const id = `pool-member-${c.id}`
            const bad = m && priority ? priorityError(m.priority) : undefined
            return (
              <li key={c.id} className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2">
                <Checkbox id={id} checked={!!m} onCheckedChange={(on) => onChange(toggleMember(value, c.id, on === true, order))} />
                <label htmlFor={id} className="flex min-w-0 flex-1 flex-col">
                  <span className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-primary">
                    <span className="truncate">{c.name}</span>
                  </span>
                  <span className="text-meta font-normal text-muted">
                    {KINDS[c.kind].label} · <span className="font-mono">{c.hint}</span>
                    {!c.enabled && ' · Disabled'}
                  </span>
                </label>
                <Health c={c} />
                {m && priority && (
                  <div className="flex items-center gap-2">
                    <span aria-hidden="true" className="text-meta text-secondary">
                      Priority
                    </span>
                    <Input
                      aria-label={`Priority of ${c.name}`}
                      aria-invalid={bad ? true : undefined}
                      type="number"
                      inputMode="numeric"
                      min={PRIORITY_MIN}
                      max={PRIORITY_MAX}
                      step={1}
                      className="w-20 tabular"
                      value={m.priority}
                      onChange={(e) => onChange(value.map((x) => (x.credential === c.id ? { ...x, priority: e.target.value } : x)))}
                    />
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
      {priority && !!credentials?.length && !error && <p className="text-meta font-normal text-muted">Higher goes first. Members with the same priority take turns.</p>}
      {error && (
        <p id={errId} className="text-meta font-normal text-danger-fg">
          {error}
        </p>
      )}
    </fieldset>
  )
}
