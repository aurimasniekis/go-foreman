import { onlineManager } from '@tanstack/react-query'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { collectPaletteEntries } from '@/components/shell/palette'
import type { Me } from '@/lib/api/auth-types'
import { open, sent, server, signedInWith, startServer } from '@/test/app'

// Holds back the code of the run page, as on a slow connection.
const page = vi.hoisted(() => ({ held: undefined as Promise<void> | undefined }))
vi.mock('@/features/runs/RunResult', async (original) => {
  await page.held
  return original()
})

// The development builds' devtools need a real browser.
vi.mock('@/components/dev/Devtools', () => ({ default: () => null }))
// CodeMirror cannot be typed into here: a text box stands for it.
vi.mock('@/components/ui/code-editor', () => ({
  CodeEditor: ({ label, value, onChange }: { label: string; value: string; onChange?: (v: string) => void }) => <textarea aria-label={label} value={value} onChange={(e) => onChange?.(e.target.value)} />,
}))

const started = { id: 'run_9', task_id: 'tsk_one_off', task_slug: 'one_off', task_name: 'Read the news.', number: 9, name: 'one_off/9', revision: 0, one_off: true, state: 'queued', trigger: { kind: 'manual' }, tokens: 0, cost: '0', created_at: '2026-01-01T10:00:00Z' }

const all = ['runs:read', 'tasks:read', 'tasks:run', 'tasks:write']

const prompt = () => screen.findByRole('textbox', { name: 'Prompt' })
const runButton = () => screen.getByRole('button', { name: 'Run' })
const starts = () => sent('POST /runs')
const keys = () => starts().map((r) => r.headers['Idempotency-Key'])

async function filled() {
  const router = open('/runs/new')
  await userEvent.type(await prompt(), 'Read the news.')
  return router
}

beforeEach(() => {
  startServer()
  server.answers = {
    'GET /tasks': { body: { items: [] } },
    'GET /runs': { body: { items: [] } },
    'POST /runs': { status: 201, body: started },
    'GET /tasks/one_off/runs/9': { body: { ...started, usage: {}, policy: {}, spec: { prompt: '', runtime: {}, tools: {}, result: {}, limits: {}, container: {} } } },
  }
  signedInWith(...all)
})
afterEach(() => vi.unstubAllGlobals())

// First: the run page's code is loaded once, and only here can it still be held back.
describe('leaving for the started run', () => {
  it('works again when Back overtakes the page of the started run', async () => {
    let load = () => {}
    page.held = new Promise<void>((done) => (load = done))
    const router = open('/runs')
    await userEvent.click(await screen.findByRole('link', { name: 'One-off run' }))
    await userEvent.type(await prompt(), 'Read the news.')
    const answered = server.answers['POST /runs']!
    server.answers['POST /runs'] = { lost: true }
    await userEvent.click(runButton())
    await screen.findByText(/It is not known whether the run started/)
    server.answers['POST /runs'] = answered
    await userEvent.click(runButton())
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks/one_off/runs/9'))
    router.history.back()
    load()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Run' })).toBeEnabled())
    expect(router.state.location.pathname).toBe('/runs/new')
    // The start was answered: nothing is unknown any more.
    expect(screen.queryByText(/It is not known whether the run started/)).not.toBeInTheDocument()

    // It asks again before what was written is lost, and starts another run.
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
    await userEvent.click(runButton())
    await waitFor(() => expect(starts()).toHaveLength(3))
    expect(keys()[1]).toBe(keys()[0])
    expect(keys()[2]).not.toBe(keys()[1])
  })
})

describe('who is offered a one-off run', () => {
  const places = [
    ['/runs', 'One-off run'],
    ['/tasks', 'One-off run'],
  ] as const

  it.each(places)('links to it from %s with both permissions', async (url, name) => {
    open(url)
    expect(await screen.findByRole('link', { name })).toHaveAttribute('href', '/runs/new')
  })

  it.each(places.flatMap(([url, name]) => [['tasks:write', url, name] as const, ['tasks:run', url, name] as const]))('offers nothing with only %s on %s', async (only, url, name) => {
    signedInWith('runs:read', 'tasks:read', only)
    open(url)
    await screen.findByRole('heading', { level: 1 })
    expect(screen.queryByRole('link', { name })).not.toBeInTheDocument()
  })

  it.each([
    [['tasks:write', 'tasks:run'], true],
    [['tasks:write'], false],
    [['tasks:run'], false],
  ])('has it in the palette with %j: %s', (permissions, offered) => {
    const me = { authenticated: true, permissions: permissions.map((p) => ({ object: p.split(':')[0], action: p.split(':')[1] })) } as unknown as Me
    expect(collectPaletteEntries({ me, layout: 'desktop' }).some((e) => e.label === 'One-off run')).toBe(offered)
  })

  it.each(['tasks:write', 'tasks:run'])('takes who has only %s from its address to Home', async (only) => {
    signedInWith('runs:read', 'tasks:read', only)
    const router = open('/runs/new')
    await screen.findByRole('heading', { level: 1, name: 'Home' })
    expect(router.state.location.pathname).toBe('/')
  })
})

describe('the one-off editor', () => {
  it('opens on Prompt and has only what a one-off run has', async () => {
    open('/runs/new')
    await prompt()
    expect(screen.getByRole('tab', { name: 'Prompt' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getAllByRole('tab').map((t) => t.textContent)).toEqual(['Prompt', 'Agent & Docker', 'Tools & MCP', 'Results', 'Budgets & Limits', 'Advanced'])
    expect(screen.getByRole('tablist', { name: 'Run settings' })).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Name' })).not.toBeRequired()
    for (const label of [/^Slug/, 'Description', 'Labels', 'Enabled', 'Input schema', 'Example input', 'When runs overlap', 'Runs at once', 'Keep the workspace', /^Workspace/])
      expect(screen.queryByLabelText(label), String(label)).not.toBeInTheDocument()
    // The container's memory is a field of its own; these switches are the task's.
    expect(screen.queryByRole('switch', { name: /Memory|Storage/ })).not.toBeInTheDocument()
    expect(screen.getByLabelText(/^Logs/)).toBeInTheDocument()
  })

  it('starts the run once with what was written, and opens it', async () => {
    const router = await filled()
    await userEvent.click(runButton())
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks/one_off/runs/9'))
    expect(starts()).toHaveLength(1)
    expect(starts()[0]!.body).toEqual({
      spec: { name: '', prompt: 'Read the news.', runtime: { name: 'claude-code' }, tools: { builtin: ['Read', 'Write', 'Edit', 'Glob', 'Grep'] }, result: { type: 'markdown' } },
    })
    expect(keys()[0]).toMatch(/^[0-9a-f]{32}$/)
    expect((await screen.findAllByText('Read the news. #9 was queued.')).length).toBeGreaterThan(0)
  })

  it('starts one run on a double click', async () => {
    let answer = () => {}
    server.answers['POST /runs'] = { status: 201, body: started, after: new Promise<void>((done) => (answer = done)) }
    const router = await filled()
    await userEvent.dblClick(runButton())
    expect(screen.getByRole('button', { name: /Run/ })).toBeDisabled()
    answer()
    await waitFor(() => expect(router.state.location.pathname).toBe('/tasks/one_off/runs/9'))
    expect(starts()).toHaveLength(1)
  })

  it('keeps the key for a retry of the same form, and takes a new one after a change', async () => {
    server.answers['POST /runs'] = { lost: true }
    await filled()
    await userEvent.click(runButton())
    expect(await screen.findByText(/It is not known whether the run started/)).toHaveTextContent('Foreman could not be reached')
    await userEvent.click(runButton())
    await waitFor(() => expect(starts()).toHaveLength(2))
    await userEvent.type(screen.getByRole('textbox', { name: 'Name' }), 'News')
    server.answers['POST /runs'] = { status: 502, body: {} }
    await userEvent.click(runButton())
    await waitFor(() => expect(starts()).toHaveLength(3))
    await screen.findByText(/HTTP 502.*It is not known/)
    const [first, again, changed] = keys()
    expect(again).toBe(first)
    expect(changed).not.toBe(first)
  })

  it('sends the key of an unanswered start again after a change that was refused', async () => {
    server.answers['POST /runs'] = { lost: true }
    await filled()
    const name = screen.getByRole('textbox', { name: 'Name' })
    await userEvent.click(runButton())
    await screen.findByText(/It is not known whether the run started/)

    server.answers['POST /runs'] = { status: 422, body: { code: 'validation_failed', detail: 'invalid', errors: [{ field: 'spec.name', message: 'is not allowed here' }] } }
    await userEvent.type(name, 'x')
    await userEvent.click(runButton())
    await screen.findByText('is not allowed here')
    // The refusal says nothing about the unanswered start.
    expect(screen.getByText(/It is not known whether the run started/)).toBeInTheDocument()

    server.answers['POST /runs'] = { status: 201, body: started }
    await userEvent.clear(name)
    await userEvent.click(runButton())
    await waitFor(() => expect(starts()).toHaveLength(3))
    const [lost, refused, again] = keys()
    expect(refused).not.toBe(lost)
    expect(again).toBe(lost)
  })

  it('leaves who has gone elsewhere there when the run starts', async () => {
    let answer = () => {}
    server.answers['POST /runs'] = { status: 201, body: started, after: new Promise<void>((done) => (answer = done)) }
    const router = await filled()
    await userEvent.click(runButton())
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Leave' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/runs'))
    answer()
    expect((await screen.findAllByText('Read the news. #9 was queued.')).length).toBeGreaterThan(0)
    expect(router.state.location.pathname).toBe('/runs')
  })

  it('tries at once also while the browser says it is offline', async () => {
    await filled()
    onlineManager.setOnline(false)
    try {
      await userEvent.click(runButton())
      await waitFor(() => expect(starts()).toHaveLength(1))
    } finally {
      onlineManager.setOnline(true)
    }
  })

  it('starts a run by its button only, not by Enter in a field', async () => {
    await filled()
    await userEvent.type(screen.getByRole('textbox', { name: 'Name' }), 'News{Enter}')
    expect(runButton()).toBeEnabled()
    expect(starts()).toHaveLength(0)
    runButton().focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(starts()).toHaveLength(1))
  })

  it('starts no run when the form itself is submitted', async () => {
    await filled()
    // jsdom submits no form of several fields on Enter, so it is submitted here.
    fireEvent.submit(runButton().closest('form')!)
    expect(runButton()).toBeEnabled()
    expect(starts()).toHaveLength(0)
  })

  it('still saves a task by Enter in a field', async () => {
    open('/tasks/new')
    await userEvent.type(await prompt(), 'Read the news.')
    await userEvent.click(screen.getByRole('tab', { name: 'General' }))
    await userEvent.type(screen.getByRole('textbox', { name: /^Name/ }), 'News{Enter}')
    await waitFor(() => expect(sent('POST /tasks')).toHaveLength(1))
  })

  it('says what a conflict means, and takes a new key after it', async () => {
    server.answers['POST /runs'] = { status: 409, body: { code: 'conflict', detail: 'Idempotency-Key was already used for a different request' } }
    await filled()
    await userEvent.click(runButton())
    expect(await screen.findByText(/A run may already have been started: look in Runs/)).toBeInTheDocument()
    await userEvent.click(runButton())
    await waitFor(() => expect(starts()).toHaveLength(2))
    expect(keys()[1]).not.toBe(keys()[0])
  })

  it('replaces the word about an unanswered start with what a conflict says', async () => {
    server.answers['POST /runs'] = { lost: true }
    await filled()
    await userEvent.click(runButton())
    await screen.findByText(/It is not known whether the run started/)
    server.answers['POST /runs'] = { status: 409, body: { code: 'conflict', detail: 'Idempotency-Key was already used for a different request' } }
    await userEvent.click(runButton())
    expect(await screen.findByText(/A run may already have been started: look in Runs/)).toBeInTheDocument()
    expect(screen.queryByText(/It is not known whether the run started/)).not.toBeInTheDocument()
  })

  it.each([
    ['spec.container.image', 'Agent & Docker'],
    ['spec.name', 'Prompt'],
    ['spec.retention.logs_days', 'Advanced'],
  ])('puts a refused %s on the tab %s', async (field, tab) => {
    server.answers['POST /runs'] = { status: 422, body: { code: 'validation_failed', detail: 'invalid', errors: [{ field: `body.${field}`, message: 'is not allowed here' }] } }
    await filled()
    await userEvent.click(screen.getByRole('tab', { name: 'Results' }))
    await userEvent.click(runButton())
    expect(await screen.findByText('is not allowed here')).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: new RegExp(tab) })).toHaveAttribute('aria-selected', 'true')
    expect(within(screen.getByRole('tab', { name: new RegExp(tab) })).getByRole('img', { name: 'has problems' })).toBeInTheDocument()
    // Refused is not started: the button can be used again.
    expect(runButton()).toBeEnabled()
  })

  it('says above the form what no tab shows', async () => {
    server.answers['POST /runs'] = { status: 422, body: { code: 'validation_failed', detail: 'invalid', errors: [{ field: 'spec.persistence', message: 'a one-off run keeps no memory' }] } }
    await filled()
    await userEvent.click(runButton())
    expect(await screen.findByText('spec.persistence: a one-off run keeps no memory')).toBeInTheDocument()
  })

  it('shows the prompt of a run without a name', async () => {
    server.answers['POST /tasks/preview'] = { body: { prompt: 'Read the news.', harness: '', variables: [] } }
    await filled()
    await userEvent.click(screen.getByRole('button', { name: 'Show the prompt' }))
    await waitFor(() => expect(sent('POST /tasks/preview')).toHaveLength(1))
    expect(sent('POST /tasks/preview')[0]!.body).toMatchObject({ slug: 'one_off', spec: { name: 'One-off run', prompt: 'Read the news.' } })
  })

  it('asks before leaving with changes, without a word about a task', async () => {
    const router = await filled()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('Leave without running?')
    expect(dialog).not.toHaveTextContent(/task|save/i)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Leave' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/runs'))
    expect(starts()).toHaveLength(0)
  })

  it('tells a failure also to who has left the form meanwhile', async () => {
    let answer = () => {}
    server.answers['POST /runs'] = { lost: true, after: new Promise<void>((done) => (answer = done)) }
    const router = await filled()
    await userEvent.click(runButton())
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Leave' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/runs'))
    answer()
    // The form's keys went with it, so nothing is promised about running again.
    const told = await screen.findAllByText(/It is not known whether the run started/)
    expect(told[0]!.textContent).toBe('Foreman could not be reached. Check that the server is running. It is not known whether the run started: look in Runs before starting it again.')
  })

  it('says on the form that the same definition starts no second run', async () => {
    server.answers['POST /runs'] = { lost: true }
    await filled()
    await userEvent.click(runButton())
    const form = within(runButton().closest('form')!)
    expect((await form.findByText(/It is not known whether the run started/)).textContent).toBe(
      'Foreman could not be reached. Check that the server is running. It is not known whether the run started. Running the same definition again does not start a second one, unless Foreman has restarted since: if in doubt, look in Runs.',
    )
  })

  it('leaves an untouched form without asking', async () => {
    const router = open('/runs/new')
    await prompt()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/runs'))
  })
})
