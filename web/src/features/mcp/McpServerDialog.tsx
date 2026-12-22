import * as React from 'react'
import { useForm } from '@tanstack/react-form'
import { Plus, X } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button, IconButton } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Field } from '@/components/ui/field'
import { Input, Textarea } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { SwitchRow } from '@/features/agents/AgentDialog'
import { announce } from '@/lib/announce'
import { api, ApiError, type Versioned } from '@/lib/api/client'
import type { McpServer, McpServerInput } from '@/lib/api/types'
import { firstError, serverErrors } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'
import { headerMap, headerProblem, slugFrom, toolCount, typedSlug, urlProblem, validSlug, type HeaderRow } from './mcp'

interface Values {
  name: string
  slug: string
  url: string
  description: string
  allow_private: boolean
  enabled: boolean
  /** For a server that has headers: whether the rows below replace them. A new server always sends its rows. */
  replace: boolean
  headers: HeaderRow[]
}

const emptyRow = (): HeaderRow => ({ name: '', value: '' })

function toInput(v: Values, isNew: boolean): McpServerInput {
  return {
    name: v.name.trim(),
    slug: v.slug.trim(),
    url: v.url.trim(),
    description: v.description.trim(),
    enabled: v.enabled,
    allow_private: v.allow_private,
    // Left out, the stored headers stay; sent, they replace all of them.
    ...(isNew || v.replace ? { headers: headerMap(v.headers) } : {}),
  }
}

/** announceSaved tells how the save went: a server that could not be reached is kept, with the reason. */
function announceSaved(s: McpServer, isNew: boolean) {
  if (s.last_error) announce(`${s.name} was saved, but Foreman could not reach it: ${s.last_error}`, 'error')
  else announce(`${s.name} was ${isNew ? 'added' : 'changed'}. It offers ${toolCount(s.tools?.length ?? 0)}.`, 'success')
}

/** McpServerDialog adds an MCP server, or changes `server`, which carries the version to change. Header values are written, never read. */
export function McpServerDialog({ server, onClose }: { server?: Versioned<McpServer>; onClose: () => void }) {
  const s = server?.data
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent
        title={s ? `Change ${s.name}` : 'New MCP server'}
        description={s ? undefined : 'Foreman connects to it now and reads its tools. Tasks can then allow some of them.'}
        size="lg"
      >
        <McpServerForm server={server} onClose={onClose} />
      </DialogContent>
    </Dialog>
  )
}

function useServerForm(s: McpServer | undefined, send: (v: Values) => Promise<unknown>, onClose: () => void) {
  return useForm({
    defaultValues: {
      name: s?.name ?? '',
      slug: s?.slug ?? '',
      url: s?.url ?? '',
      description: s?.description ?? '',
      allow_private: s?.allow_private ?? false,
      enabled: s?.enabled ?? true,
      replace: false,
      headers: s ? [] : [emptyRow()],
    } as Values,
    canSubmitWhenInvalid: true,
    validators: {
      onSubmitAsync: async ({ value }) => {
        try {
          await send(value)
          return undefined
        } catch (e) {
          if (e instanceof ApiError && e.status === 412) return { form: 'Someone else changed this server after you opened it. Close this and open it again to see their version.', fields: {} }
          return serverErrors(e, ['name', 'slug', 'url', 'description', 'headers'])
        }
      },
    },
    onSubmit: onClose,
  })
}

type McpForm = ReturnType<typeof useServerForm>

function McpServerForm({ server, onClose }: { server?: Versioned<McpServer>; onClose: () => void }) {
  const s = server?.data
  const slugTouched = React.useRef(!!s)
  const save = useAppMutation({
    mutationFn: (v: Values) =>
      s ? api.put('/mcp-servers/{id}', { path: { id: s.id }, ifMatch: server!.etag, body: toInput(v, false) }) : api.post('/mcp-servers', { body: toInput(v, true) }),
    invalidate: [['mcp-servers']],
    onSuccess: (saved) => announceSaved(saved, !s),
    silentErrors: true,
    // The variables hold header values: keep them out of the cache.
    forget: true,
  })
  const form = useServerForm(s, (v) => save.mutateAsync(v), onClose)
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
      <form.Subscribe selector={(st) => firstError(st.errors)}>{(error) => error && <Notice tone="danger">{error}</Notice>}</form.Subscribe>
      <div className="grid gap-4 sm:grid-cols-2">
        <form.Field
          name="name"
          validators={{ onSubmit: ({ value }) => (value.trim() ? undefined : 'Enter a name') }}
          listeners={{ onChange: ({ value }) => !slugTouched.current && form.setFieldValue('slug', slugFrom(value)) }}
        >
          {(f) => (
            <Field label="Name" required hint="How people know it, such as GitHub." error={firstError(f.state.meta.errors)}>
              {(p) => <Input {...p} autoComplete="off" value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
            </Field>
          )}
        </form.Field>
        <form.Field name="slug" validators={{ onSubmit: ({ value }) => (validSlug(value.trim()) ? undefined : 'Lowercase letters, digits and single dashes, starting with a letter') }}>
          {(f) => (
            <Field
              label="Slug"
              required
              hint={s ? 'Tasks name the server by it: a new slug leaves their grants pointing at nothing.' : 'Runs see its tools as mcp__slug__tool.'}
              error={firstError(f.state.meta.errors)}
            >
              {(p) => (
                <Input
                  {...p}
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  maxLength={40}
                  className="font-mono"
                  placeholder="github"
                  value={f.state.value}
                  onBlur={f.handleBlur}
                  onChange={(e) => {
                    slugTouched.current = true
                    f.handleChange(typedSlug(e.target.value))
                  }}
                />
              )}
            </Field>
          )}
        </form.Field>
      </div>
      <form.Field name="url" validators={{ onSubmit: ({ value, fieldApi }) => urlProblem(value, fieldApi.form.getFieldValue('allow_private')) }}>
        {(f) => (
          <Field label="Address" required hint="Its streamable HTTP endpoint." error={firstError(f.state.meta.errors)}>
            {(p) => (
              <Input
                {...p}
                type="url"
                inputMode="url"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="https://mcp.example.com/mcp"
                value={f.state.value}
                onBlur={f.handleBlur}
                onChange={(e) => f.handleChange(e.target.value)}
              />
            )}
          </Field>
        )}
      </form.Field>
      <form.Field name="description">
        {(f) => (
          <Field label="Description" hint="What its tools are for, for the people who write tasks." error={firstError(f.state.meta.errors)}>
            {(p) => <Textarea {...p} minRows={2} maxLength={1000} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      <Headers form={form} stored={s?.header_names ?? []} isNew={!s} />
      <form.Field name="allow_private">
        {(f) => (
          <SwitchRow
            label="On this machine or a private network"
            hint="Lets Foreman reach a local or private address. Plain http works only with this on."
            checked={f.state.value}
            onChange={f.handleChange}
          />
        )}
      </form.Field>
      <form.Field name="enabled">{(f) => <SwitchRow label="Enabled" hint="Runs may call its tools." checked={f.state.value} onChange={f.handleChange} />}</form.Field>
      {s && !!s.tools?.length && <ToolList tools={s.tools} />}
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(st) => st.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Connecting…' : s ? 'Save' : 'Add server'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}

/**
 * Headers shows the names of the stored headers, never their values. New rows
 * replace all of them; for a new server they are shown at once.
 */
function Headers({ form, stored, isNew }: { form: McpForm; stored: string[]; isNew: boolean }) {
  const legend = React.useId()
  return (
    <form.Subscribe selector={(st) => st.values.replace}>
      {(replace) => (
        <fieldset aria-labelledby={legend} className="flex flex-col gap-2">
          <span id={legend} className="text-meta text-secondary">
            Headers
          </span>
          {!isNew && !replace ? (
            <>
              {stored.length ? (
                <ul aria-label="Stored headers" className="flex flex-wrap gap-1.5">
                  {stored.map((n) => (
                    <li key={n}>
                      <Badge className="font-mono">{n}</Badge>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-[13px] text-secondary">None.</p>
              )}
              <p className="text-meta font-normal text-muted">{stored.length ? 'Their values are hidden. ' : ''}Foreman sends them with every request; runs never see them.</p>
              <div>
                <Button
                  size="sm"
                  onClick={() => {
                    form.setFieldValue('headers', stored.length ? stored.map((name) => ({ name, value: '' })) : [emptyRow()])
                    form.setFieldValue('replace', true)
                  }}
                >
                  Replace headers
                </Button>
              </div>
            </>
          ) : (
            <form.Field name="headers" validators={{ onSubmit: ({ value }) => headerProblem(value) }}>
              {(f) => {
                const rows = f.state.value
                const error = firstError(f.state.meta.errors)
                const change = (i: number, patch: Partial<HeaderRow>) => f.handleChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)))
                return (
                  <>
                    {rows.map((r, i) => (
                      <div key={i} className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto] items-center gap-2">
                        <Input
                          aria-label={`Name of header ${i + 1}`}
                          aria-invalid={error ? true : undefined}
                          autoComplete="off"
                          autoCapitalize="none"
                          spellCheck={false}
                          className="font-mono"
                          placeholder="Authorization"
                          value={r.name}
                          onChange={(e) => change(i, { name: e.target.value })}
                        />
                        <Input
                          aria-label={`Value of header ${i + 1}`}
                          aria-invalid={error ? true : undefined}
                          type="password"
                          autoComplete="off"
                          autoCapitalize="none"
                          spellCheck={false}
                          data-1p-ignore
                          data-lpignore="true"
                          placeholder="Bearer …"
                          value={r.value}
                          onChange={(e) => change(i, { value: e.target.value })}
                        />
                        <IconButton label={`Remove header ${i + 1}`} icon={<X />} size="icon-sm" tooltip={false} onClick={() => f.handleChange(rows.filter((_, j) => j !== i))} />
                      </div>
                    ))}
                    {error ? (
                      <p className="text-meta font-normal text-danger-fg">{error}</p>
                    ) : (
                      <p className="text-meta font-normal text-muted">
                        {isNew
                          ? 'Sent with every request, such as an Authorization header with a token. Stored encrypted; the values are not shown again.'
                          : rows.length
                            ? 'These replace every stored header. The values are not shown again.'
                            : 'Saved like this, the server gets no headers.'}
                      </p>
                    )}
                    <div className="flex flex-wrap gap-2">
                      <Button size="sm" onClick={() => f.handleChange([...rows, emptyRow()])}>
                        <Plus aria-hidden="true" /> Add header
                      </Button>
                      {!isNew && (
                        <Button
                          size="sm"
                          variant="ghost"
                          onClick={() => {
                            form.setFieldValue('replace', false)
                            f.handleChange([])
                          }}
                        >
                          Keep the stored headers
                        </Button>
                      )}
                    </div>
                  </>
                )
              }}
            </form.Field>
          )}
        </fieldset>
      )}
    </form.Subscribe>
  )
}

/** ToolList shows what a server offers, as Foreman last read it. */
export function ToolList({ tools, className }: { tools: NonNullable<McpServer['tools']>; className?: string }) {
  return (
    <ul aria-label="Tools" className={className ?? 'flex flex-col divide-y divide-subtle rounded-md border border-subtle'}>
      {tools.map((t) => (
        <li key={t.name} className="flex min-w-0 flex-col gap-0.5 px-3 py-2">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="font-mono text-[13px] break-all text-primary">{t.name}</span>
            {t.title && <span className="text-[13px] text-secondary">{t.title}</span>}
            {t.read_only && <Badge tone="success">Read-only</Badge>}
          </span>
          {t.description && <span className="line-clamp-3 text-meta font-normal text-muted">{t.description}</span>}
        </li>
      ))}
    </ul>
  )
}
