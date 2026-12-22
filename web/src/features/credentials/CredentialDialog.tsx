import { useForm } from '@tanstack/react-form'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Field } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { Segmented } from '@/components/ui/segmented'
import { SwitchRow } from '@/features/agents/AgentDialog'
import { api, ApiError, type Versioned } from '@/lib/api/client'
import type { Credential, CredentialInput } from '@/lib/api/types'
import { firstError, serverErrors } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'

export type CredentialKind = Credential['kind']

export const KINDS: Record<CredentialKind, { label: string; secret: string; hint: string }> = {
  api_key: { label: 'API key', secret: 'API key', hint: 'An Anthropic API key, sk-ant-api…. It stays on the server; runs reach the API through Foreman.' },
  oauth_token: {
    label: 'OAuth token',
    secret: 'OAuth token',
    hint: 'A Claude subscription token from claude setup-token, sk-ant-oat…. It is given to the run.',
  },
}

export const DEFAULT_BASE_URL = 'https://api.anthropic.com'

interface Values {
  name: string
  kind: CredentialKind
  secret: string
  base_url: string
  models: string
  max_runs: string
  enabled: boolean
}

function toInput(v: Values): CredentialInput {
  const models = v.models
    .split(/[\s,]+/)
    .map((m) => m.trim())
    .filter(Boolean)
  return {
    name: v.name.trim(),
    kind: v.kind,
    enabled: v.enabled,
    models,
    max_runs: Number(v.max_runs) || 0,
    ...(v.kind === 'api_key' && v.base_url.trim() ? { base_url: v.base_url.trim() } : {}),
    // Left out, the stored secret stays.
    ...(v.secret.trim() ? { secret: v.secret.trim() } : {}),
  }
}

/** CredentialDialog adds a credential, or changes `credential`, which carries the version to change. The secret is written, never read. */
export function CredentialDialog({ credential, onClose }: { credential?: Versioned<Credential>; onClose: () => void }) {
  const c = credential?.data
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        title={c ? `Change ${c.name}` : 'New credential'}
        description={c ? undefined : 'Runs sign in to the model provider with it. Once saved, its value is never shown again.'}
        size="lg"
      >
        <CredentialForm credential={credential} onClose={onClose} />
      </DialogContent>
    </Dialog>
  )
}

function CredentialForm({ credential, onClose }: { credential?: Versioned<Credential>; onClose: () => void }) {
  const c = credential?.data
  const save = useAppMutation({
    mutationFn: (v: Values) =>
      c ? api.put('/credentials/{id}', { path: { id: c.id }, ifMatch: credential!.etag, body: toInput(v) }) : api.post('/credentials', { body: toInput(v) }),
    invalidate: [['credentials']],
    success: (_, v) => (c ? `${v.name.trim()} was changed.` : `${v.name.trim()} was added.`),
    silentErrors: true,
    // The variables hold the secret: keep them out of the cache.
    forget: true,
  })
  const form = useForm({
    defaultValues: {
      name: c?.name ?? '',
      kind: c?.kind ?? 'api_key',
      secret: '',
      base_url: c?.base_url ?? '',
      models: (c?.models ?? []).join(', '),
      max_runs: String(c?.max_runs ?? 0),
      enabled: c?.enabled ?? true,
    } as Values,
    canSubmitWhenInvalid: true,
    validators: {
      onSubmitAsync: async ({ value }) => {
        try {
          await save.mutateAsync(value)
          return undefined
        } catch (e) {
          if (e instanceof ApiError && e.status === 412) return { form: 'Someone else changed this credential after you opened it. Close this and open it again to see their version.', fields: {} }
          return serverErrors(e, ['name', 'kind', 'secret', 'base_url', 'models', 'max_runs'])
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
          <Field label="Name" required hint="Which account it belongs to, such as team-max or anthropic-prod." error={firstError(f.state.meta.errors)}>
            {(p) => <Input {...p} autoComplete="off" spellCheck={false} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      <form.Field name="kind">
        {(f) => (
          <div className="flex flex-col items-start gap-1.5">
            <span className="text-meta text-secondary">Kind</span>
            <Segmented
              label="Kind"
              value={f.state.value}
              onValueChange={(k: CredentialKind) => f.handleChange(k)}
              options={(Object.keys(KINDS) as CredentialKind[]).map((k) => ({ value: k, label: KINDS[k].label }))}
            />
            <p className="text-meta font-normal text-muted">{KINDS[f.state.value].hint}</p>
          </div>
        )}
      </form.Field>
      <form.Subscribe selector={(s) => s.values.kind}>
        {(kind) => (
          <form.Field
            name="secret"
            validators={{
              onSubmit: ({ value }) => {
                const s = value.trim()
                if (!s) return c ? undefined : `Enter the ${KINDS[kind].secret}`
                return s.length < 16 ? 'Too short to be a key or token' : undefined
              },
            }}
          >
            {(f) => (
              <Field
                label={c ? `New ${KINDS[kind].secret}` : KINDS[kind].secret}
                required={!c}
                hint={c ? `Leave empty to keep the stored one, ending ${c.hint.replace(/^…/, '')}.` : 'Stored encrypted. It is not shown again.'}
                error={firstError(f.state.meta.errors)}
              >
                {(p) => (
                  <Input
                    {...p}
                    type="password"
                    autoComplete="new-password"
                    autoCapitalize="none"
                    spellCheck={false}
                    data-1p-ignore
                    data-lpignore="true"
                    value={f.state.value}
                    onBlur={f.handleBlur}
                    onChange={(e) => f.handleChange(e.target.value)}
                  />
                )}
              </Field>
            )}
          </form.Field>
        )}
      </form.Subscribe>
      <form.Subscribe selector={(s) => s.values.kind}>
        {(kind) =>
          kind === 'api_key' && (
            <form.Field name="base_url">
              {(f) => (
                <Field label="Endpoint" hint="Another Messages API endpoint, such as a gateway. Leave empty for Anthropic." error={firstError(f.state.meta.errors)}>
                  {(p) => (
                    <Input {...p} type="url" inputMode="url" autoComplete="off" spellCheck={false} placeholder={DEFAULT_BASE_URL} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />
                  )}
                </Field>
              )}
            </form.Field>
          )
        }
      </form.Subscribe>
      <div className="grid gap-4 sm:grid-cols-[2fr_1fr]">
        <form.Field name="models">
          {(f) => (
            <Field label="Models" hint="Only for these models, separated by commas. Leave empty for any." error={firstError(f.state.meta.errors)}>
              {(p) => <Input {...p} autoComplete="off" spellCheck={false} placeholder="Any model" value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
            </Field>
          )}
        </form.Field>
        <form.Field
          name="max_runs"
          validators={{
            onSubmit: ({ value }) => {
              const n = Number(value || 0)
              return Number.isInteger(n) && n >= 0 ? undefined : 'A whole number, 0 or more'
            },
          }}
        >
          {(f) => (
            <Field label="Runs at once" hint="0: no limit." error={firstError(f.state.meta.errors)}>
              {(p) => <Input {...p} type="number" inputMode="numeric" min={0} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
            </Field>
          )}
        </form.Field>
      </div>
      <form.Field name="enabled">{(f) => <SwitchRow label="Enabled" hint="Runs may use it." checked={f.state.value} onChange={f.handleChange} />}</form.Field>
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(s) => s.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Saving…' : c ? 'Save' : 'Add credential'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}
