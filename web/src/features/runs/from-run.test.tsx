import { focusManager } from '@tanstack/react-query'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { RunDetail, TaskSpec } from '@/lib/api/types'
import { open, sent, server, signedInWith, startServer } from '@/test/app'

// The development builds' devtools need a real browser.
vi.mock('@/components/dev/Devtools', () => ({ default: () => null }))
// CodeMirror cannot be typed into here: a text box stands for it.
vi.mock('@/components/ui/code-editor', () => ({
  CodeEditor: ({ label, value, onChange }: { label: string; value: string; onChange?: (v: string) => void }) => <textarea aria-label={label} value={value} onChange={(e) => onChange?.(e.target.value)} />,
}))

/** What the server keeps of a run started with much that a form could lose. */
const definition: TaskSpec = {
  name: 'Read the news.',
  prompt: 'Read the news.\nThen list it.',
  runtime: { name: 'claude-code', model: 'a-model-of-its-own' },
  container: { env: { CERT: 'one\ntwo', EMPTY: '', PADDED: ' x ' }, network: { policy: 'allowlist', hosts: ['example.com'] } },
  placement: { labels: { gpu: 'true' } },
  tools: { builtin: ['Bash(git *)', 'Read'] },
  result: { type: 'files', required: ['report.md'] },
  limits: { cost_usd: '2' },
}

const run = {
  id: 'run_1',
  task_id: 'tsk_one_off',
  task_slug: 'one_off',
  task_name: 'Read the news.',
  number: 7,
  name: 'one_off/7',
  revision: 0,
  one_off: true,
  state: 'succeeded',
  trigger: { kind: 'manual' },
  tokens: 0,
  cost: '0',
  created_at: '2026-01-01T10:00:00Z',
  usage: { input: 0, output: 0, cache_read: 0, cache_write: 0 },
  cost_complete: true,
  turns: 0,
  mcp_calls: 0,
  policy: {},
  spec: { prompt: '', harness: '', runtime: {}, tools: {}, result: {}, limits: {}, container: {} },
  definition,
} as unknown as RunDetail

const all = ['runs:read', 'tasks:read', 'tasks:run', 'tasks:write']
const edit = 'Edit and run again'
const save = 'Save as a task'

/** onAPhone makes every media query of a narrow window match. */
function onAPhone() {
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: query.includes('max-width'), media: query, addEventListener() {}, removeEventListener() {} }))
}

const prompt = () => screen.findByRole('textbox', { name: 'Prompt' })

beforeEach(() => {
  startServer()
  server.answers = {
    'GET /tasks': { body: { items: [] } },
    'GET /runs': { body: { items: [] } },
    'GET /runs/run_1': { body: run },
    'GET /tasks/one_off/runs/7': { body: run },
    'POST /runs': { status: 201, body: { ...run, id: 'run_2', number: 8 } },
    'GET /tasks/one_off/runs/8': { body: { ...run, id: 'run_2', number: 8 } },
  }
  signedInWith(...all)
})
afterEach(() => vi.unstubAllGlobals())

describe('what a finished one-off run offers', () => {
  const page = async () => {
    open('/tasks/one_off/runs/7')
    await screen.findByRole('heading', { level: 1 })
  }

  it('links to both forms with the run', async () => {
    await page()
    expect(screen.getByRole('link', { name: edit })).toHaveAttribute('href', '/runs/new?from=run_1')
    expect(screen.getByRole('link', { name: save })).toHaveAttribute('href', '/tasks/new?from_run=run_1')
    expect(screen.queryByRole('button', { name: 'More actions' })).not.toBeInTheDocument()
  })

  it.each([
    ['without tasks:read', ['tasks:write', 'tasks:run'], false, false],
    ['without tasks:write', ['tasks:read', 'tasks:run'], false, false],
    ['without tasks:run', ['tasks:read', 'tasks:write'], false, true],
  ])('%s', async (_, permissions, editing, saving) => {
    signedInWith('runs:read', ...permissions)
    await page()
    expect(!!screen.queryByRole('link', { name: edit })).toBe(editing)
    expect(!!screen.queryByRole('link', { name: save })).toBe(saving)
  })

  it.each([
    ['while it is running', { state: 'running' }],
    ['on the run of a task', { one_off: false }],
  ])('offers neither %s', async (_, over) => {
    server.answers['GET /tasks/one_off/runs/7'] = { body: { ...run, ...over } }
    await page()
    expect(screen.queryByRole('link', { name: edit })).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: save })).not.toBeInTheDocument()
  })

  it('has them in a menu on a phone, beside Run again, for the keyboard', async () => {
    onAPhone()
    const router = open('/tasks/one_off/runs/7')
    const more = await screen.findByRole('button', { name: 'More actions' })
    expect(screen.getByRole('button', { name: 'Run again' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: save })).not.toBeInTheDocument()

    more.focus()
    await userEvent.keyboard('{Enter}')
    const menu = await screen.findByRole('menu')
    expect(within(menu).getAllByRole('menuitem').map((i) => i.textContent?.trim())).toEqual([edit, save])
    expect(within(menu).getByRole('menuitem', { name: edit })).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}{Enter}')
    await waitFor(() => expect(router.state.location.href).toBe('/tasks/new?from_run=run_1'))
  })
})

describe('edit and run again', () => {
  const form = async (url = '/runs/new?from=run_1') => {
    const router = open(url)
    await prompt()
    return router
  }

  it('opens with the definition of the run, and starts a new run with exactly it', async () => {
    const router = await form()
    expect(screen.getByText('Filled in from Read the news. #7. That run stays as it is.')).toBeInTheDocument()
    expect(await prompt()).toHaveValue(definition.prompt)
    // The name came from the prompt, so it is left to follow it.
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('')
    expect(screen.getByRole('combobox', { name: 'Model', hidden: true })).toHaveValue('a-model-of-its-own')

    await userEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks/one_off/runs/8'))
    expect(sent('POST /runs')).toHaveLength(1)
    expect(sent('POST /runs')[0]!.body).toEqual({ spec: { ...definition, name: '' } })
    expect(server.asked.filter((r) => !r.line.startsWith('GET ')).map((r) => r.line)).toEqual(['POST /runs'])
  })

  it('explains ⏎ in the environment, where a value has several lines', async () => {
    await form()
    await userEvent.click(screen.getByRole('tab', { name: /Agent & Docker/ }))
    expect(screen.getByText(/⏎ stands for a line break in a value/)).toBeVisible()
  })

  it('leaves ⏎ out when no value has several lines', async () => {
    server.answers['GET /runs/run_1'] = {
      body: { ...run, definition: { ...definition, container: { ...definition.container, env: { LOG_LEVEL: 'debug', EMPTY: '' } } } },
    }
    await form()
    await userEvent.click(screen.getByRole('tab', { name: /Agent & Docker/ }))
    expect(screen.getByText(/One NAME=value per line/)).toBeVisible()
    expect(screen.queryByText(/⏎ stands for a line break/)).not.toBeInTheDocument()
  })

  it('sends description, icon and labels as stored, which have no field', async () => {
    const stored = { ...definition, description: 'Reads the news.', icon: 'rss', labels: { team: '', area: 'news' } }
    server.answers['GET /runs/run_1'] = { body: { ...run, definition: stored } }
    await form()
    await userEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(sent('POST /runs')).toHaveLength(1))
    expect(sent('POST /runs')[0]!.body).toEqual({ spec: { ...stored, name: '' } })
  })

  it('keeps a name that was given', async () => {
    server.answers['GET /runs/run_1'] = { body: { ...run, definition: { ...definition, name: 'News' } } }
    await form()
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('News')
  })

  it('takes a new key every time the form is opened', async () => {
    const router = await form()
    await userEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks/one_off/runs/8'))
    await router.navigate({ to: '/runs/new', search: { from: 'run_1' } })
    await prompt()
    await userEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(sent('POST /runs')).toHaveLength(2))
    const [first, second] = sent('POST /runs').map((r) => r.headers['Idempotency-Key'])
    expect(second).not.toBe(first)
  })

  it('keeps the run in the address across the tabs, and leaves an unchanged form without asking', async () => {
    const router = await form()
    await userEvent.click(screen.getByRole('tab', { name: 'Results' }))
    await waitFor(() => expect(router.state.location.search).toEqual({ from: 'run_1', tab: 'results' }))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/runs'))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })

  it('asks before a changed form is given up for an empty one', async () => {
    const router = await form()
    await userEvent.type(await prompt(), ' Now.')
    void router.navigate({ to: '/runs/new' })
    const dialog = await screen.findByRole('alertdialog')
    expect(screen.getByRole('textbox', { name: 'Prompt', hidden: true })).toHaveValue(`${definition.prompt} Now.`)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Leave' }))
    await waitFor(async () => expect(await prompt()).toHaveValue(''))
  })
})

describe('save as a task', () => {
  const form = async () => {
    const router = open('/tasks/new?from_run=run_1')
    await screen.findByRole('textbox', { name: /^Name/ })
    return router
  }

  it('opens New task filled in, and saves only on Create task', async () => {
    server.answers['POST /tasks'] = { status: 201, body: { id: 'tsk_2', slug: 'read-the-news', enabled: true, revision: 1, spec: definition } }
    const router = await form()
    expect(screen.getByText('Filled in from Read the news. #7. Nothing is saved until you choose Create task.')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: /^Name/ })).toHaveValue('Read the news.')
    expect(screen.getByRole('textbox', { name: /^Slug/ })).toHaveValue('read-the-news')
    expect(server.asked.every((r) => r.line.startsWith('GET '))).toBe(true)

    await userEvent.click(screen.getByRole('button', { name: 'Create task' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks/read-the-news'))
    expect(sent('POST /tasks')[0]!.body).toEqual({ slug: 'read-the-news', enabled: true, spec: definition })
    expect(sent('POST /runs')).toHaveLength(0)
  })

  it('has a slug also for a name without letters a slug may have, which can be changed', async () => {
    server.answers['GET /runs/run_1'] = { body: { ...run, definition: { ...definition, name: '新闻' } } }
    await form()
    const slug = screen.getByRole('textbox', { name: /^Slug/ })
    expect(slug).toHaveValue('one-off-run')
    await userEvent.clear(slug)
    await userEvent.type(slug, 'news')
    expect(slug).toHaveValue('news')
  })

  it('lets the slug follow the name until it is edited', async () => {
    await form()
    const name = screen.getByRole('textbox', { name: /^Name/ })
    await userEvent.clear(name)
    await userEvent.type(name, 'Daily news')
    expect(screen.getByRole('textbox', { name: /^Slug/ })).toHaveValue('daily-news')
  })

  it('keeps the run in the address across the tabs', async () => {
    const router = await form()
    await userEvent.click(screen.getByRole('tab', { name: 'Results' }))
    await waitFor(() => expect(router.state.location.search).toEqual({ from_run: 'run_1', tab: 'results' }))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })

  it('leaves an unchanged form without asking', async () => {
    const router = await form()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks'))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })
})

describe('the definition a form is filled in from', () => {
  it('is read once while the form is open', async () => {
    open('/runs/new?from=run_1')
    await prompt()
    // What would read a stale answer again.
    focusManager.setFocused(false)
    focusManager.setFocused(true)
    await new Promise((r) => setTimeout(r, 50))
    expect(sent('GET /runs/run_1')).toHaveLength(1)
    focusManager.setFocused(undefined)
  })

  it('is not kept once the form is left', async () => {
    const router = open('/runs/new?from=run_1')
    await prompt()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/runs'))
    server.answers['GET /runs/run_1'] = { body: { ...run, definition: { ...definition, prompt: 'Read it again.' } } }
    // gcTime counts from a timer.
    await new Promise((r) => setTimeout(r, 10))
    await router.navigate({ to: '/runs/new', search: { from: 'run_1' } })
    await waitFor(async () => expect(await prompt()).toHaveValue('Read it again.'))
    expect(sent('GET /runs/run_1')).toHaveLength(2)
  })
})

describe('a schema with empty parts', () => {
  const schema = { type: 'object', properties: { title: { type: 'string', default: '' }, extra: {} }, required: ['extra'] }
  const stored: TaskSpec = { ...definition, container: undefined, result: { type: 'json', schema } }
  const task = { id: 'tsk_2', slug: 'news', enabled: true, revision: 1, spec: { ...stored, input_schema: schema } }

  beforeEach(() => {
    server.answers['GET /runs/run_1'] = { body: { ...run, definition: stored } }
    server.answers['POST /tasks'] = { status: 201, body: task }
  })

  it('is sent as stored by Edit and run again', async () => {
    open('/runs/new?from=run_1')
    await prompt()
    await userEvent.click(screen.getByRole('button', { name: 'Run' }))
    await waitFor(() => expect(sent('POST /runs')).toHaveLength(1))
    expect((sent('POST /runs')[0]!.body as { spec: TaskSpec }).spec.result!.schema).toEqual(schema)
  })

  it('is sent as stored by Save as a task', async () => {
    open('/tasks/new?from_run=run_1')
    await userEvent.click(await screen.findByRole('button', { name: 'Create task' }))
    await waitFor(() => expect(sent('POST /tasks')).toHaveLength(1))
    expect((sent('POST /tasks')[0]!.body as { spec: TaskSpec }).spec.result!.schema).toEqual(schema)
  })

  it('is sent as typed by New task', async () => {
    open('/tasks/new')
    await userEvent.type(await screen.findByRole('textbox', { name: /^Name/ }), 'News')
    await userEvent.click(screen.getByRole('tab', { name: 'Input & Prompt' }))
    await userEvent.click(await screen.findByRole('textbox', { name: 'Input schema' }))
    await userEvent.paste(JSON.stringify(schema))
    await userEvent.click(screen.getByRole('button', { name: 'Create task' }))
    await waitFor(() => expect(sent('POST /tasks')).toHaveLength(1))
    expect((sent('POST /tasks')[0]!.body as { spec: TaskSpec }).spec.input_schema).toEqual(schema)
  })

  it('is sent as stored by Edit task', async () => {
    server.answers['GET /tasks/news'] = { body: task }
    server.answers['PUT /tasks/tsk_2'] = { body: { ...task, revision: 2 } }
    open('/tasks/news?tab=general')
    await userEvent.type(await screen.findByRole('textbox', { name: /^Name/ }), ' daily')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(server.asked.map((r) => r.line).filter((l) => !l.startsWith('GET '))).toEqual(['PUT /tasks/tsk_2']))
    const out = (sent('PUT /tasks/tsk_2')[0]!.body as { spec: TaskSpec }).spec
    expect([out.input_schema, out.result!.schema]).toEqual([schema, schema])
  })
})

describe('a link that cannot fill in a form', () => {
  const pages = [
    ['/runs/new?from=', 'Start an empty one', '/runs/new'],
    ['/tasks/new?from_run=', 'Start an empty task', '/tasks/new'],
  ] as const

  const told = async (url: string, title: string, emptyName: string, empty: string) => {
    open(url)
    expect(await screen.findByText(title)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: emptyName })).toHaveAttribute('href', empty)
    expect(screen.getByRole('link', { name: 'All runs' })).toHaveAttribute('href', '/runs')
    expect(screen.queryByRole('textbox', { name: /Prompt|Name/ })).not.toBeInTheDocument()
  }

  it.each(pages)('says on %s that there is no such run', async (url, emptyName, empty) => {
    await told(`${url}run_gone`, 'There is no such run', emptyName, empty)
  })

  // A dot is in no ID; unlike "..", an address keeps it, so a request for it would be seen.
  it.each(pages)('asks for nothing on %s when what is named is no ID', async (url, emptyName, empty) => {
    await told(`${url}run.1`, 'There is no such run', emptyName, empty)
    expect(sent('GET /runs/run.1')).toHaveLength(0)
  })

  it.each(pages)('says on %s that the run is a task’s, and links to it', async (url, emptyName, empty) => {
    server.answers['GET /runs/run_1'] = { body: { ...run, one_off: false, task_slug: 'parse-feed', definition: undefined } }
    await told(`${url}run_1`, 'This is a run of a task', emptyName, empty)
    expect(screen.getByRole('link', { name: 'Open the run' })).toHaveAttribute('href', '/tasks/parse-feed/runs/7')
  })

  it.each(pages)('says on %s that the definition may not be read', async (url, emptyName, empty) => {
    signedInWith('runs:read', 'tasks:run', 'tasks:write')
    await told(`${url}run_1`, 'You may not read this run’s definition', emptyName, empty)
    expect(sent('GET /runs/run_1')).toHaveLength(0)
  })

  it.each(pages)('offers on %s to try again after a failed load', async (url) => {
    server.answers['GET /runs/run_1'] = { status: 500, body: { detail: 'it broke' } }
    open(`${url}run_1`)
    expect(await screen.findByText('The run could not be loaded')).toBeInTheDocument()
    server.answers['GET /runs/run_1'] = { body: run }
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await prompt()).toHaveValue(definition.prompt)
  })
})
