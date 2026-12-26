import * as React from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useBlocker, useNavigate } from '@tanstack/react-router'
import { Archive } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { Input, NativeSelect } from '@/components/ui/input'
import { Field } from '@/components/ui/field'
import { Notice } from '@/components/ui/notice'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ApiError, api, errorMessage, type Versioned } from '@/lib/api/client'
import { containerSettingsQuery, credentialsQuery, imagesQuery, poolsQuery, runSettingsQuery, triggersQuery } from '@/lib/api/queries'
import type { Task } from '@/lib/api/types'
import { announce } from '@/lib/announce'
import { EFFORTS, MODELS } from '@/lib/models'
import { useIsMobile } from '@/lib/platform'
import { useCan } from '@/lib/session'
import { cn } from '@/lib/utils'
import {
  COMMON_TOOLS,
  STORAGE_DEFAULT_MB,
  TABS,
  credentialChoice,
  fieldFor,
  fromDraft,
  keepsState,
  oneAtATime,
  overlapsRuns,
  setIn,
  tabOf,
  toDraft,
  withCredentialChoice,
  withPersistence,
  type Errors,
  type Persistence as Keep,
  type TabId,
} from './draft'
import { CheckList, CodeField, EditorProvider, Group, NumberField, Row, SelectField, SwitchField, TextAreaField, TextField, useEditor } from './fields'
import { TaskTriggers } from '@/features/triggers/TaskTriggers'
import { McpGrants } from './McpGrants'
import { PromptPreview } from './PromptPreview'

interface Props {
  /** The task to change; a new one when left out. */
  task?: Versioned<Task>
  tab: TabId
  onTab: (t: TabId) => void
  readOnly?: boolean
}

const slugify = (v: string) =>
  v
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-{2,}/g, '-')

/**
 * TaskEditor edits a task in tabs. Changes are kept in the page until saved;
 * a save makes a new revision and names the version it was based on, so two
 * people cannot overwrite each other unnoticed.
 */
export function TaskEditor({ task, tab, onTab, readOnly = false }: Props) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const mobile = useIsMobile()
  const [base, setBase] = React.useState(task)
  const [initial, setInitial] = React.useState(() => toDraft(task?.data))
  const [draft, setDraft] = React.useState(initial)
  const [errors, setErrors] = React.useState<Errors>({})
  const [formError, setFormError] = React.useState<string>()
  const [conflict, setConflict] = React.useState(false)
  const [saving, setSaving] = React.useState(false)
  const dirty = React.useMemo(() => JSON.stringify(draft) !== JSON.stringify(initial), [draft, initial])

  // Someone else saved: take their version while nothing is changed here.
  React.useEffect(() => {
    if (!task || task.etag === base?.etag) return
    if (dirty) return setConflict(true)
    const d = toDraft(task.data)
    setBase(task)
    setInitial(d)
    setDraft(d)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only a new version from the server matters
  }, [task?.etag])

  const set = React.useCallback((path: string, value: unknown) => {
    setDraft((d) => setIn(d, path, value))
    // A value replaced whole takes the problems of what is inside it along.
    const stale = (k: string) => k === path || k.startsWith(path + '.')
    setErrors((e) => (Object.keys(e).some(stale) ? Object.fromEntries(Object.entries(e).filter(([k]) => !stale(k))) : e))
  }, [])

  const showErrors = (e: Errors) => {
    setErrors(e)
    const first = Object.keys(e).map(tabOf).find(Boolean)
    if (first && first !== tab && !Object.keys(e).some((k) => tabOf(k) === tab)) onTab(first)
  }

  const save = async () => {
    setFormError(undefined)
    const out = fromDraft(draft)
    if (out.errors) return showErrors(out.errors)
    setSaving(true)
    try {
      const saved = base ? await api.putVersioned('/tasks/{task}', { path: { task: base.data.id }, ifMatch: base.etag, body: out.input }) : await api.postVersioned('/tasks', { body: out.input })
      const d = toDraft(saved.data)
      setBase(saved)
      setInitial(d)
      setDraft(d)
      setErrors({})
      setConflict(false)
      qc.setQueryData(['tasks', 'one', saved.data.slug], saved)
      void qc.invalidateQueries({ queryKey: ['tasks'] })
      announce(base ? (saved.data.revision === base.data.revision ? `${saved.data.spec.name} was saved.` : `${saved.data.spec.name} was saved as revision ${saved.data.revision}.`) : `${saved.data.spec.name} was created.`, 'success')
      if (!base || saved.data.slug !== base.data.slug) {
        leaving.current = true
        void navigate({ to: '/tasks/$task', params: { task: saved.data.slug }, search: { tab }, replace: !!base }).finally(() => (leaving.current = false))
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 412) {
        setConflict(true)
        setFormError('Someone else saved this task after you opened it. Reload it to see their version, then make your change again.')
      } else if (e instanceof ApiError && e.fields.length) {
        const mapped: Errors = {}
        const rest: string[] = []
        for (const [k, m] of Object.entries(e.fieldErrors())) {
          const f = fieldFor(k)
          if (tabOf(f)) mapped[f] ??= m
          else rest.push(`${k}: ${m}`)
        }
        if (rest.length) setFormError(rest.join('; '))
        showErrors(mapped)
      } else setFormError(errorMessage(e))
    } finally {
      setSaving(false)
    }
  }

  const reload = async () => {
    if (!base) return
    const fresh = await api.getVersioned('/tasks/{task}', { path: { task: base.data.id } })
    const d = toDraft(fresh.data)
    setBase(fresh)
    setInitial(d)
    setDraft(d)
    setErrors({})
    setFormError(undefined)
    setConflict(false)
  }

  // Only leaving the task asks first: switching tabs changes just the search.
  const leaving = React.useRef(false)
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => dirty && !leaving.current && current.pathname !== next.pathname,
    enableBeforeUnload: () => dirty,
    withResolver: true,
  })
  const errorTabs = new Set(Object.keys(errors).map(tabOf))
  // A new task has no triggers yet: they can be added once it is saved.
  const tabs = base ? TABS : TABS.filter((t) => t.id !== 'triggers')
  const shown = tabs.some((t) => t.id === tab) ? tab : 'general'
  const triggers = useQuery({ ...triggersQuery(base?.data.id ?? ''), enabled: !!base }).data
  // On narrow screens the tabs scroll sideways: keep the open one in sight, such as Triggers opened from a link.
  const tabList = React.useRef<HTMLDivElement>(null)
  React.useEffect(() => {
    const list = tabList.current
    const active = list?.querySelector<HTMLElement>('[role="tab"][data-state="active"]')
    if (!list || !active) return
    const l = list.getBoundingClientRect()
    const a = active.getBoundingClientRect()
    if (a.left < l.left || a.right > l.right) list.scrollLeft += a.left - l.left - 16
  }, [shown])

  return (
    <EditorProvider value={{ draft, set, errors, readOnly }}>
      <form
        noValidate
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
        className="pb-6"
      >
        {conflict && !formError && (
          <Notice tone="warning" className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <span>Someone else saved a newer version of this task. Saving yours will be refused until you reload.</span>
            <Button size="sm" onClick={() => void reload()}>
              Reload
            </Button>
          </Notice>
        )}
        {formError && (
          <Notice tone="danger" className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <span>{formError}</span>
            {conflict && (
              <Button size="sm" onClick={() => void reload()}>
                Reload
              </Button>
            )}
          </Notice>
        )}
        <Tabs value={shown} onValueChange={(t) => onTab(t as TabId)}>
          <TabsList ref={tabList} aria-label="Task settings">
            {tabs.map((t) => (
              <TabsTrigger key={t.id} value={t.id}>
                {t.label}
                {t.id === 'triggers' && !!triggers?.length && (
                  <Badge shape="count">
                    <span className="sr-only">(</span>
                    {triggers.length}
                    <span className="sr-only">)</span>
                  </Badge>
                )}
                {errorTabs.has(t.id) && (
                  <span className="size-1.5 rounded-full bg-danger" role="img" aria-label="has problems">
                    <span className="sr-only">has problems</span>
                  </span>
                )}
              </TabsTrigger>
            ))}
          </TabsList>
          {/* Every tab stays mounted, so editors keep their state and problems can be shown on any of them. */}
          <TabsContent value="general" forceMount className="data-[state=inactive]:hidden">
            <General isNew={!base} />
          </TabsContent>
          <TabsContent value="prompt" forceMount className="data-[state=inactive]:hidden">
            <Prompt />
          </TabsContent>
          <TabsContent value="agent" forceMount className="data-[state=inactive]:hidden">
            <Agent />
          </TabsContent>
          <TabsContent value="tools" forceMount className="data-[state=inactive]:hidden">
            <Tools />
          </TabsContent>
          <TabsContent value="results" forceMount className="data-[state=inactive]:hidden">
            <Results />
          </TabsContent>
          <TabsContent value="limits" forceMount className="data-[state=inactive]:hidden">
            <Limits />
          </TabsContent>
          <TabsContent value="advanced" forceMount className="data-[state=inactive]:hidden">
            <Advanced slug={base?.data.slug} />
          </TabsContent>
          {base && (
            <TabsContent value="triggers">
              <TaskTriggers task={base.data} />
            </TabsContent>
          )}
        </Tabs>

        {!readOnly && (dirty || !base) && (
          // Sticks to the bottom of the window, above the tab bar on phones.
          <div className={cn('sticky z-30 mt-6 rounded-lg border border-default bg-elevated/95 shadow-lg backdrop-blur', mobile ? 'bottom-[calc(var(--tabbar-height)+env(safe-area-inset-bottom)+8px)]' : 'bottom-4')}>
            <div className="flex flex-wrap items-center gap-3 px-4 py-3">
              <span className="text-[13px] text-secondary">{base ? 'Unsaved changes' : 'New task'}</span>
              {base && (
                <Input
                  aria-label="What changed"
                  placeholder="What changed (optional)"
                  value={draft.note}
                  maxLength={500}
                  onChange={(e) => set('note', e.target.value)}
                  className="min-w-0 flex-1 sm:max-w-sm"
                />
              )}
              <div className="ml-auto flex gap-2">
                {base ? (
                  <Button onClick={() => setDraft(initial)} disabled={saving}>
                    Discard
                  </Button>
                ) : (
                  <Button onClick={() => void navigate({ to: '/tasks' })}>Cancel</Button>
                )}
                <Button type="submit" variant="primary" disabled={saving}>
                  {saving ? 'Saving…' : base ? 'Save' : 'Create task'}
                </Button>
              </div>
            </div>
          </div>
        )}
      </form>
      {blocker.status === 'blocked' && (
        <ConfirmDialog
          open
          onOpenChange={(o) => !o && blocker.reset()}
          tone="danger"
          title="Leave without saving?"
          description="Your changes to this task have not been saved."
          confirmLabel="Leave"
          onConfirm={() => blocker.proceed()}
        />
      )}
    </EditorProvider>
  )
}

function General({ isNew }: { isNew: boolean }) {
  const { draft, set } = useEditor()
  const [slugTouched, setSlugTouched] = React.useState(!isNew)
  // A new task's slug follows its name until it is edited by hand.
  React.useEffect(() => {
    if (!slugTouched) set('slug', slugify(draft.spec.name).replace(/^-|-$/g, '').slice(0, 64))
  }, [draft.spec.name, slugTouched, set])
  return (
    <div className="flex flex-col gap-4">
      <Group title="Task">
        <Row>
          <TextField path="spec.name" label="Name" required placeholder="Parse feed" />
          <div onInput={() => setSlugTouched(true)}>
            <TextField path="slug" label="Slug" required mono transform={slugify} hint="In addresses and run names, such as parse-feed/12." placeholder="parse-feed" />
          </div>
        </Row>
        <Row>
          <TextAreaField path="spec.description" label="Description" minRows={2} placeholder="What the task is for, for the people who read the list." />
          <TextAreaField path="text.labels" label="Labels" mono minRows={2} placeholder="team=platform" hint="One key=value per line, for finding and grouping tasks." />
        </Row>
        <SwitchField path="enabled" label="Enabled" hint="A disabled task keeps its configuration, but nothing starts it." />
      </Group>
    </div>
  )
}

function Prompt() {
  return (
    <div className="flex flex-col gap-4">
      <Group title="Input" description="A JSON Schema for what each run is given. Leave empty for a task that takes no input.">
        <CodeField path="text.inputSchema" label="Input schema" language="json" height="min-h-48" placeholder={'{\n  "type": "object",\n  "properties": {\n    "feed_url": { "type": "string", "format": "uri" }\n  },\n  "required": ["feed_url"]\n}'} />
      </Group>
      <Group
        title="Prompt"
        description={
          <>
            Markdown. <code className="font-mono">{'{{ input.name }}'}</code> inserts an input field; <code className="font-mono">{'{{ run.id }}'}</code>, <code className="font-mono">{'{{ run.number }}'}</code>,{' '}
            <code className="font-mono">{'{{ task.slug }}'}</code> and <code className="font-mono">{'{{ trigger.kind }}'}</code> are known too.
          </>
        }
      >
        <CodeField path="spec.prompt" label="Prompt" required language="markdown" height="min-h-64" />
        <CodeField path="spec.instructions" label="Extra system instructions" language="markdown" height="min-h-24" hint="Added after the service's own instructions, which explain how to deliver the result." />
      </Group>
      <PromptPreview />
    </div>
  )
}

const resource = (unit: string) => ({ unit, placeholder: 'Default' })

function Agent() {
  const { draft } = useEditor()
  const images = useQuery({ ...imagesQuery, retry: false })
  const policy = useQuery({ ...containerSettingsQuery, retry: false })
  const fixed = policy.data?.image_policy === 'approved' && images.data
  const def = images.data?.find((i) => i.default)
  return (
    <div className="flex flex-col gap-4">
      <Group title="Model">
        <Row>
          <SelectField path="spec.runtime.model" label="Model" empty="Default, from the settings" options={MODELS.map((m) => ({ value: m.id, label: m.label }))} />
          <SelectField path="spec.runtime.effort" label="Effort" empty="The model's default" options={EFFORTS.map((e) => ({ value: e, label: e }))} hint="How long the model thinks: more effort costs more tokens." />
        </Row>
      </Group>
      <Group title="Credentials" description="What runs sign in to the model provider with.">
        <Row>
          <CredentialChoice />
        </Row>
      </Group>
      <Group title="Container" description="Each run gets a new container from this image, removed when the run ends.">
        <Row>
          {fixed ? (
            <SelectField path="spec.container.image" label="Image" empty={def ? `Default (${def.name || def.ref})` : 'Default'} options={images.data!.map((i) => ({ value: i.ref, label: i.name ? `${i.name} · ${i.ref}` : i.ref }))} hint="Only approved images can be used." />
          ) : (
            <TextField path="spec.container.image" label="Image" mono placeholder={def?.ref ?? 'Default'} hint={policy.data?.image_policy === 'registries' ? `From ${policy.data.registries?.join(', ') ?? 'an allowed registry'}.` : undefined} />
          )}
        </Row>
        <Row cols={3}>
          <NumberField path="spec.container.cpu_millis" label="CPU" {...resource('mCPU')} hint="1000 is one core." />
          <NumberField path="spec.container.memory_mb" label="Memory" {...resource('MB')} />
          <NumberField path="spec.container.disk_mb" label="Disk" {...resource('MB')} />
        </Row>
        <Row cols={3}>
          <NumberField path="spec.container.tmp_mb" label="Temporary space" {...resource('MB')} />
          <NumberField path="spec.container.pids" label="Processes" placeholder="Default" />
          <SelectField
            path="spec.container.pull"
            label="Pull the image"
            empty="Default"
            options={[
              { value: 'missing', label: 'When missing' },
              { value: 'always', label: 'Always' },
              { value: 'never', label: 'Never' },
            ]}
          />
        </Row>
        <TextAreaField path="text.env" label="Environment" mono minRows={2} placeholder="LOG_LEVEL=debug" hint="One NAME=value per line. Not for secrets: they are visible to everyone who can read the task." />
      </Group>
      <Group title="Network" description="The container never reaches the host or the local network.">
        <Row>
          <SelectField
            path="spec.container.network.policy"
            label="Access"
            empty="Default"
            options={[
              { value: 'gateway', label: 'Model and MCP gateway only' },
              { value: 'allowlist', label: 'Also the hosts below' },
              { value: 'full', label: 'The whole internet' },
            ]}
          />
        </Row>
        {draft.spec.container?.network?.policy === 'allowlist' && <TextAreaField path="text.hosts" label="Hosts" mono minRows={2} placeholder={'hnrss.org\n*.githubusercontent.com'} hint="One host per line; *.example.com includes its subdomains." />}
      </Group>
    </div>
  )
}

/**
 * CredentialChoice picks the task's pool, one credential, or neither: then
 * runs use the default pool, or any usable credential when there is none.
 */
function CredentialChoice() {
  const { draft, set, errors, readOnly } = useEditor()
  const canRead = useCan('credentials:read')
  const pools = useQuery({ ...poolsQuery, enabled: canRead, retry: false })
  const credentials = useQuery({ ...credentialsQuery, enabled: canRead, retry: false })
  const runtime = draft.spec.runtime
  const value = credentialChoice(runtime)
  const def = pools.data?.find((p) => p.default)
  const pool = runtime?.pool ? pools.data?.find((p) => p.id === runtime.pool) : undefined
  const credential = runtime?.credential ? credentials.data?.find((c) => c.id === runtime.credential) : undefined
  // A pool or credential the lists do not have, or that this person may not see, keeps its ID.
  const unknown = value && !pool && !credential ? (runtime?.pool ? `Pool ${runtime.pool}` : `Credential ${runtime?.credential}`) : undefined
  const hint = runtime?.pool
    ? 'A run takes one usable member of this pool; disabled, cooling-down, rejected or busy members are skipped.'
    : runtime?.credential
      ? 'Runs use only this credential, not a pool.'
      : def
        ? 'A run takes one usable member of the default pool; disabled, cooling-down, rejected or busy members are skipped.'
        : 'There is no default pool, so a run takes any usable credential.'
  return (
    <Field label="Sign in with" hint={hint} error={errors['spec.runtime.pool'] ?? errors['spec.runtime.credential']}>
      {(fp) => (
        <NativeSelect {...fp} disabled={readOnly} value={value} onChange={(e) => set('spec.runtime', withCredentialChoice(runtime, e.target.value))}>
          <option value="">{def ? `Default pool (${def.name})` : canRead && pools.data ? 'Default: any usable credential' : 'Default pool'}</option>
          {unknown && <option value={value}>{unknown}</option>}
          {!!pools.data?.length && (
            <optgroup label="Pools">
              {pools.data.map((p) => (
                <option key={p.id} value={`pool:${p.id}`}>
                  {p.default ? `${p.name} (the default)` : p.name}
                </option>
              ))}
            </optgroup>
          )}
          {!!credentials.data?.length && (
            <optgroup label="One credential">
              {credentials.data.map((c) => (
                <option key={c.id} value={`credential:${c.id}`}>
                  {c.enabled ? c.name : `${c.name} (disabled)`}
                </option>
              ))}
            </optgroup>
          )}
        </NativeSelect>
      )}
    </Field>
  )
}

function Tools() {
  return (
    <div className="flex flex-col gap-4">
      <Group title="Built-in tools" description="Claude Code's own tools the agent may use. Tools that would wait for a person are never available.">
        <CheckList path="tools" label="Allowed tools" options={COMMON_TOOLS} />
        <TextAreaField path="text.otherTools" label="More rules" mono minRows={2} placeholder={'Bash(git *)\nWebFetch(domain:example.com)'} hint="Permission rules, one per line, to allow a tool only for some commands or hosts." />
      </Group>
      <McpGrants />
    </div>
  )
}

const RESULT_TYPES = [
  { value: 'markdown', label: 'Markdown report' },
  { value: 'text', label: 'Text' },
  { value: 'json', label: 'JSON' },
  { value: 'file', label: 'One file' },
  { value: 'files', label: 'Files' },
  { value: 'report', label: 'Report with files' },
  { value: 'none', label: 'Nothing' },
]

function Results() {
  const { draft } = useEditor()
  const type = draft.spec.result?.type
  return (
    <div className="flex flex-col gap-4">
      <Group title="Result" description="What the agent delivers. A run whose result does not fit fails, so what is kept can be relied on.">
        <Row>
          <SelectField path="spec.result.type" label="Kind" empty="Default" options={RESULT_TYPES} />
        </Row>
        <TextAreaField path="spec.result.description" label="What to deliver" minRows={2} placeholder="A short report of the new items, with links." hint="Given to the agent with the prompt." />
        {type === 'json' && <CodeField path="text.resultSchema" label="Schema" language="json" height="min-h-40" hint="A JSON Schema the result must match." />}
        {(type === 'file' || type === 'files' || type === 'report') && <TextAreaField path="text.required" label="Required files" mono minRows={2} placeholder="report.md" hint="Paths the result must include, one per line." />}
        <Row>
          <NumberField path="spec.result.max_bytes" label="Largest size" unit="bytes" placeholder="Default" />
          <NumberField path="spec.result.max_files" label="Most files" placeholder="Default" />
        </Row>
      </Group>
    </div>
  )
}

function Limits() {
  const defaults = useQuery({ ...runSettingsQuery, retry: false }).data
  const d = (v: number | string | undefined, unit = '') => (v ? `${v}${unit} (default)` : 'No limit')
  return (
    <div className="flex flex-col gap-4">
      <Group title="Budget" description="A run that reaches a limit stops at once and ends as budget exceeded.">
        <Row cols={3}>
          <NumberField path="spec.limits.timeout_seconds" label="Time" unit="s" placeholder={d(defaults?.limits.timeout_seconds)} />
          <NumberField path="spec.limits.max_turns" label="Turns" placeholder={d(defaults?.limits.max_turns)} />
          <TextField path="spec.limits.cost_usd" label="Cost (USD)" placeholder={defaults?.limits.cost_usd ? `${defaults.limits.cost_usd} (default)` : 'No limit'} hint="Such as 2.50." />
        </Row>
        <Row cols={3}>
          <NumberField path="spec.limits.input_tokens" label="Input tokens" placeholder={d(defaults?.limits.input_tokens)} />
          <NumberField path="spec.limits.output_tokens" label="Output tokens" placeholder={d(defaults?.limits.output_tokens)} />
          <NumberField path="spec.limits.total_tokens" label="All tokens" placeholder={d(defaults?.limits.total_tokens)} />
        </Row>
        <Row cols={3}>
          <NumberField path="spec.limits.mcp_calls" label="MCP calls" placeholder={d(defaults?.limits.mcp_calls)} />
        </Row>
      </Group>
      <Concurrency>
        <Row>
          <SelectField
            path="spec.concurrency.overlap"
            label="When runs overlap"
            empty="Default: wait"
            options={[
              { value: 'queue', label: 'Wait for the earlier runs' },
              { value: 'parallel', label: 'Run them together' },
              { value: 'skip', label: 'Skip the new run' },
              { value: 'replace', label: 'Cancel the earlier runs' },
            ]}
          />
          <NumberField path="spec.concurrency.max_runs" label="Runs at once" placeholder="1" hint="With “run them together”: the most at the same time." />
        </Row>
      </Concurrency>
      <Group title="Retries" description="Only failures of the infrastructure are tried again, such as a lost agent or container. A run that fails on its own is not.">
        <Row>
          <NumberField path="spec.retry.max_attempts" label="Attempts" placeholder={d(defaults?.retry.max_attempts)} min={1} />
          <NumberField path="spec.retry.backoff_seconds" label="First wait" unit="s" placeholder={d(defaults?.retry.backoff_seconds, ' s')} hint="Doubles after each attempt." />
        </Row>
      </Group>
    </div>
  )
}

function Advanced({ slug }: { slug?: string }) {
  return (
    <div className="flex flex-col gap-4">
      <Persistence slug={slug} />
      <Group title="Retention" description="How long a finished run keeps its files. The run's record and result summary stay.">
        <Row cols={3}>
          <NumberField path="spec.retention.logs_days" label="Logs" unit="days" placeholder="Default" />
          <NumberField path="spec.retention.artifacts_days" label="Results" unit="days" placeholder="Default" />
          <NumberField path="spec.retention.workspace_days" label="Workspace" unit="days" placeholder="Default" />
        </Row>
        <SwitchField path="spec.retention.keep_workspace" label="Keep the workspace" hint="Archive the run's working directory when it ends, to download or inspect later." />
      </Group>
      <Group title="Placement" description="Which execution agents may take this task's runs.">
        <TextAreaField path="text.placementLabels" label="Agent labels" mono minRows={2} placeholder="gpu=true" hint="One key=value per line; an agent needs all of them." />
        <TextAreaField path="text.agents" label="Only these agents" mono minRows={2} hint="Agent names, one per line. Leave empty for any agent." />
      </Group>
    </div>
  )
}


function Concurrency({ children }: { children: React.ReactNode }) {
  const { draft } = useEditor()
  const what = 'What happens when a run starts while another run of this task is still going.'
  return (
    <Group title="Concurrency" description={keepsState(draft.spec) ? `${what} This task keeps memory or storage, so it runs one run at a time.` : what}>
      {children}
    </Group>
  )
}

/**
 * Persistence chooses what the task keeps between its runs: Claude Code's
 * memory and the files in /storage, saved on the server after each run.
 */
function Persistence({ slug }: { slug?: string }) {
  const { draft, set, errors, readOnly } = useEditor()
  const policy = useQuery({ ...containerSettingsQuery, retry: false }).data
  const p = draft.spec.persistence
  const keeps = keepsState(draft.spec)
  const change = (patch: Partial<Keep>) => set('spec.persistence', withPersistence(p, patch))
  const disk = policy?.maximum.disk_mb
  return (
    <Group
      title="Memory and storage"
      description="What a run leaves for the next run of this task. It is saved on the server after the run, so any agent can take the next one; the newest 10 versions are kept."
    >
      <SwitchField
        path="spec.persistence.memory"
        label="Memory"
        onChange={(v) => change({ memory: v })}
        hint="Claude Code’s own memory: MEMORY.md and the notes it keeps up to date in /memory. Each run reads it when it starts."
      />
      <SwitchField path="spec.persistence.storage" label="Storage" onChange={(v) => change({ storage: v })} hint="Files a run leaves in /storage are there for the later runs." />
      {p?.storage && (
        <Row>
          <NumberField
            path="spec.persistence.storage_mb"
            label="Storage size limit"
            unit="MB"
            min={1}
            placeholder={`${STORAGE_DEFAULT_MB} (default)`}
            hint={`At most 1024 MB${disk ? ` and the containers’ disk limit of ${disk} MB` : ''}. A run that leaves more keeps nothing.`}
          />
        </Row>
      )}
      {keeps && (
        <Row>
          <Field label="Save after" error={errors['spec.persistence.save']} hint="A cancelled run never saves, nor an attempt that is tried again.">
            {(fp) => (
              <NativeSelect {...fp} disabled={readOnly} value={p?.save ?? 'success'} onChange={(e) => change({ save: e.target.value === 'always' ? 'always' : undefined })}>
                <option value="success">Successful runs</option>
                <option value="always">Every run except cancelled ones</option>
              </NativeSelect>
            )}
          </Field>
        </Row>
      )}
      {keeps && overlapsRuns(draft.spec) && (
        <Notice tone="warning" className="flex flex-wrap items-center justify-between gap-3">
          <span>A task that keeps memory or storage runs one run at a time, but its concurrency, under Budgets & Limits, lets runs go together. Saving is refused until it does not.</span>
          {!readOnly && (
            <Button size="sm" onClick={() => set('spec.concurrency', oneAtATime(draft.spec.concurrency))}>
              Run one at a time
            </Button>
          )}
        </Notice>
      )}
      {slug && (
        <p className="text-[13px]">
          <Link to="/tasks/$task/memory" params={{ task: slug }} className="inline-flex items-center gap-1.5 text-accent-fg hover:underline">
            <Archive aria-hidden="true" className="size-3.5" /> Saved versions
          </Link>
        </p>
      )}
    </Group>
  )
}
