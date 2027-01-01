import { describe, expect, it } from 'vitest'
import type { McpServer } from '@/lib/api/types'
import { type Draft, credentialChoice, draftFromRun, fieldFor, fromDraft, fromOneOffDraft, getIn, grantCount, grantView, keepsState, nameFromPrompt, oneAtATime, overlapsRuns, prune, selectTools, setGrant, setIn, slugFrom, tabOf, toDraft, withCredentialChoice, withGrant, withPersistence } from './draft'

const task = {
  slug: 'parse-feed',
  enabled: true,
  spec: {
    name: 'Parse feed',
    prompt: 'Read {{ input.url }}',
    labels: { team: 'web' },
    input_schema: { type: 'object', properties: { url: { type: 'string' } } },
    container: { cpu_millis: 1000, env: { MODE: 'fast' }, network: { policy: 'allowlist' as const, hosts: ['hnrss.org', '*.github.com'] } },
    tools: { builtin: ['Read', 'Bash(git *)', 'WebFetch'] },
    result: { type: 'json' as const, schema: { type: 'object' }, required: ['report.json'] },
  },
}

describe('task drafts', () => {
  it('round-trips a task through the editor unchanged', () => {
    const d = toDraft(task)
    expect(d.tools).toEqual(['Read', 'WebFetch'])
    expect(d.text.otherTools).toBe('Bash(git *)')
    expect(d.text.hosts).toBe('hnrss.org\n*.github.com')
    const out = fromDraft(d)
    expect(out.errors).toBeUndefined()
    expect(out.input!.spec).toEqual({ ...task.spec, tools: { builtin: ['Read', 'WebFetch', 'Bash(git *)'] } })
  })

  it('reports text it cannot read against the field', () => {
    const d = toDraft(task)
    d.text.inputSchema = '{ "type": '
    d.text.env = 'MODE fast'
    const out = fromDraft(d)
    expect(Object.keys(out.errors!)).toEqual(['text.inputSchema', 'text.env'])
    expect(out.errors!['text.env']).toBe('Line 1: write key=value')
  })

  it('leaves out empty sections and the schema of a result that is not JSON', () => {
    const d = toDraft()
    d.spec = { ...d.spec, name: 'x', prompt: 'y', result: { type: 'markdown' } }
    d.text.resultSchema = '{"type":"object"}'
    const spec = fromDraft(d).input!.spec
    expect(spec.container).toBeUndefined()
    expect(spec.placement).toBeUndefined()
    expect(spec.result).toEqual({ type: 'markdown' })
  })

  it('maps server field names to inputs and tabs', () => {
    expect(fieldFor('body.spec.container.network.hosts[1]')).toBe('text.hosts')
    expect(fieldFor('spec.prompt')).toBe('spec.prompt')
    expect(fieldFor('spec.tools.builtin[0]')).toBe('text.otherTools')
    expect(tabOf('spec.container.cpu_millis')).toBe('agent')
    expect(tabOf('text.inputSchema')).toBe('prompt')
    expect(tabOf('nonsense')).toBeUndefined()
  })

  it('sets nested values without touching the original', () => {
    const a = { spec: { name: 'a' } }
    const b = setIn(a, 'spec.limits.max_turns', 5)
    expect(a).toEqual({ spec: { name: 'a' } })
    expect(getIn(b, 'spec.limits.max_turns')).toBe(5)
    expect(prune({ a: '', b: { c: undefined }, d: [1] })).toEqual({ d: [1] })
  })

  it.each([
    ['an empty property and an empty default', { type: 'object', properties: { title: { type: 'string', default: '' }, extra: {} }, required: ['extra'] }],
    ['nothing but an empty object', {}],
  ])('sends a schema with %s as stored, or as typed', (_, schema) => {
    const spec = { ...task.spec, input_schema: schema, result: { type: 'json' as const, schema } }
    const d = toDraft({ ...task, spec })
    for (const sentSpec of [fromDraft(d).input!.spec, fromOneOffDraft(draftFromRun({ ...spec, input_schema: undefined }, 'run')).spec!, fromDraft(draftFromRun(spec, 'task')).input!.spec]) {
      expect(sentSpec.result!.schema).toEqual(schema)
    }
    expect(fromDraft(d).input!.spec.input_schema).toEqual(schema)
    expect(fromDraft(draftFromRun(spec, 'task')).input!.spec.input_schema).toEqual(schema)

    const typed = toDraft()
    typed.spec.result = { type: 'json' }
    typed.text.inputSchema = JSON.stringify(schema)
    typed.text.resultSchema = JSON.stringify(schema)
    const out = fromDraft(typed).input!.spec
    expect([out.input_schema, out.result!.schema]).toEqual([schema, schema])
  })
})

const server = (slug: string, tools: string[], extra: Partial<McpServer> = {}): McpServer => ({
  id: `mcp_${slug}`,
  slug,
  name: slug,
  url: `https://${slug}.example.com/mcp`,
  header_names: [],
  enabled: true,
  allow_private: false,
  tools: tools.map((name) => ({ name })),
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...extra,
})

describe('MCP grants', () => {
  it('adds, changes and drops a server, leaving no empty grant', () => {
    let g = setGrant(undefined, 'feeds', ['fetch'])
    expect(g).toEqual([{ server: 'feeds', tools: ['fetch'] }])
    g = setGrant(g, 'docs', ['search'])
    g = setGrant(g, 'feeds', ['fetch', 'parse'])
    expect(g).toEqual([
      { server: 'feeds', tools: ['fetch', 'parse'] },
      { server: 'docs', tools: ['search'] },
    ])
    g = setGrant(g, 'feeds', [])
    expect(g).toEqual([{ server: 'docs', tools: ['search'] }])
    expect(setGrant(g, 'docs', [])).toBeUndefined()
  })

  it('keeps a task without grants unchanged after a tool is ticked and unticked', () => {
    const d = toDraft(task)
    const ticked = setIn(d, 'spec.tools.mcp', setGrant(d.spec.tools?.mcp, 'feeds', ['fetch']))
    expect(fromDraft(ticked).input!.spec.tools!.mcp).toEqual([{ server: 'feeds', tools: ['fetch'] }])
    const unticked = setIn(ticked, 'spec.tools.mcp', setGrant(ticked.spec.tools?.mcp, 'feeds', []))
    expect(JSON.stringify(unticked)).toBe(JSON.stringify(d))
    expect(fromDraft(unticked).input!.spec.tools).toEqual({ builtin: ['Read', 'WebFetch', 'Bash(git *)'] })
  })

  it('leaves a task without tools as it was when a grant is undone', () => {
    const d = toDraft({ ...task, spec: { name: 'x', prompt: 'y' } })
    const ticked = setIn(d, 'spec.tools', withGrant(d.spec.tools, 'feeds', ['fetch']))
    expect(ticked.spec.tools).toEqual({ mcp: [{ server: 'feeds', tools: ['fetch'] }] })
    const unticked = setIn(ticked, 'spec.tools', withGrant(ticked.spec.tools, 'feeds', []))
    expect(JSON.stringify(unticked)).toBe(JSON.stringify(d))
    expect(withGrant({ builtin: ['Read'], mcp: [{ server: 'feeds', tools: ['a'] }] }, 'feeds', [])).toEqual({ builtin: ['Read'] })
  })

  it('round-trips grants and sends no server without tools', () => {
    const d = toDraft({ ...task, spec: { ...task.spec, tools: { builtin: ['Read'], mcp: [{ server: 'feeds', tools: ['fetch'] }] } } })
    expect(fromDraft(d).input!.spec.tools).toEqual({ builtin: ['Read'], mcp: [{ server: 'feeds', tools: ['fetch'] }] })
    d.spec.tools!.mcp!.push({ server: 'docs', tools: [] })
    expect(fromDraft(d).input!.spec.tools!.mcp).toEqual([{ server: 'feeds', tools: ['fetch'] }])
  })

  it('shows every server with its tools, and grants nothing offers as missing', () => {
    const view = grantView(
      [
        { server: 'feeds', tools: ['fetch', 'old_tool'] },
        { server: 'gone', tools: ['search'] },
      ],
      [server('docs', ['search']), server('feeds', ['fetch', 'parse'])],
    )
    expect(view.map((s) => [s.slug, !!s.server])).toEqual([
      ['docs', true],
      ['feeds', true],
      ['gone', false],
    ])
    expect(view[0]!.tools).toEqual([{ name: 'search', granted: false, missing: false }])
    expect(view[1]!.tools.map((t) => [t.name, t.granted, t.missing])).toEqual([
      ['fetch', true, false],
      ['parse', false, false],
      ['old_tool', true, true],
    ])
    expect(view[2]!.tools).toEqual([{ name: 'search', granted: true, missing: true }])
    expect(grantView(undefined, [])).toEqual([])
  })

  it('selects all or the read-only tools a server lists, taking nothing out', () => {
    const issues = server('issues', ['create', 'get', 'list'])
    for (const t of issues.tools!) t.read_only = t.name !== 'create'
    const toolsOf = (granted: string[]) => grantView([{ server: 'issues', tools: granted }], [issues])[0]!.tools

    // What was granted keeps its place, and a tool not listed is never added.
    const granted = ['old_tool', 'list']
    expect(selectTools(granted, toolsOf(granted), 'all')).toEqual(['old_tool', 'list', 'create', 'get'])
    expect(selectTools(granted, toolsOf(granted), 'read-only')).toEqual(['old_tool', 'list', 'get'])
    expect(selectTools(['create'], toolsOf(['create']), 'read-only')).toEqual(['create', 'get', 'list'])
    expect(selectTools([], toolsOf([]), 'all')).toEqual(['create', 'get', 'list'])
    // Nothing to add: the same names, in the same order.
    const all = ['list', 'create', 'get']
    expect(selectTools(all, toolsOf(all), 'all')).toEqual(all)
    expect(selectTools(['get', 'list'], toolsOf(['get', 'list']), 'read-only')).toEqual(['get', 'list'])

    expect(grantCount(toolsOf(granted))).toEqual({ listed: 3, selected: 1, notListed: 1 })
    expect(grantCount(toolsOf([]))).toEqual({ listed: 3, selected: 0, notListed: 0 })
  })

  it('changes only one server’s grant, in its place', () => {
    const mcp = [
      { server: 'issues', tools: ['get'] },
      { server: 'docs', tools: ['search'] },
    ]
    expect(withGrant({ mcp }, 'issues', ['get', 'list'])!.mcp).toEqual([{ server: 'issues', tools: ['get', 'list'] }, mcp[1]])
    expect(withGrant({ mcp }, 'issues', [])!.mcp).toEqual([mcp[1]])
  })

  it('shows grant problems on the Tools tab', () => {
    expect(fieldFor('body.spec.tools.mcp.1')).toBe('spec.tools.mcp')
    expect(tabOf('spec.tools.mcp')).toBe('tools')
  })

  it('chooses a pool, one credential, or the default pool', () => {
    const base = { name: 'claude-code' as const, model: 'claude-opus-5-5' }
    expect(credentialChoice(base)).toBe('')
    expect(credentialChoice(undefined)).toBe('')
    expect(credentialChoice({ ...base, pool: 'pol_1' })).toBe('pool:pol_1')
    expect(credentialChoice({ ...base, credential: 'crd_1' })).toBe('credential:crd_1')

    const pool = withCredentialChoice(base, 'pool:pol_1')
    expect(pool).toEqual({ ...base, pool: 'pol_1' })
    // At most one is set.
    const one = withCredentialChoice({ ...base, pool: 'pol_1' }, 'credential:crd_1')
    expect(one).toEqual({ ...base, credential: 'crd_1' })
    // Back to the default leaves the runtime as it was, so the draft is not changed.
    expect(JSON.stringify(withCredentialChoice(one, ''))).toBe(JSON.stringify(base))
    expect(withCredentialChoice(undefined, '')).toEqual({})
    expect(withCredentialChoice(base, 'other:x')).toEqual(base)
  })

  it('shows pool and credential problems on the Agent tab', () => {
    expect(fieldFor('body.spec.runtime.pool')).toBe('spec.runtime.pool')
    expect(tabOf('spec.runtime.credential')).toBe('agent')
  })
})

describe('memory and storage', () => {
  it('round-trips what a task keeps', () => {
    const keep = { memory: true, storage: true, storage_mb: 512, save: 'always' as const }
    const d = toDraft({ ...task, spec: { ...task.spec, persistence: keep } })
    expect(fromDraft(d).input!.spec.persistence).toEqual(keep)
    expect(fromDraft(toDraft(task)).input!.spec.persistence).toBeUndefined()
  })

  it('leaves a task that keeps nothing as it was when a switch is turned on and off', () => {
    const d = toDraft(task)
    const on = setIn(d, 'spec.persistence', withPersistence(d.spec.persistence, { memory: true }))
    expect(fromDraft(on).input!.spec.persistence).toEqual({ memory: true })
    const sized = setIn(on, 'spec.persistence', withPersistence(on.spec.persistence, { storage: true, storage_mb: 64, save: 'always' }))
    expect(fromDraft(sized).input!.spec.persistence).toEqual({ memory: true, storage: true, storage_mb: 64, save: 'always' })
    const off = setIn(sized, 'spec.persistence', withPersistence(sized.spec.persistence, { memory: false, storage: false }))
    expect(JSON.stringify(off)).toBe(JSON.stringify(d))
  })

  it('sends only what the server accepts', () => {
    // A size limit only with storage, a save policy only when something is kept.
    expect(withPersistence({ memory: true, storage_mb: 64 }, {})).toEqual({ memory: true })
    expect(withPersistence({ storage: true, storage_mb: 64, save: 'always' }, { storage: false })).toBeUndefined()
    expect(withPersistence(undefined, { save: 'always' })).toBeUndefined()
    expect(withPersistence({ storage: true }, { storage_mb: undefined })).toEqual({ storage: true })
    const d = toDraft(task)
    d.spec.persistence = { memory: false, storage: false, save: 'success' }
    expect(fromDraft(d).input!.spec.persistence).toBeUndefined()
  })

  it('knows when a task would run in parallel, and turns that off', () => {
    expect(keepsState({ persistence: { storage: true } })).toBe(true)
    expect(keepsState({})).toBe(false)
    expect(overlapsRuns({ concurrency: { overlap: 'parallel' } })).toBe(true)
    expect(overlapsRuns({ concurrency: { overlap: 'queue', max_runs: 2 } })).toBe(true)
    expect(overlapsRuns({ concurrency: { overlap: 'skip', max_runs: 1 } })).toBe(false)
    expect(overlapsRuns({})).toBe(false)
    expect(oneAtATime({ overlap: 'parallel', max_runs: 4 })).toBeUndefined()
    expect(oneAtATime({ overlap: 'replace', max_runs: 3 })).toEqual({ overlap: 'replace' })
    expect(oneAtATime({ overlap: 'skip', max_runs: 1 })).toEqual({ overlap: 'skip', max_runs: 1 })
  })

  it('shows persistence problems on the Advanced tab', () => {
    expect(fieldFor('body.spec.persistence.storage_mb')).toBe('spec.persistence.storage_mb')
    expect(tabOf('spec.persistence.save')).toBe('advanced')
    expect(tabOf('spec.concurrency.overlap')).toBe('limits')
  })
})

describe('one-off drafts', () => {
  it('never sends what a one-off run does not have, also from a definition that has it', () => {
    const d = toDraft({
      slug: 'parse-feed',
      enabled: true,
      spec: {
        ...task.spec,
        description: 'Reads a feed.',
        icon: 'rss',
        labels: { team: '', area: ' news ' },
        concurrency: { overlap: 'parallel' },
        persistence: { memory: true },
        retention: { keep_workspace: true, workspace_days: 3, logs_days: 7 },
      },
    })
    const { spec } = fromOneOffDraft(d)
    expect(Object.keys(spec!).sort()).toEqual(['container', 'description', 'icon', 'labels', 'name', 'prompt', 'result', 'retention', 'tools'])
    expect(spec!.labels).toEqual({ team: '', area: ' news ' })
    expect(spec!.retention).toEqual({ logs_days: 7 })
  })

  it('sends an empty name and prompt, and no retention left empty', () => {
    const d = setIn(toDraft(), 'spec.retention', { keep_workspace: false })
    const { spec } = fromOneOffDraft(d)
    expect(spec).toMatchObject({ name: '', prompt: '' })
    expect(spec).not.toHaveProperty('retention')
  })

  it('does not refuse text of an input a one-off run does not take', () => {
    const d = toDraft()
    d.text.inputSchema = '{'
    d.text.labels = 'x'
    expect(fromOneOffDraft(d).errors).toBeUndefined()
  })
})

describe('environment variables', () => {
  const env = { EMPTY: '', PADDED: ' x ', CERT: 'one\r\ntwo=2\n', MARK: 'a ⏎ b' }
  const spec = { ...task.spec, container: { env } }
  const sentBy = {
    'Edit task': (change: (t: string) => string) => fromDraft(changed(toDraft({ ...task, spec }), change)).input!.spec,
    'Edit and run again': (change: (t: string) => string) => fromOneOffDraft(changed(draftFromRun(spec, 'run'), change)).spec!,
    'Save as a task': (change: (t: string) => string) => fromDraft(changed(draftFromRun(spec, 'task'), change)).input!.spec,
  }
  const changed = (d: Draft, change: (t: string) => string) => ({ ...d, text: { ...d.text, env: change(d.text.env) } })

  it('shows one line for each, also for a value of several', () => {
    expect(toDraft({ ...task, spec }).text.env).toBe('EMPTY=\nPADDED= x \nCERT=one⏎two=2⏎\nMARK=a ⏎ b')
  })

  it.each(Object.entries(sentBy))('keeps what was stored of the unchanged lines in %s', (_, send) => {
    expect(send((t) => t).container!.env).toEqual(env)
    expect(send((t) => `${t}\nMORE=1\nNONE=`).container!.env).toEqual({ ...env, MORE: '1', NONE: '' })
    expect(send((t) => t.replace('PADDED= x \n', '')).container!.env).toEqual({ EMPTY: '', CERT: env.CERT, MARK: env.MARK })
  })

  it('reads ⏎ in a changed or new line as a line break when a value has several lines', () => {
    const out = sentBy['Edit task']((t) => t.replace('two=2', 'three').replace('PADDED= x ', 'PADDED= y ') + '\nCOPY=a⏎b')
    expect(out.container!.env).toEqual({ EMPTY: '', PADDED: 'y', CERT: 'one\nthree\n', MARK: env.MARK, COPY: 'a\nb' })
  })

  it('takes ⏎ as it is when no value has several lines', () => {
    const d = changed(toDraft({ ...task, spec: { ...spec, container: { env: { A: '1' } } } }), () => 'A=x⏎y')
    expect(fromDraft(d).input!.spec.container!.env).toEqual({ A: 'x⏎y' })
  })

  it('keeps an empty value that was typed', () => {
    const d = changed(toDraft(), () => 'EMPTY=')
    expect(fromDraft(d).input!.spec.container).toEqual({ env: { EMPTY: '' } })
  })
})

describe('a draft filled in from a run', () => {
  const stored = {
    name: 'News',
    prompt: 'Read the news.',
    container: { env: { CERT: 'one\ntwo', EMPTY: '' } },
    tools: { builtin: ['Bash(git *)', 'Read'] },
  }

  it('sends what was not touched as it was stored', () => {
    expect(fromOneOffDraft(draftFromRun(stored, 'run')).spec).toEqual(stored)
    expect(fromDraft(draftFromRun(stored, 'task')).input!.spec).toEqual(stored)
  })

  // Each value would be read differently from its text.
  it.each([
    ['labels', { ...stored, labels: { empty: '', padded: ' x ' } }],
    ['hosts', { ...stored, container: { network: { policy: 'allowlist' as const, hosts: [' example.com ', ''] } } }],
    ['placement labels', { ...stored, placement: { labels: { empty: '', padded: ' x ' } } }],
    ['agents', { ...stored, placement: { agents: [' agt_1 ', ''] } }],
    ['required files', { ...stored, result: { type: 'files' as const, required: [' report.md ', ''] } }],
  ])('keeps untouched %s as stored', (_, spec) => {
    expect(fromOneOffDraft(draftFromRun(spec, 'run')).spec).toEqual(spec)
    expect(fromDraft(draftFromRun(spec, 'task')).input!.spec).toEqual(spec)
  })

  it('reads the text of what was changed', () => {
    const d = draftFromRun(stored, 'run')
    const out = fromOneOffDraft({ ...d, tools: ['Read', 'Write'], text: { ...d.text, env: 'MODE=fast', otherTools: '' } }).spec!
    expect(out.container!.env).toEqual({ MODE: 'fast' })
    expect(out.tools!.builtin).toEqual(['Read', 'Write'])
  })

  it('gives nothing to a definition that left it out', () => {
    expect(fromOneOffDraft(draftFromRun({ name: 'News', prompt: 'Read.' }, 'run')).spec).toEqual({ name: 'News', prompt: 'Read.' })
  })

  it.each([
    ['Read the news.', 'Read the news.'],
    ['\n  \n  Read the news.  \nThen stop.', 'Read the news.'],
    ['é'.repeat(100), 'é'.repeat(80)],
    ['😀'.repeat(100), '😀'.repeat(80)],
    ['', 'One-off run'],
  ])('knows the name the server takes from %j', (prompt, name) => {
    expect(nameFromPrompt(prompt)).toBe(name)
  })

  it.each([
    ['Compare two changelogs', 'compare-two-changelogs'],
    ['  Read: the news! ', 'read-the-news'],
    [`${'a'.repeat(63)} b`, 'a'.repeat(63)],
    ['新闻', ''],
  ])('suggests for %j the slug %j', (name, slug) => {
    expect(slugFrom(name)).toBe(slug)
  })
})
