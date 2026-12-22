import * as React from 'react'
import { useForm } from '@tanstack/react-form'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { Dialog, DialogContent, DialogFooter } from '@/components/ui/dialog'
import { Field } from '@/components/ui/field'
import { Input, Textarea } from '@/components/ui/input'
import { Notice } from '@/components/ui/notice'
import { Switch } from '@/components/ui/switch'
import { api, ApiError, type Versioned } from '@/lib/api/client'
import type { Agent, AgentCreated, AgentInput } from '@/lib/api/types'
import { firstError, serverErrors } from '@/lib/form'
import { useAppMutation } from '@/lib/mutation'
import { formatLabels, parseLabels } from './labels'

/** The command that starts an agent; the server is this page's own address. */
export const agentCommand = (token?: string, server = window.location.origin) =>
  `${token ? `export FOREMAN_AGENT_TOKEN='${token}'\n` : ''}foreman-agent run --server ${server}`

/** AgentDialog adds an agent and then shows its token, once; or changes `agent`, which carries the version to change. */
export function AgentDialog({ agent, onClose }: { agent?: Versioned<Agent>; onClose: () => void }) {
  const [created, setCreated] = React.useState<AgentCreated>()
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      {created ? (
        <AgentTokenContent created={created} onClose={onClose} />
      ) : (
        <DialogContent
          title={agent ? `Change ${agent.data.name}` : 'New execution agent'}
          description={agent ? undefined : 'An agent runs tasks in containers on a Docker host. You get the token it signs in with next.'}
          size="lg"
        >
          <AgentForm agent={agent} onCreated={setCreated} onClose={onClose} />
        </DialogContent>
      )}
    </Dialog>
  )
}

/** AgentTokenDialog shows the token a rotation returned, once. */
export function AgentTokenDialog({ created, onClose }: { created: AgentCreated; onClose: () => void }) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <AgentTokenContent created={created} onClose={onClose} />
    </Dialog>
  )
}

function AgentTokenContent({ created, onClose }: { created: AgentCreated; onClose: () => void }) {
  return (
    <DialogContent
      title={`Copy the token of ${created.name} now`}
      description="It is shown only once. Whoever has it can take runs, with their prompts and credentials, as this agent."
      size="lg"
      // A click beside the dialog must not lose the token.
      onInteractOutside={(e) => e.preventDefault()}
    >
      <div className="flex flex-col gap-4">
        <CodeBlock caption="Agent token" code={created.token} copyLabel="Copy token" />
        <CodeBlock caption="Start it on a host with Docker" code={agentCommand(created.token, created.server_url)} copyLabel="Copy command" />
        <p className="text-meta font-normal text-muted">
          Or keep the token in a file and pass <code className="font-mono">--token-file</code>. The agent shows as online once it connects.
        </p>
      </div>
      <DialogFooter>
        <Button variant="primary" onClick={onClose}>
          I have copied it
        </Button>
      </DialogFooter>
    </DialogContent>
  )
}

interface Values {
  name: string
  max_runs: string
  labels: string
  enabled: boolean
  draining: boolean
}

function toInput(v: Values): AgentInput {
  return { name: v.name.trim().toLowerCase(), max_runs: Number(v.max_runs), labels: parseLabels(v.labels).labels ?? {}, enabled: v.enabled, draining: v.draining }
}

function AgentForm({ agent, onCreated, onClose }: { agent?: Versioned<Agent>; onCreated: (c: AgentCreated) => void; onClose: () => void }) {
  const a = agent?.data
  const save = useAppMutation({
    mutationFn: (v: Values) =>
      a ? api.put('/agents/{id}', { path: { id: a.id }, ifMatch: agent!.etag, body: toInput(v) }) : api.post('/agents', { body: toInput(v) }),
    invalidate: [['agents']],
    success: (_, v) => (a ? `${v.name.trim()} was changed.` : `${v.name.trim()} was added.`),
    silentErrors: true,
    // The answer to a create holds the token.
    forget: true,
    onSuccess: (data) => (a ? onClose() : onCreated(data as AgentCreated)),
  })
  const form = useForm({
    defaultValues: { name: a?.name ?? '', max_runs: String(a?.max_runs ?? 2), labels: formatLabels(a?.labels), enabled: a?.enabled ?? true, draining: a?.draining ?? false } as Values,
    canSubmitWhenInvalid: true,
    validators: {
      onSubmitAsync: async ({ value }) => {
        try {
          await save.mutateAsync(value)
          return undefined
        } catch (e) {
          if (e instanceof ApiError && e.status === 412) return { form: 'Someone else changed this agent after you opened it. Close this and open it again to see their version.', fields: {} }
          return serverErrors(e, ['name', 'max_runs', 'labels'])
        }
      },
    },
  })
  return (
    <form
      noValidate
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        void form.handleSubmit()
      }}
    >
      <form.Subscribe selector={(s) => firstError(s.errors)}>{(error) => error && <Notice tone="danger">{error}</Notice>}</form.Subscribe>
      <div className="grid gap-4 sm:grid-cols-[2fr_1fr]">
        <form.Field
          name="name"
          validators={{ onSubmit: ({ value }) => (!value.trim() ? 'Enter a name' : /^[a-z0-9]+(-[a-z0-9]+)*$/.test(value.trim().toLowerCase()) ? undefined : 'Lower-case words joined by dashes, such as docker-1') }}
        >
          {(f) => (
            <Field label="Name" required hint="Lower-case letters, digits and dashes, such as docker-1." error={firstError(f.state.meta.errors)}>
              {(p) => (
                <Input {...p} autoComplete="off" autoCapitalize="none" spellCheck={false} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value.toLowerCase())} />
              )}
            </Field>
          )}
        </form.Field>
        <form.Field
          name="max_runs"
          validators={{
            onSubmit: ({ value }) => {
              const n = Number(value)
              return Number.isInteger(n) && n >= 1 && n <= 256 ? undefined : 'Between 1 and 256'
            },
          }}
        >
          {(f) => (
            <Field label="Runs at once" required hint="1 to 256." error={firstError(f.state.meta.errors)}>
              {(p) => <Input {...p} type="number" inputMode="numeric" min={1} max={256} value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
            </Field>
          )}
        </form.Field>
      </div>
      <form.Field name="labels" validators={{ onSubmit: ({ value }) => parseLabels(value).error }}>
        {(f) => (
          <Field label="Labels" hint="One key=value per line. A task can require labels, such as gpu=true, to run only here." error={firstError(f.state.meta.errors)}>
            {(p) => <Textarea {...p} mono minRows={2} maxRows={8} spellCheck={false} placeholder="gpu=true" value={f.state.value} onBlur={f.handleBlur} onChange={(e) => f.handleChange(e.target.value)} />}
          </Field>
        )}
      </form.Field>
      {a && (
        <div className="flex flex-col gap-3">
          <form.Field name="enabled">{(f) => <SwitchRow label="Enabled" hint="A disabled agent finishes its runs and takes no new ones." checked={f.state.value} onChange={f.handleChange} />}</form.Field>
          <form.Field name="draining">
            {(f) => <SwitchRow label="Draining" hint="Finishes what it has and takes nothing new, such as before maintenance of the host." checked={f.state.value} onChange={f.handleChange} />}
          </form.Field>
        </div>
      )}
      <DialogFooter className="mt-2">
        <Button onClick={onClose}>Cancel</Button>
        <form.Subscribe selector={(s) => s.isSubmitting}>
          {(busy) => (
            <Button type="submit" variant="primary" disabled={busy}>
              {busy ? 'Saving…' : a ? 'Save' : 'Add agent'}
            </Button>
          )}
        </form.Subscribe>
      </DialogFooter>
    </form>
  )
}

export function SwitchRow({ label, hint, checked, onChange }: { label: string; hint?: string; checked: boolean; onChange: (v: boolean) => void }) {
  const id = React.useId()
  return (
    <div className="flex items-start gap-3">
      <Switch id={id} checked={checked} onCheckedChange={onChange} className="mt-0.5" aria-describedby={hint ? `${id}-hint` : undefined} />
      <div>
        <label htmlFor={id} className="text-[13px] font-medium text-primary">
          {label}
        </label>
        {hint && (
          <p id={`${id}-hint`} className="text-meta font-normal text-muted">
            {hint}
          </p>
        )}
      </div>
    </div>
  )
}
