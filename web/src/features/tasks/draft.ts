import type { McpGrant, McpServer, McpTool, Task, TaskInput, TaskSpec } from '@/lib/api/types'

/**
 * A Draft is a task while it is being edited. Values that are typed as text
 * (JSON Schemas, key=value lists, one-per-line lists) stay text until saved,
 * so a half-typed value is not lost or reformatted.
 */
export interface Draft {
  slug: string
  enabled: boolean
  note: string
  spec: TaskSpec
  text: {
    inputSchema: string
    resultSchema: string
    labels: string
    env: string
    hosts: string
    placementLabels: string
    agents: string
    required: string
    otherTools: string
  }
  tools: string[]
  /** The text and tools as filled in from a stored definition: what is left so is sent as stored. */
  stored?: { text: Draft['text']; tools: string[] }
}

/** Built-in tools offered as checkboxes; anything else is written as a rule. */
export const COMMON_TOOLS = ['Read', 'Write', 'Edit', 'Glob', 'Grep', 'Bash', 'WebFetch', 'WebSearch', 'TodoWrite', 'Task', 'NotebookEdit'] as const

export const NEW_SPEC: TaskSpec = {
  name: '',
  prompt: '',
  runtime: { name: 'claude-code' },
  tools: { builtin: ['Read', 'Write', 'Edit', 'Glob', 'Grep'] },
  result: { type: 'markdown' },
}

const json = (v: unknown) => (v === undefined || v === null ? '' : JSON.stringify(v, null, 2))
const pairs = (m: Record<string, string> | undefined) =>
  Object.entries(m ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
const lines = (l: readonly string[] | null | undefined) => (l ?? []).join('\n')

/** A line break inside an environment value, as its one line of text shows it. */
export const LINE_BREAK = '⏎'
const oneLine = (v: string) => v.replace(/\r\n|\r|\n/g, LINE_BREAK)
export const hasLineBreaks = (env: Record<string, string> | undefined) => Object.values(env ?? {}).some((v) => /[\r\n]/.test(v))

export function toDraft(task?: Pick<Task, 'slug' | 'enabled' | 'spec'>): Draft {
  const spec = structuredClone(task?.spec ?? NEW_SPEC)
  const builtin = spec.tools?.builtin ?? []
  return {
    slug: task?.slug ?? '',
    enabled: task?.enabled ?? true,
    note: '',
    spec,
    text: {
      inputSchema: json(spec.input_schema),
      resultSchema: json(spec.result?.schema),
      labels: pairs(spec.labels),
      env: pairs(Object.fromEntries(Object.entries(spec.container?.env ?? {}).map(([k, v]) => [k, oneLine(v)]))),
      hosts: lines(spec.container?.network?.hosts),
      placementLabels: pairs(spec.placement?.labels),
      agents: lines(spec.placement?.agents),
      required: lines(spec.result?.required),
      otherTools: lines(builtin.filter((t) => !(COMMON_TOOLS as readonly string[]).includes(t))),
    },
    tools: builtin.filter((t) => (COMMON_TOOLS as readonly string[]).includes(t)),
  }
}

/** slugify is a slug as it is typed: it may still end in a dash. */
export const slugify = (v: string) =>
  v
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-{2,}/g, '-')

/** slugFrom is the slug a task's name suggests; none for a name without letters or digits a slug may have. */
export const slugFrom = (name: string) =>
  slugify(name)
    .slice(0, 64)
    .replace(/^-|-$/g, '')

/** nameFromPrompt is the name the server gives a one-off run that was given none. */
export function nameFromPrompt(prompt: string): string {
  const line = prompt
    .split('\n')
    .map((l) => l.trim())
    .find(Boolean)
  return line ? [...line].slice(0, 80).join('').trim() : 'One-off run'
}

/**
 * draftFromRun fills the form with what a one-off run was started with, to run
 * it again or to save it as a task. A run keeps the name it took from its
 * prompt; to run again that name is left out, so it follows the prompt.
 */
export function draftFromRun(spec: TaskSpec, as: 'run' | 'task'): Draft {
  const name = as === 'run' && spec.name === nameFromPrompt(spec.prompt) ? '' : spec.name
  const d = toDraft({ slug: as === 'task' ? slugFrom(name) || 'one-off-run' : '', enabled: true, spec: { ...spec, name } })
  return { ...d, stored: { text: d.text, tools: d.tools } }
}

export type Errors = Record<string, string>

function parseJSON(text: string, field: string, errors: Errors): unknown {
  if (!text.trim()) return undefined
  try {
    return JSON.parse(text)
  } catch (e) {
    errors[field] = `Not valid JSON: ${(e as Error).message}`
    return undefined
  }
}

function parsePairs(text: string, field: string, errors: Errors, read: (name: string, value: string, raw: string) => string = (_, v) => v): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  text.split('\n').forEach((raw, i) => {
    const line = raw.trim()
    if (!line || line.startsWith('#')) return
    const eq = line.indexOf('=')
    if (eq <= 0) {
      errors[field] ??= `Line ${i + 1}: write key=value`
      return
    }
    const name = line.slice(0, eq).trim()
    out[name] = read(name, line.slice(eq + 1).trim(), raw)
  })
  return Object.keys(out).length ? out : undefined
}

/**
 * parseEnv reads the environment. A variable whose line is as it was filled in
 * keeps its value exactly: spaces around it and line breaks survive a change to
 * another line. In a changed line of an environment that has a value of several
 * lines, LINE_BREAK stands for a line break, also under a new name.
 */
function parseEnv(text: string, stored: Record<string, string> | undefined, errors: Errors) {
  const breaks = hasLineBreaks(stored)
  return parsePairs(text, 'text.env', errors, (name, value, raw) => {
    const was = stored && Object.hasOwn(stored, name) ? stored[name]! : undefined
    if (was !== undefined && raw === `${name}=${oneLine(was)}`) return was
    return breaks ? value.replaceAll(LINE_BREAK, '\n') : value
  })
}

const parseLines = (text: string) => {
  const l = text
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean)
  return l.length ? l : undefined
}

/** Drops empty strings, undefined values and objects left empty, so the stored document stays small. */
export function prune<T>(v: T): T {
  if (Array.isArray(v)) return v as T
  if (v && typeof v === 'object') {
    const out: Record<string, unknown> = {}
    for (const [k, x] of Object.entries(v)) {
      const p = prune(x)
      if (p === undefined || p === '' || (p && typeof p === 'object' && !Array.isArray(p) && Object.keys(p).length === 0)) continue
      out[k] = p
    }
    return out as T
  }
  return v
}

/**
 * The text fields that cannot hold everything a definition can, such as a value
 * of several lines or an empty one, and where their values are.
 */
const LOSSY = [
  ['labels', 'labels'],
  ['hosts', 'container.network.hosts'],
  ['placementLabels', 'placement.labels'],
  ['agents', 'placement.agents'],
  ['required', 'result.required'],
] as const

/** asStored lists what was not changed since the form was filled in, with the value to send for it. */
function asStored(d: Draft): [path: string, value: unknown][] {
  const { stored } = d
  if (!stored) return []
  const kept = LOSSY.filter(([k]) => d.text[k] === stored.text[k]).map(([, path]): string => path)
  // The order of the tools too.
  if (d.text.otherTools === stored.text.otherTools && JSON.stringify(d.tools) === JSON.stringify(stored.tools)) kept.push('tools.builtin')
  return kept.map((path) => [path, getIn(d.spec, path)])
}

/** fromDraft builds what is sent to the server, or the fields that cannot be read. */
export function fromDraft(d: Draft): { input: TaskInput; errors?: undefined } | { input?: undefined; errors: Errors } {
  const errors: Errors = {}
  const s = structuredClone(d.spec)
  const kept = asStored(d)
  // What is kept is not read back from its text.
  const text = { ...d.text }
  for (const [k, path] of LOSSY) if (kept.some(([p]) => p === path)) text[k] = ''
  s.input_schema = parseJSON(d.text.inputSchema, 'text.inputSchema', errors)
  s.labels = parsePairs(text.labels, 'text.labels', errors)
  s.container = { ...s.container, env: parseEnv(d.text.env, d.spec.container?.env, errors), network: { ...s.container?.network, hosts: parseLines(text.hosts) } }
  s.placement = { ...s.placement, labels: parsePairs(text.placementLabels, 'text.placementLabels', errors), agents: parseLines(text.agents) }
  s.result = { ...s.result, schema: s.result?.type === 'json' ? parseJSON(d.text.resultSchema, 'text.resultSchema', errors) : undefined, required: parseLines(text.required) }
  const tools = [...d.tools, ...(parseLines(d.text.otherTools) ?? [])]
  const mcp = s.tools?.mcp?.filter((g) => g.tools?.length)
  s.tools = { ...s.tools, builtin: tools.length ? tools : undefined, mcp: mcp?.length ? mcp : undefined }
  s.persistence = withPersistence(s.persistence, {})
  if (Object.keys(errors).length) return { errors }
  // Schemas and variables are sent exactly as they were read: an empty object or
  // string in them says something.
  const whole: typeof kept = [
    ['input_schema', s.input_schema],
    ['result.schema', s.result.schema],
    ['container.env', s.container.env],
    ...kept,
  ]
  const spec = whole.reduce((out, [path, value]) => (value === undefined ? out : setIn(out, path, value)), prune(s))
  return { input: { slug: d.slug.trim(), enabled: d.enabled, note: d.note.trim() || undefined, spec } }
}

/** Server field names that are edited as text under another name. */
const aliases: [string, string][] = [
  ['spec.input_schema', 'text.inputSchema'],
  ['spec.result.schema', 'text.resultSchema'],
  ['spec.result.required', 'text.required'],
  ['spec.labels', 'text.labels'],
  ['spec.container.env', 'text.env'],
  ['spec.container.network.hosts', 'text.hosts'],
  ['spec.placement.labels', 'text.placementLabels'],
  ['spec.placement.agents', 'text.agents'],
  ['spec.tools.builtin', 'text.otherTools'],
  // Grants are shown together; the message names the server.
  ['spec.tools.mcp', 'spec.tools.mcp'],
]

/** fieldFor maps a field the server named to the input that edits it. */
export function fieldFor(server: string): string {
  const f = server.replace(/^body\./, '')
  for (const [from, to] of aliases) if (f === from || f.startsWith(from + '.') || f.startsWith(from + '[')) return to
  return f.replace(/\[\d+\]$/, '')
}

export type TabId = 'general' | 'prompt' | 'agent' | 'tools' | 'results' | 'limits' | 'advanced' | 'triggers'

export const TABS: { id: TabId; label: string; fields: string[] }[] = [
  { id: 'general', label: 'General', fields: ['slug', 'enabled', 'spec.name', 'spec.description', 'spec.icon', 'text.labels', 'note'] },
  { id: 'prompt', label: 'Input & Prompt', fields: ['spec.prompt', 'spec.instructions', 'text.inputSchema'] },
  { id: 'agent', label: 'Agent & Docker', fields: ['spec.runtime', 'spec.container', 'text.env', 'text.hosts'] },
  { id: 'tools', label: 'Tools & MCP', fields: ['spec.tools', 'text.otherTools'] },
  { id: 'results', label: 'Results', fields: ['spec.result', 'text.resultSchema', 'text.required'] },
  { id: 'limits', label: 'Budgets & Limits', fields: ['spec.limits', 'spec.concurrency', 'spec.retry'] },
  { id: 'advanced', label: 'Advanced', fields: ['spec.persistence', 'spec.retention', 'spec.placement', 'text.placementLabels', 'text.agents'] },
  // Not part of the task's form: triggers are saved on their own, and only a saved task has them.
  { id: 'triggers', label: 'Triggers', fields: [] },
]

export function tabOf(field: string, tabs = TABS): TabId | undefined {
  return tabs.find((t) => t.fields.some((f) => field === f || field.startsWith(f + '.')))?.id
}

/**
 * placeErrors puts the server's field errors on the inputs that edit them.
 * Those no tab shows are told apart, to be said above the form.
 */
export function placeErrors(server: Record<string, string>, tabs = TABS): { mapped: Errors; rest: string[] } {
  const mapped: Errors = {}
  const rest: string[] = []
  for (const [k, m] of Object.entries(server)) {
    const f = fieldFor(k)
    if (tabOf(f, tabs)) mapped[f] ??= m
    else rest.push(`${k}: ${m}`)
  }
  return { mapped, rest }
}

/**
 * The tabs of a one-off run: the task's without what belongs to a saved task.
 * Its name is edited beside the prompt, and it has no input, concurrency,
 * memory or storage.
 */
export const ONE_OFF_TABS: typeof TABS = [
  { id: 'prompt', label: 'Prompt', fields: ['spec.name', 'spec.prompt', 'spec.instructions'] },
  ...TABS.filter((t) => t.id === 'agent' || t.id === 'tools' || t.id === 'results'),
  { id: 'limits', label: 'Budgets & Limits', fields: ['spec.limits', 'spec.retry'] },
  { id: 'advanced', label: 'Advanced', fields: ['spec.retention', 'spec.placement', 'text.placementLabels', 'text.agents'] },
]

/**
 * fromOneOffDraft builds the definition of a one-off run. What a one-off run
 * does not have is never sent, whatever the draft holds, such as one made from
 * a task's definition. Description, icon and labels have no field: they are
 * sent as the definition has them. The name and prompt are sent also when empty: the server
 * takes a name from the prompt, and says itself that the prompt is missing.
 */
export function fromOneOffDraft(d: Draft): { spec: TaskSpec; errors?: undefined } | { spec?: undefined; errors: Errors } {
  const out = fromDraft({ ...d, text: { ...d.text, inputSchema: '', labels: '' } })
  if (out.errors) return { errors: out.errors }
  const spec = out.input.spec
  if (d.spec.labels) spec.labels = d.spec.labels
  delete spec.input_schema
  delete spec.concurrency
  delete spec.persistence
  delete spec.retention?.keep_workspace
  delete spec.retention?.workspace_days
  // Not pruned once more: that would drop what is kept as stored, such as an empty value.
  if (spec.retention && !Object.values(spec.retention).some((v) => v !== undefined)) delete spec.retention
  return { spec: { ...spec, name: spec.name ?? '', prompt: spec.prompt ?? '' } }
}

/** getIn and setIn read and replace a value at a dotted path, copying the objects on the way. */
export function getIn(o: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((v, k) => (v && typeof v === 'object' ? (v as Record<string, unknown>)[k] : undefined), o)
}

export function setIn<T>(o: T, path: string, value: unknown): T {
  const [head, ...rest] = path.split('.')
  const cur = (o ?? {}) as Record<string, unknown>
  return { ...cur, [head!]: rest.length ? setIn(cur[head!], rest.join('.'), value) : value } as T
}

/**
 * setGrant gives a task exactly `tools` of an MCP server. A server left with
 * no tools is dropped, as the server refuses an empty grant; no grants at all
 * leave the list out, so the draft matches a task saved without them.
 */
export function setGrant(grants: readonly McpGrant[] | null | undefined, server: string, tools: readonly string[]): McpGrant[] | undefined {
  const list = [...(grants ?? [])]
  const i = list.findIndex((g) => g.server === server)
  if (tools.length === 0) {
    if (i >= 0) list.splice(i, 1)
  } else if (i >= 0) list[i] = { ...list[i]!, tools: [...tools] }
  else list.push({ server, tools: [...tools] })
  return list.length ? list : undefined
}

/** withGrant is the task's tools with `tools` of `server` allowed; empty, they are left out, so an undone change leaves the draft as it was. */
export function withGrant(current: TaskSpec['tools'], server: string, tools: readonly string[]): TaskSpec['tools'] {
  const mcp = setGrant(current?.mcp, server, tools)
  const rest = Object.fromEntries(Object.entries(current ?? {}).filter(([k]) => k !== 'mcp'))
  const next = mcp ? { ...current, mcp } : rest
  return Object.keys(next).length ? next : undefined
}

export interface GrantTool extends McpTool {
  granted: boolean
  /** Granted, but the server does not list it (any more). */
  missing: boolean
}

export interface GrantServer {
  slug: string
  /** Undefined when no server has this slug (any more). */
  server?: McpServer
  tools: GrantTool[]
}

/**
 * grantView lays out what the Tools tab shows: every known server with its
 * tools, then what the task grants that no server offers, so nothing granted
 * is hidden or dropped unseen.
 */
export function grantView(grants: readonly McpGrant[] | null | undefined, servers: readonly McpServer[]): GrantServer[] {
  const granted = new Map((grants ?? []).map((g) => [g.server, g.tools ?? []]))
  const known: GrantServer[] = servers.map((server) => {
    const on = granted.get(server.slug) ?? []
    const listed = server.tools ?? []
    const names = new Set(listed.map((t) => t.name))
    return {
      slug: server.slug,
      server,
      tools: [
        ...listed.map((t) => ({ ...t, granted: on.includes(t.name), missing: false })),
        ...on.filter((n) => !names.has(n)).map((name) => ({ name, granted: true, missing: true })),
      ],
    }
  })
  const slugs = new Set(servers.map((s) => s.slug))
  const gone: GrantServer[] = (grants ?? [])
    .filter((g) => !slugs.has(g.server))
    .map((g) => ({ slug: g.server, tools: (g.tools ?? []).map((name) => ({ name, granted: true, missing: true })) }))
  return [...known, ...gone]
}

/**
 * selectTools is a server's grant after "Select all" or "Select read-only":
 * `granted` as it is, in its order, then the tools the server lists now and it
 * lacked. Nothing is taken out, so as many names as before means no change.
 */
export function selectTools(granted: readonly string[], tools: readonly GrantTool[], which: 'all' | 'read-only'): string[] {
  const have = new Set(granted)
  const added = tools.filter((t) => !t.missing && (which === 'all' || t.read_only) && !have.has(t.name))
  return [...granted, ...added.map((t) => t.name)]
}

/** grantCount counts a server's tools: those it lists, how many of them are granted, and grants it does not list. */
export function grantCount(tools: readonly GrantTool[]): { listed: number; selected: number; notListed: number } {
  const listed = tools.filter((t) => !t.missing)
  return { listed: listed.length, selected: listed.filter((t) => t.granted).length, notListed: tools.length - listed.length }
}

/**
 * A task signs in with its own pool, one credential, or neither: then the
 * default pool. The choice is one value for a select: '', 'pool:<id>' or
 * 'credential:<id>'.
 */
export function credentialChoice(runtime: TaskSpec['runtime']): string {
  if (runtime?.pool) return `pool:${runtime.pool}`
  if (runtime?.credential) return `credential:${runtime.credential}`
  return ''
}

/** withCredentialChoice is the runtime with a choice of credentialChoice; at most one of pool and credential is set. */
export function withCredentialChoice(runtime: TaskSpec['runtime'], choice: string): TaskSpec['runtime'] {
  const rest = Object.fromEntries(Object.entries(runtime ?? {}).filter(([k]) => k !== 'pool' && k !== 'credential')) as NonNullable<TaskSpec['runtime']>
  const [kind, ...id] = choice.split(':')
  const value = id.join(':')
  if (!value) return rest
  if (kind === 'pool') return { ...rest, pool: value }
  if (kind === 'credential') return { ...rest, credential: value }
  return rest
}

export type Persistence = NonNullable<TaskSpec['persistence']>

/** The size limit of /storage when the task names none, in MB. */
export const STORAGE_DEFAULT_MB = 256

/**
 * withPersistence is what the task keeps with `patch` applied, in the shape
 * the server accepts: a size limit only with storage, a save policy only with
 * something kept, and nothing at all when nothing is kept. So an undone
 * change leaves the draft as it was.
 */
export function withPersistence(current: TaskSpec['persistence'], patch: Partial<Persistence>): Persistence | undefined {
  const p = { ...current, ...patch }
  const out: Persistence = {}
  if (p.memory) out.memory = true
  if (p.storage) out.storage = true
  if (p.storage && p.storage_mb !== undefined) out.storage_mb = p.storage_mb
  if ((p.memory || p.storage) && p.save) out.save = p.save
  return Object.keys(out).length ? out : undefined
}

/** keepsState reports whether the task keeps memory or storage between runs. */
export const keepsState = (spec: Pick<TaskSpec, 'persistence'>) => !!(spec.persistence?.memory || spec.persistence?.storage)

/**
 * overlapsRuns reports whether the task's concurrency lets runs go at the
 * same time, which a task that keeps memory or storage may not.
 */
export const overlapsRuns = (spec: Pick<TaskSpec, 'concurrency'>) => spec.concurrency?.overlap === 'parallel' || (spec.concurrency?.max_runs ?? 0) > 1

/** oneAtATime is the concurrency with parallel runs turned off: overlapping runs wait, the default. */
export function oneAtATime(c: TaskSpec['concurrency']): TaskSpec['concurrency'] {
  const rest = Object.fromEntries(Object.entries(c ?? {}).filter(([k, v]) => !(k === 'overlap' && v === 'parallel') && !(k === 'max_runs' && Number(v) > 1)))
  return Object.keys(rest).length ? (rest as TaskSpec['concurrency']) : undefined
}
